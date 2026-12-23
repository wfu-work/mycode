package mycodeui

import (
	"bytes"
	"crypto/sha256"
	"image"
	"os"
	"strings"
	"sync"
	"time"
	"weak"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

const (
	imagePreviewSide     = 1280
	imageCacheBytes      = 32 << 20
	imageCacheEntries    = 256
	imageDecodeMaxWorker = 4
)

// imageDecodeSem bounds concurrent off-thread image reads and decodes so rapid
// scrolling or large galleries never spawn unbounded goroutines.
var imageDecodeSem = make(chan struct{}, imageDecodeMaxWorker)

type imageResult struct {
	original  []byte // encoded original for the open viewer and budgeted remote previews
	src       ui.ImageSource
	w, h      float32 // original dimensions, including JPEG orientation
	err       error
	modTime   time.Time
	size      int64
	unchanged bool
	cost      int64
}

type cachedImage struct {
	mu sync.Mutex
	imageResult
	done, loading bool
	lastChecked   time.Time
	usedInSidebar bool
	lastUsed      uint64
	previewRev    *ui.Signal[int] // lazily tracked by mounted image/avatar views
	evicted       weak.Pointer[ui.Bitmap]
	evictedSVG    weak.Pointer[ui.SVG]
}

func (e *cachedImage) isEvicted() bool {
	return e.evicted != (weak.Pointer[ui.Bitmap]{}) || e.evictedSVG != (weak.Pointer[ui.SVG]{})
}

// Cache membership and recency are owned by the UI thread. Workers only
// produce imageResults, so a late completion cannot replace a newer entry.
type imageCache struct {
	entries map[string]*cachedImage
	clock   uint64
	bytes   int64
}

func imageCacheKey(target string) string {
	if len(target) <= 1024 {
		return target
	}
	// Data URIs can be larger than the previews they produce.
	sum := sha256.Sum256([]byte(target))
	return string(sum[:])
}

func (c *imageCache) Load(target string) (any, bool) {
	entry := c.entries[imageCacheKey(target)]
	if entry == nil || entry.isEvicted() {
		return nil, false
	}
	return entry, true
}

func (c *imageCache) get(key string) *cachedImage {
	if c.entries == nil {
		c.entries = make(map[string]*cachedImage)
	}
	entry := c.entries[key]
	if entry == nil {
		entry = &cachedImage{}
		c.entries[strings.Clone(key)] = entry
	} else if entry.evicted != (weak.Pointer[ui.Bitmap]{}) {
		// A mounted gallery may exceed the budget. Reuse pixels still held by
		// its widgets so that each completion doesn't trigger another decode.
		if bitmap := entry.evicted.Value(); bitmap != nil {
			entry.src = bitmap
			c.bytes += entry.cost
		} else {
			entry.done = false
			entry.cost = 0
		}
		entry.evicted = weak.Pointer[ui.Bitmap]{}
	} else if entry.evictedSVG != (weak.Pointer[ui.SVG]{}) {
		if svg := entry.evictedSVG.Value(); svg != nil {
			entry.src = svg
			c.bytes += entry.cost
		} else {
			entry.done = false
			entry.cost = 0
		}
		entry.evictedSVG = weak.Pointer[ui.SVG]{}
	}
	c.clock++
	entry.lastUsed = c.clock
	c.trim(entry)
	return entry
}

func (c *imageCache) replace(entry *cachedImage, result imageResult) {
	hadPixels := entry.src != nil
	prevErr := entry.err
	if hadPixels {
		c.bytes -= entry.cost
	}
	entry.evicted = weak.Pointer[ui.Bitmap]{}
	entry.evictedSVG = weak.Pointer[ui.SVG]{}
	entry.imageResult = result
	c.bytes += result.cost
	c.trim(entry)
	// Mounted image tiles, galleries, rows, and avatars subscribe to
	// entry.previewRev so completions update only the affected view instead of
	// triggering a full chat rebuild.
	if hadPixels || result.src != nil || (prevErr == nil) != (result.err == nil) {
		bumpSig(entry.previewRev)
	}
}

func (c *imageCache) trim(keep *cachedImage) {
	for len(c.entries) > imageCacheEntries || c.bytes > imageCacheBytes {
		overCount := len(c.entries) > imageCacheEntries
		var (
			oldest       *cachedImage
			key          string
			oldestRank   int // lower rank is preferred for eviction
		)
		for k, candidate := range c.entries {
			if candidate == nil || candidate == keep || candidate.loading {
				continue
			}
			if !overCount && (candidate.src == nil || candidate.cost == 0) {
				continue
			}
			// Under byte-budget pressure, prefer evicting large non-sidebar
			// bitmaps before touching small vector SVGs or sidebar repo logos.
			rank := 0
			if !overCount {
				_, isBitmap := candidate.src.(*ui.Bitmap)
				switch {
				case isBitmap && !candidate.usedInSidebar:
					rank = 0
				case isBitmap && candidate.usedInSidebar:
					rank = 1
				case !candidate.usedInSidebar:
					rank = 2
				default:
					rank = 3
				}
			} else if candidate.usedInSidebar {
				rank = 1
			}
			if oldest == nil || rank < oldestRank || (rank == oldestRank && candidate.lastUsed < oldest.lastUsed) {
				oldest, key, oldestRank = candidate, k, rank
			}
		}
		if oldest == nil {
			break
		}
		if oldest.src != nil {
			c.bytes -= oldest.cost
		}
		if bitmap, ok := oldest.src.(*ui.Bitmap); ok && !overCount {
			oldest.evicted = weak.Make(bitmap)
			oldest.src = nil
			oldest.cost -= int64(len(oldest.original))
			oldest.original = nil
		} else if svg, ok := oldest.src.(*ui.SVG); ok && !overCount {
			oldest.evictedSVG = weak.Make(svg)
			oldest.src = nil
			oldest.original = nil
		} else {
			delete(c.entries, key)
		}
	}
}

func decodeImage(data []byte, maxSide int) imageResult {
	if maxSide > 0 {
		if cfg, _, err := image.DecodeConfig(bytes.NewReader(data)); err == nil {
			bitmap, err := ui.DecodeBitmapScaled(data, maxSide)
			if err != nil {
				return imageResult{err: err}
			}
			w, h := bitmap.Size()
			// MyGo rotates JPEGs from EXIF after DecodeConfig reads the header.
			if (w > h && cfg.Width < cfg.Height) || (h > w && cfg.Height < cfg.Width) {
				cfg.Width, cfg.Height = cfg.Height, cfg.Width
			}
			return imageResult{src: bitmap, w: float32(cfg.Width), h: float32(cfg.Height), cost: int64(w*h) * 4}
		}
	}
	// SVGs stay vector images. The lightbox also uses this full-size path.
	src, err := ui.DecodeImage(data)
	w, h := ui.ImageSize(src)
	// Vector dimensions do not describe an allocated pixel buffer. Charge
	// the source length as an estimate of the retained drawing commands.
	var cost int64
	if src != nil {
		cost = int64(len(data))
	}
	return imageResult{src: src, w: w, h: h, err: err, cost: cost}
}

func readLocalImage(path string, maxSide int, previousMod time.Time, previousSize int64) imageResult {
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
	result := decodeImage(data, maxSide)
	if maxSide == 0 && result.err == nil {
		result.original = data
	}
	result.modTime, result.size = mod, size
	return result
}

func (a *App) invalidateLocalImageChecks() {
	for _, entry := range a.imageCache.entries {
		entry.lastChecked = time.Time{}
	}
	if a.lightboxImage != nil && !isRemoteOrDataImageURL(a.LightboxImagePath) {
		a.lightboxImage.lastChecked = time.Time{}
	}
	a.localImagesDirty = true
}

func (a *App) loadCachedImage(path string) *cachedImage {
	return a.loadLocalImage(path, false)
}

func (a *App) loadLocalImage(path string, inSidebar bool) *cachedImage {
	return a.loadImage(path, &a.imageCache, false, inSidebar)
}

func (a *App) loadLocalLogo(path string) *cachedImage {
	return a.loadImageWithReader("logo:"+path, &a.imageCache, false, true, func(prevMod time.Time, prevSize int64) imageResult {
		return readLocalLogoImage(path, prevMod, prevSize)
	})
}

func (a *App) loadCachedRemoteImage(rawURL string) *cachedImage {
	return a.loadRemoteImage(rawURL, false)
}

func (a *App) loadRemoteImage(rawURL string, inSidebar bool) *cachedImage {
	return a.loadImage(rawURL, &a.remoteImageCache, true, inSidebar)
}

// During edits the original is the first undo step. Do not replace it with
// another version of the file if an external program saves in the meantime.
func (a *App) editingImage() bool {
	v := a.viewer
	return v != nil && (v.busy || v.pixels != nil || len(v.redo) > 0)
}

func (a *App) loadLightboxImage(target string, remote bool) *cachedImage {
	if a.lightboxImage != nil && a.editingImage() {
		return a.lightboxImage
	}
	if remote && a.lightboxImage == nil {
		// Reuse the bytes the user actually saw, even for scaled previews.
		preview := a.remoteImageCache.entries[imageCacheKey(target)]
		if preview != nil && preview.src != nil && preview.original != nil {
			if w, h := ui.ImageSize(preview.src); w == preview.w && h == preview.h {
				a.lightboxImage = &cachedImage{imageResult: preview.imageResult, done: true}
			} else {
				data := preview.original
				return a.loadImageWithReader(target, nil, true, false, func(time.Time, int64) imageResult {
					result := decodeImage(data, 0)
					result.original = data
					return result
				})
			}
		}
	}
	return a.loadImage(target, nil, remote, false)
}

// A nil cache confines the original to the currently open lightbox.
func (a *App) loadImage(target string, cache *imageCache, remote, inSidebar bool) *cachedImage {
	maxSide := imagePreviewSide
	if cache == nil {
		maxSide = 0
	}
	return a.loadImageWithReader(target, cache, remote, inSidebar, func(previousMod time.Time, previousSize int64) imageResult {
		if !remote {
			return readLocalImage(target, maxSide, previousMod, previousSize)
		}
		data, err := a.readRemoteImage(target)
		if err != nil {
			return imageResult{err: err}
		}
		result := decodeImage(data, maxSide)
		if result.err == nil {
			result.original = data
			if _, raster := result.src.(*ui.Bitmap); raster {
				result.cost += int64(len(data))
			}
		}
		return result
	})
}

func (a *App) loadImageWithReader(target string, cache *imageCache, remote, inSidebar bool, reader func(previousMod time.Time, previousSize int64) imageResult) *cachedImage {
	var entry *cachedImage
	var key string
	if cache != nil {
		key = imageCacheKey(target)
		entry = cache.get(key)
	} else {
		if a.lightboxImage == nil {
			a.lightboxImage = &cachedImage{}
		}
		entry = a.lightboxImage
	}
	entry.usedInSidebar = entry.usedInSidebar || inSidebar
	now := time.Now()
	due := !remote && (a.Win == nil || now.Sub(entry.lastChecked) >= imageStatInterval)
	retry := remote && inSidebar && entry.err != nil && now.Sub(entry.lastChecked) >= avatarRetryInterval
	if entry.loading || (entry.done && !due && !retry) {
		return entry
	}
	entry.loading, entry.lastChecked = true, now
	var previousMod time.Time
	var previousSize int64
	if entry.src != nil {
		previousMod, previousSize = entry.modTime, entry.size
	}
	load := func() imageResult {
		return reader(previousMod, previousSize)
	}
	apply := func(result imageResult) {
		if cache == nil && a.lightboxImage != entry || cache != nil && cache.entries[key] != entry {
			return
		}
		entry.loading = false
		if result.unchanged {
			return
		}
		wasDone := entry.done
		hadSrc := entry.src != nil
		changed := !wasDone || entry.err == nil || result.err == nil
		entry.done = true
		if cache == nil {
			if entry.src != nil && a.editingImage() {
				return
			}
			entry.imageResult = result
		} else {
			cache.replace(entry, result)
			if !wasDone && entry.src == nil {
				bumpSig(entry.previewRev)
			}
		}
		if a.Win == nil || !changed {
			return
		}
		if cache == nil {
			a.markOverlays()
			return
		}
		if entry.usedInSidebar && (hadSrc != (entry.src != nil) || entry.src != nil) {
			a.markSidebar()
		}
		if !remote && a.LightboxImagePath == target {
			// The active original has its own lifetime, but a file rewrite
			// invalidates both the preview and the lightbox.
			if a.lightboxImage != nil {
				a.lightboxImage.lastChecked = time.Time{}
			}
			a.markOverlays()
		}
	}
	if win := a.Win; win != nil {
		go func() {
			imageDecodeSem <- struct{}{}
			result := load()
			<-imageDecodeSem
			a.postImageApply(win, func() { apply(result) })
		}()
	} else {
		apply(load())
	}
	return entry
}

// postImageApply coalesces concurrent image decode completions into a single
// main-thread Win.Update flush so bursts of loads never starve rendering or
// node recycling.
func (a *App) postImageApply(win *mygo.Window, fn func()) {
	a.imagePendingMu.Lock()
	a.imagePending = append(a.imagePending, fn)
	needPost := !a.imageFlushQueued
	if needPost {
		a.imageFlushQueued = true
	}
	a.imagePendingMu.Unlock()
	if !needPost {
		return
	}
	win.Update(func() {
		a.imagePendingMu.Lock()
		batch := a.imagePending
		a.imagePending = nil
		a.imageFlushQueued = false
		a.imagePendingMu.Unlock()
		for _, applyFn := range batch {
			applyFn()
		}
	})
}
