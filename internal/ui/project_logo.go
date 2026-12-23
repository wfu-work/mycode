package mycodeui

import (
	"bytes"
	"encoding/binary"
	"encoding/xml"
	"errors"
	"fmt"
	"image"
	"image/color"
	_ "image/gif"
	_ "image/jpeg"
	"image/png"
	"io"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	xdraw "golang.org/x/image/draw"
	_ "golang.org/x/image/webp"
)

const (
	logoMaxScanDepth   = 5
	logoMaxFileBytes   = 4 << 20 // 4 MiB safety cap
	logoMaxVisitedDirs = 512
	logoThumbnailSize  = 72
	logoAlphaThreshold = 16
	logoDiscoveryTTL   = 30 * time.Second
)

var logoSkipDirs = map[string]struct{}{
	".git":         {},
	".hg":          {},
	".svn":         {},
	"node_modules": {},
	"vendor":       {},
	"target":       {},
	"dist":         {},
	"build":        {},
	"out":          {},
	".next":        {},
	".nuxt":        {},
	".worktrees":   {},
	".venv":        {},
	"venv":         {},
	"__pycache__":  {},
	".cache":       {},
	"pods":         {},
	"deriveddata":  {},
	".gradle":      {},
	".idea":        {},
	".vscode":      {},
	"coverage":     {},
	"tmp":          {},
	"temp":         {},
}

var logoSupportedExts = map[string]int{
	".svg":  10,
	".png":  9,
	".webp": 7,
	".ico":  5,
	".jpg":  3,
	".jpeg": 3,
	".gif":  2,
}

var logoPenaltyTokens = []string{
	"screenshot", "screen-shot", "banner", "hero", "cover",
	"og-image", "og_image", "opengraph", "preview", "demo",
	"mockup", "splash", "background", "wallpaper", "diagram",
	"arrow", "chevron", "close", "check", "caret", "spinner",
	"cursor", "avatar", "placeholder",
}

type repoLogoCacheEntry struct {
	mu          sync.Mutex
	path        string
	done        bool
	loading     bool
	lastChecked time.Time
}

// DiscoverProjectLogo scans a repository root for a suitable project icon or
// logo file using a bounded depth/file-size walk and heuristic scoring.
// Priority: `.mycode/icon.*` > root `logo.*`/`icon.*` > `assets/`/`public/`
// logos & favicons > nested app icons.
func DiscoverProjectLogo(root string) (string, bool) {
	root = strings.TrimSpace(root)
	if root == "" {
		return "", false
	}
	info, err := os.Stat(root)
	if err != nil || !info.IsDir() {
		return "", false
	}

	// Fast path: explicit MyCode convention inside .mycode/.
	for _, base := range []string{"icon", "logo"} {
		for _, ext := range []string{".png", ".svg", ".webp", ".ico", ".jpg", ".jpeg", ".gif"} {
			candidate := filepath.Join(root, ".mycode", base+ext)
			if st, err := os.Stat(candidate); err == nil && st.Mode().IsRegular() && st.Size() > 0 && st.Size() <= logoMaxFileBytes {
				return candidate, true
			}
		}
	}

	repoBase := strings.ToLower(filepath.Base(filepath.Clean(root)))
	var (
		bestPath  string
		bestScore int
		bestDepth = logoMaxScanDepth + 1
		visited   int
	)

	_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if d != nil && d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if path == root {
			return nil
		}

		rel, relErr := filepath.Rel(root, path)
		if relErr != nil || rel == "." {
			return nil
		}
		relSlash := filepath.ToSlash(rel)
		depth := strings.Count(relSlash, "/")
		nameLower := strings.ToLower(d.Name())

		if d.IsDir() {
			if depth >= logoMaxScanDepth {
				return filepath.SkipDir
			}
			visited++
			if visited > logoMaxVisitedDirs {
				return filepath.SkipAll
			}
			if _, skip := logoSkipDirs[nameLower]; skip {
				return filepath.SkipDir
			}
			// Skip hidden directories other than .mycode (already checked).
			if strings.HasPrefix(nameLower, ".") {
				return filepath.SkipDir
			}
			return nil
		}

		if depth > logoMaxScanDepth {
			return nil
		}
		ext := strings.ToLower(filepath.Ext(nameLower))
		extBonus, ok := logoSupportedExts[ext]
		if !ok {
			return nil
		}

		score := scoreProjectLogoCandidate(relSlash, nameLower, ext, extBonus, depth, repoBase)
		if score <= 0 {
			return nil
		}

		fi, statErr := d.Info()
		if statErr != nil || !fi.Mode().IsRegular() || fi.Size() <= 0 || fi.Size() > logoMaxFileBytes {
			return nil
		}

		if score > bestScore ||
			(score == bestScore && depth < bestDepth) ||
			(score == bestScore && depth == bestDepth && (bestPath == "" || path < bestPath)) {
			bestScore = score
			bestDepth = depth
			bestPath = path
		}
		return nil
	})

	if bestPath == "" {
		return "", false
	}
	return bestPath, true
}

func scoreProjectLogoCandidate(relSlash, nameLower, ext string, extBonus, depth int, repoBase string) int {
	stem := strings.TrimSuffix(nameLower, ext)
	if stem == "" {
		return 0
	}
	relLower := strings.ToLower(relSlash)

	for _, bad := range logoPenaltyTokens {
		if strings.Contains(stem, bad) {
			return 0
		}
	}

	dirLower := ""
	if idx := strings.LastIndex(relLower, "/"); idx >= 0 {
		dirLower = relLower[:idx]
	}

	baseScore := 0
	switch {
	case stem == "logo" || stem == "app-icon" || stem == "app_icon" || stem == "appicon":
		baseScore = 90
	case stem == "icon" || stem == "brand" || stem == "brandmark" || stem == "mark":
		baseScore = 82
	case stem == "favicon" || stem == "apple-touch-icon":
		baseScore = 72
	case repoBase != "" && (stem == repoBase || stem == repoBase+"-logo" || stem == repoBase+"_logo" || stem == repoBase+"-icon"):
		baseScore = 86
	case strings.Contains(stem, "logo"):
		baseScore = 76
	case strings.Contains(stem, "appicon") || strings.Contains(stem, "app-icon") || strings.Contains(stem, "app_icon"):
		baseScore = 78
	case strings.Contains(stem, "favicon") || strings.HasPrefix(stem, "icon-") || strings.HasSuffix(stem, "-icon"):
		// Avoid matching random UI icons deep in component libraries unless inside a recognized icon/brand folder.
		if depth <= 2 || strings.Contains(dirLower, "tauri") || strings.Contains(dirLower, "public") || strings.Contains(dirLower, "static") {
			baseScore = 60
		}
	case stem == "128x128" || stem == "256x256" || stem == "512x512":
		if strings.Contains(dirLower, "icon") || strings.Contains(dirLower, "tauri") {
			baseScore = 68
		}
	}

	if baseScore == 0 {
		return 0
	}

	// Boost well-known asset directories.
	switch {
	case dirLower == "":
		baseScore += 14
	case dirLower == "assets" || dirLower == "public" || dirLower == "static" || dirLower == "icons" || dirLower == "resources":
		baseScore += 12
	case strings.HasPrefix(dirLower, "assets/") || strings.HasPrefix(dirLower, "public/") ||
		strings.HasPrefix(dirLower, "static/") || strings.HasPrefix(dirLower, "src/assets") ||
		strings.HasPrefix(dirLower, "src-tauri/icons") || strings.HasPrefix(dirLower, "web/public") ||
		strings.HasPrefix(dirLower, "app/"):
		baseScore += 8
	case strings.Contains(dirLower, "test") || strings.Contains(dirLower, "fixture") || strings.Contains(dirLower, "example"):
		baseScore -= 25
	}

	// Penalize deep nesting slightly and add format preference bonus.
	score := baseScore + extBonus - depth*4
	if score < 1 {
		return 0
	}
	return score
}

// DecodeAndTrimLogo reads path and produces either raw SVG bytes (isSVG=true)
// or a crisp square PNG thumbnail with transparent margins automatically cropped.
func DecodeAndTrimLogo(path string) ([]byte, bool, error) {
	st, err := os.Stat(path)
	if err != nil {
		return nil, false, err
	}
	if st.IsDir() || st.Size() <= 0 || st.Size() > logoMaxFileBytes {
		return nil, false, fmt.Errorf("invalid logo file size: %d", st.Size())
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, false, err
	}
	return DecodeAndTrimLogoBytes(data, filepath.Ext(path))
}

// DecodeAndTrimLogoBytes decodes PNG/JPEG/GIF/WebP/ICO or validates SVG data,
// trimming transparent borders on raster inputs and fitting into a 72x72 PNG.
func DecodeAndTrimLogoBytes(data []byte, ext string) ([]byte, bool, error) {
	if len(data) == 0 {
		return nil, false, errors.New("empty logo payload")
	}
	extLower := strings.ToLower(strings.TrimSpace(ext))
	if extLower == ".svg" || looksLikeSVG(data) {
		if !looksLikeSVG(data) {
			return nil, false, errors.New("invalid svg document")
		}
		return trimPaddedSVGPlate(data), true, nil
	}

	var (
		img image.Image
		err error
	)
	if extLower == ".ico" || looksLikeICO(data) {
		img, err = decodeICOImage(data)
	} else {
		img, _, err = image.Decode(bytes.NewReader(data))
	}
	if err != nil {
		return nil, false, err
	}

	crop := trimTransparentBounds(img, logoAlphaThreshold)
	squared := fitSquareRGBA(img, crop, logoThumbnailSize)

	var out bytes.Buffer
	if err := png.Encode(&out, squared); err != nil {
		return nil, false, err
	}
	return out.Bytes(), false, nil
}

func looksLikeSVG(data []byte) bool {
	head := data
	if len(head) > 1024 {
		head = head[:1024]
	}
	s := strings.ToLower(strings.TrimSpace(string(head)))
	return strings.Contains(s, "<svg")
}

var (
	reSVGOpenTag = regexp.MustCompile(`(?is)<svg\b[^>]*>`)
	reSVGViewBox = regexp.MustCompile(`(?i)\bviewBox\s*=\s*(?:"[^"]*"|'[^']*')`)
)

func parseSVGNum(raw string) (float64, bool) {
	s := strings.TrimSpace(raw)
	s = strings.TrimSuffix(s, "px")
	if s == "" || strings.HasSuffix(s, "%") {
		return 0, false
	}
	v, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
		return 0, false
	}
	return v, true
}

func parseSVGViewBox(raw string) (x, y, w, h float64, ok bool) {
	fields := strings.FieldsFunc(raw, func(r rune) bool {
		return r == ' ' || r == '\t' || r == '\n' || r == '\r' || r == ','
	})
	if len(fields) != 4 {
		return 0, 0, 0, 0, false
	}
	x, ok1 := parseSVGNum(fields[0])
	y, ok2 := parseSVGNum(fields[1])
	w, ok3 := parseSVGNum(fields[2])
	h, ok4 := parseSVGNum(fields[3])
	if !ok1 || !ok2 || !ok3 || !ok4 || w <= 0 || h <= 0 {
		return 0, 0, 0, 0, false
	}
	return x, y, w, h, true
}

func formatSVGNum(v float64) string {
	if math.Abs(v-math.Round(v)) < 1e-3 {
		return strconv.FormatInt(int64(math.Round(v)), 10)
	}
	return strconv.FormatFloat(v, 'f', -1, 64)
}

// trimPaddedSVGPlate tightens the root viewBox of macOS/iOS app-icon SVGs whose
// background plate rect leaves uniform transparent padding around the canvas
// (e.g. an 824x824 rounded plate centered inside a 1024x1024 viewBox), so SVG
// and alpha-trimmed PNG project logos render at the exact same optical size.
func trimPaddedSVGPlate(data []byte) []byte {
	dec := xml.NewDecoder(bytes.NewReader(data))
	var (
		hasVB      bool
		vx, vy     float64
		vw, vh     float64
		depth      int
		skipDepth  int
		foundPlate bool
		px, py     float64
		pw, ph     float64
	)
	for {
		tok, err := dec.Token()
		if err != nil {
			if err == io.EOF {
				break
			}
			return data
		}
		switch t := tok.(type) {
		case xml.StartElement:
			name := strings.ToLower(t.Name.Local)
			if depth == 0 {
				if name != "svg" {
					return data
				}
				for _, a := range t.Attr {
					if strings.EqualFold(a.Name.Local, "viewBox") {
						vx, vy, vw, vh, hasVB = parseSVGViewBox(a.Value)
						break
					}
				}
				if !hasVB {
					return data
				}
				depth = 1
				continue
			}
			depth++
			if skipDepth > 0 {
				continue
			}
			switch name {
			case "defs", "clippath", "mask", "style", "lineargradient", "radialgradient", "filter", "pattern", "symbol", "metadata":
				skipDepth = depth
				continue
			}
			if depth == 2 && name == "rect" && !foundPlate {
				var (
					rx, ry, rw, rh, sw float64
					hasRW, hasRH       bool
					fillNone           bool
					hasTransform       bool
					hasStroke          bool
				)
				for _, a := range t.Attr {
					switch strings.ToLower(a.Name.Local) {
					case "x":
						if v, ok := parseSVGNum(a.Value); ok {
							rx = v
						}
					case "y":
						if v, ok := parseSVGNum(a.Value); ok {
							ry = v
						}
					case "width":
						rw, hasRW = parseSVGNum(a.Value)
					case "height":
						rh, hasRH = parseSVGNum(a.Value)
					case "fill":
						fillNone = strings.EqualFold(strings.TrimSpace(a.Value), "none")
					case "stroke":
						v := strings.TrimSpace(a.Value)
						hasStroke = v != "" && !strings.EqualFold(v, "none")
					case "stroke-width":
						if v, ok := parseSVGNum(a.Value); ok && v > 0 {
							sw = v
						}
					case "transform":
						if strings.TrimSpace(a.Value) != "" {
							hasTransform = true
						}
					}
				}
				if !hasRW || !hasRH || fillNone || hasTransform || rw <= 0 || rh <= 0 {
					continue
				}
				pad := 0.0
				if hasStroke && sw > 0 {
					pad = sw / 2
				}
				tx := max(vx, rx-pad)
				ty := max(vy, ry-pad)
				tr := min(vx+vw, rx+rw+pad)
				tb := min(vy+vh, ry+rh+pad)
				tw, th := tr-tx, tb-ty

				leftGap := tx - vx
				rightGap := (vx + vw) - tr
				topGap := ty - vy
				bottomGap := (vy + vh) - tb

				// Match centered square app-icon plates that leave >=4% padding on every edge.
				if leftGap >= vw*0.04 && rightGap >= vw*0.04 &&
					topGap >= vh*0.04 && bottomGap >= vh*0.04 &&
					tw >= vw*0.55 && tw <= vw*0.95 &&
					th >= vh*0.55 && th <= vh*0.95 &&
					math.Abs(tw-th) <= max(tw, th)*0.05 &&
					math.Abs(leftGap-rightGap) <= vw*0.05 &&
					math.Abs(topGap-bottomGap) <= vh*0.05 {
					px, py, pw, ph = tx, ty, tw, th
					foundPlate = true
				}
			}
		case xml.EndElement:
			if skipDepth == depth {
				skipDepth = 0
			}
			if depth > 0 {
				depth--
			}
		}
	}
	if !foundPlate {
		return data
	}

	loc := reSVGOpenTag.FindIndex(data)
	if loc == nil {
		return data
	}
	openTag := data[loc[0]:loc[1]]
	newVB := fmt.Sprintf(`viewBox="%s %s %s %s"`, formatSVGNum(px), formatSVGNum(py), formatSVGNum(pw), formatSVGNum(ph))
	updatedTag := reSVGViewBox.ReplaceAll(openTag, []byte(newVB))
	if bytes.Equal(updatedTag, openTag) {
		return data
	}
	out := make([]byte, 0, len(data)-len(openTag)+len(updatedTag))
	out = append(out, data[:loc[0]]...)
	out = append(out, updatedTag...)
	out = append(out, data[loc[1]:]...)
	return out
}

func looksLikeICO(data []byte) bool {
	return len(data) >= 6 &&
		binary.LittleEndian.Uint16(data[0:2]) == 0 &&
		binary.LittleEndian.Uint16(data[2:4]) == 1 &&
		binary.LittleEndian.Uint16(data[4:6]) >= 1
}

// trimTransparentBounds returns the tightest bounding box containing pixels
// whose alpha exceeds alphaThreshold. Falls back to the full image bounds if
// all pixels are transparent.
func trimTransparentBounds(img image.Image, alphaThreshold uint8) image.Rectangle {
	b := img.Bounds()
	if b.Empty() {
		return b
	}
	minX, minY := b.Max.X, b.Max.Y
	maxX, maxY := b.Min.X-1, b.Min.Y-1

	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			_, _, _, a := img.At(x, y).RGBA()
			if uint8(a>>8) > alphaThreshold {
				if x < minX {
					minX = x
				}
				if x > maxX {
					maxX = x
				}
				if y < minY {
					minY = y
				}
				if y > maxY {
					maxY = y
				}
			}
		}
	}
	if maxX < minX || maxY < minY {
		return b
	}
	return image.Rect(minX, minY, maxX+1, maxY+1)
}

func fitSquareRGBA(src image.Image, crop image.Rectangle, size int) *image.RGBA {
	if size <= 0 {
		size = logoThumbnailSize
	}
	dst := image.NewRGBA(image.Rect(0, 0, size, size))
	cw, ch := crop.Dx(), crop.Dy()
	if cw <= 0 || ch <= 0 {
		return dst
	}
	var tw, th int
	if cw >= ch {
		tw = size
		th = max(1, int(math.Round(float64(size)*float64(ch)/float64(cw))))
	} else {
		th = size
		tw = max(1, int(math.Round(float64(size)*float64(cw)/float64(ch))))
	}
	ox := (size - tw) / 2
	oy := (size - th) / 2
	target := image.Rect(ox, oy, ox+tw, oy+th)
	xdraw.CatmullRom.Scale(dst, target, src, crop, xdraw.Over, nil)
	return dst
}

// decodeICOImage decodes Windows .ico files in pure Go, picking the highest
// resolution icon entry and supporting both PNG-embedded frames and 24/32-bit DIB BMPs.
func decodeICOImage(data []byte) (image.Image, error) {
	if !looksLikeICO(data) {
		return nil, errors.New("not a valid ICO header")
	}
	count := int(binary.LittleEndian.Uint16(data[4:6]))
	if count <= 0 || len(data) < 6+count*16 {
		return nil, errors.New("truncated ICO directory")
	}

	type icoEntry struct {
		w, h   int
		bpp    int
		offset uint32
		size   uint32
	}
	var best *icoEntry
	for i := 0; i < count; i++ {
		off := 6 + i*16
		w := int(data[off])
		if w == 0 {
			w = 256
		}
		h := int(data[off+1])
		if h == 0 {
			h = 256
		}
		bpp := int(binary.LittleEndian.Uint16(data[off+6 : off+8]))
		size := binary.LittleEndian.Uint32(data[off+8 : off+12])
		imgOff := binary.LittleEndian.Uint32(data[off+12 : off+16])
		if size == 0 || uint64(imgOff)+uint64(size) > uint64(len(data)) {
			continue
		}
		cand := &icoEntry{w: w, h: h, bpp: bpp, offset: imgOff, size: size}
		if best == nil ||
			cand.w*cand.h > best.w*best.h ||
			(cand.w*cand.h == best.w*best.h && cand.bpp > best.bpp) {
			best = cand
		}
	}
	if best == nil {
		return nil, errors.New("ICO has no valid image entries")
	}

	payload := data[best.offset : best.offset+best.size]
	pngMagic := []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}
	if len(payload) >= len(pngMagic) && bytes.Equal(payload[:len(pngMagic)], pngMagic) {
		return png.Decode(bytes.NewReader(payload))
	}
	return decodeICODIB(payload)
}

func decodeICODIB(payload []byte) (image.Image, error) {
	if len(payload) < 40 {
		return nil, errors.New("truncated ICO DIB header")
	}
	headerSize := int(binary.LittleEndian.Uint32(payload[0:4]))
	if headerSize < 40 || headerSize > len(payload) {
		return nil, errors.New("invalid ICO DIB header size")
	}
	w := int(int32(binary.LittleEndian.Uint32(payload[4:8])))
	rawH := int(int32(binary.LittleEndian.Uint32(payload[8:12])))
	bpp := int(binary.LittleEndian.Uint16(payload[14:16]))
	compression := binary.LittleEndian.Uint32(payload[16:20])
	if compression != 0 {
		return nil, fmt.Errorf("unsupported ICO DIB compression: %d", compression)
	}
	topDown := rawH < 0
	if rawH < 0 {
		rawH = -rawH
	}
	h := rawH / 2
	if w <= 0 || h <= 0 || w > 1024 || h > 1024 {
		return nil, fmt.Errorf("invalid ICO DIB dimensions: %dx%d", w, h)
	}
	if bpp != 32 && bpp != 24 {
		return nil, fmt.Errorf("unsupported ICO DIB bit depth: %d", bpp)
	}

	xorStride := ((w*bpp + 31) / 32) * 4
	xorBytes := xorStride * h
	if headerSize+xorBytes > len(payload) {
		return nil, errors.New("truncated ICO DIB pixel data")
	}
	xorData := payload[headerSize : headerSize+xorBytes]

	andStride := ((w + 31) / 32) * 4
	var andData []byte
	if headerSize+xorBytes+andStride*h <= len(payload) {
		andData = payload[headerSize+xorBytes : headerSize+xorBytes+andStride*h]
	}

	out := image.NewNRGBA(image.Rect(0, 0, w, h))
	hasAnyAlpha := false
	for row := 0; row < h; row++ {
		dstY := h - 1 - row
		if topDown {
			dstY = row
		}
		rowOff := row * xorStride
		for x := 0; x < w; x++ {
			var b, g, r, a uint8
			if bpp == 32 {
				p := rowOff + x*4
				b, g, r, a = xorData[p], xorData[p+1], xorData[p+2], xorData[p+3]
				if a != 0 {
					hasAnyAlpha = true
				}
			} else {
				p := rowOff + x*3
				b, g, r, a = xorData[p], xorData[p+1], xorData[p+2], 255
			}
			out.SetNRGBA(x, dstY, color.NRGBA{R: r, G: g, B: b, A: a})
		}
	}

	// Apply 1-bit AND mask for 24-bit icons or legacy 32-bit icons with zeroed alpha.
	if bpp == 24 || !hasAnyAlpha {
		for row := 0; row < h; row++ {
			dstY := h - 1 - row
			if topDown {
				dstY = row
			}
			for x := 0; x < w; x++ {
				c := out.NRGBAAt(x, dstY)
				if len(andData) > 0 {
					maskByte := andData[row*andStride+x/8]
					transparent := (maskByte & (0x80 >> uint(x%8))) != 0
					if transparent {
						c.A = 0
					} else {
						c.A = 255
					}
				} else {
					c.A = 255
				}
				out.SetNRGBA(x, dstY, c)
			}
		}
	}
	return out, nil
}

func readLocalLogoImage(path string, previousMod time.Time, previousSize int64) imageResult {
	mod, size, err := statLocalImageFile(path)
	if err != nil {
		return imageResult{err: err, modTime: mod, size: size}
	}
	if mod.Equal(previousMod) && size == previousSize {
		return imageResult{unchanged: true}
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return imageResult{err: err, modTime: mod, size: size}
	}
	trimmed, _, err := DecodeAndTrimLogoBytes(data, filepath.Ext(path))
	if err != nil {
		return imageResult{err: err, modTime: mod, size: size}
	}
	result := decodeImage(trimmed, logoThumbnailSize)
	result.modTime, result.size = mod, size
	return result
}

// discoverRepoLogo returns the cached auto-discovered logo path for repoRoot.
// In live UI runs (a.Win != nil), discovery runs asynchronously off the UI thread
// and triggers a sidebar repaint when complete.
func (a *App) discoverRepoLogo(repoRoot string) (string, bool) {
	if repoRoot == "" {
		return "", false
	}
	if a.repoLogoCache == nil {
		a.repoLogoCache = make(map[string]*repoLogoCacheEntry)
	}
	entry := a.repoLogoCache[repoRoot]
	if entry == nil {
		entry = &repoLogoCacheEntry{}
		a.repoLogoCache[repoRoot] = entry
	}
	entry.mu.Lock()
	now := time.Now()
	due := a.Win == nil || !entry.done || now.Sub(entry.lastChecked) >= logoDiscoveryTTL
	if entry.loading || !due {
		p, pending := entry.path, !entry.done
		entry.mu.Unlock()
		return p, pending
	}
	entry.loading = true
	entry.lastChecked = now
	entry.mu.Unlock()

	apply := func(found string) {
		entry.mu.Lock()
		changed := !entry.done || entry.path != found
		entry.path = found
		entry.done = true
		entry.loading = false
		entry.mu.Unlock()
		if a.Win != nil && changed {
			a.markSidebar()
		}
	}

	if win := a.Win; win != nil {
		go func() {
			found, _ := DiscoverProjectLogo(repoRoot)
			win.Update(func() { apply(found) })
		}()
		return "", true
	}

	found, _ := DiscoverProjectLogo(repoRoot)
	apply(found)
	return found, false
}
