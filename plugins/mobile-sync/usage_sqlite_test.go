package main

import (
	"database/sql"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/wfu/mycode/sdk/plugin-go/telemetry"
)

func TestWorkspaceUsageSQLite(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "preferences.json.sqlite")
	if err := os.WriteFile(filepath.Join(dir, "preferences.json"), []byte(`{"threads":[{"id":"obsolete"}]}`), 0600); err != nil {
		t.Fatal(err)
	}
	off := false
	col := telemetry.NewCollector(telemetry.CollectorOptions{HomeDir: t.TempDir(), DataDir: dir, IncludeCLILogs: &off})
	if got := col.Collect(); got.MyCodeThreadsLoaded != 0 {
		t.Fatal("read obsolete workspace")
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("created database: %v", err)
	}
	db, err := sql.Open("sqlite3", "file:"+url.PathEscape(path))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	// No payload column. Collecting usage must not need prompts or tool outputs.
	if _, err := db.Exec(`CREATE TABLE sessions(ordinal INTEGER,metadata BLOB);
 CREATE TABLE session_messages(session_id TEXT, ordinal INTEGER,usage BLOB);
 INSERT INTO sessions VALUES(0,'{"id":"th","provider":"codex","model_id":"model"}');
 INSERT INTO session_messages VALUES('th',0,NULL);`); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 2; i++ {
		if _, err := db.Exec("INSERT INTO session_messages VALUES('th',?,?)", i, []byte(`{"finished_at":"`+time.Now().UTC().Format(time.RFC3339)+`","usage":{"input_tokens":25,"output_tokens":4}}`)); err != nil {
			t.Fatal(err)
		}
		got := col.Collect()
		if got.MyCodeThreadsLoaded != 1 || len(got.Buckets) != 1 || int(got.Buckets[0].InputTokens) != 25*i {
			t.Fatalf("usage: %+v", got)
		}
	}
}
