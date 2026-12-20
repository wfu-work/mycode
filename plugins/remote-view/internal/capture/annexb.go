package capture

import (
	"encoding/binary"
	"errors"
)

const maxSample = 8 << 20

var errSample = errors.New("invalid H.264 access unit")

// VideoToolbox produces length-prefixed NAL units. Preserve their order,
// including any SEI before an IDR. Repeat the current SPS/PPS at every IDR.
func annexB(raw []byte, lengthSize int, headers func() ([][]byte, error)) ([]byte, bool, error) {
	if len(raw) == 0 || len(raw) > maxSample || (lengthSize != 1 && lengthSize != 2 && lengthSize != 4) {
		return nil, false, errSample
	}
	data := make([]byte, 0, len(raw))
	key := false
	for len(raw) > 0 {
		if len(raw) < lengthSize {
			return nil, false, errSample
		}
		var n int
		switch lengthSize {
		case 1:
			n = int(raw[0])
		case 2:
			n = int(binary.BigEndian.Uint16(raw))
		case 4:
			n = int(binary.BigEndian.Uint32(raw))
		}
		raw = raw[lengthSize:]
		if n == 0 || n > len(raw) || len(data)+4+n > maxSample {
			return nil, false, errSample
		}
		key = key || raw[0]&31 == 5
		data = append(data, 0, 0, 0, 1)
		data = append(data, raw[:n]...)
		raw = raw[n:]
	}
	if !key {
		return data, false, nil
	}
	params, err := headers()
	if err != nil {
		return nil, false, err
	}
	var sps, pps bool
	var prefix []byte
	for _, p := range params {
		if len(p) == 0 || len(prefix)+len(data)+4+len(p) > maxSample {
			return nil, false, errSample
		}
		sps = sps || p[0]&31 == 7
		pps = pps || p[0]&31 == 8
		prefix = append(prefix, 0, 0, 0, 1)
		prefix = append(prefix, p...)
	}
	if !sps || !pps {
		return nil, false, errSample
	}
	return append(prefix, data...), true, nil
}
