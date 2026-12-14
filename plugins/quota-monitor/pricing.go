package main

import "github.com/wfu/mycode/sdk/plugin-go/pricing"

func estimateCostUSD(model string, inTok, outTok, cacheRead, cacheWrite int64) float64 {
	return pricing.EstimateCostUSD(model, inTok, outTok, cacheRead, cacheWrite)
}

func estimateCacheSavingsUSD(model string, cacheRead int64) float64 {
	return pricing.EstimateCacheSavingsUSD(model, cacheRead)
}
