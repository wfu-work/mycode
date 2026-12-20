// Package capture streams one explicitly selected macOS window as Annex B H.264.
// It never falls back to another capture source.
package capture

import (
	"context"
	"errors"
	"time"
)

const (
	Width   = 1920
	Height  = 1080
	FPS     = 30
	BitRate = 5_000_000
)

var (
	ErrUnsupported = errors.New("requires macOS 14.4 or later")
	ErrPermission  = errors.New("screen recording permission required")
	ErrCovered     = errors.New("another window covers the selected point")
	ErrAppAccess   = errors.New("accessibility access denied for the target application")
	ErrFocus       = errors.New("bring the selected window to the front")
	ErrChanged     = errors.New("window or target changed")
	ErrControl     = errors.New("unsupported or disabled control")
	ErrTarget      = errors.New("selected window is not available")
	ErrSuspended   = errors.New("capture suspended, check the display and selected window")
	ErrNoFrames    = errors.New("no decodable video frame received")
)

type Window struct {
	Bundle  string `json:"-"`
	Display uint32 `json:"display_id,omitempty"`
	ID      uint32 `json:"window_id"`
	PID     int32  `json:"pid"`
	App     string `json:"app,omitempty"`
	Title   string `json:"title,omitempty"`
}

func (w Window) valid() bool {
	if w.Display != 0 {
		return w.ID == 0 && w.PID == 0
	}
	return w.ID != 0 && w.PID > 0
}

// Sample owns its bytes. The receiver may keep them after the callback returns.
type Sample struct {
	AnnexB   []byte
	IDR      bool
	Captured time.Time
}

type Stats struct {
	Width        int   `json:"width"`
	Height       int   `json:"height"`
	Frames       int   `json:"frames"`
	Keyframes    int   `json:"keyframes"`
	Dropped      int   `json:"dropped"`
	Bytes        int64 `json:"bytes"`
	FirstFrameMS int64 `json:"first_frame_ms"`
	ElapsedMS    int64 `json:"elapsed_ms"`
}

// Run starts only after re-resolving both the process and the window number.
// A nil sink discards encoded data after validation. A slow sink cannot block
// ScreenCaptureKit: the session fails instead of queueing dependent frames.
func Run(ctx context.Context, target Window, duration time.Duration, sink func(Sample) error) (Stats, error) {
	if !target.valid() {
		return Stats{}, ErrTarget
	}
	if duration < time.Second || duration > 30*time.Second {
		return Stats{}, errors.New("duration must be between 1s and 30s")
	}
	if err := ctx.Err(); err != nil {
		return Stats{}, err
	}
	return run(ctx, target, duration, sink, StreamOptions{})
}

// Rate describes encoder targets, not measured throughput or display FPS.
type Rate struct {
	Kbps   int `json:"target_kbps,omitempty"`
	FPS    int `json:"fps_limit,omitempty"`
	Height int `json:"-"`
}

func Profile(small bool, level int) Rate {
	if small {
		return [...]Rate{{3000, FPS, 720}, {1600, 15, 540}, {750, 10, 360}}[level]
	}
	return [...]Rate{{BitRate / 1000, FPS, 1080}, {2400, 15, 720}, {1000, 10, 540}}[level]
}

func (r Rate) Width() int { return r.Height * 16 / 9 }

// Stream uses a short-lived authorization context owned by the session.
// Only a live connection may extend it. A cancelled session cannot restart.
type StreamOptions struct {
	HD720    bool
	Keyframe <-chan struct{}
	Rates    <-chan Rate
	Applied  func(Rate)
}

func Stream(ctx context.Context, w Window, opts StreamOptions, sink func(Sample) error) error {
	if !w.valid() || sink == nil {
		return ErrTarget
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	_, err := run(ctx, w, 0, sink, opts)
	return err
}
