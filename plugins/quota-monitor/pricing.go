package main

import "strings"

// modelPrice holds per-1M-token USD pricing for input, output, cache-read, and cache-write tokens.
type modelPrice struct {
	Match          string
	InputPer1M     float64
	OutputPer1M    float64
	CacheReadPer1M float64
	CacheWrite1M   float64
}

var modelPricingTable = []modelPrice{
	// Anthropic Claude
	{Match: "claude-opus-5", InputPer1M: 15.0, OutputPer1M: 75.0, CacheReadPer1M: 1.5, CacheWrite1M: 18.75},
	{Match: "claude-opus-4", InputPer1M: 15.0, OutputPer1M: 75.0, CacheReadPer1M: 1.5, CacheWrite1M: 18.75},
	{Match: "claude-fable", InputPer1M: 3.0, OutputPer1M: 15.0, CacheReadPer1M: 0.3, CacheWrite1M: 3.75},
	{Match: "claude-sonnet-4", InputPer1M: 3.0, OutputPer1M: 15.0, CacheReadPer1M: 0.3, CacheWrite1M: 3.75},
	{Match: "claude-3-7-sonnet", InputPer1M: 3.0, OutputPer1M: 15.0, CacheReadPer1M: 0.3, CacheWrite1M: 3.75},
	{Match: "claude-3-5-sonnet", InputPer1M: 3.0, OutputPer1M: 15.0, CacheReadPer1M: 0.3, CacheWrite1M: 3.75},
	{Match: "claude-haiku-4", InputPer1M: 0.8, OutputPer1M: 4.0, CacheReadPer1M: 0.08, CacheWrite1M: 1.0},
	{Match: "claude-3-5-haiku", InputPer1M: 0.8, OutputPer1M: 4.0, CacheReadPer1M: 0.08, CacheWrite1M: 1.0},
	{Match: "opus", InputPer1M: 15.0, OutputPer1M: 75.0, CacheReadPer1M: 1.5, CacheWrite1M: 18.75},
	{Match: "sonnet", InputPer1M: 3.0, OutputPer1M: 15.0, CacheReadPer1M: 0.3, CacheWrite1M: 3.75},
	{Match: "haiku", InputPer1M: 0.8, OutputPer1M: 4.0, CacheReadPer1M: 0.08, CacheWrite1M: 1.0},
	// OpenAI / Codex
	{Match: "gpt-5-mini", InputPer1M: 0.25, OutputPer1M: 2.0, CacheReadPer1M: 0.025, CacheWrite1M: 0.25},
	{Match: "gpt-5.3-codex", InputPer1M: 1.75, OutputPer1M: 14.0, CacheReadPer1M: 0.175, CacheWrite1M: 1.75},
	{Match: "gpt-5.2-codex", InputPer1M: 1.75, OutputPer1M: 14.0, CacheReadPer1M: 0.175, CacheWrite1M: 1.75},
	{Match: "gpt-5", InputPer1M: 1.25, OutputPer1M: 10.0, CacheReadPer1M: 0.125, CacheWrite1M: 1.25},
	{Match: "codex-mini", InputPer1M: 1.5, OutputPer1M: 6.0, CacheReadPer1M: 0.375, CacheWrite1M: 1.5},
	{Match: "codex", InputPer1M: 2.0, OutputPer1M: 8.0, CacheReadPer1M: 0.5, CacheWrite1M: 2.0},
	{Match: "o4-mini", InputPer1M: 1.1, OutputPer1M: 4.4, CacheReadPer1M: 0.275, CacheWrite1M: 1.1},
	{Match: "o3", InputPer1M: 2.0, OutputPer1M: 8.0, CacheReadPer1M: 0.5, CacheWrite1M: 2.0},
	{Match: "gpt-4.1-mini", InputPer1M: 0.4, OutputPer1M: 1.6, CacheReadPer1M: 0.1, CacheWrite1M: 0.4},
	{Match: "gpt-4.1", InputPer1M: 2.0, OutputPer1M: 8.0, CacheReadPer1M: 0.5, CacheWrite1M: 2.0},
	// Google Gemini / Antigravity
	{Match: "gemini-4-neon", InputPer1M: 2.5, OutputPer1M: 12.0, CacheReadPer1M: 0.25, CacheWrite1M: 2.5},
	{Match: "gemini-4", InputPer1M: 2.5, OutputPer1M: 12.0, CacheReadPer1M: 0.25, CacheWrite1M: 2.5},
	{Match: "gemini-2.5-pro", InputPer1M: 1.25, OutputPer1M: 10.0, CacheReadPer1M: 0.31, CacheWrite1M: 1.25},
	{Match: "gemini-2.5-flash", InputPer1M: 0.15, OutputPer1M: 0.6, CacheReadPer1M: 0.0375, CacheWrite1M: 0.15},
	{Match: "gemini-3-flash", InputPer1M: 0.25, OutputPer1M: 1.0, CacheReadPer1M: 0.06, CacheWrite1M: 0.25},
	{Match: "gemini-3", InputPer1M: 1.25, OutputPer1M: 10.0, CacheReadPer1M: 0.31, CacheWrite1M: 1.25},
	{Match: "gemini", InputPer1M: 0.5, OutputPer1M: 2.5, CacheReadPer1M: 0.1, CacheWrite1M: 0.5},
	// DeepSeek / Kimi / GLM
	{Match: "deepseek-r1", InputPer1M: 0.55, OutputPer1M: 2.19, CacheReadPer1M: 0.14, CacheWrite1M: 0.55},
	{Match: "deepseek", InputPer1M: 0.27, OutputPer1M: 1.10, CacheReadPer1M: 0.07, CacheWrite1M: 0.27},
	{Match: "kimi", InputPer1M: 0.6, OutputPer1M: 2.5, CacheReadPer1M: 0.15, CacheWrite1M: 0.6},
	{Match: "glm", InputPer1M: 0.5, OutputPer1M: 2.0, CacheReadPer1M: 0.1, CacheWrite1M: 0.5},
}

func lookupModelPrice(model string) modelPrice {
	norm := strings.ToLower(strings.TrimSpace(model))
	for _, p := range modelPricingTable {
		if strings.Contains(norm, p.Match) {
			return p
		}
	}
	return modelPrice{InputPer1M: 1.0, OutputPer1M: 4.0, CacheReadPer1M: 0.1, CacheWrite1M: 1.0}
}

// estimateCostUSD computes estimated USD spend for one token usage record.
func estimateCostUSD(model string, inTok, outTok, cacheRead, cacheWrite int64) float64 {
	p := lookupModelPrice(model)
	cost := (float64(inTok) * p.InputPer1M / 1_000_000) +
		(float64(outTok) * p.OutputPer1M / 1_000_000) +
		(float64(cacheRead) * p.CacheReadPer1M / 1_000_000) +
		(float64(cacheWrite) * p.CacheWrite1M / 1_000_000)
	if cost < 0 {
		return 0
	}
	return cost
}

// estimateCacheSavingsUSD estimates USD saved compared to paying full input price for cached reads.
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
