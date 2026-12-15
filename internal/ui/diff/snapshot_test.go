package diff

import (
	"strings"
	"testing"
)

func TestSnapshotEncodingAndIsolation(t *testing.T) {
	var enc Encoder
	text := strings.Repeat("测试\n", 2048)
	one, two, empty := enc.Capture(text, "done"), enc.Capture("", text), enc.Capture("", "")
	if one.Size() >= len(text) {
		t.Fatal("large text was not compressed")
	}
	for _, tc := range []struct {
		s    *Snapshot
		a, b string
	}{{one, text, "done"}, {two, "", text}, {empty, "", ""}} {
		a, b, ok := tc.s.Restore()
		if !ok || a != tc.a || b != tc.b {
			t.Fatal("lost snapshot after encoder reuse")
		}
	}
	one.data = one.data[:1]
	if _, _, ok := one.Restore(); ok {
		t.Fatal("accepted truncated snapshot")
	}
}
