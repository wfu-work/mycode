package storage

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"fmt"
	"os"

	"mycode/internal/config"
)

// ArtifactSource is supplied by the host. A reference is local to one
// assistant message. Never accept a path or a blob digest as read authority.
type ArtifactSource struct {
	ID   string
	Read func(root string) (string, error)
}

const artifactQuota = 128 << 20
const artifactSchema = `
CREATE TABLE IF NOT EXISTS artifact_bodies(digest TEXT PRIMARY KEY, body BLOB NOT NULL);
CREATE TABLE IF NOT EXISTS message_artifacts(
 session_id TEXT NOT NULL,message_id TEXT NOT NULL,ref TEXT NOT NULL,digest TEXT NOT NULL,
 PRIMARY KEY(session_id,message_id,ref));
CREATE INDEX IF NOT EXISTS artifact_refs ON message_artifacts(digest);
CREATE TRIGGER IF NOT EXISTS artifact_gc AFTER DELETE ON message_artifacts BEGIN
 DELETE FROM artifact_bodies WHERE digest=OLD.digest AND NOT EXISTS(SELECT 1 FROM message_artifacts WHERE digest=OLD.digest);
END;
CREATE TRIGGER IF NOT EXISTS artifact_session_gc AFTER DELETE ON sessions BEGIN
 DELETE FROM message_artifacts WHERE session_id=OLD.id;
END;`

func (w *Writer) archiveArtifacts(tx *sql.Tx, th config.SavedThread, rows []config.SavedMessage, patches map[int]config.SavedMessage) error {
	if w.Artifacts == nil {
		return nil
	}
	// Reordering can move an ID to another ordinal. Reconcile only after both
	// tail and point changes, and only within the edited session.
	if _, err := tx.Exec(`DELETE FROM message_artifacts WHERE session_id=? AND NOT EXISTS
 (SELECT 1 FROM session_messages m WHERE m.session_id=message_artifacts.session_id AND m.message_id=message_artifacts.message_id)`, th.ID); err != nil {
		return err
	}
	// An edit can remove a reference without deleting the message. Read only
	// link keys, never the archived HTML, and retain the first saved version.
	links, err := tx.Query("SELECT message_id,ref FROM message_artifacts WHERE session_id=?", th.ID)
	if err != nil {
		return err
	}
	existing := map[string]map[string]bool{}
	for links.Next() {
		var msg, ref string
		if err := links.Scan(&msg, &ref); err != nil {
			links.Close()
			return err
		}
		if existing[msg] == nil {
			existing[msg] = map[string]bool{}
		}
		existing[msg][ref] = true
	}
	links.Close()
	if err := links.Err(); err != nil {
		return err
	}
	capture := func(m *config.SavedMessage) error {
		var sources []ArtifactSource
		if !m.IsUser && m.ID != "" && !m.FinishedAt.IsZero() {
			sources = w.Artifacts(m.Text)
		}
		for old := range existing[m.ID] {
			kept := false
			for _, source := range sources {
				if source.ID == old {
					kept = true
					break
				}
			}
			if !kept {
				if _, err := tx.Exec("DELETE FROM message_artifacts WHERE session_id=? AND message_id=? AND ref=?", th.ID, m.ID, old); err != nil {
					return err
				}
				delete(existing[m.ID], old)
			}
		}
		for _, source := range sources {
			if existing[m.ID][source.ID] {
				continue
			}
			fragment, err := source.Read(th.WorktreePath)
			if err != nil || len(fragment) == 0 || len(fragment) > 1<<20 {
				continue
			}
			hash := fmt.Sprintf("%x", sha256.Sum256([]byte(fragment)))
			// Reuse existing content at capacity, never evict someone else's report.
			if _, err = tx.Exec(`INSERT OR IGNORE INTO artifact_bodies(digest,body)
         SELECT ?,? WHERE (SELECT COALESCE(SUM(length(body)),0) FROM artifact_bodies)<=?`, hash, []byte(fragment), artifactQuota-len(fragment)); err != nil {
				return err
			}
			if _, err = tx.Exec(`INSERT OR IGNORE INTO message_artifacts(session_id,message_id,ref,digest)
         SELECT ?,?,?,digest FROM artifact_bodies WHERE digest=?`, th.ID, m.ID, source.ID, hash); err != nil {
				return err
			}
		}
		return nil
	}
	for i := range rows {
		if err := capture(&rows[i]); err != nil {
			return err
		}
	}
	for _, m := range patches {
		if err := capture(&m); err != nil {
			return err
		}
	}
	return nil
}

// A missing archive (including profiles from older releases) permits the
// original scoped live-file fallback. No database is created during a read.
func ReadArtifact(ctx context.Context, path, thread, message, ref string) (string, bool) {
	if path == "" || thread == "" || message == "" {
		return "", false
	}
	if _, err := os.Stat(databasePath(path)); err != nil {
		return "", false
	}
	db, release, err := acquireReadDB(path)
	if err != nil {
		return "", false
	}
	defer release()
	var body string
	err = db.QueryRowContext(ctx, `SELECT b.body FROM message_artifacts a JOIN artifact_bodies b USING(digest)
 WHERE a.session_id=? AND a.message_id=? AND a.ref=? AND length(b.body) BETWEEN 1 AND 1048576`, thread, message, ref).Scan(&body)
	return body, err == nil
}

func ArtifactMetadata(path, thread, message, ref string) (string, int) {
	if path == "" {
		return "", 0
	}
	if _, err := os.Stat(databasePath(path)); err != nil {
		return "", 0
	}
	db, release, err := acquireReadDB(path)
	if err != nil {
		return "", 0
	}
	defer release()
	var digest string
	var size int
	if db.QueryRow(`SELECT a.digest,length(b.body) FROM message_artifacts a JOIN artifact_bodies b USING(digest)
 WHERE a.session_id=? AND a.message_id=? AND a.ref=?`, thread, message, ref).Scan(&digest, &size) != nil {
		return "", 0
	}
	return digest, size
}
