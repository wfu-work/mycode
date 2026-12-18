package storage

import (
	"database/sql"
	"encoding/json"
	"fmt"

	"mycode/internal/config"
)

// MessagePatches replaces individual existing rows before the optional
// suffix. Ordinals are absolute, including deferred history. Structural
// edits (insert, truncate, reorder) always go through the suffix path.
type MessagePatches map[string]map[int]config.SavedMessage

func (w *Writer) patchMessages(tx *sql.Tx, id string, changes map[int]config.SavedMessage, limit int) error {
	stmt, err := tx.Prepare(upsertMessage)
	if err != nil {
		return err
	}
	defer stmt.Close()
	cache := w.cache[id]
	for pos, m := range changes {
		if pos < 0 || (limit >= 0 && pos >= limit) {
			return fmt.Errorf("invalid message patch at %d", pos)
		}
		var current string
		if err := tx.QueryRow("SELECT message_id FROM session_messages WHERE session_id=? AND ordinal=?", id, pos).Scan(&current); err != nil {
			return err
		}
		if current != m.ID {
			return fmt.Errorf("message identity changed at ordinal %d", pos)
		}
		raw, err := json.Marshal(&m)
		if err != nil {
			return err
		}
		err = putMessage(stmt, id, pos, &m, raw)
		if err != nil {
			return err
		}
		// Invalidate only this comparison. Never let a stale cached row
		// suppress a subsequent edit back to its original value.
		if i := pos - cache.start; i >= 0 && i < len(cache.rows) && cache.rows[i] != nil {
			cache.size -= cache.rows[i].size
			cache.rows[i] = nil
		}
	}
	if len(cache.rows) > 0 {
		w.cacheRows(id, cache)
	}
	return nil
}
