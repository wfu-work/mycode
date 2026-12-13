package agent

import (
	"os"
	"strings"
	"testing"
)

func TestHandoffSnapshot(t *testing.T) {
	req := RunRequest{Prompt: "new prompt", HandoffSnapshot: "older context", Files: []string{"example.txt"}}
	cleanup, err := req.attachHandoffSnapshot()
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	if len(req.Files) != 2 {
		t.Fatal(req.Files)
	}
	file := req.Files[1]
	b, err := os.ReadFile(file)
	if err != nil || string(b) != "older context" || !strings.Contains(req.Prompt, file) || !strings.HasSuffix(req.Prompt, "new prompt") || req.HandoffSnapshot != "" {
		t.Fatal("wrong attachment", err)
	}
	cleanup()
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Error("retained snapshot")
	}
}
