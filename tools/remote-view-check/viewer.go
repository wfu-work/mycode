package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/pion/rtcp"
	rtc "github.com/pion/webrtc/v4"
	"mycode-plugin-remote-view/internal/capture"
	"mycode-plugin-remote-view/internal/stream"
)

// Use the same sender and receive-only offer as the phone path. Keep both
// endpoints on loopback and restrict the input to our own counter window.
func viewCheck(parent context.Context, w capture.Window, out io.Writer) error {
	start := time.Now()
	codec := rtc.RTPCodecCapability{MimeType: rtc.MimeTypeH264, ClockRate: 90000, SDPFmtpLine: "level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=42e028"}
	var pair stream.Pair
	if *relay || *auto {
		network, stop, err := localTURN()
		if err != nil {
			return err
		}
		defer stop()
		pair = network
	}
	cfg, err := pair.Viewer.Configuration()
	if err != nil {
		return err
	}
	client, err := configuredPeer(codec, cfg)
	if err != nil {
		return err
	}
	defer client.GracefulClose()
	// Stop the sender before taking down the viewer and local TURN server.
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	frames := make(chan time.Time, 512)
	failed := make(chan error, 1)
	var ssrc uint32
	readyTrack := make(chan uint32, 1)
	client.OnTrack(func(t *rtc.TrackRemote, _ *rtc.RTPReceiver) {
		readyTrack <- uint32(t.SSRC())
		failed <- receive(t, out, frames)
	})
	if _, err = client.AddTransceiverFromKind(rtc.RTPCodecTypeVideo, rtc.RTPTransceiverInit{Direction: rtc.RTPTransceiverDirectionRecvonly}); err != nil {
		return err
	}
	// Only a fixed status exchange. This harness never dispatches input.
	channel, err := client.CreateDataChannel(stream.Channel, nil)
	if err != nil {
		return err
	}
	acknowledged := make(chan struct{}, 1)
	channel.OnMessage(func(m rtc.DataChannelMessage) {
		if m.IsString && string(m.Data) == `{"op":"status"}` {
			select {
			case acknowledged <- struct{}{}:
			default:
			}
		}
	})
	offer, err := client.CreateOffer(nil)
	if err != nil {
		return err
	}
	ready := rtc.GatheringCompletePromise(client)
	if err = client.SetLocalDescription(offer); err != nil {
		return err
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-ready:
	}
	if (*auto || *relay) && !strings.Contains(client.LocalDescription().SDP, " typ relay") {
		return errors.New("no relay candidate")
	}
	sent := make(chan int, 1)
	monitor := &stream.Monitor{}
	updates := make(chan capture.Rate, 16)
	sender := stream.Sender{LoopbackOnly: true, Network: pair.Sender, Monitor: monitor, Control: func(data []byte) (any, []byte) {
		if string(data) != `{"op":"status"}` {
			return nil, nil
		}
		return map[string]string{"op": "status"}, nil
	}, Source: func(ctx context.Context, w capture.Window, opts capture.StreamOptions, write func(capture.Sample) error) error {
		duration := 3 * time.Second
		if *adapt {
			duration = 10 * time.Second
		}
		applied := opts.Applied
		opts.Applied = func(r capture.Rate) { applied(r); updates <- r }
		run, stop := context.WithTimeout(ctx, duration)
		defer stop()
		n := 0
		err := capture.Stream(run, w, opts, func(f capture.Sample) error {
			if err := write(f); err != nil {
				return err
			}
			n++
			return nil
		})
		if err != nil && !errors.Is(err, context.DeadlineExceeded) {
			return err
		}
		sent <- n
		<-ctx.Done()
		return ctx.Err()
	}}
	answer, err := sender.Answer(ctx, w, client.LocalDescription().SDP, cancel)
	if err != nil {
		return err
	}
	if err = client.SetRemoteDescription(rtc.SessionDescription{Type: rtc.SDPTypeAnswer, SDP: answer}); err != nil {
		return err
	}
	n, total := 0, -1
	low, recovered := false, false
	checked := false

	ticker := time.NewTicker(400 * time.Millisecond)
	defer ticker.Stop()
	// Use a high starting sequence to keep synthetic reports ahead of
	// the receiver's ordinary RTCP counters for this short fixture.
	var seq uint32 = 1 << 28

	for total < 0 || n < total || !checked {
		select {
		case <-ctx.Done():
			return fmt.Errorf("received %d/%d: %w", n, total, ctx.Err())
		case <-acknowledged:
			checked = true
		case id := <-readyTrack:
			ssrc = id
		case rate := <-updates:
			fmt.Println("applied", rate.Height, "p", rate.Kbps, "kbps", rate.FPS, "fps")
			if rate.FPS == 10 {
				low = true
			}
			if low && rate.FPS > 10 {
				recovered = true
			}
		case <-ticker.C:
			if !checked && n > 0 && channel.ReadyState() == rtc.DataChannelStateOpen {
				if err = channel.SendText(`{"op":"status"}`); err != nil {
					return err
				}
			}
			if !*adapt || ssrc == 0 || recovered {
				continue
			}
			seq++
			var loss uint8
			if !low {
				loss = 64
			}
			if err = client.WriteRTCP([]rtcp.Packet{&rtcp.ReceiverReport{SSRC: 1, Reports: []rtcp.ReceptionReport{{SSRC: ssrc, FractionLost: loss, LastSequenceNumber: seq}}}}); err != nil {
				return err
			}
		case err := <-failed:
			return err
		case total = <-sent:
		case at := <-frames:
			if n == 0 {
				fmt.Printf("first received frame after negotiation start %v\n", at.Sub(start).Round(time.Millisecond))
			}
			n++
		}
	}
	if *adapt && !recovered {
		return errors.New("no observed rate reduction and recovery")
	}
	status := monitor.Status()
	fmt.Println("selected path", status.Route, status.Height)
	if (*relay && status.Route != "relay") || (!*relay && status.Route != "direct") {
		return errors.New("unexpected path")
	}
	if total < 2 {
		return errors.New("expected a changing window")
	}
	fmt.Printf("Receive-only WebRTC 127.0.0.1 · %d/%d frames · DataChannel OK\n", n, total)
	return nil
}
