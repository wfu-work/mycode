package mycodeui

import "github.com/wfu/mycode/sdk/plugin-go/pricing"

const sharedModelCatalogCacheFile = pricing.CatalogCacheFilename

type usageModelPrice = pricing.ModelPrice

func usageLookupPrice(model string) usageModelPrice {
	return pricing.Lookup(model)
}

func usageEstimateCostUSD(model string, uncachedIn, outTok, cacheRead, cacheWrite int64) float64 {
	return pricing.EstimateCostUSD(model, uncachedIn, outTok, cacheRead, cacheWrite)
}

func usageEstimateCacheSavingsUSD(model string, cacheRead int64) float64 {
	return pricing.EstimateCacheSavingsUSD(model, cacheRead)
}
