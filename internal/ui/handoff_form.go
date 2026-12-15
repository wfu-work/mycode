package mycodeui

import (
	"context"
	"path/filepath"
	"strings"

	"mycode/internal/agent"
	"mycode/internal/git"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
)

type handoffForm struct {
	src             *Thread
	kind            handoffKind
	target          Provider
	goal, note      *ui.Signal[string]
	extended, added *ui.Signal[bool]
	patch           string
	preview         string
	previewSnapshot string
	peek            bool
	loading         bool
	version         int
}

func (tab *ChatTab) composerAgent(t *Thread) (Provider, string, string, agent.PermissionMode) {
	if h := tab.pendingSwitch; h != nil {
		return h.target, h.model, h.effort, h.mode
	}
	return t.Provider, t.ModelID, t.Effort, t.Mode
}

func (a *App) openHandoff(t *Thread, kind handoffKind) {
	if t.history != nil {
		a.toast(a.t("handoff.busy"))
		return
	}
	if cur := a.handoff; kind != handoffContinue && cur != nil && cur.kind == kind && cur.src == t {
		a.handoff = nil
		a.markDiff()
		return
	}
	f := &handoffForm{src: t, kind: kind, goal: ui.NewSignal(handoffGoal(t)), note: ui.NewSignal(""), extended: ui.NewSignal(false), added: ui.NewSignal(false)}
	for _, opt := range a.selectableAgents() {
		if opt.Provider == t.Provider {
			continue
		}
		if f.target == "" || opt.Provider == ProviderCodex {
			f.target = opt.Provider
		}
	}
	if f.target == "" {
		a.toast(a.t("handoff.unavailable"))
		return
	}
	a.handoff = f
	if kind == handoffContinue {
		a.handoffOpen.Set(true)
	} else if kind == handoffReview {
		a.prepareReview(f, false)
	}
	a.markDiff()
}

func (a *App) peekSwitch(h *handoffInput) {
	a.handoff = &handoffForm{kind: handoffContinue, preview: h.context, peek: true}
	a.handoffOpen.Set(true)
	a.markDiff()
}

func (a *App) handoffRequest(f *handoffForm) (*handoffInput, string) {
	h := a.makeHandoff(f.src, f.kind, f.target, strings.TrimSpace(f.goal.Peek()), f.patch, f.extended.Peek())
	note := strings.TrimSpace(f.note.Peek())
	if note == "" {
		// Keep the button caption in the chat, without turning it into a user instruction.
		h.autoNote = true
		note = a.t(f.submitKey())
	}
	return h, note
}

func (f *handoffForm) submitKey() string {
	switch f.kind {
	case handoffReview:
		return "handoff.submitReview"
	case handoffVerify:
		return "handoff.submitVerify"
	default:
		return "handoff.submit"
	}
}

func (a *App) submitHandoff(f *handoffForm) {
	if a.handoff != f || f.loading || a.activeThread() != f.src {
		return
	}
	if f.kind == handoffReview {
		if !strings.Contains(f.patch, "@@ ") {
			a.toast(a.t("handoff.empty"))
			return
		}
		if !f.src.IsDemo {
			a.prepareReview(f, true)
			return
		}
	}
	a.sendHandoff(f)
}

func (a *App) sendHandoff(f *handoffForm) {
	if a.handoff != f || a.activeThread() != f.src {
		return
	}
	h, note := a.handoffRequest(f)
	if f.preview != "" && (f.preview != h.prompt(note) || f.previewSnapshot != h.snapshot) {
		f.preview, f.previewSnapshot = h.prompt(note), h.snapshot
		a.toast(a.t("handoff.changed"))
		a.markOverlays()
		a.markDiff()
		return
	}
	if a.startHandoff(a.focusedPane(), f.src, h, note) != nil {
		a.handoffOpen.Set(false)
		a.handoff = nil
		a.Sync()
	}
}

// Snapshots are immutable. Building a patch and checking it against disk
// on submit can be expensive, so neither operation belongs in a UI frame.
func (a *App) prepareReview(f *handoffForm, submit bool) {
	type file struct {
		change    git.FileChange
		old, next editor.Snapshot
	}
	t := f.src
	var files []file
	for _, d := range t.Files {
		if d == nil || reviewSide(d, true) == nil || reviewSide(d, false) == nil {
			continue
		}
		files = append(files, file{git.FileChange{Path: d.Path, ChangeKind: d.ChangeKind}, d.PanelDiff.Old.Snapshot(), d.PanelDiff.New.Snapshot()})
	}
	dir, base, demo := expandHome(t.WorktreePath), t.BaseBranch, t.IsDemo
	multi, subs := a.threadMultiSubRepos(t)
	added := f.added.Peek()
	// A click authorizes this recipient and these instructions only. Git
	// revalidation can finish after the user has edited the form.
	target, goal, note := f.target, f.goal.Peek(), f.note.Peek()
	count, provider := len(t.Messages), t.Provider
	f.loading = true
	f.version++
	version := f.version
	a.markDiff()
	go func() {
		var changes []git.FileChange
		var err error
		if submit {
			if multi {
				changes, err = git.MultiRepoStatusAndDiffs(context.Background(), dir, subs)
			} else {
				changes, err = git.StatusAndDiffs(context.Background(), dir, base)
			}
		} else {
			for _, file := range files {
				d := file.change
				d.OldContent, d.NewContent = file.old.String(), file.next.String()
				changes = append(changes, d)
			}
		}
		var selected []git.FileChange
		var root string
		if !demo {
			root, _ = filepath.EvalSymlinks(dir)
		}
		for _, d := range changes {
			if d.ChangeKind == "A" && !added {
				continue
			}
			if !demo && d.ChangeKind != "D" {
				path := filepath.Join(dir, d.Path)
				real, e := filepath.EvalSymlinks(path)
				if e != nil || root == "" || !filepath.IsLocal(d.Path) || real != filepath.Join(root, d.Path) {
					continue
				}
			}
			selected = append(selected, d)
		}
		patch := handoffPatch(selected)
		a.runOnUI(func() {
			if a.handoff != f || f.version != version {
				return
			}
			f.loading = false
			if submit {
				if err != nil || patch != f.patch || target != f.target || goal != f.goal.Peek() || note != f.note.Peek() || count != len(t.Messages) || provider != t.Provider {
					f.preview = ""
					f.patch = patch
					a.toast(a.t("handoff.changed"))
					a.refreshThreadDiffsAsync(t, nil, false)
				} else {
					a.sendHandoff(f)
				}
			} else {
				f.patch = patch
			}
			a.markDiff()
		})
	}()
}
