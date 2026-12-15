package core

import (
	"context"

	"mycode/internal/config"
	"mycode/internal/storage"
)

// Project saved rows exactly once, like the live tail. The ordered activities
// include reasoning, while the compatibility tools list excludes it.
func projectHistory(rows []config.SavedMessage, extra int) []Message {
	out := make([]Message, len(rows), len(rows)+extra)
	for i, row := range rows {
		out[i] = HydrateSavedMessage(row)
		presentMessage(&out[i])
	}
	return out
}

// AttachHistory joins a previously read prefix to a detached snapshot. A
// desktop thread might already have become fully loaded during the read.
func (th *Thread) AttachHistory(prefix []Message) {
	if th.History != nil {
		th.Messages = append(prefix, th.Messages...)
		th.History = nil
	}
	th.TotalMessages = len(th.Messages)
	th.HasOlderMessages = false
}

// ResolveHistory hydrates a detached snapshot, not the live thread. Interactive
// reads must not keep every historical transcript resident on the daemon.
func (th *Thread) ResolveHistory(ctx context.Context, path string) error {
	var messages []Message
	if th.History != nil {
		prefix, err := storage.LoadPrefix(ctx, path, th.ID, th.History.Count)
		if err != nil {
			return err
		}
		messages = projectHistory(prefix, len(th.Messages))
	}
	th.AttachHistory(messages)
	return nil
}

// MessagePage selects the in-memory interval before either host copies and
// presents messages. Only the missing portion needs a database read.
type MessagePage struct {
	Start, End               int
	total, prefix, remaining int
	before                   string
}

func PlanMessagePage(history *config.DeferredHistory, count, limit int, before string, idAt func(int) string) MessagePage {
	p := MessagePage{End: count}
	if history != nil {
		p.prefix = history.Count
	}
	p.total = p.prefix + count
	if limit <= 0 {
		p.remaining = p.prefix
		return p
	}
	if before != "" {
		p.End = 0
		p.before = before
		for i := 0; i < count; i++ {
			if idAt(i) == before {
				p.End = i
				p.before = ""
				break
			}
		}
	}
	p.Start = max(0, p.End-limit)
	p.remaining = min(p.prefix, limit-(p.End-p.Start))
	return p
}

// Complete runs outside the engine lock or UI callback. th already contains
// the detached live messages in [Start, End).
func (p MessagePage) Complete(ctx context.Context, path string, th *Thread) error {
	older := p.prefix + p.Start
	if p.remaining > 0 {
		rows, offset, err := storage.ReadPage(ctx, path, th.ID, p.prefix, p.remaining, p.before)
		if err != nil {
			return err
		}
		th.Messages = append(projectHistory(rows, len(th.Messages)), th.Messages...)
		older = offset
	}
	th.TotalMessages = p.total
	th.HasOlderMessages = older > 0
	th.History = nil
	return nil
}

func (e *Engine) ThreadPage(ctx context.Context, id string, limit int, before string) (Thread, error) {
	e.mu.RLock()
	t := e.findThreadLocked(id)
	if t == nil {
		e.mu.RUnlock()
		return Thread{}, ErrThreadNotFound
	}
	p := PlanMessagePage(t.History, len(t.Messages), limit, before, func(i int) string { return t.Messages[i].ID })
	view := *t
	view.Messages = t.Messages[p.Start:p.End]
	var th Thread
	if p.End == len(t.Messages) {
		th = e.threadDetailLocked(&view)
	} else {
		// A historical page cannot contain the active text question.
		th = cloneThread(&view, true)
	}
	e.mu.RUnlock()
	if err := p.Complete(ctx, e.prefsPath, &th); err != nil {
		return Thread{}, err
	}
	return th, nil
}

// SelectPage is the fallback for backends that only return full snapshots.
func (th *Thread) SelectPage(ctx context.Context, path string, limit int, before string) error {
	p := PlanMessagePage(th.History, len(th.Messages), limit, before, func(i int) string { return th.Messages[i].ID })
	th.Messages = th.Messages[p.Start:p.End:p.End]
	return p.Complete(ctx, path, th)
}
