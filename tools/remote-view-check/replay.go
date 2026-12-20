package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"time"

	rtc "github.com/pion/webrtc/v4"
	"github.com/pion/webrtc/v4/pkg/media"

	"mycode-plugin-remote-view/internal/capture"
)

// Raw Annex B does not store original capture times. Repacketize each access
// unit at a fixed rate for transport checks only, never as a latency benchmark.
func play(ctx context.Context, track *rtc.TrackLocalStaticSample, path string) (int, error) {
	f, err := os.Open(path)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	const maxClip = 32 << 20
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > maxClip {
		return 0, errors.New("expected a nonempty regular file up to 32 MiB")
	}
	clip, err := io.ReadAll(io.LimitReader(f, maxClip))
	if err != nil {
		return 0, err
	}
	cmd := exec.CommandContext(ctx, "ffprobe", "-v", "error", "-f", "h264", "-show_entries", "packet=size", "-of", "csv=p=0", "pipe:0")
	cmd.Stdin = bytes.NewReader(clip)
	sizes, err := cmd.Output()
	if err != nil {
		return 0, fmt.Errorf("ffprobe: %w", err)
	}
	r := bytes.NewReader(sizes)
	start := time.Now()
	const interval = time.Second / capture.FPS
	for i := 0; ; i++ {
		var n int
		if _, err := fmt.Fscan(r, &n); err != nil {
			if errors.Is(err, io.EOF) && len(clip) == 0 {
				return i, nil
			}
			return i, fmt.Errorf("invalid packet size list: %w", err)
		}
		if n <= 0 || n > len(clip) || n > 8<<20 || i >= 300 {
			return i, errors.New("invalid frame or clip exceeds 300 frames")
		}
		select {
		case <-ctx.Done():
			return i, ctx.Err()
		case <-time.After(time.Until(start.Add(time.Duration(i) * interval))):
		}
		if err := track.WriteSample(media.Sample{Data: clip[:n], Duration: interval}); err != nil {
			return i, err
		}
		clip = clip[n:]
	}
}
