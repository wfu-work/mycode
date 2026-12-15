package mycodeui

import (
	"mycode/internal/config"
	"mycode/internal/core"
	"mycode/internal/storage"
)

// Preserve the raw imported representation until the projected thread first
// changes. Subsequent saves use the writer's bounded per-message comparison
// cache, avoiding repeated JSON encoding of the entire live conversation.
type workspaceSaver struct {
	*storage.Writer
	saved map[string]string
}

func newWorkspaceSaver(path string, revision int64) *workspaceSaver {
	return &workspaceSaver{Writer: storage.NewWriter(path, revision), saved: make(map[string]string)}
}

func (s *workspaceSaver) save(p config.Preferences, snapshot storage.Transcripts) error {
	changed := make(storage.Transcripts)
	for id, msgs := range snapshot {
		if baseline, ok := s.saved[id]; ok {
			hash := core.SavedMessagesFingerprint(msgs)
			if hash == baseline && (hash != "" || len(msgs) == 0) {
				continue
			}
		}
		changed[id] = msgs
	}
	err := s.Commit(p, changed)
	if storage.Committed(err) {
		for id := range s.saved {
			_, present := snapshot[id]
			_, updated := changed[id]
			if !present || updated {
				delete(s.saved, id)
			}
		}
	}
	return err
}
