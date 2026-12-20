// Command windowcheck is an opt-in, local graphical integration check.
// It captures only this process's own changing counter, without a display fallback.
package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"time"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	rtc "github.com/pion/webrtc/v4"
	"github.com/pion/webrtc/v4/pkg/media"

	"mycode-plugin-remote-view/internal/capture"
)

var capturePair = flag.Bool("capture-pair", false, "verify a cold sidecar can capture a new child window without input")
var mousePair = flag.Bool("mouse-pair", false, "verify a window-relative mouse click on a new child fixture")
var pairedCheck = flag.Bool("control-pair", false, "press only a test checkbox in a separate child process with existing permissions")
var control = flag.Bool("control", false, "snapshot the local fixture and press only its test checkbox if already authorized")
var relay = flag.Bool("relay", false, "force both peers through a private loopback TURN server with -viewer")
var auto = flag.Bool("auto", false, "offer direct and local TURN paths together with -viewer")
var adapt = flag.Bool("adaptive", false, "send synthetic RTCP loss and recovery reports with -viewer")
var viewer = flag.Bool("viewer", false, "exercise the production receive-only negotiation with the test window")
var replay = flag.String("replay", "", "replay a short local Annex B clip instead of opening a window (needs ffprobe)")
var output = flag.String("out", "", "optional new file for received H.264")

func main() {
	flag.Parse()
	pair := *mousePair || *pairedCheck || *capturePair
	if *mousePair && *pairedCheck || *capturePair && (*mousePair || *pairedCheck) || pair && (*viewer || *control || *replay != "" || *output != "") {
		log.Fatal("choose one isolated fixture check")
	}
	if *auto && *relay {
		log.Fatal("choose -auto or -relay")
	}
	if (*relay || *adapt || *auto) && (!*viewer || *control || *replay != "") {
		log.Fatal("network checks require -viewer alone")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 16*time.Second)
	defer cancel()
	if *replay != "" {
		if err := runCheck(ctx, func(track *rtc.TrackLocalStaticSample) (int, error) { return play(ctx, track, *replay) }); err != nil {
			log.Fatal(err)
		}
		return
	}
	if pair {
		// The real sender is a headless sidecar, independent of the UI app.
		if err := controlPair(ctx); err != nil {
			log.Fatal(err)
		}
		return
	}
	done := make(chan error, 1)
	mygo.App.WhenReady(func() {
		n := ui.NewSignal(0)
		win := mygo.NewWindow(mygo.WindowOptions{Title: "MyCode · Remote View", Width: 960, Height: 540, Content: ui.View(func() {
			ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Align(s.Center), s.Justify(s.Center), s.Gap(20)).Children(func() {
				ui.Text("MyCode").Style(s.FontSize(24), s.FontWeight(s.Bold))
				ui.Textf("%06d", n).Style(s.FontSize(72), s.FontWeight(s.Bold))
			})
		})})
		win.OnClosed(cancel)
		if *control {
			installFixture(func(f func()) { win.Update(f) })
		}
		go func() {
			if *control {
				return
			} // Keep the checkbox region unchanged until the press.
			ticker := time.NewTicker(time.Second / 30)
			defer ticker.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-ticker.C:
					win.Update(func() { n.Set(n.Get() + 1) })
				}
			}
		}()
		go func() {
			done <- check(ctx)
			mygo.App.Quit()
		}()
	})
	if err := mygo.App.Run(); err != nil {
		log.Fatal(err)
	}
	cancel()
	if err := <-done; err != nil {
		log.Fatal(err)
	}
}

func check(ctx context.Context) error {
	if *control && os.Getenv("MYCODE_CHECK_CHILD") == "1" {
		// Avoid initializing a second ScreenCaptureKit client for the
		// fixture. Its AppKit window number is already available locally.
		return controlCheck(ctx, capture.Window{PID: int32(os.Getpid())})
	}
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	var w capture.Window
	for w.ID == 0 {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
		list, err := capture.Windows(ctx, true)
		if err != nil {
			return err
		}
		for _, v := range list {
			if int(v.PID) == os.Getpid() && v.Title == "MyCode · Remote View" {
				w = v
				break
			}
		}
	}
	fmt.Println("test window ready", w.ID, w.PID)
	if *control {
		return controlCheck(ctx, w)
	}
	if *viewer {
		return withOutput(func(out io.Writer) error { return viewCheck(ctx, w, out) })
	}
	return runCheck(ctx, func(track *rtc.TrackLocalStaticSample) (int, error) {
		var prev time.Time
		stats, err := capture.Run(ctx, w, 3*time.Second, func(f capture.Sample) error {
			delta := time.Second / capture.FPS
			if !prev.IsZero() {
				delta = f.Captured.Sub(prev)
			}
			prev = f.Captured
			return track.WriteSample(media.Sample{Data: f.AnnexB, Duration: delta})
		})
		fmt.Printf("%+v\n", stats)
		return stats.Frames, err
	})
}

func runCheck(ctx context.Context, send func(*rtc.TrackLocalStaticSample) (int, error)) error {
	return withOutput(func(out io.Writer) error { return loopback(ctx, out, send) })
}
func withOutput(fn func(io.Writer) error) error {
	var receiver io.Writer = io.Discard
	if *output != "" {
		out, err := os.OpenFile(*output, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			return err
		}
		defer out.Close()
		receiver = out
	}
	return fn(receiver)
}
