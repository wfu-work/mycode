package mycodeui

import (
	"math"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"mycode/internal/agent"

	"github.com/egoist/mygo/ui/markdown/parser"
)

const (
	lightboxMinZoom float32 = 0.25
	lightboxMaxZoom float32 = 4.0
)

func normalizeLightboxTarget(target string) string {
	s := strings.TrimSpace(target)
	if s == "" {
		return ""
	}
	if isRemoteOrDataImageURL(s) {
		return s
	}
	return filepath.Clean(expandHome(s))
}

// collectThreadImages gathers all viewable images in chronological order across
// a conversation (user image attachments, inline Markdown images, and linked
// local image previews), deduplicated by canonical target so Left/Right
// navigation steps cleanly through distinct images.
func collectThreadImages(t *Thread) []string {
	if t == nil {
		return nil
	}
	seen := make(map[string]bool)
	var out []string
	appendUnique := func(raw string) {
		target := normalizeLightboxTarget(raw)
		if target == "" || seen[target] {
			return
		}
		seen[target] = true
		out = append(out, target)
	}

	for _, m := range t.Messages {
		if m == nil {
			continue
		}
		if m.IsUser {
			for _, att := range m.Attachments {
				if att.IsImage && strings.TrimSpace(att.Path) != "" {
					appendUnique(att.Path)
				}
			}
			continue
		}
		if m.Tools != nil {
			for _, it := range m.Tools.Items {
				if it == nil || it.Kind == "reasoning" || it.Kind == "status" {
					continue
				}
				sem := resolveToolSemantic(it)
				switch sem.Action {
				case agent.ToolActionRead, agent.ToolActionEdit, agent.ToolActionWrite:
					raw := agent.RecoverTruncatedPath(sem.Target, it.Detail)
					rel := agent.RelativizeToolTarget(raw, expandHome(t.WorktreePath), userHomeDir())
					if ref, ok := parseToolFileRef(rel); ok && isSupportedImageExt(ref.Name) {
						abs := resolveToolFilePath(t.WorktreePath, &ref)
						if st, err := os.Stat(abs); err == nil && !st.IsDir() && st.Size() > 0 && st.Size() <= maxLocalImageBytes {
							appendUnique(abs)
						}
					}
				}
			}
		}
		displayText := displayMessageText(t, m)
		if strings.TrimSpace(displayText) == "" {
			continue
		}
		doc := parser.New(parser.Default)
		doc.Set(displayText)
		for bi := 1; bi < doc.Len(); bi++ {
			b := doc.Block(bi)
			if b.Kind != parser.Paragraph && b.Kind != parser.Heading && b.Kind != parser.TableCell {
				continue
			}
			for _, in := range doc.Inlines(bi) {
				if in.Kind != parser.Image {
					continue
				}
				cleaned := cleanMarkdownDest(in.Dest)
				if isRemoteOrDataImageURL(cleaned) {
					appendUnique(cleaned)
					continue
				}
				if p := existingLocalImagePath(in.Dest, t.WorktreePath); p != "" {
					appendUnique(p)
				}
			}
		}
		for _, linked := range extractLinkedLocalImages(displayText, t.WorktreePath) {
			appendUnique(linked)
		}
	}
	return out
}

func (a *App) openImageLightboxWithList(rawList []string, target string) {
	normTarget := normalizeLightboxTarget(target)
	if normTarget == "" {
		return
	}
	seen := make(map[string]bool, len(rawList)+1)
	imgs := make([]string, 0, len(rawList)+1)
	idx := -1
	for _, item := range rawList {
		norm := normalizeLightboxTarget(item)
		if norm == "" || seen[norm] {
			continue
		}
		seen[norm] = true
		if norm == normTarget {
			idx = len(imgs)
		}
		imgs = append(imgs, norm)
	}
	if idx < 0 {
		idx = len(imgs)
		imgs = append(imgs, normTarget)
	}
	a.viewer = &imageViewer{}
	a.LightboxImages = imgs
	a.LightboxIndex = idx
	a.lightboxImage = nil
	a.LightboxImagePath = imgs[idx]
	a.LightboxZoom = 0
}

func (a *App) stepLightboxImage(delta int) {
	if len(a.LightboxImages) <= 1 || delta == 0 {
		return
	}
	next := a.LightboxIndex + delta
	if next < 0 {
		next = 0
	}
	if next >= len(a.LightboxImages) {
		next = len(a.LightboxImages) - 1
	}
	if next == a.LightboxIndex {
		return
	}
	a.viewer = &imageViewer{focus: a.viewer != nil && a.viewer.focus}
	a.LightboxIndex = next
	a.lightboxImage = nil
	a.LightboxImagePath = a.LightboxImages[next]
	a.LightboxZoom = 0
}

func (a *App) closeImageLightbox() {
	a.viewer = nil
	a.lightboxImage = nil
	a.LightboxImagePath = ""
	a.LightboxImages = nil
	a.LightboxIndex = 0
	a.LightboxZoom = 0
}

func isRemoteOrDataImageURL(raw string) bool {
	lower := strings.ToLower(strings.TrimSpace(raw))
	return strings.HasPrefix(lower, "http://") ||
		strings.HasPrefix(lower, "https://") ||
		strings.HasPrefix(lower, "data:")
}

func lightboxDisplayTitle(target string) string {
	lower := strings.ToLower(strings.TrimSpace(target))
	if strings.HasPrefix(lower, "data:") {
		if strings.HasPrefix(lower, "data:image/svg+xml") {
			return "diagram.svg"
		}
		return "image"
	}
	if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") {
		if u, err := url.Parse(target); err == nil {
			if base := filepath.Base(u.Path); base != "" && base != "/" && base != "." {
				return base
			}
			if u.Host != "" {
				return u.Host
			}
		}
		return target
	}
	return filepath.Base(target)
}

func stepLightboxZoom(current float32, dir int) float32 {
	steps := []float32{0.25, 0.5, 0.75, 1.0, 1.25, 1.5, 2.0, 2.5, 3.0, 4.0}
	if dir > 0 {
		for _, s := range steps {
			if s > current+0.01 {
				return s
			}
		}
		return lightboxMaxZoom
	}
	for i := len(steps) - 1; i >= 0; i-- {
		if steps[i] < current-0.01 {
			return steps[i]
		}
	}
	return lightboxMinZoom
}

func wheelZoomFactor(dy, sensitivity float32) float32 {
	f := float32(math.Exp(float64(-dy * sensitivity)))
	if math.IsNaN(float64(f)) || math.IsInf(float64(f), 0) || f <= 0 {
		return 1
	}
	if f < 0.5 {
		return 0.5
	}
	if f > 2.0 {
		return 2.0
	}
	return f
}

func (a *App) applyLightboxZoomFactor(fitScale, factor float32) {
	if math.IsNaN(float64(factor)) || math.IsInf(float64(factor), 0) || factor <= 0 || factor == 1 {
		return
	}
	// Read live LightboxZoom instead of a frame-captured scalar so multiple rapid
	// 120Hz trackpad pinch events delivered before the next frame compound cleanly.
	cur := a.LightboxZoom
	if cur <= 0 {
		cur = fitScale
	}
	next := cur * factor
	if next < lightboxMinZoom {
		next = lightboxMinZoom
	}
	if next > lightboxMaxZoom {
		next = lightboxMaxZoom
	}
	a.LightboxZoom = next
}
