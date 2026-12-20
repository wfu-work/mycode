package capture

import (
	"errors"
	"fmt"
	"time"
	"unsafe"

	"github.com/ebitengine/purego/objc"
)

func osStatus(op string, status int32) error {
	if status != 0 {
		return fmt.Errorf("%s (OSStatus %d)", op, status)
	}
	return nil
}

func createEncoder(width, height int, rate Rate) (ref, error) {
	keys := [2]ref{mac.hardware, mac.lowLatency}
	vals := [2]ref{mac.yes, mac.yes}
	opts := mac.dict(0, &keys[0], &vals[0], len(keys), 0, 0)
	if opts == 0 {
		return 0, errors.New("encoder options unavailable")
	}
	defer mac.release(opts)
	const avc1 = 0x61766331
	var enc ref
	if err := osStatus("VTCompressionSessionCreate", mac.create(0, int32(width), int32(height), avc1, opts, 0, 0, 0, 0, &enc)); err != nil {
		return 0, err
	}
	if enc == 0 {
		return 0, errors.New("hardware encoder unavailable")
	}
	if err := configure(enc, rate); err != nil {
		mac.invalidate(enc)
		mac.release(enc)
		return 0, err
	}
	return enc, nil
}

func configure(enc ref, rate Rate) error {
	set := func(key, val ref) error { return osStatus("VTSessionSetProperty", mac.set(enc, key, val)) }
	if err := set(mac.realtime, mac.yes); err != nil {
		return err
	}
	if err := set(mac.profile, mac.baseline); err != nil {
		return err
	}
	return setRate(enc, rate)
}
func setRate(enc ref, rate Rate) error {
	for _, p := range []struct {
		key   ref
		value int32
	}{{mac.fps, int32(rate.FPS)}, {mac.bitrate, int32(rate.Kbps * 1000)}, {mac.keyInterval, int32(rate.FPS * 2)}} {
		const int32Type = 3
		n := mac.number(0, int32Type, &p.value)
		if n == 0 {
			return errors.New("invalid encoder property")
		}
		err := osStatus("VTSessionSetProperty", mac.set(enc, p.key, n))
		mac.release(n)
		if err != nil {
			return err
		}
	}
	return nil
}

// Read the parameter sets while the framework still owns the sample. Neither
// the CMBlockBuffer nor pointers into its format description escape this call.
func accessUnit(sample ref) ([]byte, bool, error) {
	block, desc := mac.blockBuffer(sample), mac.description(sample)
	if block == 0 || desc == 0 {
		return nil, false, errSample
	}
	size := mac.dataLength(block)
	if size == 0 || size > maxSample {
		return nil, false, errSample
	}
	raw := make([]byte, size)
	if err := osStatus("CMBlockBufferCopyDataBytes", mac.copyData(block, 0, size, &raw[0])); err != nil {
		return nil, false, err
	}
	var width int32
	var count ref
	if err := osStatus("H264 format", mac.parameterSet(desc, 0, nil, nil, &count, &width)); err != nil {
		return nil, false, err
	}
	return annexB(raw, int(width), func() ([][]byte, error) {
		if count < 2 || count > 32 {
			return nil, errSample
		}
		sets := make([][]byte, count)
		for i := range sets {
			var data *byte
			var n ref
			if err := osStatus("H264 parameter set", mac.parameterSet(desc, ref(i), &data, &n, nil, nil)); err != nil {
				return nil, err
			}
			if data == nil || n == 0 || n > 65535 {
				return nil, errSample
			}
			sets[i] = unsafe.Slice(data, int(n))
		}
		return sets, nil
	})
}

func (s *session) submit(pixel ref, now time.Time) {
	pts := cmTime{Value: now.Sub(s.start).Nanoseconds(), Scale: 1_000_000_000, Flags: 1}
	duration := cmTime{Value: 1, Scale: int32(s.rate.FPS), Flags: 1}
	// The block is copied by VideoToolbox until it finishes the frame. Its
	// per-frame closure avoids retaining native buffers or Go pointers in C.
	cb := objc.NewBlock(func(_ objc.Block, status int32, flags uint32, buf ref) {
		if err := osStatus("H264 output", status); err != nil {
			s.fail(err)
			return
		}
		if flags&2 != 0 || buf == 0 {
			s.dropped.Add(1)
			return
		}
		data, key, err := accessUnit(buf)
		if err != nil {
			s.fail(err)
			return
		}
		select {
		case s.frames <- Sample{AnnexB: data, IDR: key, Captured: now}:
		default:
			s.fail(errors.New("video consumer too slow"))
		}
	})
	defer cb.Release()
	var options ref
	select {
	case <-s.keyframe:
		options = mac.dict(0, &mac.forceFrame, &mac.yes, 1, 0, 0)
		if options != 0 {
			defer mac.release(options)
		}
	default:
	}
	if err := osStatus("VTCompressionSessionEncodeFrame", mac.encode(s.encoder, pixel, pts, duration, options, nil, cb)); err != nil {
		s.fail(err)
	}
}
