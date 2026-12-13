package core

import (
	"os"
	"path/filepath"
	"testing"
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
