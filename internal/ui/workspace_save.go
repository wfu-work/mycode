package mycodeui

import (
	"maps"
	"slices"
	"sync"

	"mycode/internal/config"
	"mycode/internal/core"
	"mycode/internal/storage"
)

// Each edit owns a distinct snapshot. Its pointer is the version token: a
// completed write may only retire the exact version it received. Messages
// and the deferred prefix offset must travel together, even if a tab opens
// while a tail-only write is waiting for disk.
type transcriptVersion struct {
	messages  []config.SavedMessage
	patches   map[int]config.SavedMessage
	history   *config.DeferredHistory
	committed bool // accessed only by the serial persistence worker
}

type transcriptBatch map[string]*transcriptVersion

type workspaceSaver struct {
	*storage.Writer
	// The UI and writer share only the pending pointers. Never hold mu
	// during projection, fingerprinting, disk I/O or callbacks.
	mu      sync.Mutex
	pending transcriptBatch
	digest  rowDigester
	images  map[imageSource]string     // private copies indexed by the original attachment, writer only
	saved   map[string]projectionIndex // durable row fingerprints, owned by the writer
}

func newWorkspaceSaver(path string, revision int64) *workspaceSaver {
	return &workspaceSaver{Writer: storage.NewWriter(path, revision), saved: make(map[string]projectionIndex)}
}

func historyOffset(h *config.DeferredHistory) int {
	if h == nil {
		return 0
	}
	return h.Count
}

// The UI is the sole producer. The worker can retire a version between
// here and stage, which only makes the new snapshot slightly wider.
func (s *workspaceSaver) tailStart(id string, history *config.DeferredHistory, start int) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	if prev := s.pending[id]; prev != nil {
		start = min(start, historyOffset(prev.history)-historyOffset(history))
	}
	return max(0, start)
}

// Each queued job carries every unacknowledged version for its index. Replacing
// adjacent jobs is then safe across sessions and settings-only saves. An absent
// key leaves a transcript untouched. An explicit nil slice clears it.
func (s *workspaceSaver) stage(index []config.SavedThread, edits storage.Transcripts) transcriptBatch {
	return s.stageEdits(index, edits, nil)
}

func (s *workspaceSaver) stageEdits(index []config.SavedThread, edits storage.Transcripts, patches storage.MessagePatches) transcriptBatch {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(edits) == 0 && len(s.pending) == 0 {
		return nil
	}
	batch := make(transcriptBatch, len(edits)+len(s.pending))
	for i := range index {
		th := &index[i]
		if msgs, ok := edits[th.ID]; ok {
			points := patches[th.ID]
			// Older outstanding patches survive coalescing unless superseded
			// by a newer point or included in the new contiguous suffix.
			if prev := s.pending[th.ID]; prev != nil {
				for pos, msg := range prev.patches {
					if _, replaced := points[pos]; replaced || pos >= historyOffset(th.History) {
						continue
					}
					if points == nil {
						points = make(map[int]config.SavedMessage)
					}
					points[pos] = msg
				}
			}
			batch[th.ID] = &transcriptVersion{messages: msgs, history: th.History, patches: points}
		} else if prev := s.pending[th.ID]; prev != nil {
			batch[th.ID] = prev
		}
	}
	// Drop removed sessions. Never mutate an older job's map.
	s.pending = maps.Clone(batch)
	return batch
}

func (s *workspaceSaver) flush(p config.Preferences, batch transcriptBatch) error {
	var snapshot storage.Transcripts
	var patches storage.MessagePatches
	if len(batch) > 0 {
		snapshot = make(storage.Transcripts, len(batch))
		for i := range p.Threads {
			th := &p.Threads[i]
			if v := batch[th.ID]; v != nil && !v.committed {
				snapshot[th.ID] = v.messages
				th.History = v.history
				if len(v.patches) > 0 {
					if patches == nil {
						patches = make(storage.MessagePatches)
					}
					patches[th.ID] = v.patches
				}
			}
		}
	}
	err := s.saveEdits(p, snapshot, patches)
	if err == nil && len(batch) > 0 {
		s.mu.Lock()
		for id, v := range batch {
			v.committed = true
			v.messages = nil
			v.patches = nil
			if s.pending[id] == v {
				delete(s.pending, id)
			}
		}
		s.mu.Unlock()
	}
	return err
}

type projectionIndex struct {
	start int
	rows  []rowStamp
}

func projectSavedRow(th *Thread, m *Message) config.SavedMessage {
	cm := projectUIMessageToCore(th, m, threadProjectOptions{forPersist: true})
	return core.ExportWorkspaceRow(&cm)
}

// Called only after the final drain. Check all resident rows, even if a
// caller mutated nested fields without marking an edit. The final row is
// always exported together with the current queue by saveWorkspace.
func (s *workspaceSaver) verifyCheckpoint(th *Thread) {
	base, ok := s.saved[th.ID]
	if !ok || base.start != historyOffset(th.history) || s.pending[th.ID] != nil || len(th.Messages) != len(base.rows) {
		th.savePrefix = 0
		return
	}
	var row config.SavedMessage
	for i := 0; i < len(th.Messages)-1; i++ {
		m := th.Messages[i]
		if m == nil || m.ID != base.rows[i].id {
			// Insertion, replacement or reorder shifts subsequent ordinals.
			th.savePrefix = min(th.savePrefix, i)
			return
		}
		row = projectSavedRow(th, m)
		if !s.digest.matches(base.rows[i], &row) {
			th.dirtyRow(i)
		}
	}
}

// Import the restored UI projection one row at a time. For example, an
// imported tool or questionnaire can differ from its on-disk representation.
// Treat the restored values as clean without rewriting the original data.
func (s *workspaceSaver) rememberImport(th *Thread) {
	base := projectionIndex{start: historyOffset(th.history), rows: make([]rowStamp, len(th.Messages))}
	var row config.SavedMessage
	for i, m := range th.Messages {
		row = projectSavedRow(th, m)
		if i == len(th.Messages)-1 && len(th.Queue) > 0 {
			var ct core.Thread
			projectUIQueue(&ct, th.Queue)
			row.Queue = core.QueueCheckpoint(&ct)
		}
		base.rows[i] = s.digest.stamp(&row)
	}
	s.saved[th.ID] = base
}

func (s *workspaceSaver) prependImport(id string, rows []rowStamp) {
	tail := s.saved[id]
	if tail.start == len(rows) {
		s.saved[id] = projectionIndex{rows: append(rows, tail.rows...)}
	} else {
		// A missing or shifted baseline requires a full check next time.
		delete(s.saved, id)
	}
}

func (s *workspaceSaver) save(p config.Preferences, snapshot storage.Transcripts) error {
	return s.saveEdits(p, snapshot, nil)
}

func (s *workspaceSaver) saveEdits(p config.Preferences, snapshot storage.Transcripts, patches storage.MessagePatches) error {
	changed := make(storage.Transcripts, len(snapshot))
	for i := range p.Threads {
		th := &p.Threads[i]
		msgs, ok := snapshot[th.ID]
		if !ok {
			continue
		}
		start := historyOffset(th.History)
		if base, ok := s.saved[th.ID]; ok && start >= base.start {
			idx := start - base.start
			skip := 0
			for skip < len(msgs) && idx+skip < len(base.rows) && s.digest.matches(base.rows[idx+skip], &msgs[skip]) {
				skip++
			}
			if skip == len(msgs) && idx+skip == len(base.rows) {
				continue
			}
			if skip > 0 {
				th.History = &config.DeferredHistory{Count: start + skip}
				msgs = msgs[skip:]
			}
		}
		changed[th.ID] = msgs
	}
	diskRows, diskPatches := s.archiveImages(changed, patches)
	err := s.CommitEdits(p, diskRows, diskPatches)
	if err != nil {
		return err
	}
	active := make(map[string]bool, len(p.Threads))
	for i := range p.Threads {
		th := &p.Threads[i]
		active[th.ID] = true
		base, known := s.saved[th.ID]
		if msgs, updated := changed[th.ID]; updated {
			start := historyOffset(th.History)
			if !known || start < base.start || start > base.start+len(base.rows) {
				base = projectionIndex{start: start}
			}
			keep := start - base.start
			clear(base.rows[keep:])
			base.rows = slices.Grow(base.rows[:keep], len(msgs))
			for j := range msgs {
				base.rows = append(base.rows, s.digest.stamp(&msgs[j]))
			}
			s.saved[th.ID] = base
		}
		for pos, msg := range patches[th.ID] {
			if j := pos - base.start; j >= 0 && j < len(base.rows) {
				base.rows[j] = s.digest.stamp(&msg)
			}
		}
	}
	for id := range s.saved {
		if !active[id] {
			delete(s.saved, id)
		}
	}
	return err
}
