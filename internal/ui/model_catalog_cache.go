package mycodeui

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"mycode/internal/config"
)

const sharedModelCatalogCacheFile = "model-catalog-cache.json"

type sharedCatalogModel struct {
	ID              string  `json:"id"`
	ContextWindow   int     `json:"context_window"`
	InputPer1M      float64 `json:"input_per_1m"`
	OutputPer1M     float64 `json:"output_per_1m"`
	CacheReadPer1M  float64 `json:"cache_read_per_1m"`
	CacheWritePer1M float64 `json:"cache_write_per_1m"`
}

type sharedCatalogCache struct {
	Models    []sharedCatalogModel `json:"models"`
	Overrides []sharedCatalogModel `json:"overrides"`
}

type compiledHostCatalog struct {
	overrideExact map[string]usageModelPrice
	overrideList  []usageModelPrice
	remoteExact   map[string]usageModelPrice
	remoteList    []usageModelPrice
}

var (
	hostCatalogMu        sync.RWMutex
	hostCatalogLastCheck time.Time
	hostCatalogLastPath  string
	hostCatalogLastMod   time.Time
	hostCatalogLastSize  int64
	hostCatalogCompiled  *compiledHostCatalog
	hostCatalogPathFn    = defaultHostModelCatalogPath
)

func defaultHostModelCatalogPath() string {
	dir, err := config.DataDir()
	if err != nil || strings.TrimSpace(dir) == "" {
		return ""
	}
	return filepath.Join(dir, sharedModelCatalogCacheFile)
}

func loadHostCatalogIndex() *compiledHostCatalog {
	now := time.Now()
	hostCatalogMu.RLock()
	pathFn := hostCatalogPathFn
	if now.Sub(hostCatalogLastCheck) < 2*time.Second {
		idx := hostCatalogCompiled
		hostCatalogMu.RUnlock()
		return idx
	}
	hostCatalogMu.RUnlock()

	path := pathFn()
	if path == "" {
		return nil
	}
	st, err := os.Stat(path)

	hostCatalogMu.Lock()
	defer hostCatalogMu.Unlock()
	hostCatalogLastCheck = now
	if err != nil || st.IsDir() {
		if hostCatalogLastPath == path {
			hostCatalogCompiled = nil
			hostCatalogLastMod = time.Time{}
			hostCatalogLastSize = 0
		}
		return nil
	}
	if hostCatalogCompiled != nil &&
		hostCatalogLastPath == path &&
		st.ModTime().Equal(hostCatalogLastMod) &&
		st.Size() == hostCatalogLastSize {
		return hostCatalogCompiled
	}
	raw, rerr := os.ReadFile(path)
	if rerr != nil {
		return hostCatalogCompiled
	}
	var c sharedCatalogCache
	if jerr := json.Unmarshal(raw, &c); jerr != nil {
		return hostCatalogCompiled
	}
	idx := compileHostCatalog(c)
	hostCatalogLastPath = path
	hostCatalogLastMod = st.ModTime()
	hostCatalogLastSize = st.Size()
	hostCatalogCompiled = idx
	return idx
}

func compileHostCatalog(c sharedCatalogCache) *compiledHostCatalog {
	idx := &compiledHostCatalog{
		overrideExact: make(map[string]usageModelPrice, len(c.Overrides)*2),
		remoteExact:   make(map[string]usageModelPrice, len(c.Models)*2),
	}
	add := func(exact map[string]usageModelPrice, list *[]usageModelPrice, m sharedCatalogModel) {
		id := normalizeCatalogModelID(m.ID)
		if id == "" || (m.InputPer1M <= 0 && m.OutputPer1M <= 0) {
			return
		}
		cr := m.CacheReadPer1M
		if cr <= 0 && m.InputPer1M > 0 {
			cr = m.InputPer1M * 0.1
		}
		cw := m.CacheWritePer1M
		if cw <= 0 && m.InputPer1M > 0 {
			cw = m.InputPer1M
		}
		mp := usageModelPrice{
			match:          id,
			inputPer1M:     m.InputPer1M,
			outputPer1M:    m.OutputPer1M,
			cacheReadPer1M: cr,
			cacheWrite1M:   cw,
		}
		if _, ok := exact[id]; !ok {
			exact[id] = mp
		}
		if slash := strings.IndexByte(id, '/'); slash > 0 && slash+1 < len(id) {
			short := id[slash+1:]
			if _, ok := exact[short]; !ok {
				smp := mp
				smp.match = short
				exact[short] = smp
			}
		}
		*list = append(*list, mp)
	}
	for _, m := range c.Overrides {
		add(idx.overrideExact, &idx.overrideList, m)
	}
	for _, m := range c.Models {
		add(idx.remoteExact, &idx.remoteList, m)
	}
	sort.SliceStable(idx.overrideList, func(i, j int) bool { return len(idx.overrideList[i].match) > len(idx.overrideList[j].match) })
	sort.SliceStable(idx.remoteList, func(i, j int) bool { return len(idx.remoteList[i].match) > len(idx.remoteList[j].match) })
	return idx
}

func normalizeCatalogModelID(model string) string {
	s := strings.ToLower(strings.TrimSpace(model))
	s = strings.TrimPrefix(s, "models/")
	s = strings.TrimPrefix(s, "model_google_")
	s = strings.TrimPrefix(s, "model_openai_")
	s = strings.TrimPrefix(s, "model_")
	s = strings.ReplaceAll(s, "_", "-")
	return s
}

func lookupHostPriceIn(norm string, exact map[string]usageModelPrice, list []usageModelPrice) (usageModelPrice, bool) {
	if len(exact) == 0 && len(list) == 0 {
		return usageModelPrice{}, false
	}
	if mp, ok := exact[norm]; ok {
		return mp, true
	}
	if slash := strings.IndexByte(norm, '/'); slash > 0 && slash+1 < len(norm) {
		if mp, ok := exact[norm[slash+1:]]; ok {
			return mp, true
		}
	}
	for _, suf := range []string{"-xhigh", "-high", "-medium", "-low", "-max"} {
		if strings.HasSuffix(norm, suf) {
			if mp, ok := exact[strings.TrimSuffix(norm, suf)]; ok {
				return mp, true
			}
		}
	}
	for _, mp := range list {
		if len(mp.match) >= 4 && strings.Contains(norm, mp.match) {
			return mp, true
		}
	}
	return usageModelPrice{}, false
}

func usageLookupCachedCatalogPrice(model string) (usageModelPrice, bool) {
	norm := normalizeCatalogModelID(model)
	if norm == "" {
		return usageModelPrice{}, false
	}
	idx := loadHostCatalogIndex()
	if idx == nil {
		return usageModelPrice{}, false
	}
	if mp, ok := lookupHostPriceIn(norm, idx.overrideExact, idx.overrideList); ok {
		return mp, true
	}
	if mp, ok := lookupHostPriceIn(norm, idx.remoteExact, idx.remoteList); ok {
		return mp, true
	}
	return usageModelPrice{}, false
}
