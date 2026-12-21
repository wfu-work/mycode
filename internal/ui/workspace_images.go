package mycodeui

import (
	"crypto/sha256"
	"fmt"
	"io"
	"log"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"mycode/internal/config"
	"mycode/internal/storage"
)

type imageSource struct {
	thread, message, id, path string
}

// The serial writer archives only sent images. The runner still receives the
// selected path, and checkpoint comparisons still use the live UI projection.
// Never edit queued snapshots: they can also belong to a newer pending job.
func (s *workspaceSaver) archiveImages(changed storage.Transcripts, patches storage.MessagePatches) (storage.Transcripts, storage.MessagePatches) {
	rows := maps.Clone(changed)
	for id, msgs := range changed {
		copied := false
		for i := range msgs {
			if len(msgs[i].ImageAttachments) == 0 {
				continue
			}
			images := s.archiveRow(id, &msgs[i])
			if images == nil {
				continue
			}
			if !copied {
				rows[id] = slices.Clone(msgs)
				copied = true
			}
			rows[id][i].ImageAttachments = images
		}
	}
	points := maps.Clone(patches)
	for id, edits := range patches {
		points[id] = maps.Clone(edits)
		for i, msg := range edits {
			if images := s.archiveRow(id, &msg); images != nil {
				msg.ImageAttachments = images
				points[id][i] = msg
			}
		}
	}
	return rows, points
}

// Return nil when all images are already durable or no new copy succeeded.
func (s *workspaceSaver) archiveRow(thread string, row *config.SavedMessage) []config.SavedImageAttachment {
	if len(row.ImageAttachments) == 0 || !row.IsUser {
		return nil
	}
	dir := filepath.Join(filepath.Dir(s.Path()), "attachments", "images")
	var images []config.SavedImageAttachment
	for i, img := range row.ImageAttachments {
		if filepath.Dir(img.Path) == dir || !isImagePath(img.Path) {
			continue
		}
		key := imageSource{thread, row.ID, img.ID, img.Path}
		path := s.images[key]
		if path == "" {
			// A missing/removable file must not abort saving the conversation.
			// Retain the original reference if it cannot be copied.
			var err error
			path, err = archiveImage(dir, img.Path)
			if err != nil {
				log.Printf("workspace: could not archive image for message %s: %v", row.ID, err)
				continue
			}
			if s.images == nil {
				s.images = make(map[imageSource]string)
			}
			s.images[key] = path
		}
		if images == nil {
			images = slices.Clone(row.ImageAttachments)
		}
		images[i].Path = path
	}
	return images
}

// Stream into a private temporary file. Publish by content hash only after a
// complete copy so reusing a filename cannot replace an older message's image.
func archiveImage(dir, src string) (string, error) {
	info, err := os.Stat(src)
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() || info.Size() <= 0 {
		return "", fmt.Errorf("invalid image file %q", src)
	}
	in, err := os.Open(src)
	if err != nil {
		return "", err
	}
	defer in.Close()
	if err := os.MkdirAll(dir, 0700); err != nil {
		return "", err
	}
	tmp, err := os.CreateTemp(dir, ".image-*")
	if err != nil {
		return "", err
	}
	defer os.Remove(tmp.Name())
	hash := sha256.New()
	n, err := io.Copy(io.MultiWriter(tmp, hash), io.LimitReader(in, info.Size()+1))
	if err == nil && n != info.Size() {
		err = io.ErrUnexpectedEOF
	}
	if err == nil {
		err = tmp.Sync()
	}
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return "", err
	}
	path := filepath.Join(dir, fmt.Sprintf("%x%s", hash.Sum(nil), strings.ToLower(filepath.Ext(src))))
	if existing, err := os.Lstat(path); err == nil && existing.Mode().IsRegular() && existing.Size() == n {
		return path, nil
	}
	return path, os.Rename(tmp.Name(), path)
}
