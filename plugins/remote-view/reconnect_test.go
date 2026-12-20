package main

import (
	"context"
	"encoding/json"
	"net"
	"testing"
	"time"

	"github.com/pion/ice/v4"
	rtc "github.com/pion/webrtc/v4"
	"mycode-plugin-remote-view/internal/capture"
	"mycode-plugin-remote-view/internal/stream"
)

// Exercise two real peer connections with a lost click reply. The source
// and action are synthetic. Both ends of the transport are loopback-only.
func TestWebRTCReconnectAfterLostReceipt(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	f := controlFixture(t)
	f.allow(f.g.window, f.g.device, stream.Pair{}, grantPolicy{30 * time.Minute, true})
	g := f.current
	f.panel("enable-click:" + g.toggle)
	dispatched := make(chan struct{})
	snapshot := f.snapshot
	f.snapshot = func(ctx context.Context, w capture.Window) (*capture.Frame, error) {
		if f.sent != 0 {
			close(dispatched)
			<-ctx.Done() // drop the post-action picture and its acknowledgement
			return nil, ctx.Err()
		}
		return snapshot(ctx, w)
	}
	video := make(chan struct{}, 1)
	f.answer = func(ctx context.Context, w capture.Window, offer string, network stream.Network, monitor *stream.Monitor, control stream.Control, end func()) (string, error) {
		sender := stream.Sender{LoopbackOnly: true, Network: network, Monitor: monitor, Control: control,
			Source: func(ctx context.Context, _ capture.Window, _ capture.StreamOptions, write func(capture.Sample) error) error {
				if err := write(capture.Sample{AnnexB: []byte{0, 0, 0, 1, 0x65, 1, 2, 3}, IDR: true, Captured: time.Now()}); err != nil {
					return err
				}
				video <- struct{}{}
				<-ctx.Done()
				return ctx.Err()
			}}
		return sender.Answer(ctx, w, offer, end)
	}

	open := func() (string, *rtc.DataChannel, <-chan rtc.DataChannelMessage) {
		t.Helper()
		settings := rtc.SettingEngine{}
		settings.SetIncludeLoopbackCandidate(true)
		settings.SetIPFilter(func(ip net.IP) bool { return ip.IsLoopback() })
		settings.SetRemoteIPFilter(func(ip net.IP) bool { return ip.IsLoopback() })
		settings.SetNetworkTypes([]rtc.NetworkType{rtc.NetworkTypeUDP4})
		settings.SetICEMulticastDNSMode(ice.MulticastDNSModeDisabled)
		m := &rtc.MediaEngine{}
		codec := rtc.RTPCodecCapability{MimeType: rtc.MimeTypeH264, ClockRate: 90000, SDPFmtpLine: "level-asymmetry-allowed=1;packetization-mode=1;profile-level-id=42e028"}
		if err := m.RegisterCodec(rtc.RTPCodecParameters{RTPCodecCapability: codec, PayloadType: 109}, rtc.RTPCodecTypeVideo); err != nil {
			t.Fatal(err)
		}
		pc, err := rtc.NewAPI(rtc.WithSettingEngine(settings), rtc.WithMediaEngine(m)).NewPeerConnection(rtc.Configuration{})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = pc.Close() })
		if _, err = pc.AddTransceiverFromKind(rtc.RTPCodecTypeVideo, rtc.RTPTransceiverInit{Direction: rtc.RTPTransceiverDirectionRecvonly}); err != nil {
			t.Fatal(err)
		}
		ch, err := pc.CreateDataChannel(stream.Channel, nil)
		if err != nil {
			t.Fatal(err)
		}
		ready := make(chan struct{})
		replies := make(chan rtc.DataChannelMessage, 4)
		ch.OnOpen(func() { close(ready) })
		ch.OnMessage(func(msg rtc.DataChannelMessage) {
			select {
			case replies <- msg:
			case <-ctx.Done():
			}
		})
		offer, err := pc.CreateOffer(nil)
		if err != nil {
			t.Fatal(err)
		}
		gathered := rtc.GatheringCompletePromise(pc)
		if err = pc.SetLocalDescription(offer); err != nil {
			t.Fatal(err)
		}
		select {
		case <-gathered:
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
		reply := f.handle(signal{Op: "open", Device: g.device.ID, Source: g.source, SDP: pc.LocalDescription().SDP})
		if reply.Status != 200 {
			t.Fatalf("open failed: %d", reply.Status)
		}
		body := reply.Body.(map[string]string)
		if err = pc.SetRemoteDescription(rtc.SessionDescription{Type: rtc.SDPTypeAnswer, SDP: body["sdp"]}); err != nil {
			t.Fatal(err)
		}
		for _, signal := range []<-chan struct{}{ready, video} {
			select {
			case <-signal:
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
		}
		return body["session_id"], ch, replies
	}

	read := func(replies <-chan rtc.DataChannelMessage) rtc.DataChannelMessage {
		t.Helper()
		select {
		case msg := <-replies:
			return msg
		case <-ctx.Done():
			t.Fatal(ctx.Err())
			return rtc.DataChannelMessage{}
		}
	}
	id, ch, replies := open()
	if err := ch.SendText(`{"op":"arm","id":"frame","details":true}`); err != nil {
		t.Fatal(err)
	}
	var frame result
	if json.Unmarshal(read(replies).Data, &frame) != nil || frame.Op != "frame" || frame.Lease == "" {
		t.Fatal("no lease")
	}
	if pic := read(replies); pic.IsString || len(pic.Data) != frame.Bytes {
		t.Fatal("missing synthetic picture")
	}
	click := `{"op":"click","id":"tap","u":0.75,"v":0.4,"lease":"` + frame.Lease + `","details":true}`
	if err := ch.SendText(click); err != nil {
		t.Fatal(err)
	}
	select {
	case <-dispatched:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if f.handle(signal{Op: "close", Device: "a", Session: id}).Status != 200 {
		t.Fatal("close")
	}
	newID, next, replies := open()
	if id == newID || f.handle(signal{Op: "close", Device: "a", Session: id}).Status != 403 {
		t.Fatal("stale session")
	}
	for _, tc := range []struct{ request, op string }{{`{"op":"receipt","id":"tap","details":true}`, "ack"}, {click, "denied"}} {
		if err := next.SendText(tc.request); err != nil {
			t.Fatal(err)
		}
		var r result
		if json.Unmarshal(read(replies).Data, &r) != nil || r.Op != tc.op || r.ID != "tap" || r.Bytes != 0 {
			t.Fatalf("bad receipt %+v", r)
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.sent != 1 {
		t.Fatalf("dispatched %d times", f.sent)
	}
}
