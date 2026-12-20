package stream

import (
	"sync"
	"time"

	"github.com/pion/rtcp"
	rtc "github.com/pion/webrtc/v4"
	"mycode-plugin-remote-view/internal/capture"
)

// Only expose the selected path and applied encoding limits to the phone.
// The ICE candidates, reports and addresses stay with the peer.
type Status struct {
	Route  string `json:"route,omitempty"`
	Height int    `json:"height,omitempty"`
	capture.Rate
}
type Monitor struct {
	mu     sync.Mutex
	status Status
}

func (m *Monitor) Status() Status {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.status
}
func (m *Monitor) selected(pair *rtc.ICECandidatePair) {
	if pair == nil || pair.Local == nil || pair.Remote == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.status.Route = "direct"
	if pair.Local.Typ == rtc.ICECandidateTypeRelay || pair.Remote.Typ == rtc.ICECandidateTypeRelay {
		m.status.Route = "relay"
	}
}
func (m *Monitor) applied(rate capture.Rate) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.status.Height = rate.Height
	m.status.Rate = rate
}

// Only the feedback reader mutates a controller. Ignore reports from other
// streams, duplicate/idle intervals and reordered sequence numbers.
type controller struct {
	small            bool
	ssrc             uint32
	last             uint32
	seen             bool
	level, bad, good int
	changed          time.Time
}

func (c *controller) report(r rtcp.ReceptionReport, now time.Time) (capture.Rate, bool) {
	if r.SSRC != c.ssrc || (c.seen && int32(r.LastSequenceNumber-c.last) <= 0) {
		return capture.Rate{}, false
	}
	c.seen = true
	c.last = r.LastSequenceNumber
	// FractionLost is an unsigned fixed point fraction with 8 fractional bits.
	switch {
	case r.FractionLost >= 13 || r.Jitter >= 9000: // 5% loss or 100 ms at 90 kHz
		c.bad++
		c.good = 0
	case r.FractionLost <= 2 && r.Jitter < 3600: // below 1%
		c.good++
		c.bad = 0
	default:
		c.bad, c.good = 0, 0
	}
	level := c.level
	switch {
	case r.FractionLost >= 39:
		level = 2 // ~15% in a single interval
	case c.bad >= 2:
		level = min(2, level+1)
	case c.good >= 5 && now.Sub(c.changed) >= 5*time.Second:
		level = max(0, level-1)
	}
	if level == c.level {
		return capture.Rate{}, false
	}
	c.level, c.changed, c.good, c.bad = level, now, 0, 0
	return capture.Profile(c.small, level), true
}
