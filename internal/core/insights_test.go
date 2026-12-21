package core

import (
	"errors"
	"fmt"
	"mycode/internal/config"
	"mycode/internal/storage"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestColdSearchAndMemoryPersistence(t *testing.T) {
	t.Setenv("MYCODE_HOME", t.TempDir())
	path := t.TempDir() + "/preferences.json"
	p := config.DefaultPreferences()
	p.Repos = []config.SavedRepo{{ID: "r", Path: t.TempDir(), Name: "one"}, {ID: "s", Path: t.TempDir(), Name: "two"}}
	th := config.SavedThread{ID: "t", Provider: "codex", Workspace: "main", RepoID: "r"}
	for i := range 301 {
		th.Messages = append(th.Messages, config.SavedMessage{ID: fmt.Sprintf("m-%d", i), Text: "ordinary", IsUser: i%2 == 0})
	}
	th.Messages[0].Text = strings.Repeat("界", 160) + "KELVIN 中文代码 " + strings.Repeat("文", 100)
	p.Threads = []config.SavedThread{th}
	if err := storage.SaveSettings(path, p); err != nil {
		t.Fatal(err)
	}
	e, err := NewEngine(Options{PrefsPath: path, Runner: &capturingRunner{}, DisableHookServer: true})
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	hits, err := e.Sessions().Search(t.Context(), []string{"missing", "t"}, "kelvin 中文")
	if err != nil || len(hits) != 1 || hits[0].MessageID != "m-0" || !utf8.ValidString(hits[0].Snippet) || !strings.Contains(hits[0].Snippet, "中文代码") {
		t.Fatalf("search: %v %v", hits, err)
	}
	if e.findThreadLocked("t").History == nil {
		t.Fatal("search made the old transcript resident")
	}
	if _, err = e.ProjectNote(t.Context(), "one", &MemoryEdit{Text: "x"}); !errors.Is(err, ErrRepoNotFound) {
		t.Fatal("accepted a repo name")
	}
	if _, err = e.ProjectNote(t.Context(), "r", &MemoryEdit{Text: strings.Repeat("文", 2001)}); !errors.Is(err, ErrMemoryInvalid) {
		t.Fatal("size")
	}
	old := e.Workspaces()
	if _, err = e.ProjectNote(t.Context(), "r", &MemoryEdit{Text: "  项目约定  "}); err != nil {
		t.Fatal(err)
	}
	if old.Repos()[0].ProjectMemory != "" {
		t.Fatal("mutated earlier catalog")
	}
	if _, err = e.ProjectNote(t.Context(), "r", &MemoryEdit{Text: "stale"}); !errors.Is(err, ErrMemoryConflict) {
		t.Fatal("lost concurrent update")
	}
	loaded, err := storage.Load(path)
	if err != nil || len(loaded.Repos) != 2 || loaded.Repos[0].ProjectMemory != "项目约定" || loaded.Repos[1].ProjectMemory != "" {
		t.Fatalf("memory: %+v %v", loaded.Repos, err)
	}
	src := &Thread{ProjectMemory: HydrateSavedRepo(loaded.Repos[0]).ProjectMemory}
	context, _ := HandoffContext(src, "zh-Hans", "Codex", HandoffKindContinue, "", "", false)
	if !strings.Contains(context, "项目约定") {
		t.Fatal("missing note")
	}
	if note, err := e.ProjectNote(t.Context(), "r", &MemoryEdit{Previous: "项目约定"}); err != nil || note != "" {
		t.Fatal("clear")
	}
}

func TestSearchSkipsReasoningAndMatchesCode(t *testing.T) {
	m := Message{ChangedFiles: []DiffFile{{Path: "app/main.go"}}, Tools: []ToolCall{{Kind: "reasoning", Output: "private"}, {Kind: "command", Command: "go test ./..."}}}
	if messageExcerpt(&m, "private") != "" || messageExcerpt(&m, "test") == "" || messageExcerpt(&m, "main.go") == "" {
		t.Fatal("search scope")
	}
	p := SampleProcess()
	p.Count(true, false, 3)
	if p.Heap == 0 || p.Elapsed <= 0 || p.Queued != 3 || p.Running != 1 {
		t.Fatal(p)
	}
}
