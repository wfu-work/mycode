package core

import (
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"unicode"

	"mycode/internal/config"
)

const MaxAttachmentBytes = 10 << 20

type AttachmentUpload struct {
	Name string `json:"name"`
	Data []byte `json:"data"`
}

type StagedAttachment struct {
	Name    string
	Path    string
	Size    int64
	IsImage bool
}

// AddImageAttachment keeps display metadata and the paths used by the
// authenticated image endpoint together, including on a cold start.
func (m *Message) AddImageAttachment(image config.SavedImageAttachment) {
	if m.Role != "user" || image.Path == "" {
		return
	}
	if image.ID == "" {
		image.ID = fmt.Sprintf("%s-image-%d", m.ID, len(m.ImageAttachments)+1)
	}
	if image.Name == "" {
		image.Name = filepath.Base(image.Path)
	}
	m.ImageAttachments = append(m.ImageAttachments, image)
	m.ImageFiles = append(m.ImageFiles, image.Path)
}

func AttachmentCacheDir() string {
	root, err := os.UserCacheDir()
	if err != nil || root == "" {
		root = os.TempDir()
	}
	return filepath.Join(root, "mycode", "attachments")
}

// StageAttachments keeps each turn's uploads private and outside the repository.
func StageAttachments(root string, uploads []AttachmentUpload) ([]StagedAttachment, func(), error) {
	if len(uploads) == 0 {
		return nil, func() {}, nil
	}
	if len(uploads) > 10 {
		return nil, nil, errors.New("a message accepts up to 10 attachments")
	}
	total := 0
	for _, upload := range uploads {
		name := strings.TrimSpace(upload.Name)
		if name == "" || name == "." || name == ".." || len(name) > 240 ||
			strings.ContainsAny(name, `/\`) || strings.ContainsFunc(name, unicode.IsControl) {
			return nil, nil, errors.New("invalid attachment name")
		}
		total += len(upload.Data)
		if len(upload.Data) == 0 || total > MaxAttachmentBytes {
			return nil, nil, errors.New("attachments must be nonempty and total at most 10 MiB")
		}
	}
	if err := os.MkdirAll(root, 0700); err != nil {
		return nil, nil, err
	}
	dir, err := os.MkdirTemp(root, "mobile-")
	if err != nil {
		return nil, nil, err
	}
	cleanup := func() { _ = os.RemoveAll(dir) }
	var staged []StagedAttachment
	replacer := strings.NewReplacer(":", "_", "*", "_", "?", "_", `"`, "_", "<", "_", ">", "_", "|", "_")
	for i, upload := range uploads {
		name := strings.TrimSpace(upload.Name)
		diskName := replacer.Replace(strings.TrimRight(name, "."))
		mime := http.DetectContentType(upload.Data)
		extension := map[string]string{
			"image/png": ".png", "image/jpeg": ".jpg", "image/gif": ".gif", "image/webp": ".webp",
		}[mime]
		// The runners infer image media types from the path, so use the detected format.
		if extension != "" && !strings.EqualFold(filepath.Ext(diskName), extension) {
			diskName = strings.TrimSuffix(diskName, filepath.Ext(diskName)) + extension
		}
		// The prefix avoids both duplicate names and Windows device names.
		path := filepath.Join(dir, fmt.Sprintf("%d-%s", i+1, diskName))
		if err := os.WriteFile(path, upload.Data, 0600); err != nil {
			cleanup()
			return nil, nil, err
		}
		staged = append(staged, StagedAttachment{
			Name: name, Path: path, Size: int64(len(upload.Data)),
			IsImage: extension != "",
		})
	}
	return staged, cleanup, nil
}

func AttachmentPrompt(prompt string, attachments []StagedAttachment) (string, []string, []string) {
	var lines, images, files []string
	for _, attachment := range attachments {
		if attachment.IsImage {
			images = append(images, attachment.Path)
			lines = append(lines, fmt.Sprintf("[Attached image: %s]", attachment.Path))
		} else {
			files = append(files, attachment.Path)
			lines = append(lines, fmt.Sprintf("[Attached file: %s]", attachment.Path))
		}
	}
	if len(lines) == 0 {
		return prompt, images, files
	}
	if prompt != "" {
		lines = append([]string{prompt, ""}, lines...)
	}
	return strings.Join(lines, "\n"), images, files
}
