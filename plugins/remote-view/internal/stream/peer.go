// Package stream sends a single window to a receive-only native WebRTC peer.
package stream

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/pion/ice/v4"
	"github.com/pion/rtcp"
	"github.com/pion/rtp"
	"github.com/pion/rtp/codecs"
	"github.com/pion/sdp/v3"
	rtc "github.com/pion/webrtc/v4"
	"mycode-plugin-remote-view/internal/capture"
)

var ErrOffer = errors.New("receive-only H.264 video offer required")

// Accept one receive-only video and an optional ordered control channel. Match constrained baseline mode 1
// and honor the receiver's advertised H.264 level (3.1 for 720p, 4 for 1080p).
func videoCodec(raw string) (rtc.RTPCodecParameters, bool, error) {
	var desc sdp.SessionDescription
	var codec rtc.RTPCodecParameters
	if len(raw) > 128<<10 || desc.Unmarshal([]byte(raw)) != nil || len(desc.MediaDescriptions) < 1 || len(desc.MediaDescriptions) > 2 {
		return codec, false, ErrOffer
	}
	m := desc.MediaDescriptions[0]
	if len(desc.MediaDescriptions) == 2 {
		a := desc.MediaDescriptions[1].MediaName
		if a.Media != "application" || a.Port.Value == 0 || strings.Join(a.Protos, "/") != "UDP/DTLS/SCTP" || strings.Join(a.Formats, " ") != "webrtc-datachannel" {
			return codec, false, ErrOffer
		}
	}
	if _, ok := m.Attribute("recvonly"); !ok || m.MediaName.Media != "video" || m.MediaName.Port.Value == 0 {
		return codec, false, ErrOffer
	}
	for _, attr := range m.Attributes {
		switch attr.Key {
		case "sendrecv", "sendonly", "inactive":
			return codec, false, ErrOffer
		}
	}
	for _, c := range desc.GetCodecMap() {
		if !strings.EqualFold(c.Name, "H264") || c.ClockRate != 90000 {
			continue
		}
		fields := map[string]string{}
		for _, part := range strings.Split(strings.ToLower(c.Fmtp), ";") {
			k, v, _ := strings.Cut(strings.TrimSpace(part), "=")
			fields[k] = v
		}
		profile := fields["profile-level-id"]
		if fields["packetization-mode"] != "1" || len(profile) != 6 || (profile[:4] != "42e0" && profile[:4] != "42c0") {
			continue
		}
		level, err := strconv.ParseUint(profile[4:], 16, 8)
		if err != nil || level < 31 {
			continue
		}
		codec = rtc.RTPCodecParameters{PayloadType: rtc.PayloadType(c.PayloadType), RTPCodecCapability: rtc.RTPCodecCapability{
			MimeType: rtc.MimeTypeH264, ClockRate: 90000, SDPFmtpLine: c.Fmtp, RTCPFeedback: []rtc.RTCPFeedback{{Type: "nack"}, {Type: "nack", Parameter: "pli"}},
		}}
		if level >= 40 {
			return codec, false, nil
		}
	}
	if codec.MimeType == "" {
		return codec, false, ErrOffer
	}
	return codec, true, nil
}

type Source func(context.Context, capture.Window, capture.StreamOptions, func(capture.Sample) error) error

const Channel = "mycode.click.v1"

type Control func([]byte) (any, []byte)

type Sender struct {
	Control      Control
	Source       Source
	LoopbackOnly bool
	Network      Network
	Monitor      *Monitor
}

// Answer creates a single-window peer. Neither signaling nor ICE gathering
// starts the capture. A completed DTLS connection is required first.
func (s Sender) Answer(ctx context.Context, w capture.Window, raw string, ended func()) (string, error) {
	codec, small, err := videoCodec(raw)
	if err != nil {
		return "", err
	}
	m := &rtc.MediaEngine{}
	if err = m.RegisterCodec(codec, rtc.RTPCodecTypeVideo); err != nil {
		return "", err
	}
	var settings rtc.SettingEngine
	settings.SetICEMulticastDNSMode(ice.MulticastDNSModeDisabled)
	settings.SetICETimeouts(5*time.Second, 10*time.Second, 2*time.Second)
	if s.LoopbackOnly {
		settings.SetIncludeLoopbackCandidate(true)
		settings.SetIPFilter(func(ip net.IP) bool { return ip.IsLoopback() })
		settings.SetRemoteIPFilter(func(ip net.IP) bool { return ip.IsLoopback() })
	} else {
		settings.SetRemoteIPFilter(func(ip net.IP) bool { return ip.IsGlobalUnicast() })
	}
	config, err := s.Network.Configuration()
	if err != nil {
		return "", err
	}
	if s.Network.RelayOnly && !relaySDP(raw) {
		return "", ErrNetwork
	}
	settings.SetSTUNGatherTimeout(3 * time.Second)
	if s.Network.RelayOnly {
		settings.SetRelayAcceptanceMinWait(0)
	}
	if s.Monitor == nil {
		s.Monitor = &Monitor{}
	}
	pc, err := rtc.NewAPI(rtc.WithMediaEngine(m), rtc.WithSettingEngine(settings)).NewPeerConnection(config)
	if err != nil {
		return "", err
	}
	var live, claimed atomic.Bool
	pc.OnDataChannel(func(ch *rtc.DataChannel) {
		if s.Control == nil || ch.Label() != Channel || ch.Protocol() != "" || !ch.Ordered() || ch.MaxRetransmits() != nil || ch.MaxPacketLifeTime() != nil || !claimed.CompareAndSwap(false, true) {
			_ = ch.Close()
			return
		}
		// Pion runs this handler serially on the channel reader. Bound both
		// input and queued output. An uncertain delivery is never retried.
		ch.OnMessage(func(msg rtc.DataChannelMessage) {
			if ctx.Err() != nil || !msg.IsString || len(msg.Data) > 1024 || ch.BufferedAmount() > 2<<20 {
				_ = ch.Close()
				return
			}
			if !live.Load() {
				return
			}
			header, picture := s.Control(msg.Data)
			data, err := json.Marshal(header)
			if err != nil || ctx.Err() != nil || ch.SendText(string(data)) != nil {
				_ = ch.Close()
				return
			}
			for len(picture) > 0 {
				n := min(12<<10, len(picture))
				if ctx.Err() != nil || ch.Send(picture[:n]) != nil {
					_ = ch.Close()
					return
				}
				picture = picture[n:]
			}
		})
	})
	active := false
	defer func() {
		if !active {
			_ = pc.Close()
		}
	}()
	track, err := rtc.NewTrackLocalStaticRTP(codec.RTPCodecCapability, "window", "mac")
	if err != nil {
		return "", err
	}
	tx, err := pc.AddTransceiverFromTrack(track, rtc.RTPTransceiverInit{Direction: rtc.RTPTransceiverDirectionSendonly})
	if err != nil {
		return "", err
	}
	transport := tx.Sender().Transport().ICETransport()
	transport.OnSelectedCandidatePairChange(s.Monitor.selected)
	ready := make(chan struct{})
	var once sync.Once
	pc.OnConnectionStateChange(func(state rtc.PeerConnectionState) {
		switch state {
		case rtc.PeerConnectionStateConnected:
			once.Do(func() { close(ready) })
		case rtc.PeerConnectionStateDisconnected, rtc.PeerConnectionStateFailed, rtc.PeerConnectionStateClosed:
			ended()
		}
	})
	if err = pc.SetRemoteDescription(rtc.SessionDescription{Type: rtc.SDPTypeOffer, SDP: raw}); err != nil {
		return "", err
	}
	answer, err := pc.CreateAnswer(nil)
	if err != nil {
		return "", err
	}
	gathered := rtc.GatheringCompletePromise(pc)
	if err = pc.SetLocalDescription(answer); err != nil {
		return "", err
	}
	select {
	case <-ctx.Done():
		return "", ctx.Err()
	case <-time.After(6 * time.Second):
		// Auto mode can still use already gathered direct candidates when
		// a configured TURN server does not respond.
		if s.Network.TURN == nil || s.Network.RelayOnly {
			return "", context.DeadlineExceeded
		}
	case <-gathered:
	}
	result := pc.LocalDescription().SDP
	if s.Network.RelayOnly && !relaySDP(result) {
		return "", ErrNetwork
	}
	if !strings.Contains(result, "a=sendonly") || !strings.Contains(result, "a=candidate:") {
		return "", ErrOffer
	}
	active = true
	go func() {
		defer pc.Close()
		defer ended()
		select {
		case <-ctx.Done():
			return
		case <-time.After(12 * time.Second):
			return
		case <-ready:
		}
		pair, err := transport.GetSelectedCandidatePair()
		if err != nil || pair == nil || s.Network.RelayOnly && pair.Local.Typ != rtc.ICECandidateTypeRelay {
			return
		}
		s.Monitor.selected(pair)
		key := make(chan struct{}, 1)
		rates := make(chan capture.Rate, 1)
		encodings := tx.Sender().GetParameters().Encodings
		if len(encodings) != 1 {
			return
		}
		adaptive := controller{small: small, ssrc: uint32(encodings[0].SSRC)}
		go func() {
			for {
				reports, _, err := tx.Sender().ReadRTCP()
				if err != nil {
					return
				}
				for _, report := range reports {
					switch r := report.(type) {
					case *rtcp.ReceiverReport:
						for _, block := range r.Reports {
							if rate, changed := adaptive.report(block, time.Now()); changed {
								// A newer limit supersedes any pending change.
								select {
								case <-rates:
								default:
								}
								rates <- rate
							}
						}
					case *rtcp.PictureLossIndication, *rtcp.FullIntraRequest:
						select {
						case key <- struct{}{}:
						default:
						}
					}
				}
			}
		}()
		packetizer := rtp.NewPacketizer(1180, 0, 0, &codecs.H264Payloader{}, rtp.NewRandomSequencer(), 90000)
		var last time.Time
		_ = s.Source(ctx, w, capture.StreamOptions{HD720: small, Keyframe: key, Rates: rates, Applied: func(rate capture.Rate) { s.Monitor.applied(small, rate) }}, func(f capture.Sample) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			if !last.IsZero() {
				packetizer.SkipSamples(uint32(max(1, f.Captured.Sub(last).Nanoseconds()*90000/int64(time.Second))))
			}
			last = f.Captured
			for _, pkt := range packetizer.Packetize(f.AnnexB, 0) {
				if err := ctx.Err(); err != nil {
					return err
				}
				if err := track.WriteRTP(pkt); err != nil {
					return err
				}
				live.Store(true)
			}
			return nil
		})
	}()
	return result, nil
}
