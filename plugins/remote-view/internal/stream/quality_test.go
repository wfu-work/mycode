package stream

import (
	"testing"
	"time"

	"github.com/pion/rtcp"
	rtc "github.com/pion/webrtc/v4"
	"mycode-plugin-remote-view/internal/capture"
)

func TestLossHysteresisAndRecovery(t *testing.T) {
	for _, small := range []bool{true, false} {
		c := controller{ssrc: 19, small: small}
		report := func(seq, ssrc uint32, loss uint8, want int) {
			t.Helper()
			got, change := c.report(rtcp.ReceptionReport{SSRC: ssrc, LastSequenceNumber: seq, FractionLost: loss}, time.Unix(int64(seq), 0))
			if change != (want >= 0) || change && got != capture.Profile(small, want) {
				t.Fatalf("seq %d, got %+v change=%v want=%d", seq, got, change, want)
			}
		}
		report(1, 19, 13, -1)
		report(1, 19, 255, -1)
		report(2, 10, 255, -1)
		report(2, 19, 14, 1)
		report(3, 19, 39, 2)
		report(2, 19, 0, -1)
		for seq := uint32(4); seq < 8; seq++ {
			report(seq, 19, 0, -1)
		}
		report(8, 19, 1, 1)
		report(9, 19, 7, -1)
		for seq := uint32(10); seq < 14; seq++ {
			report(seq, 19, 0, -1)
		}
		report(14, 19, 0, 0)
	}
}

func TestMonitorDescribesSelectedCandidates(t *testing.T) {
	var monitor Monitor
	for _, tc := range []struct {
		local, remote rtc.ICECandidateType
		route         string
	}{
		{rtc.ICECandidateTypeHost, rtc.ICECandidateTypeSrflx, "direct"},
		{rtc.ICECandidateTypeHost, rtc.ICECandidateTypeRelay, "relay"},
		{rtc.ICECandidateTypeRelay, rtc.ICECandidateTypeHost, "relay"},
	} {
		monitor.selected(rtc.NewICECandidatePair(&rtc.ICECandidate{Typ: tc.local}, &rtc.ICECandidate{Typ: tc.remote}))
		monitor.applied(capture.Profile(true, 2))
		got := monitor.Status()
		if got.Route != tc.route || got.Kbps != 750 || got.FPS != 10 || got.Height != 360 {
			t.Fatal(got)
		}
	}
}

func TestJitterCanLowerResolutionWithoutLoss(t *testing.T) {
	c := controller{ssrc: 42, small: true}
	for i := uint32(1); i <= 2; i++ {
		got, ok := c.report(rtcp.ReceptionReport{SSRC: 42, LastSequenceNumber: i, Jitter: 9001}, time.Unix(int64(i), 0))
		if ok != (i == 2) || ok && (got.Height != 540 || got.Width() != 960) {
			t.Fatal(got, ok)
		}
	}
}
