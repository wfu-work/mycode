package main

import "github.com/wfu/mycode/sdk/plugin-go/pricing"

func estimateCostUSD(model string, inTok, outTok, cacheRead, cacheWrite int64) float64 {
	return pricing.EstimateCostUSD(model, inTok, outTok, cacheRead, cacheWrite)
}

func estimateCacheSavingsUSD(model string, cacheRead int64) float64 {
	return pricing.EstimateCacheSavingsUSD(model, cacheRead)
}

func formatCompactTokens(n int) string          { return pricing.FormatCompactTokens(int64(n)) }
func formatUSD(v float64) string                { return pricing.FormatUSD(v) }
func formatPercent(pct float64) string          { return pricing.FormatPercent(pct) }
func formatDurationSec(ms int64) string         { return pricing.FormatDurationSec(ms) }
func formatTPS(tps float64) string              { return pricing.FormatTPS(tps) }
func formatShortTPS(tps float64) string         { return pricing.FormatShortTPS(tps) }
func formatShortModel(model string) string         { return pricing.FormatShortModel(model) }
func formatDisplayModel(model string) string       { return pricing.FormatDisplayModel(model) }
func formatEffortLabel(effort string) string       { return pricing.FormatEffortLabel(effort) }
func formatModelWithEffort(m, eff string) string   { return pricing.FormatModelWithEffort(m, eff) }
func splitModelAndEffort(m, eff string) (string, string) {
	return pricing.SplitModelAndEffort(m, eff)
}
func canonicalModelKey(model string) string { return pricing.CanonicalModelKey(model) }
func sameModelFamily(a, b string) bool      { return pricing.SameModelFamily(a, b) }
func hasKnownDisplayName(model string) bool { return pricing.HasKnownDisplayName(model) }
func truncateRunes(s string, maxLen int) string { return pricing.TruncateRunes(s, maxLen) }
func calcPct(num, den int) float64              { return pricing.CalcPercent(num, den) }
func firstNonEmpty(vals ...string) string       { return pricing.FirstNonEmpty(vals...) }
