package pricing

import "testing"

func TestPricingAndFormatters(t *testing.T) {
	if got := Lookup("claude-sonnet-4").InputPer1M; got != 3.0 {
		t.Fatalf("claude-sonnet-4 input price = %v, want 3.0", got)
	}
	if got := DefaultContextWindow("antigravity", ""); got != 512000 {
		t.Fatalf("antigravity default window = %d, want 512000", got)
	}
	if cost := EstimateCostUSD("claude-sonnet-4", 1_000_000, 0, 0, 0); cost != 3.0 {
		t.Fatalf("estimate cost = %v, want 3.0", cost)
	}
	if saved := EstimateCacheSavingsUSD("claude-sonnet-4", 1_000_000); saved != 2.7 {
		t.Fatalf("cache savings = %v, want 2.7", saved)
	}
	if got := FormatCompactTokens(153700); got != "153.7k" {
		t.Fatalf("FormatCompactTokens = %q", got)
	}
	if got := FormatCompactTokensUpper(153700); got != "153.7K" {
		t.Fatalf("FormatCompactTokensUpper = %q", got)
	}
	if got := FormatShortModel("gemini-4-neon-xhigh"); got != "neon-4-xhigh" {
		t.Fatalf("FormatShortModel = %q", got)
	}
	if got := FormatPercent(95.0); got != "95%" {
		t.Fatalf("FormatPercent = %q", got)
	}
	if got := FirstNonEmpty("  ", "\t", "alpha", "beta"); got != "alpha" {
		t.Fatalf("FirstNonEmpty = %q", got)
	}
	if got := TruncateRunes("你好世界测试", 4); got != "你好世…" {
		t.Fatalf("TruncateRunes = %q", got)
	}
	if got := CalcPercent(150, 100); got != 100 {
		t.Fatalf("CalcPercent clamp = %v, want 100", got)
	}
	if got := CalcPercent(25, 100); got != 25 {
		t.Fatalf("CalcPercent = %v, want 25", got)
	}
}
