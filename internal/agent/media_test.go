package agent

import (
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"mycode/internal/config"
)

// Tiny valid 1x1 transparent PNG.
const synthetic1x1PNGBase64 = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNkYAAAAAYAAjCB0C8AAAAASUVORK5CYII="

func TestInlineMediaSurvivesTempDirectoryCleanup(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", home)
	t.Setenv("APPDATA", home)
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	t.Setenv("TMP", tmp)
	t.Setenv("TEMP", tmp)

	prefsPath, err := config.DefaultPath()
	if err != nil {
		t.Fatal(err)
	}
	path := saveBase64Image("image/png", synthetic1x1PNGBase64)
	if want := filepath.Join(filepath.Dir(prefsPath), "media"); filepath.Dir(path) != want {
		t.Errorf("saved media directory = %q, want %q", filepath.Dir(path), want)
	}
	if err := os.RemoveAll(tmp); err != nil {
		t.Fatal(err)
	}
	if _, err := os.ReadFile(path); err != nil {
		t.Fatalf("saved image missing after temporary directory cleanup: %v", err)
	}
}

func TestExtractContentImagesSupportsAnthropicACPAndMCPBlocks(t *testing.T) {
	oldDir := mediaDirOverride
	mediaDirOverride = t.TempDir()
	t.Cleanup(func() { mediaDirOverride = oldDir })

	// 1. Anthropic Claude tool_result image block.
	claudePayload := json.RawMessage(`[
		{"type":"text","text":"screenshot captured"},
		{"type":"image","source":{"type":"base64","media_type":"image/png","data":"` + synthetic1x1PNGBase64 + `"}}
	]`)
	imgs := extractContentImages(claudePayload)
	if len(imgs) != 1 {
		t.Fatalf("expected 1 saved image from Claude payload, got %v", imgs)
	}
	raw, err := os.ReadFile(imgs[0])
	if err != nil {
		t.Fatalf("read saved image: %v", err)
	}
	wantBytes, _ := base64.StdEncoding.DecodeString(synthetic1x1PNGBase64)
	if string(raw) != string(wantBytes) {
		t.Fatalf("saved image bytes mismatch")
	}

	// 2. ACP nested content wrapper with MCP image block (same content deduplicates to same file).
	acpPayload := json.RawMessage(`[
		{"type":"content","content":{"type":"image","mimeType":"image/png","data":"` + synthetic1x1PNGBase64 + `"}}
	]`)
	imgs2 := extractContentImages(acpPayload)
	if len(imgs2) != 1 || imgs2[0] != imgs[0] {
		t.Fatalf("expected content-addressed reuse %q, got %v", imgs[0], imgs2)
	}
}

func TestClaudeAndCodexParsersEmitMarkdownForToolResultImages(t *testing.T) {
	oldDir := mediaDirOverride
	mediaDirOverride = t.TempDir()
	t.Cleanup(func() { mediaDirOverride = oldDir })

	// Claude tool_result containing an inline base64 PNG.
	var claudeEvents []Event
	cParse := newClaudeParser()
	cLine := `{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"tu-1","content":[{"type":"text","text":"ok"},{"type":"image","source":{"type":"base64","media_type":"image/png","data":"` + synthetic1x1PNGBase64 + `"}}]}]}}`
	cParse(cLine, func(ev Event) { claudeEvents = append(claudeEvents, ev) })

	foundClaudeImg := false
	for _, ev := range claudeEvents {
		if ev.Kind == EventText && strings.Contains(ev.Text, "![image](file://") {
			foundClaudeImg = true
		}
	}
	if !foundClaudeImg {
		t.Fatalf("expected Claude parser to emit inline Markdown image for base64 tool_result, got %+v", claudeEvents)
	}

	// Codex mcp_tool_call completed with an inline base64 PNG.
	var codexEvents []Event
	xParse := newCodexParser()
	xLine := `{"type":"item.completed","item":{"id":"it-1","type":"mcp_tool_call","server":"browser","tool":"screenshot","status":"completed","result":{"content":[{"type":"image","mimeType":"image/png","data":"` + synthetic1x1PNGBase64 + `"}]}}}`
	xParse(xLine, func(ev Event) { codexEvents = append(codexEvents, ev) })

	foundCodexImg := false
	for _, ev := range codexEvents {
		if ev.Kind == EventText && strings.Contains(ev.Text, "![image](file://") {
			foundCodexImg = true
		}
	}
	if !foundCodexImg {
		t.Fatalf("expected Codex parser to emit inline Markdown image for MCP image result, got %+v", codexEvents)
	}
}
