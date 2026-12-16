package storage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"testing"

	"mycode/internal/config"
)

func TestUpgradeBlobsAtomically(t *testing.T) {
	for _, corrupt := range []bool{false, true} {
		t.Run(fmt.Sprint(corrupt), func(t *testing.T) {
			path, p := profile(t)
			if err := SaveSettings(path, p); err != nil {
				t.Fatal(err)
			}
			db, err := open(path)
			if err != nil {
				t.Fatal(err)
			}
			raw, _ := json.Marshal(p.Threads[0].Messages)
			if _, err = db.Exec("UPDATE sessions SET messages=? WHERE id='one'", raw); err != nil {
				t.Fatal(err)
			}
			if corrupt {
				if _, err = db.Exec("UPDATE sessions SET messages=x'5b' WHERE id='two'"); err != nil {
					t.Fatal(err)
				}
			}
			if _, err = db.Exec("DROP TABLE session_messages; PRAGMA user_version=1"); err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			restored, err := Load(path)
			if corrupt {
				if err == nil {
					t.Fatal("migrated a broken transcript")
				}
				var v, count int
				if err := db.QueryRow("PRAGMA user_version").Scan(&v); err != nil {
					t.Fatal(err)
				}
				if err := db.QueryRow("SELECT count(*) FROM sessions WHERE messages IS NOT NULL").Scan(&count); err != nil {
					t.Fatal(err)
				}
				if v != 1 || count != 2 {
					t.Fatalf("schema or payload changed after failed migration: %d, %d", v, count)
				}
				return
			}
			if err != nil || restored.WorkspaceRevision != 1 || !reflect.DeepEqual(restored.Threads, p.Threads) {
				t.Fatalf("legacy migration: %v", err)
			}
			var v int
			if err := db.QueryRow("PRAGMA user_version").Scan(&v); err != nil || v != 2 {
				t.Fatalf("version %d, %v", v, err)
			}
		})
	}
}

func TestMessageDeltaAndDeferredHistory(t *testing.T) {
	path, p := profile(t)
	for i := 1; i <= 50; i++ {
		p.Threads[0].Messages = append(p.Threads[0].Messages, config.SavedMessage{ID: fmt.Sprintf("msg-%d", i), Text: fmt.Sprint(i)})
	}
	p.Threads[0].Messages[1].Usage = &config.SavedUsage{InputTokens: 42}
	p.Threads[0].Messages[2].Tools = []config.SavedToolItem{{ID: "tool-1234", Images: []string{"x"}}}
	w := NewWriter(path, 0)
	defer w.Close()
	if err := w.Commit(p, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := w.db.Exec(`CREATE TABLE writes(op TEXT,pos INTEGER);
 CREATE TRIGGER row_update AFTER UPDATE ON session_messages BEGIN INSERT INTO writes VALUES('update',new.ordinal); END;
 CREATE TRIGGER row_delete AFTER DELETE ON session_messages BEGIN INSERT INTO writes VALUES('delete',old.ordinal); END;
 CREATE TRIGGER row_insert AFTER INSERT ON session_messages BEGIN INSERT INTO writes VALUES('insert',new.ordinal); END;`); err != nil {
		t.Fatal(err)
	}
	check := func(want string) {
		t.Helper()
		var got string
		if err := w.db.QueryRow("SELECT coalesce(group_concat(op||pos,','),'') FROM writes").Scan(&got); err != nil {
			t.Fatal(err)
		}
		if got != want {
			t.Fatalf("wrote %q, want %q", got, want)
		}
		if _, err := w.db.Exec("DELETE FROM writes"); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Commit(p, nil); err != nil {
		t.Fatal(err)
	}
	check("")
	p.Threads[0].Messages[2].Tools[0].Images[0] = "detached"
	if err := w.Commit(p, nil); err != nil {
		t.Fatal(err)
	}
	check("update2")
	cold, err := LoadStartup(path)
	if err != nil {
		t.Fatal(err)
	}
	th := &cold.Threads[0]
	h := th.History
	if h == nil || h.Count != 51-startupTail || h.MaxSequence != 1234 || len(h.Usage) != 1 || h.Usage[0].Usage.InputTokens != 42 || len(th.Messages) != startupTail {
		t.Fatalf("bad cold index: %+v", h)
	}
	th.Messages[len(th.Messages)-1].Text = "modified"
	th.Messages = append(th.Messages, config.SavedMessage{ID: "end", Text: "hello"})
	if err := w.Commit(cold, nil); err != nil {
		t.Fatal(err)
	}
	check("update50,insert51")
	old, err := LoadPrefix(context.Background(), path, th.ID, h.Count)
	if err != nil || !reflect.DeepEqual(old, p.Threads[0].Messages[:h.Count]) {
		t.Fatalf("lost prefix: %v", err)
	}
	want := append(old, th.Messages...)
	for _, read := range []func(string) (config.Preferences, error){Load, config.LoadLegacy} {
		got, err := read(path)
		if err != nil || !reflect.DeepEqual(got.Threads[0].Messages, want) {
			t.Fatalf("full history: %v", err)
		}
	}
	th.Messages = th.Messages[:len(th.Messages)-1]
	if err := w.Commit(cold, nil); err != nil {
		t.Fatal(err)
	}
	check("delete51")
	bad := config.SavedMessage{ID: "bad", Questions: json.RawMessage("{")}
	th.Messages[0].Text = "uncommitted"
	th.Messages = append(th.Messages, bad)
	if err := w.Commit(cold, nil); Committed(err) {
		t.Fatal("committed broken batch")
	}
	check("")
	th.Messages = th.Messages[:len(th.Messages)-1]
	if err := w.Commit(cold, nil); err != nil {
		t.Fatal(err)
	}
	check(fmt.Sprintf("update%d", h.Count))
}

func TestStartupLoadsRecoveryAndOpenPanes(t *testing.T) {
	path, p := profile(t)
	p.Threads = nil
	for _, id := range []string{"open", "background", "pending", "cold"} {
		th := config.SavedThread{ID: id}
		for j := 0; j < 30; j++ {
			th.Messages = append(th.Messages, config.SavedMessage{ID: fmt.Sprint(j), Text: "message"})
		}
		p.Threads = append(p.Threads, th)
	}
	p.Threads[1].Messages[1].BackgroundRun = &config.SavedAgentRun{ID: "desktop"}
	p.Threads[2].Messages[1].Recovery = &config.SavedTurnRecovery{}
	p.ChatLayout = &config.SavedPane{Tabs: []config.SavedTab{{ThreadID: "open"}, {ThreadID: "cold"}}}
	if err := SaveSettings(path, p); err != nil {
		t.Fatal(err)
	}
	got, err := LoadStartup(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, th := range got.Threads {
		if (th.History != nil) != (th.ID == "cold") {
			t.Fatalf("wrong hydration for %s", th.ID)
		}
	}
}

// Exercise kernel lock release, uncommitted WAL recovery and a crash after
// primary commit but before JSON publication in real, isolated child processes.
func TestWorkspaceCrashRecovery(t *testing.T) {
	if os.Getenv("MYCODE_CRASH_HELPER") == "1" {
		path := filepath.Join(os.Getenv("MYCODE_HOME"), "preferences.json")
		owner, err := Claim(path)
		if err != nil {
			t.Fatal(err)
		}
		defer owner.Close()
		db, err := open(path)
		if err != nil {
			t.Fatal(err)
		}
		tx, err := db.Begin()
		if err != nil {
			t.Fatal(err)
		}
		if _, err = tx.Exec("UPDATE session_messages SET payload=? WHERE session_id='one'", []byte(`{"id":"message","text":"new"}`)); err != nil {
			t.Fatal(err)
		}
		if _, err = tx.Exec("INSERT INTO mirror_pending VALUES('one')"); err != nil {
			t.Fatal(err)
		}
		if os.Getenv("MYCODE_CRASH_COMMITTED") == "yes" {
			p := config.DefaultPreferences()
			p.WorkspaceRevision = 2
			raw, _ := json.Marshal(p)
			if _, err = tx.Exec("UPDATE workspace SET revision=2,settings=?", raw); err != nil {
				t.Fatal(err)
			}
			if err := tx.Commit(); err != nil {
				t.Fatal(err)
			}
		}
		os.Exit(71)
	}
	for _, committed := range []string{"no", "yes"} {
		t.Run(committed, func(t *testing.T) {
			path, p := profile(t)
			if err := SaveSettings(path, p); err != nil {
				t.Fatal(err)
			}
			cmd := exec.Command(os.Args[0], "-test.run=^TestWorkspaceCrashRecovery$")
			cmd.Env = append(os.Environ(), "MYCODE_CRASH_HELPER=1", "MYCODE_HOME="+filepath.Dir(path), "MYCODE_CRASH_COMMITTED="+committed)
			out, err := cmd.CombinedOutput()
			var exit *exec.ExitError
			if !errors.As(err, &exit) || exit.ExitCode() != 71 {
				t.Fatalf("child %v: %s", err, out)
			}
			owner, err := Claim(path)
			if err != nil {
				t.Fatal(err)
			}
			defer owner.Close()
			restored, err := Load(path)
			if err != nil {
				t.Fatal(err)
			}
			want := "original"
			if committed == "yes" {
				want = "new"
			}
			if restored.Threads[0].Messages[0].Text != want {
				t.Fatal("wrong transaction after crash")
			}
			restored.Threads[0].Messages = nil
			if err := SaveSettings(path, restored); err != nil {
				t.Fatal(err)
			}
			legacy, err := config.LoadLegacy(path)
			if err != nil || legacy.Threads[0].Messages[0].Text != want {
				t.Fatalf("mirror out of sync: %v", err)
			}
		})
	}
}

func TestReadPageReusesOpenWriterReadPoolAndMirrorPreservesOrder(t *testing.T) {
	path, p := profile(t)
	p.Threads[0].Messages = nil
	for i := range 60 {
		p.Threads[0].Messages = append(p.Threads[0].Messages, config.SavedMessage{
			ID:   fmt.Sprintf("m-%03d", i),
			Text: fmt.Sprintf("payload-%03d", i),
		})
	}

	w := NewWriter(path, 0)
	if err := w.Commit(p, nil); err != nil {
		w.Close()
		t.Fatal(err)
	}

	// Multiple ReadPage calls while Writer is open must reuse a single pooled read-only DB handle.
	beforeOpens := sharedReadOpenCount.Load()
	for page := range 5 {
		end := 60 - page*10
		rows, start, err := ReadPage(context.Background(), path, p.Threads[0].ID, end, 10, "")
		if err != nil || len(rows) != 10 || start != end-10 || rows[0].ID != fmt.Sprintf("m-%03d", start) {
			w.Close()
			t.Fatalf("page %d: start=%d len=%d err=%v", page, start, len(rows), err)
		}
	}
	if opens := sharedReadOpenCount.Load() - beforeOpens; opens != 1 {
		w.Close()
		t.Fatalf("expected 1 pooled read DB open across 5 pages, got %d", opens)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}

	// Verify shared reader entry was cleaned up after Writer.Close().
	sharedReadersMu.Lock()
	_, stillRegistered := sharedReaders[readerPoolKey(path)]
	sharedReadersMu.Unlock()
	if stillRegistered {
		t.Fatal("shared reader remained registered after Writer.Close()")
	}

	// Re-mirror with a cold Writer (empty rowCache) to exercise SQLite ordered row scan in mirrorRecords.
	loaded, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	loaded.Threads[0].Messages[59].Text = "tail-updated"
	coldWriter := NewWriter(path, loaded.WorkspaceRevision)
	defer coldWriter.Close()
	if err := coldWriter.Commit(loaded, nil); err != nil {
		t.Fatal(err)
	}
	legacy, err := config.LoadLegacy(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(legacy.Threads[0].Messages) != 60 {
		t.Fatalf("expected 60 mirrored messages, got %d", len(legacy.Threads[0].Messages))
	}
	for i, m := range legacy.Threads[0].Messages {
		wantID := fmt.Sprintf("m-%03d", i)
		if m.ID != wantID {
			t.Fatalf("mirror message %d out of order: got %q want %q", i, m.ID, wantID)
		}
	}
	if legacy.Threads[0].Messages[59].Text != "tail-updated" {
		t.Fatalf("unexpected last mirrored text %q", legacy.Threads[0].Messages[59].Text)
	}
}
