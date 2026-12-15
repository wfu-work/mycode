package mycodeui

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"mycode/internal/config"
	"mycode/internal/core"
	"mycode/internal/remote"
	"mycode/internal/storage"
)

// Exercise actual startup hydration, HTTP serialization, and model updates.
// Re-projecting activities would drop reasoning, while missing projection
// entirely would leak reasoning into the compatibility tools list.
func TestColdThreadRemoteProjection(t *testing.T) {
	for _, host := range []string{"desktop", "headless"} {
		t.Run(host, func(t *testing.T) {
			t.Setenv("MYCODE_HOME", t.TempDir())
			path, err := config.DefaultPath()
			if err != nil {
				t.Fatal(err)
			}
			p := config.DefaultPreferences()
			p.StartupBehavior = 1
			th := config.SavedThread{ID: "cold", Title: "Cold thread", Provider: "codex", Workspace: "quick", ModelID: "initial"}
			for i := range 12 {
				id := fmt.Sprintf("m%d", i)
				th.Messages = append(th.Messages, config.SavedMessage{
					ID: id, Text: "Before\n\nAfter ![test](https://example.test/example.png)", TimelineRecorded: true,
					Tools: []config.SavedToolItem{
						{ID: id + "-r", Kind: "reasoning", Label: "Thinking", TextOffset: 6},
						{ID: id + "-t", Kind: "tool", Label: "Read", Detail: "Contents", TextOffset: 6},
					},
				})
			}
			p.Threads = []config.SavedThread{th}
			if err := storage.SaveSettings(path, p); err != nil {
				t.Fatal(err)
			}
			startup, err := storage.LoadStartup(path)
			if err != nil {
				t.Fatal(err)
			}
			prefix := startup.Threads[0].History
			if prefix == nil || prefix.Count == 0 {
				t.Fatal("test fixture was fully resident at startup")
			}
			var backend core.Workspace
			if host == "desktop" {
				app := NewApp()
				app.DisableLiveTerminal()
				defer app.Close()
				app.ApplyPreferences(path, startup)
				backend = &desktopRemoteAdapter{app: app}
				defer func() {
					if current := app.threadByID(th.ID); current == nil || current.history == nil || len(current.Messages) != len(th.Messages)-prefix.Count {
						t.Error("remote request replaced the desktop's live tail")
					}
				}()
			} else {
				eng, err := core.NewEngine(core.Options{PrefsPath: path, Runner: syntheticRemoteRunner{}, DisableHookServer: true})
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
			token := auth.MintEphemeralToken("cold-projection")
			server := remote.NewServer(backend, auth)
			call := func(method, query, body string) core.Thread {
				t.Helper()
				req := httptest.NewRequest(method, "/api/v1/threads/cold"+query, strings.NewReader(body))
				req.Header.Set("Authorization", "Bearer "+token)
				rec := httptest.NewRecorder()
				server.ServeHTTP(rec, req)
				if rec.Code != http.StatusOK {
					t.Fatalf("%s %s: %d %s", method, query, rec.Code, rec.Body.String())
				}
				var response core.Thread
				if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil {
					t.Fatal(err)
				}
				return response
			}
			full := call("GET", "", "")
			if full.TotalMessages != len(th.Messages) || len(full.Messages) != len(th.Messages) || full.HasOlderMessages {
				t.Fatalf("incomplete GET: total %d, returned %d", full.TotalMessages, len(full.Messages))
			}
			for i, m := range full.Messages {
				if m.ID != th.Messages[i].ID || len(m.Tools) != 1 || m.Tools[0].ID != m.ID+"-t" || len(m.Images) != 1 ||
					len(m.Timeline) != 3 || m.Timeline[1].Kind != "activity" || len(m.Timeline[1].Tools) != 2 ||
					m.Timeline[1].Tools[0].Kind != "reasoning" || m.Timeline[1].Tools[1].Output != "Contents" {
					t.Fatalf("message %d lost projection: tools=%v timeline=%v images=%v", i, m.Tools, m.Timeline, m.Images)
				}
			}
			page := call("GET", "?tail=2&before=m2", "")
			if !reflect.DeepEqual(page.Messages, full.Messages[:2]) {
				t.Fatal("older page projection differs from full GET")
			}
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			if _, err := backend.UpdateThread(ctx, th.ID, core.UpdateThreadInput{ModelID: "discard"}); !errors.Is(err, context.Canceled) {
				t.Fatalf("canceled prefix read: %v", err)
			}
			metadata := call("PATCH", "", `{"title":"Renamed"}`)
			if len(metadata.Messages) != 0 || metadata.ModelID != full.ModelID || metadata.Title != "Renamed" {
				t.Fatalf("metadata patch returned %d messages, model %s, title %s", len(metadata.Messages), metadata.ModelID, metadata.Title)
			}
			updated := call("PATCH", "", `{"model_id":"changed","effort":"high"}`)
			if updated.ModelID != "changed" || updated.TotalMessages != full.TotalMessages || !reflect.DeepEqual(updated.Messages, full.Messages) {
				t.Fatalf("model patch returned %d of %d messages, model %s", len(updated.Messages), updated.TotalMessages, updated.ModelID)
			}
		})
	}
}
