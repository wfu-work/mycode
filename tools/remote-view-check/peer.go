package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"time"

	"github.com/pion/ice/v4"
	"github.com/pion/rtp/codecs"
	rtc "github.com/pion/webrtc/v4"
)

// This check uses loopback only. No external signaling, discovery or relay.
func peer(codec rtc.RTPCodecCapability) (*rtc.PeerConnection, error) {
	return configuredPeer(codec, rtc.Configuration{})
}

func configuredPeer(codec rtc.RTPCodecCapability, cfg rtc.Configuration) (*rtc.PeerConnection, error) {
	s := rtc.SettingEngine{}
	s.SetIncludeLoopbackCandidate(true)
	s.SetIPFilter(func(ip net.IP) bool { return ip.IsLoopback() })
	s.SetNetworkTypes([]rtc.NetworkType{rtc.NetworkTypeUDP4})
	s.SetICEMulticastDNSMode(ice.MulticastDNSModeDisabled)
	m := &rtc.MediaEngine{}
	if err := m.RegisterCodec(rtc.RTPCodecParameters{RTPCodecCapability: codec, PayloadType: 109}, rtc.RTPCodecTypeVideo); err != nil {
		return nil, err
	}
	return rtc.NewAPI(rtc.WithSettingEngine(s), rtc.WithMediaEngine(m)).NewPeerConnection(cfg)
}

func signal(ctx context.Context, a, b *rtc.PeerConnection, desc rtc.SessionDescription) error {
	ready := rtc.GatheringCompletePromise(a)
	if err := a.SetLocalDescription(desc); err != nil {
		return err
	}
	select {
	case <-ready:
		return b.SetRemoteDescription(*a.LocalDescription())
	case <-ctx.Done():
		return ctx.Err()
	}
}

func connect(ctx context.Context, a, b *rtc.PeerConnection) error {
	ack := make(chan error, 1)
	// A diagnostic round trip uses a fixed string, never real input.
	control, err := a.CreateDataChannel("echo", nil)
	if err != nil {
		return err
	}
	control.OnMessage(func(m rtc.DataChannelMessage) {
		if string(m.Data) == "probe" {
			if err := control.SendText("ok"); err != nil {
				ack <- err
			}
		}
	})
	b.OnDataChannel(func(d *rtc.DataChannel) {
		d.OnMessage(func(m rtc.DataChannelMessage) {
			if string(m.Data) == "ok" {
				ack <- nil
			}
		})
		d.OnOpen(func() {
			if err := d.SendText("probe"); err != nil {
				ack <- err
			}
		})
	})
	offer, err := a.CreateOffer(nil)
	if err != nil {
		return err
	}
	if err = signal(ctx, a, b, offer); err != nil {
		return err
	}
	answer, err := b.CreateAnswer(nil)
	if err != nil {
		return err
	}
	if err = signal(ctx, b, a, answer); err != nil {
		return err
	}
	select {
	case err := <-ack:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

func receive(t *rtc.TrackRemote, out io.Writer, frames chan<- time.Time) error {
	var parser codecs.H264Packet
	for {
		p, _, err := t.ReadRTP()
		if err != nil {
			return err
		}
		data, err := parser.Unmarshal(p.Payload)
		if err != nil {
			return err
		}
		if len(data) > 0 {
			if _, err = out.Write(data); err != nil {
				return err
			}
		}
		if p.Marker {
			frames <- time.Now()
		}
	}
}

func loopback(ctx context.Context, out io.Writer, send func(*rtc.TrackLocalStaticSample) (int, error)) error {
	codec := rtc.RTPCodecCapability{MimeType: rtc.MimeTypeH264, ClockRate: 90000, SDPFmtpLine: "level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=42c028"}
	a, err := peer(codec)
	if err != nil {
		return err
	}
	defer a.Close()
	b, err := peer(codec)
	if err != nil {
		return err
	}
	defer b.Close()
	track, err := rtc.NewTrackLocalStaticSample(codec, "window", "mac")
	if err != nil {
		return err
	}
	if _, err = a.AddTrack(track); err != nil {
		return err
	}
	frames := make(chan time.Time, 512)
	failed := make(chan error, 1)
	b.OnTrack(func(t *rtc.TrackRemote, _ *rtc.RTPReceiver) { failed <- receive(t, out, frames) })
	if err = connect(ctx, a, b); err != nil {
		return err
	}
	start := time.Now()
	n, err := send(track)
	if err != nil {
		return err
	}
	if n < 2 {
		return errors.New("expected a changing window")
	}
	for i := 0; i < n; i++ {
		select {
		case at := <-frames:
			if i == 0 {
				fmt.Printf("first received frame %v\n", at.Sub(start).Round(time.Millisecond))
			}
		case err := <-failed:
			return err
		case <-ctx.Done():
			return fmt.Errorf("received %d/%d frames: %w", i, n, ctx.Err())
		}
	}
	fmt.Printf("WebRTC 127.0.0.1 · %d/%d frames · DataChannel OK\n", n, n)
	return nil
}
