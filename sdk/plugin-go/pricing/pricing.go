// Package pricing provides shared per-1M-token USD pricing estimates, default
// context window sizes, and compact telemetry formatters for MyCode plugins.
package pricing

import (
	"fmt"
	"math"
	"strings"
)

// ModelPrice holds per-1M-token USD pricing and default context window size.
type ModelPrice struct {
	Match          string
	InputPer1M     float64
	OutputPer1M    float64
	CacheReadPer1M float64
	CacheWrite1M   float64
	DefaultWindow  int
}

var defaultPricingTable = []ModelPrice{
	// Anthropic Claude
	{Match: "claude-opus-5", InputPer1M: 15.0, OutputPer1M: 75.0, CacheReadPer1M: 1.5, CacheWrite1M: 18.75, DefaultWindow: 200000},
	{Match: "claude-sonnet-5", InputPer1M: 3.0, OutputPer1M: 15.0, CacheReadPer1M: 0.3, CacheWrite1M: 3.75, DefaultWindow: 200000},
	{Match: "claude-opus-4", InputPer1M: 15.0, OutputPer1M: 75.0, CacheReadPer1M: 1.5, CacheWrite1M: 18.75, DefaultWindow: 200000},
	{Match: "claude-fable", InputPer1M: 3.0, OutputPer1M: 15.0, CacheReadPer1M: 0.3, CacheWrite1M: 3.75, DefaultWindow: 200000},
	{Match: "claude-sonnet-4", InputPer1M: 3.0, OutputPer1M: 15.0, CacheReadPer1M: 0.3, CacheWrite1M: 3.75, DefaultWindow: 200000},
	{Match: "claude-3-7-sonnet", InputPer1M: 3.0, OutputPer1M: 15.0, CacheReadPer1M: 0.3, CacheWrite1M: 3.75, DefaultWindow: 200000},
	{Match: "claude-3-5-sonnet", InputPer1M: 3.0, OutputPer1M: 15.0, CacheReadPer1M: 0.3, CacheWrite1M: 3.75, DefaultWindow: 200000},
	{Match: "claude-haiku-4", InputPer1M: 0.8, OutputPer1M: 4.0, CacheReadPer1M: 0.08, CacheWrite1M: 1.0, DefaultWindow: 200000},
	{Match: "claude-3-5-haiku", InputPer1M: 0.8, OutputPer1M: 4.0, CacheReadPer1M: 0.08, CacheWrite1M: 1.0, DefaultWindow: 200000},
	{Match: "opus", InputPer1M: 15.0, OutputPer1M: 75.0, CacheReadPer1M: 1.5, CacheWrite1M: 18.75, DefaultWindow: 200000},
	{Match: "sonnet", InputPer1M: 3.0, OutputPer1M: 15.0, CacheReadPer1M: 0.3, CacheWrite1M: 3.75, DefaultWindow: 200000},
	{Match: "haiku", InputPer1M: 0.8, OutputPer1M: 4.0, CacheReadPer1M: 0.08, CacheWrite1M: 1.0, DefaultWindow: 200000},
	// OpenAI / Codex
	{Match: "gpt-5.4", InputPer1M: 2.0, OutputPer1M: 12.0, CacheReadPer1M: 0.2, CacheWrite1M: 2.0, DefaultWindow: 400000},
	{Match: "gpt-5-mini", InputPer1M: 0.25, OutputPer1M: 2.0, CacheReadPer1M: 0.025, CacheWrite1M: 0.25, DefaultWindow: 272000},
	{Match: "gpt-5.3-codex", InputPer1M: 1.75, OutputPer1M: 14.0, CacheReadPer1M: 0.175, CacheWrite1M: 1.75, DefaultWindow: 272000},
	{Match: "gpt-5.2-codex", InputPer1M: 1.75, OutputPer1M: 14.0, CacheReadPer1M: 0.175, CacheWrite1M: 1.75, DefaultWindow: 272000},
	{Match: "gpt-5", InputPer1M: 1.25, OutputPer1M: 10.0, CacheReadPer1M: 0.125, CacheWrite1M: 1.25, DefaultWindow: 272000},
	{Match: "codex-mini", InputPer1M: 1.5, OutputPer1M: 6.0, CacheReadPer1M: 0.375, CacheWrite1M: 1.5, DefaultWindow: 200000},
	{Match: "codex", InputPer1M: 2.0, OutputPer1M: 8.0, CacheReadPer1M: 0.5, CacheWrite1M: 2.0, DefaultWindow: 272000},
	{Match: "o4-mini", InputPer1M: 1.1, OutputPer1M: 4.4, CacheReadPer1M: 0.275, CacheWrite1M: 1.1, DefaultWindow: 200000},
	{Match: "o3", InputPer1M: 2.0, OutputPer1M: 8.0, CacheReadPer1M: 0.5, CacheWrite1M: 2.0, DefaultWindow: 200000},
	{Match: "gpt-4.1-mini", InputPer1M: 0.4, OutputPer1M: 1.6, CacheReadPer1M: 0.1, CacheWrite1M: 0.4, DefaultWindow: 1000000},
	{Match: "gpt-4.1", InputPer1M: 2.0, OutputPer1M: 8.0, CacheReadPer1M: 0.5, CacheWrite1M: 2.0, DefaultWindow: 1000000},
	// Google Gemini / Antigravity
	{Match: "neon", InputPer1M: 2.5, OutputPer1M: 12.0, CacheReadPer1M: 0.25, CacheWrite1M: 2.5, DefaultWindow: 1000000},
	{Match: "carbon", InputPer1M: 1.25, OutputPer1M: 8.0, CacheReadPer1M: 0.15, CacheWrite1M: 1.25, DefaultWindow: 1000000},
	{Match: "hydrogen", InputPer1M: 0.5, OutputPer1M: 2.5, CacheReadPer1M: 0.06, CacheWrite1M: 0.5, DefaultWindow: 1000000},
	{Match: "argon", InputPer1M: 2.5, OutputPer1M: 12.0, CacheReadPer1M: 0.25, CacheWrite1M: 2.5, DefaultWindow: 1000000},
	{Match: "gemini-4", InputPer1M: 2.5, OutputPer1M: 12.0, CacheReadPer1M: 0.25, CacheWrite1M: 2.5, DefaultWindow: 1000000},
	{Match: "gemini-3-flash", InputPer1M: 0.25, OutputPer1M: 1.0, CacheReadPer1M: 0.06, CacheWrite1M: 0.25, DefaultWindow: 1000000},
	{Match: "gemini-3", InputPer1M: 1.25, OutputPer1M: 10.0, CacheReadPer1M: 0.31, CacheWrite1M: 1.25, DefaultWindow: 1000000},
	{Match: "gemini-2.5-pro", InputPer1M: 1.25, OutputPer1M: 10.0, CacheReadPer1M: 0.31, CacheWrite1M: 1.25, DefaultWindow: 1000000},
	{Match: "gemini-2.5-flash", InputPer1M: 0.15, OutputPer1M: 0.6, CacheReadPer1M: 0.0375, CacheWrite1M: 0.15, DefaultWindow: 1000000},
	{Match: "gemini", InputPer1M: 0.5, OutputPer1M: 2.5, CacheReadPer1M: 0.1, CacheWrite1M: 0.5, DefaultWindow: 512000},
	// DeepSeek / Kimi / GLM
	{Match: "deepseek-r1", InputPer1M: 0.55, OutputPer1M: 2.19, CacheReadPer1M: 0.14, CacheWrite1M: 0.55, DefaultWindow: 128000},
	{Match: "deepseek", InputPer1M: 0.27, OutputPer1M: 1.10, CacheReadPer1M: 0.07, CacheWrite1M: 0.27, DefaultWindow: 128000},
	{Match: "kimi", InputPer1M: 0.6, OutputPer1M: 2.5, CacheReadPer1M: 0.15, CacheWrite1M: 0.6, DefaultWindow: 256000},
	{Match: "glm", InputPer1M: 0.5, OutputPer1M: 2.0, CacheReadPer1M: 0.1, CacheWrite1M: 0.5, DefaultWindow: 200000},
}

// Lookup resolves the closest known ModelPrice for model.
// Precedence: user overrides in model-catalog-cache.json > remote synced catalog > built-in defaults.
func Lookup(model string) ModelPrice {
	if cached, ok := LookupCached(model); ok {
		return cached
	}
	norm := strings.ToLower(strings.TrimSpace(model))
	for _, p := range defaultPricingTable {
		if strings.Contains(norm, p.Match) {
			return p
		}
	}
	return ModelPrice{InputPer1M: 1.0, OutputPer1M: 4.0, CacheReadPer1M: 0.1, CacheWrite1M: 1.0, DefaultWindow: 200000}
}

// DefaultContextWindow returns the canonical default context window in tokens.
func DefaultContextWindow(provider, model string) int {
	if strings.TrimSpace(model) != "" {
		return Lookup(model).DefaultWindow
	}
	switch strings.ToLower(strings.TrimSpace(provider)) {
	case "antigravity":
		return 512000
	case "codex":
		return 272000
	case "claude":
		return 200000
	default:
		return 200000
	}
}

// EstimateCostUSD computes estimated USD spend for one token usage record.
func EstimateCostUSD(model string, inTok, outTok, cacheRead, cacheWrite int64) float64 {
	p := Lookup(model)
	cost := (float64(inTok) * p.InputPer1M / 1_000_000) +
		(float64(outTok) * p.OutputPer1M / 1_000_000) +
		(float64(cacheRead) * p.CacheReadPer1M / 1_000_000) +
		(float64(cacheWrite) * p.CacheWrite1M / 1_000_000)
	if cost < 0 || math.IsNaN(cost) || math.IsInf(cost, 0) {
		return 0
	}
	return cost
}

// EstimateCacheSavingsUSD estimates USD saved compared to paying full input
// price for cached token reads.
func EstimateCacheSavingsUSD(model string, cacheRead int64) float64 {
	if cacheRead <= 0 {
		return 0
	}
	p := Lookup(model)
	diff := p.InputPer1M - p.CacheReadPer1M
	if diff <= 0 {
		return 0
	}
	return float64(cacheRead) * diff / 1_000_000
}

// FormatCompactTokens formats token counts using lowercase k/M suffixes.
func FormatCompactTokens(n int64) string {
	switch {
	case n >= 1_000_000:
		return fmt.Sprintf("%.2fM", float64(n)/1_000_000)
	case n >= 1000:
		return fmt.Sprintf("%.1fk", float64(n)/1000)
	default:
		if n < 0 {
			n = 0
		}
		return fmt.Sprintf("%d", n)
	}
}

// FormatCompactTokensUpper formats token counts using uppercase K/M suffixes.
func FormatCompactTokensUpper(n int64) string {
	switch {
	case n >= 1_000_000:
		return fmt.Sprintf("%.2fM", float64(n)/1_000_000)
	case n >= 1_000:
		return fmt.Sprintf("%.1fK", float64(n)/1_000)
	default:
		return fmt.Sprintf("%d", n)
	}
}

// FormatUSD formats a USD amount with adaptive precision for small per-step costs.
func FormatUSD(v float64) string {
	if v <= 0 {
		return "$0.000"
	}
	if v < 0.001 {
		return fmt.Sprintf("$%.4f", v)
	}
	if v < 10 {
		return fmt.Sprintf("$%.3f", v)
	}
	return fmt.Sprintf("$%.2f", v)
}

// FormatDurationSec formats millisecond durations as compact seconds or m+s.
func FormatDurationSec(ms int64) string {
	if ms <= 0 {
		return "—"
	}
	sec := float64(ms) / 1000.0
	if sec < 60 {
		return fmt.Sprintf("%.1fs", sec)
	}
	m := int(sec) / 60
	rem := sec - float64(m*60)
	return fmt.Sprintf("%dm%.0fs", m, rem)
}

// FormatTPS formats generation throughput as "42.5 tok/s".
func FormatTPS(tps float64) string {
	if tps <= 0 {
		return "—"
	}
	return fmt.Sprintf("%.1f tok/s", tps)
}

// FormatShortTPS formats compact status-bar throughput as "42.5 t/s".
func FormatShortTPS(tps float64) string {
	if tps <= 0 {
		return ""
	}
	return fmt.Sprintf("%.1f t/s", tps)
}

// FormatPercent formats percentages clamped to [0, 100].
func FormatPercent(pct float64) string {
	if pct <= 0 {
		return "0%"
	}
	if pct >= 100 {
		return "100%"
	}
	if math.Abs(pct-math.Round(pct)) < 0.05 {
		return fmt.Sprintf("%.0f%%", math.Round(pct))
	}
	return fmt.Sprintf("%.1f%%", pct)
}

// FormatShortModel normalizes verbose provider model identifiers to compact display labels.
func FormatShortModel(model string) string {
	m := strings.TrimSpace(model)
	if m == "" {
		return "—"
	}
	low := strings.ToLower(m)
	low = strings.TrimPrefix(low, "model_google_")
	low = strings.TrimPrefix(low, "model_openai_")
	low = strings.TrimPrefix(low, "model_")
	low = strings.ReplaceAll(low, "_", "-")
	low = strings.TrimPrefix(low, "models/")
	if strings.HasPrefix(low, "gemini-4-") {
		low = strings.TrimPrefix(low, "gemini-4-")
		if !strings.Contains(low, "-4") {
			if idx := strings.IndexByte(low, '-'); idx > 0 {
				low = low[:idx] + "-4" + low[idx:]
			} else {
				low += "-4"
			}
		}
	}
	low = strings.TrimPrefix(low, "gemini-")
	if len(low) > 18 {
		return low[:17] + "…"
	}
	return low
}

// FirstNonEmpty returns the first trimmed non-empty string in vals.
func FirstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
}

// TruncateRunes trims s and clips it to at most maxLen Unicode runes,
// appending an ellipsis when truncated.
func TruncateRunes(s string, maxLen int) string {
	r := []rune(strings.TrimSpace(s))
	if maxLen <= 0 || len(r) <= maxLen {
		return string(r)
	}
	if maxLen <= 1 {
		return string(r[:maxLen])
	}
	return string(r[:maxLen-1]) + "…"
}

// CalcPercent returns num/den as a percentage clamped to [0, 100].
func CalcPercent(num, den int) float64 {
	if den <= 0 || num <= 0 {
		return 0
	}
	p := float64(num) * 100.0 / float64(den)
	if p > 100 {
		return 100
	}
	return p
}
