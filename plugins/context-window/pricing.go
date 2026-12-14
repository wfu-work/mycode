package main

import "github.com/wfu/mycode/sdk/plugin-go/pricing"

func defaultContextWindow(provider, model string) int {
	return pricing.DefaultContextWindow(provider, model)
}

func estimateCostUSD(model string, inTok, outTok, cacheRead, cacheWrite int64) float64 {
	return pricing.EstimateCostUSD(model, inTok, outTok, cacheRead, cacheWrite)
}

func estimateCacheSavingsUSD(model string, cacheRead int64) float64 {
	return pricing.EstimateCacheSavingsUSD(model, cacheRead)
}

func formatCompactTokens(n int) string          { return pricing.FormatCompactTokens(int64(n)) }
func formatUSD(v float64) string                { return pricing.FormatUSD(v) }
func formatDurationSec(ms int64) string         { return pricing.FormatDurationSec(ms) }
func formatTPS(tps float64) string              { return pricing.FormatTPS(tps) }
func formatShortTPS(tps float64) string         { return pricing.FormatShortTPS(tps) }
func formatShortModel(raw string) string        { return pricing.FormatShortModel(raw) }
func formatPercent(pct float64) string          { return pricing.FormatPercent(pct) }
func firstNonEmpty(vals ...string) string       { return pricing.FirstNonEmpty(vals...) }
func truncateRunes(s string, maxLen int) string { return pricing.TruncateRunes(s, maxLen) }
func calcPct(num, den int) float64              { return pricing.CalcPercent(num, den) }
