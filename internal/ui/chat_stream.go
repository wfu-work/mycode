package mycodeui

import (
	"strings"
	"sync"

	"mycode/internal/agent"
)

// A stream can deliver hundreds of tiny deltas before the UI thread gets
// its next turn. Join adjacent appends to the same provider block while the
// first callback is queued. There is no timer: the first delta posts at once.
// Replacements, tool calls, decisions and completion always form boundaries.
type streamDeltas struct {
	mu      sync.Mutex
	pending *deltaBatch
}

type deltaBatch struct {
	kind                       agent.EventKind
	textID, blockID, summaryID string
	text                       strings.Builder
}

const maxDeltaBytes = 64 << 10

func (s *streamDeltas) add(ev *agent.Event) (batch *deltaBatch, joined bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if ev == nil || (ev.Kind != agent.EventText && ev.Kind != agent.EventThinking) ||
		ev.ReplaceBlock || ev.Text == "" || len(ev.Text) > maxDeltaBytes ||
		(ev.Kind == agent.EventThinking && ev.BlockID == "" && ev.SummaryID == "" && strings.TrimSpace(ev.Text) == "") {
		s.pending = nil
		return nil, false
	}
	if b := s.pending; b != nil && b.kind == ev.Kind && b.blockID == ev.BlockID && b.summaryID == ev.SummaryID && b.textID == ev.TextID && b.text.Len()+len(ev.Text) <= maxDeltaBytes {
		b.text.WriteString(ev.Text)
		return nil, true
	}
	batch = &deltaBatch{kind: ev.Kind, textID: ev.TextID, blockID: ev.BlockID, summaryID: ev.SummaryID}
	batch.text.WriteString(ev.Text)
	s.pending = batch
	return batch, false
}

// take detaches the builder before handing its string to the message.
func (s *streamDeltas) take(batch *deltaBatch) string {
	s.mu.Lock()
	if s.pending == batch {
		s.pending = nil
	}
	s.mu.Unlock()
	return batch.text.String()
}
