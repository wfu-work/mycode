package sdui

import (
	"bytes"
	"encoding/base64"
	"errors"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	contractsdui "mycode/internal/contract/sdui"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const (
	sduiMaxImageBytes = 24 << 20
	sduiMaxImageSide  = 1280
	swipeMinDistance  = 12.0
)

var (
	sduiStageOnce   sync.Once
	sduiStageBg     s.Color
	sduiStageBorder s.Color
)

func sduiDarkStageColors() (bg, border s.Color) {
	sduiStageOnce.Do(func() {
		sduiStageBg = s.LightDark(s.Hex("#111318"), s.Hex("#0B0D12"))
		sduiStageBorder = s.LightDark(s.Hex("#272B35"), s.Hex("#252A36"))
	})
	return sduiStageBg, sduiStageBorder
}

func isAllowedSDUIImageExt(path string) bool {
	switch strings.ToLower(filepath.Ext(strings.TrimSpace(path))) {
	case ".png", ".jpg", ".jpeg", ".webp", ".gif":
		return true
	default:
		return false
	}
}

func readSDUIImageBytes(src string) ([]byte, error) {
	trimmed := strings.TrimSpace(src)
	if trimmed == "" {
		return nil, errors.New("empty image source")
	}
	if strings.HasPrefix(trimmed, "data:image/") {
		comma := strings.IndexByte(trimmed, ',')
		if comma <= 0 {
			return nil, errors.New("malformed data URI")
		}
		header := strings.ToLower(trimmed[:comma])
		if !strings.Contains(header, ";base64") {
			return nil, errors.New("unsupported data URI encoding")
		}
		raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(trimmed[comma+1:]))
		if err != nil {
			return nil, err
		}
		if len(raw) == 0 || len(raw) > sduiMaxImageBytes {
			return nil, errors.New("image exceeds size limit")
		}
		return raw, nil
	}
	clean := filepath.Clean(trimmed)
	if !isAllowedSDUIImageExt(clean) {
		return nil, fmt.Errorf("unsupported image extension %q", filepath.Ext(clean))
	}
	st, err := os.Stat(clean)
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() {
		return nil, errors.New("image path is not a regular file")
	}
	if st.Size() <= 0 || st.Size() > sduiMaxImageBytes {
		return nil, errors.New("image file exceeds size limit")
	}
	return os.ReadFile(clean)
}

func decodeSDUIImage(src string, maxSide int) (ui.ImageSource, float32, float32, error) {
	data, err := readSDUIImageBytes(src)
	if err != nil {
		return nil, 0, 0, err
	}
	if maxSide <= 0 {
		maxSide = sduiMaxImageSide
	}
	var origW, origH float32
	if cfg, _, cfgErr := image.DecodeConfig(bytes.NewReader(data)); cfgErr == nil {
		origW = float32(cfg.Width)
		origH = float32(cfg.Height)
	}
	bmp, err := ui.DecodeBitmapScaled(data, maxSide)
	if err != nil {
		return nil, 0, 0, err
	}
	bw, bh := bmp.Size()
	if origW <= 0 || origH <= 0 {
		origW = float32(bw)
		origH = float32(bh)
	} else if (bw > bh && origW < origH) || (bh > bw && origH < origW) {
		origW, origH = origH, origW
	}
	return bmp, origW, origH, nil
}

// MapImagePointer maps local pointer coordinates (px, py) inside an image box
// of size (boxW, boxH) displaying an image of natural pixel dimensions (imgW, imgH)
// with fit ("contain" | "cover") into normalized image coordinates [0, 1].
// Returns ok=false when the click falls inside contain letterbox margins.
func MapImagePointer(fit string, boxW, boxH, imgW, imgH, px, py float32) (nx, ny float32, ok bool) {
	if boxW <= 0 || boxH <= 0 {
		return 0, 0, false
	}
	if imgW <= 0 || imgH <= 0 {
		if px < 0 || py < 0 || px > boxW || py > boxH {
			return 0, 0, false
		}
		return clamp01(px / boxW), clamp01(py / boxH), true
	}
	switch strings.ToLower(strings.TrimSpace(fit)) {
	case "cover":
		if px < 0 || py < 0 || px > boxW || py > boxH {
			return 0, 0, false
		}
		scale := boxW / imgW
		if sy := boxH / imgH; sy > scale {
			scale = sy
		}
		drawnW := imgW * scale
		drawnH := imgH * scale
		offX := (boxW - drawnW) / 2
		offY := (boxH - drawnH) / 2
		return clamp01((px - offX) / drawnW), clamp01((py - offY) / drawnH), true
	default:
		scale := boxW / imgW
		if sy := boxH / imgH; sy < scale {
			scale = sy
		}
		drawnW := imgW * scale
		drawnH := imgH * scale
		offX := (boxW - drawnW) / 2
		offY := (boxH - drawnH) / 2
		if px < offX || px > offX+drawnW || py < offY || py > offY+drawnH {
			return 0, 0, false
		}
		return clamp01((px - offX) / drawnW), clamp01((py - offY) / drawnH), true
	}
}

// MapImagePointerClamped maps (px, py) into [0, 1] clamping points outside letterbox margins.
func MapImagePointerClamped(fit string, boxW, boxH, imgW, imgH, px, py float32) (nx, ny float32) {
	if boxW <= 0 || boxH <= 0 {
		return 0, 0
	}
	if imgW <= 0 || imgH <= 0 {
		return clamp01(px / boxW), clamp01(py / boxH)
	}
	scale := boxW / imgW
	if strings.ToLower(strings.TrimSpace(fit)) == "cover" {
		if sy := boxH / imgH; sy > scale {
			scale = sy
		}
	} else {
		if sy := boxH / imgH; sy < scale {
			scale = sy
		}
	}
	drawnW := imgW * scale
	drawnH := imgH * scale
	offX := (boxW - drawnW) / 2
	offY := (boxH - drawnH) / 2
	return clamp01((px - offX) / drawnW), clamp01((py - offY) / drawnH)
}

func clamp01(v float32) float32 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

func (slot *ImageSlot) syncSource(frameKey, src string, maxSide int, runOnUI func(func())) {
	if strings.TrimSpace(src) == "" {
		slot.mu.Lock()
		slot.activeKey = ""
		slot.pendingKey = ""
		slot.pendingSrc = ""
		slot.natW = 0
		slot.natH = 0
		slot.mu.Unlock()
		if slot.Src.Peek() != nil {
			slot.Src.Set(nil)
		}
		if slot.Err.Peek() != "" {
			slot.Err.Set("")
		}
		return
	}

	slot.mu.Lock()
	if slot.activeKey == frameKey && (slot.loading || slot.Src.Peek() != nil) {
		slot.mu.Unlock()
		return
	}
	if slot.loading {
		slot.pendingKey = frameKey
		slot.pendingSrc = src
		slot.mu.Unlock()
		return
	}
	slot.activeKey = frameKey
	slot.loading = true
	slot.mu.Unlock()

	finish := func(decodedKey string, bmp ui.ImageSource, w, h float32, err error) {
		var nextKey, nextSrc string
		slot.mu.Lock()
		slot.loading = false
		if err == nil && bmp != nil {
			slot.natW = w
			slot.natH = h
		}
		if slot.pendingKey != "" && slot.pendingKey != decodedKey {
			nextKey = slot.pendingKey
			nextSrc = slot.pendingSrc
			slot.pendingKey = ""
			slot.pendingSrc = ""
		}
		slot.mu.Unlock()

		if err == nil && bmp != nil {
			slot.Src.Set(bmp)
			if slot.Err.Peek() != "" {
				slot.Err.Set("")
			}
		} else if err != nil && slot.Src.Peek() == nil {
			slot.Err.Set(err.Error())
		}
		if nextKey != "" {
			slot.syncSource(nextKey, nextSrc, maxSide, runOnUI)
		}
	}

	if runOnUI == nil {
		bmp, w, h, err := decodeSDUIImage(src, maxSide)
		finish(frameKey, bmp, w, h, err)
		return
	}

	go func() {
		bmp, w, h, err := decodeSDUIImage(src, maxSide)
		runOnUI(func() {
			finish(frameKey, bmp, w, h, err)
		})
	}()
}

func renderImageNode(opts RenderOptions, node contractsdui.UINode, key string) {
	pal := opts.Palette
	src := strings.TrimSpace(propString(node.Props, "src", opts.Locale))
	rev := propString(node.Props, "rev", opts.Locale)
	if rev == "" {
		if f := propFloat(node.Props, "rev", 0); f != 0 {
			rev = fmt.Sprintf("%.0f", f)
		}
	}
	alt := propString(node.Props, "alt", opts.Locale)
	caption := propString(node.Props, "caption", opts.Locale)
	fitStr := strings.ToLower(strings.TrimSpace(propString(node.Props, "fit", opts.Locale)))
	fit := ui.Contain
	if fitStr == "cover" {
		fit = ui.Cover
	}
	radius := propFloat(node.Props, "radius", 12)
	height := propFloat(node.Props, "height", 0)
	maxHeight := propFloat(node.Props, "max_height", 480)
	if height <= 0 {
		height = maxHeight
	}
	if height < 120 {
		height = 120
	}
	darkStage := propBool(node.Props, "dark_stage", false)
	interactive := propBool(node.Props, "interactive", false) && strings.TrimSpace(node.ActionID) != "" && opts.OnAction != nil

	slot := opts.State.ImageSlot(key)
	frameKey := src + "#" + rev
	slot.syncSource(frameKey, src, sduiMaxImageSide, opts.RunOnUI)

	stageBg := pal.SurfaceMuted
	stageBorder := pal.BorderSubtle
	if darkStage {
		stageBg, stageBorder = sduiDarkStageColors()
	}

	ui.Column().Key(key).Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
		outerAttrs := []s.Attr{
			s.Width(s.Fill),
			s.Height(height),
			s.Padding(8),
			s.Radius(radius),
			s.Background(stageBg),
			s.BorderWidth(1),
			s.BorderColor(stageBorder),
			s.Align(s.Center),
			s.Justify(s.Center),
		}
		ui.Box().Key(key + "-stage").Style(outerAttrs...).Children(func() {
			imgWrapAttrs := []s.Attr{
				s.Width(s.Fill),
				s.Height(s.Fill),
				s.Align(s.Center),
				s.Justify(s.Center),
			}
			if interactive {
				imgWrapAttrs = append(imgWrapAttrs, s.Cursor(s.CursorPointer))
			}
			imgWrap := ui.Box().Key(key + "-viewport").Style(imgWrapAttrs...)
			if interactive {
				actionID := node.ActionID
				imgWrap.OnPointer(func(ev ui.PointerEvent) {
					if ev.Button != 0 && ev.Kind != ui.PointerCancel {
						return
					}
					b := imgWrap.Bounds()
					natW, natH := slot.NaturalSize()
					switch ev.Kind {
					case ui.PointerPress:
						if _, _, ok := MapImagePointer(fitStr, b.W, b.H, natW, natH, ev.X, ev.Y); ok {
							slot.mu.Lock()
							slot.pressed = true
							slot.pressX = ev.X
							slot.pressY = ev.Y
							slot.pressTime = time.Now()
							slot.mu.Unlock()
						}
					case ui.PointerCancel:
						slot.mu.Lock()
						slot.pressed = false
						slot.mu.Unlock()
					case ui.PointerRelease:
						slot.mu.Lock()
						wasPressed := slot.pressed
						px1, py1 := slot.pressX, slot.pressY
						pressAt := slot.pressTime
						slot.pressed = false
						slot.mu.Unlock()
						if !wasPressed {
							return
						}
						nx1, ny1 := MapImagePointerClamped(fitStr, b.W, b.H, natW, natH, px1, py1)
						nx2, ny2 := MapImagePointerClamped(fitStr, b.W, b.H, natW, natH, ev.X, ev.Y)
						dist := math.Hypot(float64(ev.X-px1), float64(ev.Y-py1))
						durMs := time.Since(pressAt).Milliseconds()
						if durMs < 40 {
							durMs = 40
						}
						if durMs > 1500 {
							durMs = 1500
						}
						vals := opts.State.SnapshotFormValues()
						if vals == nil {
							vals = make(map[string]any, 8)
						}
						if dist >= swipeMinDistance {
							vals["pointer_kind"] = "swipe"
							vals["pointer_x"] = float64(nx1)
							vals["pointer_y"] = float64(ny1)
							vals["pointer_x2"] = float64(nx2)
							vals["pointer_y2"] = float64(ny2)
							vals["pointer_duration_ms"] = int(durMs)
						} else {
							vals["pointer_kind"] = "tap"
							vals["pointer_x"] = float64(nx2)
							vals["pointer_y"] = float64(ny2)
						}
						if natW > 0 && natH > 0 {
							vals["image_w"] = int(natW)
							vals["image_h"] = int(natH)
						}
						opts.OnAction(actionID, vals)
					}
				})
			}
			imgWrap.Children(func() {
				ui.Dynamic(func() {
					imgSrc := slot.Src.Get()
					errMsg := slot.Err.Get()
					if imgSrc != nil {
						ui.Image(func() ui.ImageSource { return slot.Src.Get() }).
							Fit(fit).
							Key(key + "-img").
							Style(s.Width(s.Fill), s.Height(s.Fill))
						return
					}
					placeholder := alt
					if errMsg != "" && placeholder == "" {
						placeholder = errMsg
					}
					if placeholder == "" {
						placeholder = "Waiting for frame…"
					}
					ui.Column().Style(s.Align(s.Center), s.Justify(s.Center), s.Gap(6)).Children(func() {
						if errMsg == "" && src != "" {
							ui.Spinner().Style(s.FontSize(14), s.TextColor(pal.TextMuted))
						}
						ui.Text(placeholder).Style(s.FontSize(12), s.TextColor(pal.TextMuted))
					})
				})
			})
		})
		if caption != "" {
			ui.Text(caption).Style(s.FontSize(11), s.TextColor(pal.TextMuted))
		}
	})
}
