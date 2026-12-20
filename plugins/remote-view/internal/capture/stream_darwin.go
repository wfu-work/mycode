package capture

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ebitengine/purego/objc"
)

// Only opaque ObjC IDs cross the callbacks. Entries exist until the output
// is detached, including the interval while a start is being cancelled.
var sessions sync.Map

type session struct {
	mu        sync.Mutex
	encoder   ref
	rate      Rate
	keyframe  <-chan struct{}
	external  bool
	start     time.Time
	frames    chan Sample
	errors    chan error
	dropped   atomic.Int64
	suspended atomic.Bool
}

func (s *session) fail(err error) {
	select {
	case s.errors <- err:
	default:
	}
}

func streamError(self objc.ID, _ objc.SEL, _ objc.ID, e objc.ID) {
	if v, ok := sessions.Load(self); ok {
		v.(*session).fail(fmt.Errorf("SCStream stopped (code %d)", int64(e.Send(sel("code")))))
	}
}

func receiveScreen(self objc.ID, _ objc.SEL, _ objc.ID, sample ref, kind int64) {
	v, ok := sessions.Load(self)
	if !ok || sample == 0 || kind != 0 {
		return
	}
	s := v.(*session)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.encoder == 0 {
		return
	}
	items := mac.attachments(sample, false)
	if items == 0 || items.Send(sel("count")) == 0 {
		return
	}
	status := items.Send(sel("objectAtIndex:"), 0).Send(sel("objectForKey:"), mac.frameStatus)
	if status == 0 {
		return
	}

	switch status.Send(sel("integerValue")) {
	case 0, 4: // complete, started
		if pixel := mac.pixelBuffer(sample); pixel != 0 {
			s.suspended.Store(false)
			// Never enqueue stale raw frames during resize or network backpressure.
			// Already encoded dependent frames stay in order.
			if int(mac.height(pixel)) != s.rate.Height || int(mac.width(pixel)) != s.rate.Width() || len(s.frames) >= 2 {
				s.dropped.Add(1)
				return
			}
			s.submit(pixel, time.Now())
		}
	case 1: // unchanged
	case 3: // A brief suspension is common during the window opening animation.
		s.suspended.Store(true)
		if time.Since(s.start) > time.Second {
			s.fail(ErrSuspended)
		}
	default:
		s.fail(fmt.Errorf("%w (SCFrameStatus %d)", ErrTarget, status.Send(sel("integerValue"))))
	}
}

func changeCapture(ctx context.Context, stream objc.ID, method string) error {
	result := make(chan error, 1)
	cb := objc.NewBlock(func(_ objc.Block, e objc.ID) {
		if e == 0 {
			result <- nil
		} else {
			result <- fmt.Errorf("%s (code %d)", method, int64(e.Send(sel("code"))))
		}
	})
	defer cb.Release()
	stream.Send(sel(method), cb)
	select {
	case err := <-result:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

func configuration(width, height, fps int) objc.ID {
	cfg := objc.ID(objc.GetClass("SCStreamConfiguration")).Send(sel("new"))

	cfg.Send(sel("setWidth:"), width)
	cfg.Send(sel("setHeight:"), height)
	cfg.Send(sel("setQueueDepth:"), 3)
	cfg.Send(sel("setMinimumFrameInterval:"), cmTime{Value: 1, Scale: int32(fps), Flags: 1})
	cfg.Send(sel("setPixelFormat:"), uint32(0x34323076)) // NV12, video range
	cfg.Send(sel("setPreservesAspectRatio:"), true)
	cfg.Send(sel("setScalesToFit:"), true)
	cfg.Send(sel("setIgnoreShadowsSingleWindow:"), true)
	cfg.Send(sel("setShowsCursor:"), false)
	cfg.Send(sel("setCapturesAudio:"), false)
	return cfg
}

func newStream(filter, observer objc.ID, width, height int) (objc.ID, error) {
	cfg := configuration(width, height, FPS)
	defer cfg.Send(sel("release"))
	stream := objc.ID(objc.GetClass("SCStream")).Send(sel("alloc")).Send(sel("initWithFilter:configuration:delegate:"), filter, cfg, observer)
	if stream == 0 {
		return 0, errors.New("cannot create SCStream")
	}
	var e objc.ID
	if !objc.Send[bool](stream, sel("addStreamOutput:type:sampleHandlerQueue:error:"), observer, 0, 0, &e) {
		stream.Send(sel("release"))
		return 0, fmt.Errorf("SCStream add output (code %d)", int64(e.Send(sel("code"))))
	}
	return stream, nil
}

func run(ctx context.Context, target Window, duration time.Duration, sink func(Sample) error, opts StreamOptions) (Stats, error) {
	stats := Stats{Width: Width, Height: Height}
	if opts.HD720 {
		stats.Width, stats.Height = 1280, 720
	}
	if err := load(); err != nil {
		return stats, err
	}
	defer pool()()
	s := &session{external: int(target.PID) != os.Getpid(), keyframe: opts.Keyframe, start: time.Now(), frames: make(chan Sample, 6), errors: make(chan error, 1)}
	filter, err := filterFor(ctx, target)
	if err != nil {
		return stats, err
	}
	defer filter.Send(sel("release"))
	s.rate = Profile(opts.HD720, 0)
	enc, err := createEncoder(stats.Width, stats.Height, s.rate)
	if err != nil {
		return stats, err
	}
	s.encoder = enc
	// The active encoder may be replaced at a resolution boundary.
	defer func() { mac.invalidate(enc); mac.release(enc) }()
	observer := objc.ID(mac.observer).Send(sel("new"))
	defer observer.Send(sel("release"))
	stream, err := newStream(filter, observer, stats.Width, stats.Height)
	if err != nil {
		return stats, err
	}
	defer stream.Send(sel("release"))
	sessions.Store(observer, s)
	defer sessions.Delete(observer)
	start, cancel := context.WithTimeout(ctx, 5*time.Second)
	err = changeCapture(start, stream, "startCaptureWithCompletionHandler:")
	cancel()
	if err == nil {
		if opts.Applied != nil {
			opts.Applied(s.rate)
		}
		err = s.collect(ctx, duration, &stats, sink, stream, opts)
	}
	// Fence the output callback before invalidating the session. Even a late
	// frame queued by ScreenCaptureKit cannot call a released encoder.
	s.mu.Lock()
	enc = s.encoder
	s.encoder = 0
	s.mu.Unlock()
	stop, done := context.WithTimeout(context.Background(), 2*time.Second)
	stopErr := changeCapture(stop, stream, "stopCaptureWithCompletionHandler:")
	done()
	stream.Send(sel("removeStreamOutput:type:error:"), observer, 0, 0)
	drainErr := osStatus("VTCompressionSessionCompleteFrames", mac.finish(enc, cmTime{}))
	stats.Dropped = int(s.dropped.Load())
	if err != nil {
		return stats, err
	}
	if stopErr != nil || drainErr != nil {
		return stats, errors.Join(stopErr, drainErr)
	}
	// CompleteFrames guarantees no further output for submitted frames.
	close(s.frames)
	for frame := range s.frames {
		if err := s.deliver(ctx, frame, &stats, sink); err != nil {
			return stats, err
		}
	}
	select {
	case err := <-s.errors:
		return stats, err
	default:
	}
	stats.ElapsedMS = time.Since(s.start).Milliseconds()
	if s.suspended.Load() {
		return stats, ErrSuspended
	}
	if stats.Keyframes == 0 {
		return stats, ErrNoFrames
	}
	return stats, nil
}

func (s *session) collect(ctx context.Context, d time.Duration, stats *Stats, sink func(Sample) error, stream objc.ID, opts StreamOptions) error {
	// Reconfigure the source instead of dropping already encoded dependent
	// frames. Continue draining VideoToolbox while the update is in flight.
	var pending <-chan error
	var next Rate
	requests := opts.Rates
	var deadline <-chan time.Time
	if d > 0 {
		timer := time.NewTimer(d)
		defer timer.Stop()
		deadline = timer.C
	}
	guard := time.NewTicker(time.Second)
	defer guard.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case rate, ok := <-requests:
			if !ok {
				requests = nil
				continue
			}
			if rate == s.rate {
				continue
			}
			next = rate
			requests = nil
			pending = updateInterval(stream, rate.Width(), rate.Height, rate.FPS)
		case err := <-pending:
			if err != nil {
				return err
			}
			pending = nil
			requests = opts.Rates
			if err = s.changeProfile(next); err != nil {
				return err
			}
			stats.Width, stats.Height = next.Width(), next.Height
			if opts.Applied != nil {
				opts.Applied(next)
			}
		case <-guard.C:
			if stats.Frames == 0 && time.Since(s.start) > 4*time.Second {
				if s.suspended.Load() {
					return ErrSuspended
				}
				return ErrNoFrames
			}
			if s.suspended.Load() && time.Since(s.start) > time.Second {
				return ErrSuspended
			}
			if s.external && (!mac.preflight() || !Unlocked()) {
				return ErrPermission
			}
		case <-deadline:
			return nil
		case e := <-s.errors:
			return e
		case f := <-s.frames:
			if err := s.deliver(ctx, f, stats, sink); err != nil {
				return err
			}
		}
	}
}

func (s *session) deliver(ctx context.Context, f Sample, stats *Stats, sink func(Sample) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if stats.Frames == 0 {
		if !f.IDR {
			return ErrNoFrames
		}
		stats.FirstFrameMS = time.Since(s.start).Milliseconds()
	}
	if sink != nil {
		if err := sink(f); err != nil {
			return err
		}
	}
	stats.Frames++
	if f.IDR {
		stats.Keyframes++
	}
	stats.Bytes += int64(len(f.AnnexB))
	return nil
}

// Keep only the result channel in the native completion block. It can be
// called after cancellation and never references a released encoder.
func updateInterval(stream objc.ID, width, height, fps int) <-chan error {
	cfg := configuration(width, height, fps)
	defer cfg.Send(sel("release"))
	done := make(chan error, 1)
	cb := objc.NewBlock(func(_ objc.Block, e objc.ID) {
		if e != 0 {
			done <- errors.New("screen capture rate update failed")
			return
		}
		done <- nil
	})
	defer cb.Release()
	stream.Send(sel("updateConfiguration:completionHandler:"), cfg, cb)
	return done
}

// Only collect changes encoders. Drain the old callbacks before admitting
// the new encoder's opening IDR and parameter sets on the same RTP track.
func (s *session) changeProfile(next Rate) error {
	if next.Height == s.rate.Height {
		s.mu.Lock()
		defer s.mu.Unlock()
		if err := setRate(s.encoder, next); err != nil {
			return err
		}
		s.rate = next
		return nil
	}
	replacement, err := createEncoder(next.Width(), next.Height, next)
	if err != nil {
		return err
	}
	s.mu.Lock()
	old := s.encoder
	err = osStatus("drain before resize", mac.finish(old, cmTime{}))
	s.encoder, s.rate = replacement, next
	s.mu.Unlock()
	mac.invalidate(old)
	mac.release(old)
	return err
}
