package core

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"mycode/internal/config"
)

func TestStageAttachments(t *testing.T) {
	root := t.TempDir()
	png := []byte("\x89PNG\r\n\x1a\n")
	attachments, cleanup, err := StageAttachments(root, []AttachmentUpload{
		{Name: "screen.png", Data: png},
		{Name: "trace.log", Data: []byte("synthetic log")},
		{Name: "trace.log", Data: []byte("another log")},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	prompt, images, files := AttachmentPrompt("Check this", attachments)
	if len(images) != 1 || len(files) != 2 || files[0] == files[1] || prompt == "Check this" {
		t.Fatalf("unexpected prompt and paths: %q %v %v", prompt, images, files)
	}
	if data, err := os.ReadFile(files[0]); err != nil || string(data) != "synthetic log" {
		t.Fatalf("staged file: %q, %v", data, err)
	}
	cleanup()
	if _, err := os.Stat(filepath.Dir(images[0])); !os.IsNotExist(err) {
		t.Fatalf("staging directory survived cleanup: %v", err)
	}
}

func TestStageAttachmentsRejectsInvalidUploads(t *testing.T) {
	root := t.TempDir()
	for _, upload := range []AttachmentUpload{
		{Name: "../secret", Data: []byte("synthetic")},
		{Name: "dir\\file", Data: []byte("synthetic")},
		{Name: "trace.log\nexample", Data: []byte("synthetic")},
		{Name: "empty.log"},
		{Name: "large.log", Data: make([]byte, MaxAttachmentBytes+1)},
	} {
		if _, _, err := StageAttachments(root, []AttachmentUpload{upload}); err == nil {
			t.Errorf("accepted %q", upload.Name)
		}
	}
	if entries, err := os.ReadDir(root); err != nil || len(entries) != 0 {
		t.Fatalf("invalid uploads created files: %v, %v", entries, err)
	}
}

func TestUserImagePersistenceAndWirePrivacy(t *testing.T) {
	msg := Message{ID: "u1", Role: "user", Text: "check"}
	msg.AddImageAttachment(config.SavedImageAttachment{Name: "screen.png", Path: "/private/host/screen.png", Size: 123})
	saved := ExportWorkspaceRow(&msg)
	msg.ImageAttachments[0].Name = "changed"
	restored := HydrateSavedMessage(saved)
	saved.ImageAttachments[0].Name = "changed again"
	if len(restored.ImageFiles) != 1 || restored.ImageFiles[0] != "/private/host/screen.png" || restored.AttachedSummary != "screen.png" || restored.ImageAttachments[0].Name != "screen.png" || restored.ImageAttachments[0].ID == "" {
		t.Fatal("attachment metadata did not round-trip independently")
	}
	wire, err := json.Marshal(restored)
	if err != nil || bytes.Contains(wire, []byte("/private/host")) || bytes.Contains(wire, []byte("image_attachments")) {
		t.Fatalf("private metadata on wire: %s %v", wire, err)
	}
	saved.IsUser = false
	if m := HydrateSavedMessage(saved); len(m.ImageAttachments)+len(m.ImageFiles) != 0 {
		t.Fatal("assistant paths must not become user attachments")
	}
	var legacy config.SavedMessage
	if err := json.Unmarshal([]byte(`{"id":"u2","is_user":true,"text":"[Attached image: /private/sample.png]"}`), &legacy); err != nil {
		t.Fatal(err)
	}
	m := HydrateSavedMessage(legacy)
	if m.Text != legacy.Text || len(m.ImageFiles) != 0 || len(ExportWorkspaceRow(&m).ImageAttachments) != 0 {
		t.Fatal("legacy prompt text must never grant file access")
	}
}
