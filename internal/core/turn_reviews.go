package core

import (
	"context"
	"errors"
	"sort"
	"sync"

	"mycode/internal/agent"
	"mycode/internal/contract/plugin"
	"mycode/internal/turnreview"
)

// Only an exact match for a preselected check can provide a verification result.
type ReviewObserver struct {
	Store       *turnreview.Store
	Thread, Run string
	mu          sync.Mutex
	commands    map[string]string
}

func (o *ReviewObserver) Begin(ctx context.Context, message, dir string, workflow *WorkflowTurn) {
	check := ""
	var source turnreview.Source
	if workflow != nil {
		source = workflow.Source
		check = workflow.Check
	}
	o.Store.BeginChecked(ctx, o.Thread, o.Run, message, dir, workflow != nil, check, source)
}

func (o *ReviewObserver) Observe(ctx context.Context, ev agent.Event) {
	if o.Store == nil || ev.ToolID == "" || (ev.Kind != agent.EventToolStart && ev.Kind != agent.EventToolUpdate && ev.Kind != agent.EventToolEnd) {
		return
	}
	o.mu.Lock()
	if ev.ToolCommand != "" {
		if o.commands == nil {
			o.commands = map[string]string{}
		}
		o.commands[ev.ToolID] = ev.ToolCommand
	}
	cmd := o.commands[ev.ToolID]
	if ev.Kind == agent.EventToolEnd {
		delete(o.commands, ev.ToolID)
	}
	o.mu.Unlock()
	if ev.Kind == agent.EventToolEnd && ev.ToolExitCode != nil && cmd != "" {
		o.Store.Check(ctx, o.Thread, o.Run, cmd, *ev.ToolExitCode)
	}
}

func FinishReview(wg *sync.WaitGroup, profile string, r TurnReport, hasResult bool, events WorkspaceEvents) {
	if profile == "" || r.RunID == "" || r.WorktreePath == "" {
		return
	}
	wg.Go(func() {
		if turnreview.For(profile).Finish(r.ThreadID, r.RunID, string(r.Outcome), hasResult) {
			events.ThreadUpdated(r.ThreadID)
		}
	})
}

func DecorateReviews(snap *plugin.LiveSessionsSnapshot, profile string) {
	if snap == nil {
		return
	}
	inbox := turnreview.For(profile).Inbox()
	for i, sess := range snap.Sessions {
		state := inbox[sess.ThreadID]
		if state == "" {
			continue
		}
		if sess.Status == "waiting" || sess.PendingApprovals > 0 {
			state = "waiting"
		} else if sess.Status == "running" {
			state = "tracked"
		}
		snap.Sessions[i].ReviewState = state
	}
}

type ReviewCommand struct {
	Action  string `json:"action"`
	RunID   string `json:"run_id"`
	Version string `json:"version"`
	Enabled bool   `json:"enabled"`
	Check   string `json:"check"`
}
type ReviewItem struct {
	ThreadID string `json:"thread_id"`
	Repo     string `json:"repo"`
	Title    string `json:"title"`
	State    string `json:"state"`
}
type ReviewPage struct {
	Code      string              `json:"code,omitempty"`
	Tracking  turnreview.Tracking `json:"tracking"`
	Turns     []turnreview.Review `json:"turns"`
	Inbox     []ReviewItem        `json:"inbox"`
	Summary   string              `json:"summary,omitempty"`
	NewThread string              `json:"new_thread,omitempty"`
}

func reviewBlockers(snap Snapshot) map[string]bool {
	blocked := map[string]bool{}
	for _, a := range snap.Approvals {
		if a.Decision == "" {
			blocked[a.ThreadID] = true
		}
	}
	for _, q := range snap.Questions {
		blocked[q.ThreadID] = true
	}
	return blocked
}

// All paths and Git refs originate from the host's own registered thread.
func ReviewTurn(ctx context.Context, h WorkspaceBackend, id string, in ReviewCommand) (ReviewPage, error) {
	page := ReviewPage{Inbox: []ReviewItem{}, Turns: []turnreview.Review{}}
	var t Thread
	var err error
	// Listing and acceptance only need the live thread state and latest turn.
	if paged, ok := h.(ThreadPageBackend); ok && in.Action != "preview" && in.Action != "fork" {
		t, err = paged.ThreadPage(ctx, id, 1, "")
	} else {
		t, err = h.ThreadByID(id)
	}
	if err != nil {
		return page, err
	}
	store := turnreview.For(t.ProfilePath)
	if store == nil {
		return page, turnreview.ErrUnavailable
	}
	dir := expandHomeDir(t.WorktreePath)
	switch in.Action {
	case "track":
		err = store.Track(id, turnreview.Tracking{Enabled: in.Enabled, Check: in.Check})
	case "accept":
		if t.Status != "ready" || len(t.Messages) == 0 || reviewBlockers(h.Snapshot())[id] {
			return page, turnreview.ErrStale
		}
		last := t.Messages[len(t.Messages)-1]
		if last.Role != "assistant" || last.Execution.ID != in.RunID || last.IsStreaming || len(last.Questions) > 0 {
			return page, turnreview.ErrStale
		}
		err = store.Accept(ctx, id, in.RunID, dir, in.Version)
	case "preview", "fork":
		rows := store.History(ctx, id, dir)
		var found bool
		for _, r := range rows {
			if r.RunID != in.RunID || r.Before != in.Version || !r.Available {
				continue
			}
			for i, m := range t.Messages {
				if m.ID != r.MessageID || m.Role != "assistant" {
					continue
				}
				previous := t
				previous.Messages = t.Messages[:i]
				previous.Diffs = nil
				page.Summary, _ = HandoffHistory(&previous, 3500, false)
				found = true
				break
			}
			break
		}
		if !found {
			return page, turnreview.ErrUnavailable
		}
		if in.Action == "preview" {
			page.Code, err = store.Preview(ctx, id, in.RunID, dir, in.Version)
			if err != nil {
				return page, err
			}
		}
		if in.Action == "fork" {
			fork, e := store.Fork(ctx, id, in.RunID, dir, in.Version)
			if e != nil {
				return page, e
			}
			created, e := h.CreateThread(ctx, CreateThreadInput{RepoName: t.RepoID, WorkspaceMode: "worktree", Provider: t.Provider, ModelID: &t.ModelID, ModelLabel: t.Model, Effort: t.Effort, Title: t.Title + " · " + fork.Head[:8], restored: &fork})
			if e != nil {
				fork.Discard(dir)
				return page, e
			}
			page.NewThread = created.ID
		}
	case "", "list":
	default:
		return page, errors.New("invalid review action")
	}
	if err != nil {
		return page, err
	}
	if in.Action == "track" || in.Action == "accept" {
		h.Bus().Events().ThreadUpdated(id)
	}
	page.Tracking = store.Tracking(id)
	for _, row := range store.History(ctx, id, dir) {
		// Detailed manifests may contain thousands of paths. Return these only
		// for a requested preview, never for every stored turn in a list.
		if in.Action != "preview" || row.RunID != in.RunID {
			row.Files, row.Skipped = nil, nil
		}
		page.Turns = append(page.Turns, row)
	}
	states := store.Inbox()
	if len(states) == 0 {
		return page, nil
	}
	snap := h.Snapshot()
	blocked := reviewBlockers(snap)
	for _, th := range snap.Threads {
		state := states[th.ID]
		if state == "" {
			continue
		}
		if th.Status == "waiting" || blocked[th.ID] {
			state = "waiting"
		} else if th.Status == "running" {
			continue
		}
		if state == "tracked" {
			continue
		}
		page.Inbox = append(page.Inbox, ReviewItem{th.ID, th.RepoName, th.DisplayTitle(), state})
	}
	priority := map[string]int{"waiting": 0, "failed": 1, "review": 2}
	sort.SliceStable(page.Inbox, func(i, j int) bool { return priority[page.Inbox[i].State] < priority[page.Inbox[j].State] })
	return page, nil
}
