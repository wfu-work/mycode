package main

import (
	"fmt"
	"math"
	"strings"
)

type modelPrice struct {
	Match          string
	InputPer1M     float64
	OutputPer1M    float64
	CacheReadPer1M float64
	CacheWrite1M   float64
	DefaultWindow  int
}

var modelPricingTable = []modelPrice{
	// Anthropic Claude
	{Match: "claude-opus-5", InputPer1M: 15.0, OutputPer1M: 75.0, CacheReadPer1M: 1.5, CacheWrite1M: 18.75, DefaultWindow: 200000},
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
	{Match: "gpt-5-mini", InputPer1M: 0.25, OutputPer1M: 2.0, CacheReadPer1M: 0.025, CacheWrite1M: 0.25, DefaultWindow: 272000},
	{Match: "gpt-5.3-codex", InputPer1M: 1.75, OutputPer1M: 14.0, CacheReadPer1M: 0.175, CacheWrite1M: 1.75, DefaultWindow: 272000},
	{Match: "gpt-5.2-codex", InputPer1M: 1.75, OutputPer1M: 14.0, CacheReadPer1M: 0.175, CacheWrite1M: 1.75, DefaultWindow: 272000},
	{Match: "gpt-5", InputPer1M: 1.25, OutputPer1M: 10.0, CacheReadPer1M: 0.125, CacheWrite1M: 1.25, DefaultWindow: 272000},
	{Match: "codex-mini", InputPer1M: 1.5, OutputPer1M: 6.0, CacheReadPer1M: 0.375, CacheWrite1M: 1.5, DefaultWindow: 200000},
	{Match: "codex", InputPer1M: 2.0, OutputPer1M: 8.0, CacheReadPer1M: 0.5, CacheWrite1M: 2.0, DefaultWindow: 272000},
	{Match: "o4-mini", InputPer1M: 1.1, OutputPer1M: 4.4, CacheReadPer1M: 0.275, CacheWrite1M: 1.1, DefaultWindow: 200000},
	{Match: "o3", InputPer1M: 2.0, OutputPer1M: 8.0, CacheReadPer1M: 0.5, CacheWrite1M: 2.0, DefaultWindow: 200000},
	{Match: "gpt-4.1", InputPer1M: 2.0, OutputPer1M: 8.0, CacheReadPer1M: 0.5, CacheWrite1M: 2.0, DefaultWindow: 1000000},
	// Google Gemini / Antigravity
	{Match: "neon", InputPer1M: 2.5, OutputPer1M: 12.0, CacheReadPer1M: 0.25, CacheWrite1M: 2.5, DefaultWindow: 512000},
	{Match: "gemini-4", InputPer1M: 2.5, OutputPer1M: 12.0, CacheReadPer1M: 0.25, CacheWrite1M: 2.5, DefaultWindow: 512000},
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

func lookupModelPrice(model string) modelPrice {
	norm := strings.ToLower(strings.TrimSpace(model))
	for _, p := range modelPricingTable {
		if strings.Contains(norm, p.Match) {
			return p
		}
	}
	return modelPrice{InputPer1M: 1.0, OutputPer1M: 4.0, CacheReadPer1M: 0.1, CacheWrite1M: 1.0, DefaultWindow: 200000}
}

func defaultContextWindow(provider, model string) int {
	if strings.TrimSpace(model) != "" {
		return lookupModelPrice(model).DefaultWindow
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

func estimateCostUSD(model string, inTok, outTok, cacheRead, cacheWrite int64) float64 {
	p := lookupModelPrice(model)
	cost := (float64(inTok) * p.InputPer1M / 1_000_000) +
		(float64(outTok) * p.OutputPer1M / 1_000_000) +
		(float64(cacheRead) * p.CacheReadPer1M / 1_000_000) +
		(float64(cacheWrite) * p.CacheWrite1M / 1_000_000)
	if cost < 0 || math.IsNaN(cost) || math.IsInf(cost, 0) {
		return 0
	}
	return cost
}

func estimateCacheSavingsUSD(model string, cacheRead int64) float64 {
	if cacheRead <= 0 {
		return 0
	}
	p := lookupModelPrice(model)
	diff := p.InputPer1M - p.CacheReadPer1M
	if diff <= 0 {
		return 0
	}
	return float64(cacheRead) * diff / 1_000_000
}

func formatCompactTokens(n int) string {
	switch {
	case n >= 1_000_000:
		return fmt.Sprintf("%.2fM", float64(n)/1_000_000)
	case n >= 1000:
		return fmt.Sprintf("%.1fk", float64(n)/1000)
	default:
		return fmt.Sprintf("%d", max(0, n))
	}
}

func formatUSD(v float64) string {
	if v <= 0 {
		return "$0.000"
	}
	if v < 0.001 {
		return fmt.Sprintf("$%.4f", v)
	}
	if v < 1.0 {
		return fmt.Sprintf("$%.3f", v)
	}
	return fmt.Sprintf("$%.2f", v)
}

func formatDurationSec(ms int64) string {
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

func formatTPS(tps float64) string {
	if tps <= 0 {
		return "—"
	}
	return fmt.Sprintf("%.1f tok/s", tps)
}

func formatShortTPS(tps float64) string {
	if tps <= 0 {
		return ""
	}
	return fmt.Sprintf("%.1f t/s", tps)
}

func formatShortModel(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "—"
	}
	lower := strings.ToLower(s)
	for _, prefix := range []string{"models/", "gemini-", "claude-", "openai/"} {
		if strings.HasPrefix(lower, prefix) && len(s) > len(prefix) {
			s = s[len(prefix):]
			lower = strings.ToLower(s)
			break
		}
	}
	if len(s) > 18 {
		return s[:17] + "…"
	}
	return s
}

func formatPercent(pct float64) string {
	if pct <= 0 {
		return "0%"
	}
	if pct >= 100 {
		return "100%"
	}
	if pct >= 10 && math.Abs(pct-math.Round(pct)) < 0.05 {
		return fmt.Sprintf("%.0f%%", math.Round(pct))
	}
	return fmt.Sprintf("%.1f%%", pct)
}
