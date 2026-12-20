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

	phoneThemeOnce   sync.Once
	phoneChassisBg   s.Color
	phoneChassisRim  s.Color
	phoneButtonBg    s.Color
	phoneButtonRim   s.Color
	phoneBezelBg     s.Color
	phoneBezelRim    s.Color
	phoneSpeakerBg   s.Color
	phoneCameraRing  s.Color
	phoneCameraCore  s.Color
	phoneCameraGlint s.Color
	phoneScreenBg    s.Color
	phoneScreenRim   s.Color
	phoneShadowNear  s.Color
	phoneShadowFar   s.Color
)

func sduiDarkStageColors() (bg, border s.Color) {
	sduiStageOnce.Do(func() {
		sduiStageBg = s.LightDark(s.Hex("#111318"), s.Hex("#0B0D12"))
		sduiStageBorder = s.LightDark(s.Hex("#272B35"), s.Hex("#252A36"))
	})
	return sduiStageBg, sduiStageBorder
}

func initPhoneFramePalette() {
	phoneThemeOnce.Do(func() {
		// Calibrated titanium monochrome palette with crisp Light & Dark theme contrast.
		phoneChassisBg = s.LightDark(s.Hex("#D7DAE2"), s.Hex("#3A3E48"))
		phoneChassisRim = s.LightDark(s.Hex("#B3B8C5"), s.Hex("#626878"))
		phoneButtonBg = s.LightDark(s.Hex("#C5C9D4"), s.Hex("#4D5260"))
		phoneButtonRim = s.LightDark(s.Hex("#9EA4B2"), s.Hex("#6A7182"))
		phoneBezelBg = s.LightDark(s.Hex("#111318"), s.Hex("#08090C"))
		phoneBezelRim = s.LightDark(s.Hex("#2C303A"), s.Hex("#20242D"))
		phoneSpeakerBg = s.LightDark(s.Hex("#2A2E38"), s.Hex("#252933"))
		phoneCameraRing = s.Hex("#222630")
		phoneCameraCore = s.Hex("#0B0D12")
		phoneCameraGlint = s.RGBA(120, 148, 210, 0.45)
		phoneScreenBg = s.Hex("#0C0E13")
		phoneScreenRim = s.RGBA(255, 255, 255, 0.08)
		phoneShadowNear = s.LightDark(s.RGBA(0, 0, 0, 0.12), s.RGBA(0, 0, 0, 0.42))
		phoneShadowFar = s.LightDark(s.RGBA(0, 0, 0, 0.16), s.RGBA(0, 0, 0, 0.52))
	})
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
	deviceFrame := strings.ToLower(strings.TrimSpace(propString(node.Props, "device_frame", opts.Locale)))
	interactive := propBool(node.Props, "interactive", false) && strings.TrimSpace(node.ActionID) != "" && opts.OnAction != nil

	slot := opts.State.ImageSlot(key)
	frameKey := src + "#" + rev
	slot.syncSource(frameKey, src, sduiMaxImageSide, opts.RunOnUI)

	if deviceFrame == "phone" || deviceFrame == "android" || deviceFrame == "ios" {
		renderPhoneFramedImage(opts, node, key, slot, deviceFrame, src, alt, caption, height, interactive)
		return
	}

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
							Key(key+"-img").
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

// phoneViewportSize computes tight, aspect-accurate OLED screen dimensions so
// the realistic smartphone chassis wraps the live frame edge-to-edge with zero
// letterbox void in both portrait and landscape orientations.
func phoneViewportSize(natW, natH, targetH float32) (dispW, dispH float32, landscape bool) {
	aspect := float32(9.0 / 19.5)
	if natW > 0 && natH > 0 {
		aspect = natW / natH
	}
	if targetH < 240 {
		targetH = 240
	}
	if targetH > 560 {
		targetH = 560
	}
	if aspect > 1.05 {
		landscape = true
		dispW = targetH * 1.10
		if dispW > 500 {
			dispW = 500
		}
		if dispW < 300 {
			dispW = 300
		}
		dispH = dispW / aspect
		if dispH > 300 {
			dispH = 300
			dispW = dispH * aspect
		}
		if dispH < 160 {
			dispH = 160
			dispW = dispH * aspect
		}
		return float32(math.Round(float64(dispW))), float32(math.Round(float64(dispH))), true
	}

	dispH = targetH
	dispW = dispH * aspect
	if dispW < 180 {
		dispW = 180
		dispH = dispW / aspect
		if dispH > 560 {
			dispH = 560
		}
	}
	if dispW > 320 {
		dispW = 320
		dispH = dispW / aspect
		if dispH < 220 {
			dispH = 220
		}
	}
	return float32(math.Round(float64(dispW))), float32(math.Round(float64(dispH))), false
}

func renderPhoneFramedImage(
	opts RenderOptions,
	node contractsdui.UINode,
	key string,
	slot *ImageSlot,
	frameKind string,
	src string,
	alt string,
	caption string,
	height float32,
	interactive bool,
) {
	initPhoneFramePalette()
	pal := opts.Palette
	isIOS := frameKind == "ios"

	ui.Column().Key(key).Style(s.Width(s.Fill), s.Align(s.Center), s.Padding(8, 0), s.Gap(10)).Children(func() {
		ui.Dynamic(func() {
			imgSrc := slot.Src.Get()
			errMsg := slot.Err.Get()
			natW, natH := slot.NaturalSize()

			const (
				chassisPad    = float32(2.5)
				chassisBorder = float32(1)
				bezelSide     = float32(7)
				bezelEnd      = float32(9)
				bezelBorder   = float32(0.5)
				btnProtrude   = float32(2.5)
				btnTuck       = float32(3)
			)
			dispW, dispH, landscape := phoneViewportSize(natW, natH, height-2*(chassisPad+chassisBorder+bezelEnd+bezelBorder))

			bezelHPad, bezelVPad := bezelSide, bezelEnd
			if landscape {
				bezelHPad, bezelVPad = bezelEnd, bezelSide
			}
			innerR := float32(22)
			if isIOS {
				innerR = 26
			}
			bezelR := innerR + bezelSide
			outerR := bezelR + chassisPad

			bezelW := dispW + 2*(bezelHPad+bezelBorder)
			bezelH := dispH + 2*(bezelVPad+bezelBorder)
			chassisW := bezelW + 2*(chassisPad+chassisBorder)
			chassisH := bezelH + 2*(chassisPad+chassisBorder)
			envW := chassisW + 2*btnProtrude
			envH := chassisH + 2*btnProtrude

			ui.Box().Key(key+"-phone-env").Style(
				s.Width(envW),
				s.Height(envH),
				s.Align(s.Center),
				s.Justify(s.Center),
				s.NoShrink(true),
			).Children(func() {
				// Physical side hardware buttons tucked cleanly under the machined rail.
				btnSpan := btnProtrude + btnTuck
				if !landscape {
					if isIOS {
						// iPhone Pro: left Action + Volume Up/Down, right Side Power button.
						renderSideButton(key+"-btn-action", true, btnProtrude+chassisH*0.165, 16, btnSpan)
						renderSideButton(key+"-btn-volup", true, btnProtrude+chassisH*0.235, 32, btnSpan)
						renderSideButton(key+"-btn-voldn", true, btnProtrude+chassisH*0.325, 32, btnSpan)
						renderSideButton(key+"-btn-power", false, btnProtrude+chassisH*0.265, 48, btnSpan)
					} else {
						// Android flagship (Pixel-style): right Power + Volume rocker.
						renderSideButton(key+"-btn-power", false, btnProtrude+chassisH*0.235, 28, btnSpan)
						renderSideButton(key+"-btn-vol", false, btnProtrude+chassisH*0.335, 56, btnSpan)
					}
				} else {
					// Landscape hardware buttons along the top edge.
					renderTopButton(key+"-btn-top-1", btnProtrude+chassisW*0.24, 30, btnSpan)
					renderTopButton(key+"-btn-top-2", btnProtrude+chassisW*0.34, 52, btnSpan)
				}

				// Outer machined titanium frame with dual studio shadows.
				ui.Box().Key(key+"-chassis").Style(
					s.Width(chassisW),
					s.Height(chassisH),
					s.Padding(chassisPad),
					s.Radius(outerR),
					s.Background(phoneChassisBg),
					s.BorderWidth(1),
					s.BorderColor(phoneChassisRim),
					s.Shadow(
						s.BoxShadow{X: 0, Y: 4, Blur: 12, Color: phoneShadowNear},
						s.BoxShadow{X: 0, Y: 16, Blur: 36, Color: phoneShadowFar},
					),
					s.Align(s.Center),
					s.Justify(s.Center),
				).Children(func() {
					// Deep obsidian front glass bezel.
					ui.Box().Key(key+"-bezel").Style(
						s.Width(s.Fill),
						s.Height(s.Fill),
						s.Padding(bezelVPad, bezelHPad),
						s.Radius(bezelR),
						s.Background(phoneBezelBg),
						s.BorderWidth(0.5),
						s.BorderColor(phoneBezelRim),
						s.Align(s.Center),
						s.Justify(s.Center),
					).Children(func() {
						// Subtle top micro-earpiece speaker slit nestled in the top bezel rim.
						if !landscape {
							const speakerW = float32(36)
							ui.Box().Key(key+"-speaker").Style(
								s.Position(s.Absolute),
								s.Top(3),
								s.Left((bezelW-speakerW)/2),
								s.Width(speakerW),
								s.Height(2.5),
								s.Radius(999),
								s.Background(phoneSpeakerBg),
							)
						}

						// Hardware-clipped interactive OLED display viewport.
						screenAttrs := []s.Attr{
							s.Width(dispW),
							s.Height(dispH),
							s.NoShrink(true),
							s.Radius(innerR),
							s.Overflow(s.Clip),
							s.Background(phoneScreenBg),
							s.BorderWidth(0.5),
							s.BorderColor(phoneScreenRim),
							s.Align(s.Center),
							s.Justify(s.Center),
						}
						if interactive {
							screenAttrs = append(screenAttrs, s.Cursor(s.CursorPointer))
						}
						imgWrap := ui.Box().Key(key + "-viewport").Style(screenAttrs...)
						if interactive {
							actionID := node.ActionID
							imgWrap.OnPointer(func(ev ui.PointerEvent) {
								if ev.Button != 0 && ev.Kind != ui.PointerCancel {
									return
								}
								b := imgWrap.Bounds()
								nw, nh := slot.NaturalSize()
								switch ev.Kind {
								case ui.PointerPress:
									if _, _, ok := MapImagePointer("cover", b.W, b.H, nw, nh, ev.X, ev.Y); ok {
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
									nx1, ny1 := MapImagePointerClamped("cover", b.W, b.H, nw, nh, px1, py1)
									nx2, ny2 := MapImagePointerClamped("cover", b.W, b.H, nw, nh, ev.X, ev.Y)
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
									if nw > 0 && nh > 0 {
										vals["image_w"] = int(nw)
										vals["image_h"] = int(nh)
									}
									opts.OnAction(actionID, vals)
								}
							})
						}
						imgWrap.Children(func() {
							if imgSrc != nil {
								ui.Image(func() ui.ImageSource { return slot.Src.Get() }).
									Fit(ui.Cover).
									Key(key+"-img").
									Style(s.Width(s.Fill), s.Height(s.Fill))
							} else {
								placeholder := alt
								if errMsg != "" && placeholder == "" {
									placeholder = errMsg
								}
								if placeholder == "" {
									placeholder = "Waiting for frame…"
								}
								ui.Column().Style(s.Align(s.Center), s.Justify(s.Center), s.Padding(16), s.Gap(8)).Children(func() {
									if errMsg == "" && src != "" {
										ui.Spinner().Style(s.FontSize(14), s.TextColor(pal.TextMuted))
									}
									ui.Text(placeholder).Style(s.FontSize(11.5), s.TextColor(pal.TextMuted))
								})
							}

							// Authentic front camera cutout (Dynamic Island on iOS, precision punch-hole on Android).
							if !landscape {
								if isIOS {
									const islandW, islandH = float32(56), float32(15)
									ui.Row().Key(key+"-island").Style(
										s.Position(s.Absolute),
										s.Top(6),
										s.Left((dispW-islandW)/2),
										s.Width(islandW),
										s.Height(islandH),
										s.Radius(999),
										s.Background(phoneCameraCore),
										s.BorderWidth(0.5),
										s.BorderColor(phoneCameraRing),
										s.Align(s.Center),
										s.Justify(s.End),
										s.Padding(0, 4.5),
									).Children(func() {
										ui.Box().Key(key+"-island-lens").Style(
											s.Width(5.5),
											s.Height(5.5),
											s.Radius(999),
											s.Background(phoneCameraRing),
											s.Align(s.Center),
											s.Justify(s.Center),
										).Children(func() {
											ui.Box().Style(s.Width(2), s.Height(2), s.Radius(999), s.Background(phoneCameraGlint))
										})
									})
								} else {
									const holeD = float32(8.5)
									ui.Box().Key(key+"-punchhole").Style(
										s.Position(s.Absolute),
										s.Top(6),
										s.Left((dispW-holeD)/2),
										s.Width(holeD),
										s.Height(holeD),
										s.Radius(999),
										s.Background(phoneCameraCore),
										s.BorderWidth(0.75),
										s.BorderColor(phoneCameraRing),
										s.Align(s.Center),
										s.Justify(s.Center),
									).Children(func() {
										ui.Box().Style(s.Width(2.5), s.Height(2.5), s.Radius(999), s.Background(phoneCameraGlint))
									})
								}
							}
						})
					})
				})
			})
		})

		if caption != "" {
			ui.Text(caption).Style(
				s.FontSize(11),
				s.TextColor(pal.TextMuted),
			)
		}
	})
}

func renderSideButton(key string, left bool, top, h, w float32) {
	attrs := []s.Attr{
		s.Position(s.Absolute),
		s.Top(top),
		s.Width(w),
		s.Height(h),
		s.Radius(1.75),
		s.Background(phoneButtonBg),
		s.BorderWidth(0.5),
		s.BorderColor(phoneButtonRim),
	}
	if left {
		attrs = append(attrs, s.Left(0))
	} else {
		attrs = append(attrs, s.Right(0))
	}
	ui.Box().Key(key).Style(attrs...)
}

func renderTopButton(key string, left, w, h float32) {
	ui.Box().Key(key).Style(
		s.Position(s.Absolute),
		s.Top(0),
		s.Left(left),
		s.Width(w),
		s.Height(h),
		s.Radius(1.75),
		s.Background(phoneButtonBg),
		s.BorderWidth(0.5),
		s.BorderColor(phoneButtonRim),
	)
}

// Compact leading artwork for switches. Only small inline images are
// accepted here, never a plugin-supplied filesystem path or URL.
func renderSwitchIcon(opts RenderOptions, key, label, src string) {
	pal := opts.Palette
	ui.Box().Key(key+"-icon").Style(s.Width(32), s.Height(32), s.NoShrink(true), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
		var slot *ImageSlot
		if strings.HasPrefix(src, "data:image/png;base64,") && len(src) <= 48<<10 {
			slot = opts.State.ImageSlot(key + "-icon")
			slot.syncSource(src, src, 64, opts.RunOnUI)
		}
		ui.Dynamic(func() {
			if slot != nil && slot.Src.Get() != nil {
				ui.Image(func() ui.ImageSource { return slot.Src.Get() }).Fit(ui.Contain).Style(s.Width(32), s.Height(32))
				return
			}
			initial := ""
			for _, r := range strings.TrimSpace(label) {
				initial = string(r)
				break
			}
			ui.Box().Style(s.Width(28), s.Height(28), s.Radius(7), s.Background(pal.SurfaceMuted), s.Align(s.Center), s.Justify(s.Center)).Children(func() {
				ui.Text(initial).Style(s.FontSize(13), s.TextColor(pal.TextSecondary))
			})
		})
	})
}
