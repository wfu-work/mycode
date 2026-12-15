package mycodeui

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"mycode/internal/core"
	"mycode/internal/remote"
)

// Both production hosts must satisfy the same HTTP contract. Exercise actual
// Git contents beyond the inline budget, not a mock returning pre-cut pages.
func TestWorkspaceAPIBothHosts(t *testing.T) {
	for _, host := range []string{"desktop", "headless"} {
		t.Run(host, func(t *testing.T) {
			t.Setenv("MYCODE_HOME", t.TempDir())
			dir := t.TempDir()
			runSyntheticGit(t, dir, "init", "-b", "main")
			runSyntheticGit(t, dir, "commit", "--allow-empty", "-m", "initial")
			var backend core.Workspace
			if host == "desktop" {
				app := NewApp()
				app.DisableLiveTerminal()
				defer app.Close()
				backend = &desktopRemoteAdapter{app: app}
			} else {
				eng, err := core.NewEngine(core.Options{Runner: syntheticRemoteRunner{}, DisableHookServer: true, DisableAutoLoad: true, DisablePersist: true})
				if err != nil {
					t.Fatal(err)
				}
				defer eng.Close()
				backend = eng
			}
			auth, err := remote.NewAuthStore("")
			if err != nil {
				t.Fatal(err)
			}
			token := auth.MintEphemeralToken("workspace-api")
			handler := remote.NewServer(backend, auth)
			call := func(method, path string, body any, status int, result any) {
				t.Helper()
				raw, err := json.Marshal(body)
				if err != nil {
					t.Fatal(err)
				}
				req := httptest.NewRequest(method, "/api/v1/threads"+path, bytes.NewReader(raw))
				req.Header.Set("Authorization", "Bearer "+token)
				w := httptest.NewRecorder()
				handler.ServeHTTP(w, req)
				if w.Code != status {
					t.Fatalf("%s %s status %d: %s", method, path, w.Code, w.Body.String())
				}
				if result != nil {
					if err := json.Unmarshal(w.Body.Bytes(), result); err != nil {
						t.Fatal(err)
					}
				}
			}
			var th core.Thread
			call("POST", "", map[string]any{
				"workspace_mode": " MAIN ", "repo_path": dir, "provider": " Codex ",
				"title": "  Named task ", "model": " test-model ", "effort": " high ",
				"sidebar_group": " Group ", "sidebar_badge": " S ", "source_plugin": " scheduler ",
				"persona_entity_id": " role ", "hidden_from_sidebar": true,
			}, http.StatusCreated, &th)
			if th.ID == "" || th.Workspace != "main" || th.Title != "Named task" || th.ModelID != "test-model" || th.Provider != "codex" || th.Effort != "high" ||
				th.SidebarGroup != "Group" || th.SidebarBadge != "S" || th.SourcePlugin != "scheduler" || th.PersonaEntityID != "role" || !th.HiddenFromSidebar {
				t.Fatalf("inconsistent thread metadata: %+v", th)
			}
			path := "/" + th.ID
			var renamed core.Thread
			call("PATCH", path, map[string]any{"title": "Personal task", "pinned": true}, http.StatusOK, &renamed)
			if renamed.Title != "Personal task" || !renamed.Pinned || renamed.ModelID != th.ModelID || renamed.Effort != th.Effort {
				t.Fatalf("metadata patch changed model: %+v", renamed)
			}
			call("POST", "", map[string]string{"workspace_mode": "invalid"}, http.StatusBadRequest, nil)
			var quick core.Thread
			call("POST", "", map[string]string{"workspace_mode": "Quick", "model": "legacy", "model_id": ""}, http.StatusCreated, &quick)
			if quick.ModelID != "" || quick.Workspace != "quick" || quick.RepoID != "" {
				t.Fatalf("quick with CLI default: %+v", quick)
			}
			file := filepath.Join(dir, "big.txt")
			write := func(last string) {
				t.Helper()
				if err := os.WriteFile(file, []byte(strings.Repeat("body\n", 1499)+last+"\n"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			write("last")
			var preview struct{ Files []core.DiffFile }
			call("GET", path+"/diff", nil, http.StatusOK, &preview)
			if len(preview.Files) != 1 || len(preview.Files[0].Lines) != core.MaxDiffLinesPerFile || !preview.Files[0].Truncated {
				t.Fatalf("unbounded or absent preview, file count %d", len(preview.Files))
			}
			var editorFile *DiffFile
			if desktop, ok := backend.(*desktopRemoteAdapter); ok {
				editorFile = desktop.app.threadByID(th.ID).Files[0]
			}
			seq := backend.Bus().Seq()
			for i := 0; i < 3; i++ {
				call("GET", path+"/diff", nil, http.StatusOK, nil)
			}
			var page core.DiffFile
			call("GET", path+"/diff?file=big.txt&offset=1200&limit=500", nil, http.StatusOK, &page)
			if page.ID != preview.Files[0].ID || page.TotalLines != 1500 || len(page.Lines) != 300 || page.Lines[299].Text != "last" || page.Truncated {
				t.Fatalf("page total=%d, returned %d lines, truncated=%t", page.TotalLines, len(page.Lines), page.Truncated)
			}
			if got := backend.Bus().Seq(); got != seq {
				t.Fatalf("unchanged reads published %d events", got-seq)
			}
			if desktop, ok := backend.(*desktopRemoteAdapter); ok && editorFile != desktop.app.threadByID(th.ID).Files[0] {
				t.Fatal("unchanged reads replaced live editor state")
			}
			write("next")
			call("GET", path+"/diff", nil, http.StatusOK, nil)
			call("GET", path+"/diff?file=big.txt&offset=1499&limit=1", nil, http.StatusOK, &page)
			if len(page.Lines) != 1 || page.Lines[0].Text != "next" {
				t.Fatal("same-length edit returned stale content")
			}
			if desktop, ok := backend.(*desktopRemoteAdapter); ok && editorFile == desktop.app.threadByID(th.ID).Files[0] {
				t.Fatal("live editor did not refresh on disk changes")
			}
			if host == "headless" {
				replay, reset, _, unsub := backend.Bus().Subscribe(seq)
				defer unsub()
				if reset || len(replay) != 1 || replay[0].Kind != "diff.updated" {
					t.Fatalf("tail-only change missed: %+v", replay)
				}
			}
			call("DELETE", path, nil, http.StatusOK, nil)
			call("GET", path, nil, http.StatusNotFound, nil)
		})
	}
}
