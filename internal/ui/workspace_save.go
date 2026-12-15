package mycodeui

import (
	"mycode/internal/config"
	"mycode/internal/core"
	"mycode/internal/storage"
)

// workspaceSaver is owned by the ordered persistence queue. Keep the hashes
// of committed projections here, never on mutable UI messages. A failed save
// must be retryable, including when the next change only affects preferences.
type workspaceSaver struct {
	*storage.Writer
	saved map[string]string
}

func newWorkspaceSaver(path string, revision int64) *workspaceSaver {
	return &workspaceSaver{Writer: storage.NewWriter(path, revision), saved: make(map[string]string)}
}

func (s *workspaceSaver) save(p config.Preferences, snapshot storage.Transcripts) error {
	next := make(map[string]string, len(snapshot))
	changed := make(storage.Transcripts)
	for id, msgs := range snapshot {
		hash := core.SavedMessagesFingerprint(msgs)
		old, ok := s.saved[id]
		// A nonempty transcript with an empty fingerprint failed to encode.
		// Let the transaction report the error instead of skipping it.
		if !ok || old != hash || (hash == "" && len(msgs) > 0) {
			changed[id] = msgs
		}
		next[id] = hash
	}
	err := s.Commit(p, changed)
	if storage.Committed(err) {
		s.saved = next
	}
	return err
}
