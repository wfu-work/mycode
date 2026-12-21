package mycodeui

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"mycode/internal/config"
	"mycode/internal/core"
	"mycode/internal/storage"

	"github.com/egoist/mygo/ui"
)

func reopenImageWorkspace(t *testing.T, path string) *App {
	t.Helper()
	p, err := storage.LoadStartup(path)
	if err != nil {
		t.Fatal(err)
	}
	a := NewApp()
	a.DisableLiveTerminal()
	p.Onboarded = true
	a.ApplyPreferences(path, p)
	return a
}

func TestSavedImagesSurviveCacheRemovalAndTwoRestarts(t *testing.T) {
	path := deferredTestProfile(t)
	a := reopenImageWorkspace(t, path)
	a.attachmentDir = t.TempDir()
	tab := a.activeTab()
	th := a.threadByID("visible")
	first, second := makeSyntheticPNG(t, 30, 20), makeSyntheticPNG(t, 11, 15)
	src := filepath.Join(t.TempDir(), "shot.png")
	if err := os.WriteFile(src, first, 0600); err != nil {
		t.Fatal(err)
	}
	if a.addAttachmentPathsToTab(tab, []string{src}) != 1 || !a.addPastedPNGToTab(tab, second) {
		t.Fatal("attach file and clipboard")
	}
	pasted := tab.Attachments[1]
	th.Messages = []*Message{{ID: "msg-1", IsUser: true, Text: "look here", Attachments: cloneAttachments(tab.Attachments)}}
	tab.Attachments = nil
	a.Close()
	if th.Messages[0].Attachments[0].Path != src {
		t.Fatal("save modified live attachments")
	}
	for _, file := range []string{src, pasted.Path} {
		if err := os.Remove(file); err != nil {
			t.Fatal(err)
		}
	}
	var archived string
	for range 2 {
		a = reopenImageWorkspace(t, path)
		th = a.threadByID("visible")
		if len(th.Messages) != 1 || len(th.Messages[0].Attachments) != 2 {
			t.Fatal("lost user images on restart")
		}
		imgs := th.Messages[0].Attachments
		if imgs[1].ID != pasted.ID || imgs[1].Name != pasted.Name || imgs[0].Name != "shot.png" || imgs[0].ID == imgs[1].ID {
			t.Fatal("metadata mismatch")
		}
		if archived != "" && archived != imgs[0].Path {
			t.Fatal("re-archived existing image")
		}
		archived = imgs[0].Path
		for i, want := range [][]byte{first, second} {
			img := imgs[i]
			if !img.IsImage || img.Thumb != nil || img.Size != int64(len(want)) {
				t.Fatal("must hydrate metadata only")
			}
			if data, err := os.ReadFile(img.Path); err != nil || !bytes.Equal(data, want) {
				t.Fatalf("missing original bytes: %v", err)
			}
			if _, err := decodeLocalImageFile(img.Path); err != nil {
				t.Fatal(err)
			}
		}
		tester := ui.NewTester(a.View, 1320, 840)
		tester.Frame()
		if err := tester.Click("shot.png"); err != nil {
			t.Fatal(err)
		}
		tester.Frame()
		if a.LightboxImagePath != archived || len(a.LightboxImages) != 2 {
			t.Fatal("restored thumbnail did not open image gallery")
		}
		a.Close()
	}
}

func TestPhoneImageOnlyMessageRestarts(t *testing.T) {
	path := deferredTestProfile(t)
	a := reopenImageWorkspace(t, path)
	a.attachmentDir = t.TempDir()
	adapter := &desktopRemoteAdapter{app: a}
	data := makeSyntheticPNG(t, 20, 16)
	msg, err := adapter.SendMessage(t.Context(), "visible", core.SendMessageInput{
		Attachments: []core.AttachmentUpload{{Name: "phone.png", Data: data}, {Name: "phone.png", Data: makeSyntheticPNG(t, 40, 10)}},
	})
	if err != nil {
		t.Fatal(err)
	}
	a.Close()
	a = reopenImageWorkspace(t, path)
	defer a.Close()
	th := a.threadByID("visible")
	if len(th.Messages) == 0 || th.Messages[0].ID != msg.ID || len(th.Messages[0].Attachments) != 2 {
		t.Fatal("phone-only images lost")
	}
	imgs := th.Messages[0].Attachments
	if imgs[0].ID == "" || imgs[0].ID == imgs[1].ID || imgs[0].Path == imgs[1].Path {
		t.Fatal("duplicate phone attachment identity")
	}
	restored, err := (&desktopRemoteAdapter{app: a}).ThreadByID("visible")
	if err != nil || len(restored.Messages) == 0 || len(restored.Messages[0].ImageFiles) != 2 || restored.Messages[0].ImageFiles[0] != imgs[0].Path {
		t.Fatalf("remote re-projection lost images: %v", err)
	}
}

func TestImageOnlyCheckpointEditAndDeferredHistory(t *testing.T) {
	path := deferredTestProfile(t)
	src := filepath.Join(t.TempDir(), "old.png")
	data := makeSyntheticPNG(t, 24, 16)
	if err := os.WriteFile(src, data, 0600); err != nil {
		t.Fatal(err)
	}
	a := reopenImageWorkspace(t, path)
	pane := a.Panes[0]
	pane.ActiveTab = pane.threadTabIndex("older")
	a.focusPane(pane)
	m := a.threadByID("older").Messages[0]
	m.Attachments = []Attachment{{IsImage: true, Name: "old.png", Path: src, Size: int64(len(data))}}
	// No dirty flag. Close must detect even an attachment-only point edit.
	a.Close()
	if err := os.Remove(src); err != nil {
		t.Fatal(err)
	}
	p, err := storage.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	p.ChatLayout = &config.SavedPane{Tabs: []config.SavedTab{{ThreadID: "visible"}, {ThreadID: "older"}}, Focused: true}
	if err := storage.SaveSettings(path, p); err != nil {
		t.Fatal(err)
	}
	a = reopenImageWorkspace(t, path)
	defer a.Close()
	th := a.threadByID("older")
	if th.history == nil {
		t.Fatal("expected deferred history")
	}
	page, err := (&desktopRemoteAdapter{app: a}).ThreadPage(t.Context(), "older", 1, "msg-2")
	if err != nil || len(page.Messages) != 1 || len(page.Messages[0].ImageFiles) != 1 {
		t.Fatalf("deferred image missing: %v", err)
	}
	pane = a.Panes[0]
	pane.ActiveTab = pane.threadTabIndex("older")
	a.focusPane(pane)
	if len(th.Messages) != 100 || len(th.Messages[0].Attachments) != 1 {
		t.Fatal("prefix image missing on tab focus")
	}
	got, err := os.ReadFile(th.Messages[0].Attachments[0].Path)
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("checkpoint image not archived: %v", err)
	}
}

func TestImageArchivePreservesSentVersionAndHandlesMissingFile(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "file.png")
	s := newWorkspaceSaver(filepath.Join(dir, "prefs.json"), 0)
	defer s.Close()
	row := config.SavedMessage{ID: "user1", IsUser: true, ImageAttachments: []config.SavedImageAttachment{
		{ID: "att-1", Path: src}, {ID: "att-2", Path: filepath.Join(dir, "missing.png")},
	}}
	a, b := makeSyntheticPNG(t, 15, 10), makeSyntheticPNG(t, 10, 15)
	if err := os.WriteFile(src, a, 0600); err != nil {
		t.Fatal(err)
	}
	first := s.archiveRow("thread", &row)
	if len(first) != 2 || first[0].Path == src || first[1].Path != row.ImageAttachments[1].Path || row.ImageAttachments[0].Path != src {
		t.Fatal("archive fallback or snapshot isolation failed")
	}
	row.ImageAttachments = row.ImageAttachments[:1]
	row.ID = "user2"
	if second := s.archiveRow("thread", &row); second[0].Path != first[0].Path {
		t.Fatal("identical images not deduplicated")
	}
	if err := os.WriteFile(src, b, 0600); err != nil {
		t.Fatal(err)
	}
	row.ID = "user3"
	if third := s.archiveRow("thread", &row); third[0].Path == first[0].Path {
		t.Fatal("different images share a path")
	}
	row.ID = "user1"
	if again := s.archiveRow("thread", &row); again[0].Path != first[0].Path {
		t.Fatal("re-saving picked up a newer version")
	}
	if got, err := os.ReadFile(first[0].Path); err != nil || !bytes.Equal(got, a) {
		t.Fatal("the original image changed")
	}
}
