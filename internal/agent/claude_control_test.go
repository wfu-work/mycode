package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// The fake print process stays open until the parent closes stdin after result.
func TestClaudePrintWire(t *testing.T) {
	if os.Getenv("MYCODE_TEST_CLAUDE_PRINT") != "1" {
		return
	}
	var frame struct {
		Type    string `json:"type"`
		Message struct {
			Content []struct {
				Type   string `json:"type"`
				Text   string `json:"text"`
				Source struct {
					Type      string `json:"type"`
					MediaType string `json:"media_type"`
					Data      []byte `json:"data"`
				} `json:"source"`
			} `json:"content"`
		} `json:"message"`
	}
	input := json.NewDecoder(os.Stdin)
	imageExpected := os.Getenv("MYCODE_TEST_CLAUDE_IMAGE") == "1"
	contentCount := 1
	if imageExpected {
		contentCount = 2
	}
	if input.Decode(&frame) != nil || frame.Type != "user" || len(frame.Message.Content) != contentCount ||
		frame.Message.Content[0].Type != "text" || frame.Message.Content[0].Text != "Synthetic prompt" {
		os.Exit(91)
	}
	if imageExpected {
		image := frame.Message.Content[1]
		if image.Type != "image" || image.Source.Type != "base64" || image.Source.MediaType != "image/png" ||
			string(image.Source.Data) != "\x89PNG\r\n\x1a\nsynthetic" {
			os.Exit(94)
		}
	}
	_, _ = os.Stdout.WriteString("{\"type\":\"result\",\"subtype\":\"success\",\"result\":\"Synthetic reply\"}\n")
	var extra json.RawMessage
	if input.Decode(&extra) == nil {
		os.Exit(92)
	}
	os.Exit(0)
}

func TestClaudePrintClosesInputAfterResult(t *testing.T) {
	t.Run("text", func(t *testing.T) { testClaudePrint(t, false) })
	t.Run("image", func(t *testing.T) { testClaudePrint(t, true) })
}

func testClaudePrint(t *testing.T, includeImage bool) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	t.Setenv("MYCODE_TEST_CLAUDE_PRINT", "1")
	events := make(chan Event, 16)
	req := RunRequest{
		Provider: ProviderClaude, Prompt: "Synthetic prompt", WorktreePath: t.TempDir(),
	}
	if includeImage {
		t.Setenv("MYCODE_TEST_CLAUDE_IMAGE", "1")
		path := filepath.Join(req.WorktreePath, "synthetic.png")
		if err := os.WriteFile(path, []byte("\x89PNG\r\n\x1a\nsynthetic"), 0o600); err != nil {
			t.Fatal(err)
		}
		req.Images = []string{path}
	}
	handle, err := startClaudeStreamWithArgs(ctx, os.Args[0], []string{"-test.run=^TestClaudePrintWire$"}, req, func(ev Event) { events <- ev })
	if err != nil {
		t.Fatal(err)
	}
	defer handle.Cancel()
	select {
	case <-handle.Done():
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	close(events)
	var text string
	for ev := range events {
		switch ev.Kind {
		case EventError:
			t.Fatal(ev.Err)
		case EventText:
			text += ev.Text
		}
	}
	if text != "Synthetic reply" {
		t.Fatalf("reply = %q", text)
	}
}
