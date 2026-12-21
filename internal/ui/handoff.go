package mycodeui

import (
	"strings"

	"mycode/internal/agent"
	"mycode/internal/core"
	"mycode/internal/git"
)

type handoffKind int

const (
	handoffContinue handoffKind = iota
	handoffReview
	handoffVerify
)

const handoffBudget = core.HandoffBudget
const omitted = "\n[… omitted …]\n"

func handoffClip(text string, limit int) string { return core.HandoffClip(text, limit) }

// Copy only the fields used by the shared planner. In particular no terminal,
// editor or reactive UI state escapes this snapshot.
func handoffSource(th *Thread) *core.Thread {
	src := &core.Thread{ID: th.ID, Title: th.displayTitle(), CustomTitle: th.CustomTitle, Provider: string(th.Provider), HandoffGoal: th.HandoffGoal, Branch: th.Branch, WorktreePath: th.WorktreePath}
	for _, f := range th.Files {
		if f != nil {
			src.Diffs = append(src.Diffs, core.DiffFile{Path: f.Path, Added: f.Added, Deleted: f.Deleted})
		}
	}
	for _, m := range th.Messages {
		if m == nil {
			continue
		}
		cm := core.Message{ID: m.ID, Role: "assistant", Text: m.Text, AutoHandoff: m.autoHandoff, Outcome: string(m.outcome), IsStreaming: m.ThinkingLive}
		if m.IsUser {
			cm.Role = "user"
		}
		for _, p := range m.PlanSteps {
			cm.PlanSteps = append(cm.PlanSteps, core.PlanStep{Title: p.Title, Status: p.Status})
		}
		if m.Tools != nil {
			for _, it := range m.Tools.Items {
				if it != nil {
					cm.Tools = append(cm.Tools, projectUIToolToCore(it, false))
				}
			}
		}
		src.Messages = append(src.Messages, cm)
	}
	return src
}

func (a *App) projectHandoffSource(th *Thread) *core.Thread {
	src := handoffSource(th)
	if repo := a.repoByID(th.RepoID); th.RepoID != "" && repo != nil && !th.isQuickChat() {
		src.ProjectMemory = repo.ProjectMemory
	}
	return src
}

func handoffGoal(th *Thread) string { return core.HandoffGoal(handoffSource(th)) }

func handoffExcerpt(th *Thread, limit int) string {
	body, _ := core.HandoffHistory(handoffSource(th), limit, false)
	return body
}

func (kind handoffKind) wire() core.HandoffKind {
	switch kind {
	case handoffReview:
		return core.HandoffKindReview
	case handoffVerify:
		return core.HandoffKindVerify
	default:
		return core.HandoffKindContinue
	}
}

type handoffInput struct {
	kind              handoffKind
	autoNote          bool
	goal              string
	sourceID          string
	messages          int
	from, target      Provider
	model, effort     string
	serviceTier       string
	mode              agent.PermissionMode
	context, snapshot string
}

func (a *App) handoffMode(kind handoffKind, target Provider) agent.PermissionMode {
	return core.HandoffMode(a.providerRegistry(), kind.wire(), agent.Provider(target))
}

func (a *App) makeHandoff(th *Thread, kind handoffKind, target Provider, goal, patch string, extended bool) *handoffInput {
	if kind == handoffContinue {
		goal = handoffGoal(th)
	}
	h := &handoffInput{
		kind: kind, goal: goal,
		sourceID: th.ID, messages: len(th.Messages),
		from: th.Provider, target: target,
		mode: a.handoffMode(kind, target),
	}
	h.context, h.snapshot = core.HandoffContext(a.projectHandoffSource(th), a.lang(), a.providerDisplayName(th.Provider), kind.wire(), goal, patch, extended)
	return h
}

func (h *handoffInput) prompt(text string) string {
	if h.autoNote {
		return strings.TrimSpace(h.context)
	}
	return h.context + text
}

// The preview and the outgoing request must use the same patch. Exclude
// binary/truncated placeholders and common secret files. An omitted file
// is explicitly marked so a reviewer cannot claim full coverage.
func handoffPatch(changes []git.FileChange) string {
	patch, _ := core.BuildHandoffPatch("", changes, true, true)
	return patch
}
