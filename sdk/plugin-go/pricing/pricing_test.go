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

func TestDisplayModelAndEffortFormatting(t *testing.T) {
	splitCases := []struct {
		raw      string
		explicit string
		wantBase string
		wantEff  string
	}{
		{"gemini-4-neon-xhigh", "", "gemini-4-neon", "xhigh"},
		{"gemini-4-neon", "xhigh", "gemini-4-neon", "xhigh"},
		{"Gemini 4 Neon (Extra High)", "", "Gemini 4 Neon", "xhigh"},
		{"Gemini 4 Neon · 极高", "", "Gemini 4 Neon", "xhigh"},
		{"claude-opus-5-5-medium", "", "claude-opus-5-5", "medium"},
		{"gpt-5-mini", "", "gpt-5-mini", ""},
		{"gpt-5.4@high", "", "gpt-5.4", "high"},
		{"claude-opus-4-6", "max", "claude-opus-4-6", "max"},
	}
	for _, tc := range splitCases {
		gotBase, gotEff := SplitModelAndEffort(tc.raw, tc.explicit)
		if gotBase != tc.wantBase || gotEff != tc.wantEff {
			t.Errorf("SplitModelAndEffort(%q, %q) = (%q, %q), want (%q, %q)",
				tc.raw, tc.explicit, gotBase, gotEff, tc.wantBase, tc.wantEff)
		}
	}

	displayCases := []struct {
		raw    string
		effort string
		want   string
	}{
		{"gemini-4-neon-xhigh", "", "Gemini 4 Neon · 极高"},
		{"gemini-4-neon", "xhigh", "Gemini 4 Neon · 极高"},
		{"gemini-4-carbon-medium", "", "Gemini 4 Carbon · 中"},
		{"gemini-4-hydrogen-low", "", "Gemini 4 Hydrogen · 低"},
		{"claude-opus-4-6-20250929", "high", "Claude Opus 4.6 · 高"},
		{"claude-sonnet-4-6", "max", "Claude Sonnet 4.6 · 极限"},
		{"claude-haiku-4-5-20251001", "", "Claude Haiku 4.5"},
		{"gpt-5.4", "xhigh", "GPT-5.4 · 极高"},
		{"gpt-5.3-codex", "high", "GPT-5.3 Codex · 高"},
		{"gpt-5-mini", "", "GPT-5 Mini"},
		{"o4-mini", "medium", "o4-mini · 中"},
		{"models/gemini-2.5-pro", "", "Gemini 2.5 Pro"},
		{"gemini-5-nova-high", "", "Gemini 5 Nova · 高"},
	}
	for _, tc := range displayCases {
		if got := FormatModelWithEffort(tc.raw, tc.effort); got != tc.want {
			t.Errorf("FormatModelWithEffort(%q, %q) = %q, want %q", tc.raw, tc.effort, got, tc.want)
		}
	}

	if !SameModelFamily("gemini-4-neon-xhigh", "gemini-4-neon") {
		t.Fatalf("expected gemini-4-neon-xhigh and gemini-4-neon to share model family")
	}
	if !SameModelFamily("Gemini 4 Neon", "gemini-4-neon-high") {
		t.Fatalf("expected Gemini 4 Neon and gemini-4-neon-high to share model family")
	}
	if SameModelFamily("gemini-4-neon-xhigh", "gemini-2.5-flash") {
		t.Fatalf("expected gemini-4-neon-xhigh and gemini-2.5-flash to differ")
	}
	if got := CanonicalModelKey("claude-sonnet-4-6-20250929"); got != "claude-sonnet-4-6" {
		t.Fatalf("CanonicalModelKey = %q, want claude-sonnet-4-6", got)
	}
}
