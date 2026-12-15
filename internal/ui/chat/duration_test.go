package chat

import "testing"

func TestCompletedWorkDuration(t *testing.T) {
	for _, tc := range []struct{ locale, raw, want string }{{"zh-Hans", "1h 2s", "1小时2秒"}, {"ja", "600ms", "1秒"}, {"en", "  pending ", "pending"}, {"ko", "1m2s", "1분 2초"}} {
		if got := FormatCompletedWorkDuration(tc.locale, tc.raw); got != tc.want {
			t.Errorf("%s %s: %q", tc.locale, tc.raw, got)
		}
	}
}
