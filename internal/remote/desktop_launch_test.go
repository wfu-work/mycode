package remote

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"mycode/internal/agent"
)

func TestDesktopLaunchLabelStableAcrossExecutables(t *testing.T) {
	root := filepath.Join(t.TempDir(), "background")
	labelA := desktopLaunchLabel(root)
	labelB := desktopLaunchLabel(root + string(filepath.Separator))
	if labelA != labelB {
		t.Fatalf("expected identical label for cleaned root, got %q vs %q", labelA, labelB)
	}
	if !strings.HasPrefix(labelA, "com.xiaoxi.mycode.background.") || len(labelA) != 36 {
		t.Fatalf("unexpected launch label format: %q (len=%d)", labelA, len(labelA))
	}
	other := desktopLaunchLabel(filepath.Join(t.TempDir(), "other-bg"))
	if other == labelA {
		t.Fatalf("expected distinct labels for different roots, both %q", labelA)
	}
	plistA := renderDesktopLaunchPlist(labelA, "/Applications/MyCode.app/Contents/MacOS/mycode", root)
	plistB := renderDesktopLaunchPlist(labelA, "/tmp/go-build-123/mycode", root)
	if !strings.Contains(plistA, "<string>"+labelA+"</string>") || !strings.Contains(plistB, "<string>"+labelA+"</string>") {
		t.Fatalf("expected both plists to share stable label %q", labelA)
	}
	if plistA == plistB {
		t.Fatal("expected plist contents to reflect updated executable path")
	}
}

func TestResolveDesktopRunEnvPreservesCustomProxy(t *testing.T) {
	callerEnv := []string{"PATH=/usr/bin", "HTTP_PROXY=http://127.0.0.1:7890", "NO_PROXY=localhost"}
	req := DesktopRunRequest{
		RunRequest: agent.RunRequest{
			Environment:            callerEnv,
			SessionCacheGeneration: "gen-42",
		},
	}
	got := resolveDesktopRunEnv(req)
	if !slices.Contains(got, "HTTP_PROXY=http://127.0.0.1:7890") {
		t.Fatalf("expected custom HTTP_PROXY preserved, got %v", got)
	}
	if !slices.Contains(got, "MYCODE_SESSION_CACHE_GENERATION=gen-42") {
		t.Fatalf("expected session cache generation appended, got %v", got)
	}
	if slices.Contains(callerEnv, "MYCODE_SESSION_CACHE_GENERATION=gen-42") {
		t.Fatal("expected caller env slice not to be mutated in place")
	}

	fallback := resolveDesktopRunEnv(DesktopRunRequest{})
	if len(fallback) == 0 {
		t.Fatal("expected fallback to os.Environ() when no custom env provided")
	}
}

func TestDesktopRunOrphanedJournalEmitsDaemonLost(t *testing.T) {
	root := filepath.Join(t.TempDir(), "runs")
	if err := os.MkdirAll(root, 0700); err != nil {
		t.Fatal(err)
	}
	id := NewDesktopRunID()
	journalPath := filepath.Join(root, id+".jsonl")
	// Simulate an orphaned journal written by a previous serve daemon that died
	// before recording EventDone.
	partial, err := json.Marshal(DesktopEvent{
		Agent: &agent.Event{Kind: agent.EventSession, SessionID: "sess-orphan-1"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(journalPath, append(partial, '\n'), 0600); err != nil {
		t.Fatal(err)
	}

	server := newDesktopRuns(root, nil)
	t.Cleanup(server.close)
	res := httptest.NewRecorder()
	server.ServeHTTP(res, httptest.NewRequest(http.MethodGet, "/runs/"+id+"/events", nil))
	if res.Code != http.StatusOK {
		t.Fatalf("events status: %d %s", res.Code, res.Body.String())
	}
	var events []DesktopEvent
	dec := json.NewDecoder(res.Body)
	for dec.More() {
		var ev DesktopEvent
		if err := dec.Decode(&ev); err != nil {
			t.Fatal(err)
		}
		events = append(events, ev)
	}
	if len(events) != 2 {
		t.Fatalf("expected 2 events (replayed session + synthetic daemon_lost done), got %d: %+v", len(events), events)
	}
	if events[0].Agent == nil || events[0].Agent.SessionID != "sess-orphan-1" {
		t.Fatalf("unexpected first event: %+v", events[0])
	}
	if events[1].Agent == nil || events[1].Agent.Kind != agent.EventDone || events[1].Agent.Outcome != agent.TurnInterrupted || !events[1].DaemonLost {
		t.Fatalf("expected DaemonLost TurnInterrupted EventDone, got %+v", events[1])
	}
}
