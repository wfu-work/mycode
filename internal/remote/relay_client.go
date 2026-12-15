package remote

import (
	"net/http"

	"github.com/wfu/mycode/sdk/relayclient"
)

// RelayTunnelConfig configures a MyCode host's outbound reverse tunnel to a
// self-hosted MyCode relay server.
type RelayTunnelConfig = relayclient.Config

// RelayTunnel maintains a persistent outbound WebSocket+yamux tunnel to a
// RelayServer and serves MyCode's standard HTTP+SSE handler (plus safe
// X-MyCode-Preview-Port loopback forwarding) over incoming multiplexed streams.
type RelayTunnel = relayclient.Tunnel

// NewRelayTunnel validates cfg and returns an idle RelayTunnel ready to Start.
func NewRelayTunnel(cfg RelayTunnelConfig) (*RelayTunnel, error) {
	return relayclient.NewTunnel(cfg)
}

// NewRelayPreviewHandler wraps next to proxy authenticated X-MyCode-Preview-Port
// requests to loopback while rejecting ports <1024, >65535, or in excludedPorts.
func NewRelayPreviewHandler(next http.Handler, excludedPorts []int) http.Handler {
	return relayclient.NewRelayPreviewHandler(next, excludedPorts)
}
