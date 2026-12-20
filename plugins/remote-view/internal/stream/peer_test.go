package stream

import (
	"strings"
	"testing"
)

func TestReceiveOnlyNegotiation(t *testing.T) {
	const offer = "v=0\r\no=- 1 1 IN IP4 127.0.0.1\r\ns=-\r\nt=0 0\r\nm=video 9 UDP/TLS/RTP/SAVPF 102\r\na=recvonly\r\na=rtpmap:102 H264/90000\r\na=fmtp:102 packetization-mode=1;profile-level-id=42e01f\r\n"
	if c, small, e := videoCodec(offer); e != nil || !small || c.PayloadType != 102 {
		t.Fatal(c, small, e)
	}
	if _, small, e := videoCodec(strings.ReplaceAll(offer, "42e01f", "42c028")); e != nil || small {
		t.Fatal(small, e)
	}
	const ch = "m=application 9 UDP/DTLS/SCTP webrtc-datachannel\r\na=sctp-port:5000\r\n"
	if _, _, err := videoCodec(offer + ch); err != nil {
		t.Fatal("ordered channel rejected", err)
	}
	for _, input := range []string{offer + ch + ch, offer + strings.Replace(ch, "webrtc-datachannel", "arbitrary", 1), offer + "m=audio 9 UDP/TLS/RTP/SAVPF 111\r\n", strings.ReplaceAll(offer, "recvonly", "sendrecv"), strings.ReplaceAll(offer, "42e01f", "640c28"), strings.ReplaceAll(offer, "mode=1", "mode=0"), "broken"} {
		if _, _, err := videoCodec(input); err == nil {
			t.Fatal("invalid SDP accepted")
		}
	}
}
