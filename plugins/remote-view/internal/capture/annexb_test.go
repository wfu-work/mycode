package capture

import (
	"bytes"
	"context"
	"errors"
	"testing"
	"time"
)

func TestAnnexB(t *testing.T) {
	for _, size := range []int{1, 2, 4} {
		unit := func(b byte) []byte {
			return append([]byte{0, 0, 0, 1}[4-size:], b)
		}
		input := append(unit(6), unit(0x65)...)
		got, key, err := annexB(input, size, func() ([][]byte, error) {
			return [][]byte{{0x67}, {0x68}}, nil
		})
		clear(input)
		want := []byte{0, 0, 0, 1, 0x67, 0, 0, 0, 1, 0x68, 0, 0, 0, 1, 6, 0, 0, 0, 1, 0x65}
		if err != nil || !key || !bytes.Equal(got, want) {
			t.Fatalf("length %d: IDR %x %v %v", size, got, key, err)
		}
		got, key, err = annexB(unit(0x41), size, nil)
		if err != nil || key || !bytes.Equal(got, []byte{0, 0, 0, 1, 0x41}) {
			t.Fatalf("length %d: delta %x %v %v", size, got, key, err)
		}
	}
}

func TestAnnexBInvalid(t *testing.T) {
	for _, c := range []struct {
		data  []byte
		width int
	}{
		{nil, 1}, {[]byte{1, 5}, 3}, {[]byte{0}, 1}, {[]byte{255, 255, 255, 255}, 4},
		{[]byte{0, 2, 1}, 2}, {[]byte{0, 1, 1, 2}, 2}, {[]byte{1, 5}, 1},
		{make([]byte, maxSample+1), 4},
	} {
		got, key, err := annexB(c.data, c.width, func() ([][]byte, error) { return [][]byte{{7}}, nil })
		if got != nil || key || !errors.Is(err, errSample) {
			t.Fatalf("accepted malformed unit width=%d length=%d", c.width, len(c.data))
		}
	}
}

func TestRunRejectsInvalidOrCancelledRequests(t *testing.T) {
	if _, err := Run(t.Context(), Window{ID: 4}, time.Second, nil); !errors.Is(err, ErrTarget) {
		t.Fatal(err)
	}
	w := Window{ID: 4, PID: 5}
	for _, d := range []time.Duration{0, 31 * time.Second} {
		if _, err := Run(t.Context(), w, d, nil); err == nil {
			t.Fatalf("accepted %s", d)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := Run(ctx, w, time.Second, nil); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}
