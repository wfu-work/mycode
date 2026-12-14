package main

import (
	"bytes"
	"fmt"
	"image"
	"image/draw"
	"image/jpeg"
	"image/png"
	"math"
	"strconv"
	"strings"
)

// ClipRegion defines a rectangular screen sub-region in device screen coordinates.
type ClipRegion struct {
	X      int `json:"x"`
	Y      int `json:"y"`
	Width  int `json:"width"`
	Height int `json:"height"`
}

// ScreenshotProcessOptions configures cropping, scaling, and encoding of screenshots.
type ScreenshotProcessOptions struct {
	Format  string      // "jpeg" (default) | "png"
	Quality int         // 1-100 for JPEG (default 75)
	MaxSize int         // max width or height in px (default 1024; <=0 disables unless Scale set)
	Scale   float64     // 0 < Scale <= 1.0 (ignored when MaxSize > 0)
	Clip    *ClipRegion // optional crop in screen coordinates before scaling
}

// ProcessedScreenshot holds encoded image bytes plus dimensions and coordinate mapping text.
type ProcessedScreenshot struct {
	Data              []byte
	MIMEType          string
	Width             int
	Height            int
	ScreenWidth       int
	ScreenHeight      int
	CoordinateMapping string
}

// processScreenshot decodes raw PNG/JPEG bytes, optionally crops and downscales
// in pure Go (zero CGO), re-encodes to JPEG or PNG, and generates an exact
// coordinate mapping instruction for vision-based tap fallback.
func processScreenshot(raw []byte, screenW, screenH int, opts ScreenshotProcessOptions) (*ProcessedScreenshot, error) {
	srcImg, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil, fmt.Errorf("decode screenshot: %w", err)
	}
	bounds := srcImg.Bounds()
	origW, origH := bounds.Dx(), bounds.Dy()
	if origW <= 0 || origH <= 0 {
		return nil, fmt.Errorf("invalid screenshot dimensions %dx%d", origW, origH)
	}

	// Reconcile reported screen size orientation with actual screenshot orientation.
	effScreenW, effScreenH := screenW, screenH
	if effScreenW <= 0 || effScreenH <= 0 {
		effScreenW, effScreenH = origW, origH
	} else {
		effScreenW, effScreenH = orientLike(effScreenW, effScreenH, origW, origH)
	}

	work := srcImg
	if opts.Clip != nil && opts.Clip.Width > 0 && opts.Clip.Height > 0 {
		// Map screen-space clip region onto source image pixel bounds.
		scaleX := float64(origW) / float64(effScreenW)
		scaleY := float64(origH) / float64(effScreenH)
		cx := clampInt(int(math.Round(float64(opts.Clip.X)*scaleX)), 0, origW-1)
		cy := clampInt(int(math.Round(float64(opts.Clip.Y)*scaleY)), 0, origH-1)
		cw := clampInt(int(math.Round(float64(opts.Clip.Width)*scaleX)), 1, origW-cx)
		ch := clampInt(int(math.Round(float64(opts.Clip.Height)*scaleY)), 1, origH-cy)
		work = cropImage(work, image.Rect(bounds.Min.X+cx, bounds.Min.Y+cy, bounds.Min.X+cx+cw, bounds.Min.Y+cy+ch))
	}

	curW, curH := work.Bounds().Dx(), work.Bounds().Dy()
	targetW, targetH := curW, curH
	if opts.MaxSize > 0 {
		maxDim := curW
		if curH > maxDim {
			maxDim = curH
		}
		if maxDim > opts.MaxSize {
			ratio := float64(opts.MaxSize) / float64(maxDim)
			targetW = maxInt(1, int(math.Round(float64(curW)*ratio)))
			targetH = maxInt(1, int(math.Round(float64(curH)*ratio)))
		}
	} else if opts.Scale > 0 && opts.Scale < 1.0 {
		targetW = maxInt(1, int(math.Round(float64(curW)*opts.Scale)))
		targetH = maxInt(1, int(math.Round(float64(curH)*opts.Scale)))
	}

	if targetW != curW || targetH != curH {
		work = resizeImageBilinear(work, targetW, targetH)
	}

	format := strings.ToLower(strings.TrimSpace(opts.Format))
	if format != "png" {
		format = "jpeg"
	}
	quality := opts.Quality
	if quality <= 0 || quality > 100 {
		quality = 75
	}

	var buf bytes.Buffer
	mimeType := "image/jpeg"
	if format == "png" {
		mimeType = "image/png"
		if err := png.Encode(&buf, work); err != nil {
			return nil, fmt.Errorf("encode png: %w", err)
		}
	} else {
		if err := jpeg.Encode(&buf, work, &jpeg.Options{Quality: quality}); err != nil {
			return nil, fmt.Errorf("encode jpeg: %w", err)
		}
	}

	outW, outH := work.Bounds().Dx(), work.Bounds().Dy()
	mapping := describeCoordinateMapping(outW, outH, effScreenW, effScreenH, opts.Clip)
	return &ProcessedScreenshot{
		Data:              buf.Bytes(),
		MIMEType:          mimeType,
		Width:             outW,
		Height:            outH,
		ScreenWidth:       effScreenW,
		ScreenHeight:      effScreenH,
		CoordinateMapping: mapping,
	}, nil
}

func cropImage(src image.Image, rect image.Rectangle) image.Image {
	dst := image.NewRGBA(image.Rect(0, 0, rect.Dx(), rect.Dy()))
	draw.Draw(dst, dst.Bounds(), src, rect.Min, draw.Src)
	return dst
}

// resizeImageBilinear performs pure-Go bilinear interpolation with zero external dependencies.
func resizeImageBilinear(src image.Image, dstW, dstH int) *image.RGBA {
	sb := src.Bounds()
	srcW, srcH := sb.Dx(), sb.Dy()
	rgba := image.NewRGBA(image.Rect(0, 0, srcW, srcH))
	draw.Draw(rgba, rgba.Bounds(), src, sb.Min, draw.Src)

	dst := image.NewRGBA(image.Rect(0, 0, dstW, dstH))
	xRatio := float64(srcW) / float64(dstW)
	yRatio := float64(srcH) / float64(dstH)

	for y := 0; y < dstH; y++ {
		sy := (float64(y)+0.5)*yRatio - 0.5
		if sy < 0 {
			sy = 0
		}
		y0 := int(sy)
		y1 := y0 + 1
		if y1 >= srcH {
			y1 = srcH - 1
		}
		fy := sy - float64(y0)
		wy0 := 1.0 - fy
		wy1 := fy

		for x := 0; x < dstW; x++ {
			sx := (float64(x)+0.5)*xRatio - 0.5
			if sx < 0 {
				sx = 0
			}
			x0 := int(sx)
			x1 := x0 + 1
			if x1 >= srcW {
				x1 = srcW - 1
			}
			fx := sx - float64(x0)
			wx0 := 1.0 - fx
			wx1 := fx

			i00 := rgba.PixOffset(x0, y0)
			i10 := rgba.PixOffset(x1, y0)
			i01 := rgba.PixOffset(x0, y1)
			i11 := rgba.PixOffset(x1, y1)

			w00 := wx0 * wy0
			w10 := wx1 * wy0
			w01 := wx0 * wy1
			w11 := wx1 * wy1

			di := dst.PixOffset(x, y)
			for c := 0; c < 4; c++ {
				v := float64(rgba.Pix[i00+c])*w00 +
					float64(rgba.Pix[i10+c])*w10 +
					float64(rgba.Pix[i01+c])*w01 +
					float64(rgba.Pix[i11+c])*w11
				if v < 0 {
					v = 0
				} else if v > 255 {
					v = 255
				}
				dst.Pix[di+c] = uint8(math.Round(v))
			}
		}
	}
	return dst
}

func orientLike(screenW, screenH, shotW, shotH int) (int, int) {
	if (screenW > screenH) == (shotW > shotH) {
		return screenW, screenH
	}
	return screenH, screenW
}

func formatRatio(r float64) string {
	return strconv.FormatFloat(math.Round(r*1000)/1000, 'f', -1, 64)
}

// describeCoordinateMapping returns a concise instruction explaining how to map
// pixel positions in a downscaled or clipped screenshot back to device screen coordinates.
func describeCoordinateMapping(shotW, shotH, screenW, screenH int, clip *ClipRegion) string {
	if shotW <= 0 || shotH <= 0 {
		return ""
	}
	if clip != nil && clip.Width > 0 && clip.Height > 0 {
		rx := formatRatio(float64(clip.Width) / float64(shotW))
		ry := formatRatio(float64(clip.Height) / float64(shotH))
		return fmt.Sprintf(
			"Screenshot is %dx%d and shows screen region at %d,%d sized %dx%d. To tap something you see in this screenshot, multiply its x by %s and add %d, multiply its y by %s and add %d.",
			shotW, shotH, clip.X, clip.Y, clip.Width, clip.Height, rx, clip.X, ry, clip.Y,
		)
	}
	if screenW <= 0 || screenH <= 0 {
		return ""
	}
	sw, sh := orientLike(screenW, screenH, shotW, shotH)
	if shotW == sw && shotH == sh {
		return fmt.Sprintf("Screenshot is %dx%d and its coordinates match the screen.", shotW, shotH)
	}
	rx := formatRatio(float64(sw) / float64(shotW))
	ry := formatRatio(float64(sh) / float64(shotH))
	return fmt.Sprintf(
		"Screenshot is %dx%d. Screen coordinates are %dx%d. To tap something you see in this screenshot, multiply its x by %s and y by %s.",
		shotW, shotH, sw, sh, rx, ry,
	)
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
