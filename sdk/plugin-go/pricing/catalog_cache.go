package pricing

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	// CatalogCacheSchemaVersion identifies the shared model catalog cache JSON format.
	CatalogCacheSchemaVersion = 1
	// CatalogCacheFilename is stored under MyCode's persistent DataDir so the
	// model-catalog plugin writes once and Desktop + sibling plugins read with zero RPC.
	CatalogCacheFilename = "model-catalog-cache.json"
)

// CatalogModel represents one normalized model entry synced from remote registries
// (models.dev / LiteLLM / custom URL), built-in defaults, or user overrides.
type CatalogModel struct {
	ID              string  `json:"id"`
	Name            string  `json:"name"`
	Provider        string  `json:"provider"`
	ProviderName    string  `json:"provider_name"`
	Family          string  `json:"family,omitempty"`
	ContextWindow   int     `json:"context_window"`
	MaxOutput       int     `json:"max_output,omitempty"`
	InputPer1M      float64 `json:"input_per_1m"`
	OutputPer1M     float64 `json:"output_per_1m"`
	CacheReadPer1M  float64 `json:"cache_read_per_1m,omitempty"`
	CacheWritePer1M float64 `json:"cache_write_per_1m,omitempty"`
	Reasoning       bool    `json:"reasoning,omitempty"`
	Vision          bool    `json:"vision,omitempty"`
	ToolCall        bool    `json:"tool_call,omitempty"`
	OpenWeights     bool    `json:"open_weights,omitempty"`
	ReleaseDate     string  `json:"release_date,omitempty"`
	Source          string  `json:"source,omitempty"`
	Deprecated      bool    `json:"deprecated,omitempty"`
}

// CatalogCache is the on-disk shared snapshot written atomically by the
// mycode-model-catalog plugin and read hot-reloaded by pricing.Lookup.
type CatalogCache struct {
	SchemaVersion int            `json:"schema_version"`
	Source        string         `json:"source"`
	UpdatedAt     string         `json:"updated_at"`
	ETag          string         `json:"etag,omitempty"`
	Models        []CatalogModel `json:"models"`
	Overrides     []CatalogModel `json:"overrides,omitempty"`
}

// DefaultDataDir resolves MyCode's persistent data directory consistently across
// Desktop host and L2 Sidecar plugins (honoring MYCODE_HOME and MYCODE_DEV).
func DefaultDataDir() string {
	if custom := strings.TrimSpace(os.Getenv("MYCODE_HOME")); custom != "" {
		if custom == "~" || strings.HasPrefix(custom, "~/") || strings.HasPrefix(custom, `~\`) {
			if home, err := os.UserHomeDir(); err == nil && home != "" {
				if custom == "~" {
					custom = home
				} else {
					custom = filepath.Join(home, custom[2:])
				}
			}
		}
		if abs, err := filepath.Abs(custom); err == nil {
			return abs
		}
		return filepath.Clean(custom)
	}
	dir, err := os.UserConfigDir()
	if err != nil || strings.TrimSpace(dir) == "" {
		if home, herr := os.UserHomeDir(); herr == nil && home != "" {
			return filepath.Join(home, ".mycode")
		}
		return os.TempDir()
	}
	sub := "mycode"
	switch strings.ToLower(strings.TrimSpace(os.Getenv("MYCODE_DEV"))) {
	case "1", "true", "yes", "on":
		sub = "mycode-dev"
	}
	return filepath.Join(dir, sub)
}

// DefaultCachePath returns the canonical shared model-catalog-cache.json path.
func DefaultCachePath() string {
	return filepath.Join(DefaultDataDir(), CatalogCacheFilename)
}

// SaveCatalogCache atomically writes cache to path via temp file + rename.
func SaveCatalogCache(path string, cache CatalogCache) error {
	if strings.TrimSpace(path) == "" {
		path = DefaultCachePath()
	}
	if cache.SchemaVersion == 0 {
		cache.SchemaVersion = CatalogCacheSchemaVersion
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(cache, "", "  ")
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	InvalidateCatalogCache()
	return nil
}

// LoadCatalogCache reads and parses a CatalogCache JSON file from path.
func LoadCatalogCache(path string) (CatalogCache, error) {
	if strings.TrimSpace(path) == "" {
		path = DefaultCachePath()
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return CatalogCache{}, err
	}
	var c CatalogCache
	if err := json.Unmarshal(raw, &c); err != nil {
		return CatalogCache{}, err
	}
	return c, nil
}

type compiledCatalogIndex struct {
	overrideExact map[string]ModelPrice
	overrideList  []ModelPrice
	overrideNames map[string]string
	remoteExact   map[string]ModelPrice
	remoteList    []ModelPrice
	remoteNames   map[string]string
}

var (
	catalogCacheMu        sync.RWMutex
	catalogCachePathFn    = DefaultCachePath
	catalogCacheLastCheck time.Time
	catalogCacheLastPath  string
	catalogCacheLastMod   time.Time
	catalogCacheLastSize  int64
	catalogCacheCompiled  *compiledCatalogIndex
	catalogStatInterval   = 2 * time.Second
)

// InvalidateCatalogCache forces the next Lookup call to re-stat and reload the
// shared model-catalog-cache.json file immediately.
func InvalidateCatalogCache() {
	catalogCacheMu.Lock()
	catalogCacheLastCheck = time.Time{}
	catalogCacheLastMod = time.Time{}
	catalogCacheLastSize = -1
	catalogCacheMu.Unlock()
}

// SetCatalogCachePathForTest overrides the cache path resolution during tests.
func SetCatalogCachePathForTest(fn func() string) (restore func()) {
	catalogCacheMu.Lock()
	prev := catalogCachePathFn
	prevInterval := catalogStatInterval
	if fn == nil {
		catalogCachePathFn = DefaultCachePath
	} else {
		catalogCachePathFn = fn
	}
	catalogStatInterval = 0
	catalogCacheLastCheck = time.Time{}
	catalogCacheLastMod = time.Time{}
	catalogCacheLastSize = -1
	catalogCacheCompiled = nil
	catalogCacheMu.Unlock()
	return func() {
		catalogCacheMu.Lock()
		catalogCachePathFn = prev
		catalogStatInterval = prevInterval
		catalogCacheLastCheck = time.Time{}
		catalogCacheLastMod = time.Time{}
		catalogCacheLastSize = -1
		catalogCacheCompiled = nil
		catalogCacheMu.Unlock()
	}
}

func currentCatalogIndex() *compiledCatalogIndex {
	now := time.Now()
	catalogCacheMu.RLock()
	pathFn := catalogCachePathFn
	interval := catalogStatInterval
	if interval > 0 && now.Sub(catalogCacheLastCheck) < interval {
		idx := catalogCacheCompiled
		catalogCacheMu.RUnlock()
		return idx
	}
	catalogCacheMu.RUnlock()

	path := pathFn()
	st, err := os.Stat(path)

	catalogCacheMu.Lock()
	defer catalogCacheMu.Unlock()
	catalogCacheLastCheck = now
	if err != nil || st.IsDir() {
		if catalogCacheLastPath == path {
			catalogCacheCompiled = nil
			catalogCacheLastMod = time.Time{}
			catalogCacheLastSize = 0
		}
		return nil
	}
	if catalogCacheCompiled != nil &&
		catalogCacheLastPath == path &&
		st.ModTime().Equal(catalogCacheLastMod) &&
		st.Size() == catalogCacheLastSize {
		return catalogCacheCompiled
	}
	raw, rerr := os.ReadFile(path)
	if rerr != nil {
		return catalogCacheCompiled
	}
	var c CatalogCache
	if jerr := json.Unmarshal(raw, &c); jerr != nil {
		return catalogCacheCompiled
	}
	idx := compileCatalogCache(c)
	catalogCacheLastPath = path
	catalogCacheLastMod = st.ModTime()
	catalogCacheLastSize = st.Size()
	catalogCacheCompiled = idx
	return idx
}

func compileCatalogCache(c CatalogCache) *compiledCatalogIndex {
	idx := &compiledCatalogIndex{
		overrideExact: make(map[string]ModelPrice, len(c.Overrides)*2),
		overrideNames: make(map[string]string, len(c.Overrides)*2),
		remoteExact:   make(map[string]ModelPrice, len(c.Models)*2),
		remoteNames:   make(map[string]string, len(c.Models)*2),
	}
	addEntry := func(exact map[string]ModelPrice, names map[string]string, list *[]ModelPrice, m CatalogModel) {
		id := normalizeModelKey(m.ID)
		if id == "" {
			return
		}
		if dispName := strings.TrimSpace(m.Name); dispName != "" {
			if _, exists := names[id]; !exists {
				names[id] = dispName
			}
			if slash := strings.IndexByte(id, '/'); slash > 0 && slash+1 < len(id) {
				short := id[slash+1:]
				if _, exists := names[short]; !exists {
					names[short] = dispName
				}
			}
		}
		mp := catalogModelToPrice(m, id)
		if mp.InputPer1M <= 0 && mp.OutputPer1M <= 0 && mp.DefaultWindow <= 0 {
			return
		}
		if _, exists := exact[id]; !exists {
			exact[id] = mp
		}
		if slash := strings.IndexByte(id, '/'); slash > 0 && slash+1 < len(id) {
			short := id[slash+1:]
			if _, exists := exact[short]; !exists {
				shortMP := mp
				shortMP.Match = short
				exact[short] = shortMP
			}
		}
		*list = append(*list, mp)
	}
	for _, m := range c.Overrides {
		addEntry(idx.overrideExact, idx.overrideNames, &idx.overrideList, m)
	}
	for _, m := range c.Models {
		addEntry(idx.remoteExact, idx.remoteNames, &idx.remoteList, m)
	}
	// Longer match keys first so specific variants (e.g. "gpt-5-mini") beat shorter ones ("gpt-5").
	sortByMatchLen := func(list []ModelPrice) {
		sort.SliceStable(list, func(i, j int) bool {
			return len(list[i].Match) > len(list[j].Match)
		})
	}
	sortByMatchLen(idx.overrideList)
	sortByMatchLen(idx.remoteList)
	return idx
}

func catalogModelToPrice(m CatalogModel, normID string) ModelPrice {
	win := m.ContextWindow
	if win <= 0 {
		win = 200000
	}
	cw := m.CacheWritePer1M
	if cw <= 0 && m.InputPer1M > 0 {
		cw = m.InputPer1M
	}
	cr := m.CacheReadPer1M
	if cr <= 0 && m.InputPer1M > 0 {
		cr = m.InputPer1M * 0.1
	}
	return ModelPrice{
		Match:          normID,
		InputPer1M:     m.InputPer1M,
		OutputPer1M:    m.OutputPer1M,
		CacheReadPer1M: cr,
		CacheWrite1M:   cw,
		DefaultWindow:  win,
	}
}

func normalizeModelKey(model string) string {
	s := strings.ToLower(strings.TrimSpace(model))
	s = strings.TrimPrefix(s, "models/")
	s = strings.TrimPrefix(s, "model_google_")
	s = strings.TrimPrefix(s, "model_openai_")
	s = strings.TrimPrefix(s, "model_")
	s = strings.ReplaceAll(s, "_", "-")
	return s
}

func lookupInCompiled(norm string, exact map[string]ModelPrice, list []ModelPrice) (ModelPrice, bool) {
	if len(exact) == 0 && len(list) == 0 {
		return ModelPrice{}, false
	}
	if mp, ok := exact[norm]; ok {
		return mp, true
	}
	if slash := strings.IndexByte(norm, '/'); slash > 0 && slash+1 < len(norm) {
		if mp, ok := exact[norm[slash+1:]]; ok {
			return mp, true
		}
	}
	// Strip Antigravity/CLI effort suffix (-low, -medium, -high, -xhigh, -max) for exact hit.
	for _, suf := range []string{"-xhigh", "-high", "-medium", "-low", "-max"} {
		if strings.HasSuffix(norm, suf) {
			trimmed := strings.TrimSuffix(norm, suf)
			if mp, ok := exact[trimmed]; ok {
				return mp, true
			}
		}
	}
	for _, mp := range list {
		if len(mp.Match) >= 4 && strings.Contains(norm, mp.Match) {
			return mp, true
		}
	}
	return ModelPrice{}, false
}

// LookupCached resolves a model from the live synced cache (overrides > remote),
// returning (price, true) on hit or (_, false) when the caller should fall back
// to built-in defaults.
func LookupCached(model string) (ModelPrice, bool) {
	norm := normalizeModelKey(model)
	if norm == "" {
		return ModelPrice{}, false
	}
	idx := currentCatalogIndex()
	if idx == nil {
		return ModelPrice{}, false
	}
	if mp, ok := lookupInCompiled(norm, idx.overrideExact, idx.overrideList); ok {
		return mp, true
	}
	if mp, ok := lookupInCompiled(norm, idx.remoteExact, idx.remoteList); ok {
		return mp, true
	}
	return ModelPrice{}, false
}

// LookupCachedName resolves a model's human-readable catalog Name from the
// synced model-catalog-cache.json (overrides > remote) for exact/stripped IDs.
func LookupCachedName(model string) (string, bool) {
	if name, ok := LookupCachedOverrideName(model); ok {
		return name, true
	}
	return LookupCachedRemoteName(model)
}

func lookupNameInMap(norm string, names map[string]string) (string, bool) {
	if len(names) == 0 || norm == "" {
		return "", false
	}
	if name, ok := names[norm]; ok && name != "" {
		return name, true
	}
	if slash := strings.IndexByte(norm, '/'); slash > 0 && slash+1 < len(norm) {
		if name, ok := names[norm[slash+1:]]; ok && name != "" {
			return name, true
		}
	}
	return "", false
}

// LookupCachedOverrideName resolves a user-overridden model Name from cache.
func LookupCachedOverrideName(model string) (string, bool) {
	norm := normalizeModelKey(model)
	idx := currentCatalogIndex()
	if idx == nil {
		return "", false
	}
	return lookupNameInMap(norm, idx.overrideNames)
}

// LookupCachedRemoteName resolves a remote synced catalog model Name from cache.
func LookupCachedRemoteName(model string) (string, bool) {
	norm := normalizeModelKey(model)
	idx := currentCatalogIndex()
	if idx == nil {
		return "", false
	}
	return lookupNameInMap(norm, idx.remoteNames)
}

// BuiltinCatalogModels exposes the canonical offline baseline models in
// CatalogModel format so the Model Preview plugin always displays flagship
// models (including Antigravity internal codenames) even before remote sync.
func BuiltinCatalogModels() []CatalogModel {
	return []CatalogModel{
		{ID: "gemini-4-neon", Name: "Gemini 4 Neon", Provider: "google", ProviderName: "Google / Antigravity", Family: "gemini-4", ContextWindow: 1000000, MaxOutput: 65536, InputPer1M: 2.5, OutputPer1M: 12.0, CacheReadPer1M: 0.25, CacheWritePer1M: 2.5, Reasoning: true, Vision: true, ToolCall: true, Source: "builtin"},
		{ID: "gemini-4-carbon", Name: "Gemini 4 Carbon", Provider: "google", ProviderName: "Google / Antigravity", Family: "gemini-4", ContextWindow: 1000000, MaxOutput: 65536, InputPer1M: 1.25, OutputPer1M: 8.0, CacheReadPer1M: 0.15, CacheWritePer1M: 1.25, Reasoning: true, Vision: true, ToolCall: true, Source: "builtin"},
		{ID: "gemini-4-hydrogen", Name: "Gemini 4 Hydrogen", Provider: "google", ProviderName: "Google / Antigravity", Family: "gemini-4", ContextWindow: 1000000, MaxOutput: 65536, InputPer1M: 0.5, OutputPer1M: 2.5, CacheReadPer1M: 0.06, CacheWritePer1M: 0.5, Reasoning: true, Vision: true, ToolCall: true, Source: "builtin"},
		{ID: "gemini-2.5-pro", Name: "Gemini 2.5 Pro", Provider: "google", ProviderName: "Google", Family: "gemini-2.5", ContextWindow: 1048576, MaxOutput: 65536, InputPer1M: 1.25, OutputPer1M: 10.0, CacheReadPer1M: 0.31, CacheWritePer1M: 1.25, Reasoning: true, Vision: true, ToolCall: true, Source: "builtin"},
		{ID: "gemini-2.5-flash", Name: "Gemini 2.5 Flash", Provider: "google", ProviderName: "Google", Family: "gemini-2.5", ContextWindow: 1048576, MaxOutput: 65536, InputPer1M: 0.15, OutputPer1M: 0.6, CacheReadPer1M: 0.0375, CacheWritePer1M: 0.15, Reasoning: true, Vision: true, ToolCall: true, Source: "builtin"},
		{ID: "claude-opus-5-5", Name: "Claude Opus 5.5", Provider: "anthropic", ProviderName: "Anthropic", Family: "claude-opus", ContextWindow: 200000, MaxOutput: 64000, InputPer1M: 15.0, OutputPer1M: 75.0, CacheReadPer1M: 1.5, CacheWritePer1M: 18.75, Reasoning: true, Vision: true, ToolCall: true, Source: "builtin"},
		{ID: "claude-sonnet-5-5", Name: "Claude Sonnet 5.5", Provider: "anthropic", ProviderName: "Anthropic", Family: "claude-sonnet", ContextWindow: 200000, MaxOutput: 64000, InputPer1M: 3.0, OutputPer1M: 15.0, CacheReadPer1M: 0.3, CacheWritePer1M: 3.75, Reasoning: true, Vision: true, ToolCall: true, Source: "builtin"},
		{ID: "claude-opus-4-6", Name: "Claude Opus 4.6", Provider: "anthropic", ProviderName: "Anthropic", Family: "claude-opus", ContextWindow: 200000, MaxOutput: 64000, InputPer1M: 15.0, OutputPer1M: 75.0, CacheReadPer1M: 1.5, CacheWritePer1M: 18.75, Reasoning: true, Vision: true, ToolCall: true, Source: "builtin"},
		{ID: "claude-sonnet-4-6", Name: "Claude Sonnet 4.6", Provider: "anthropic", ProviderName: "Anthropic", Family: "claude-sonnet", ContextWindow: 200000, MaxOutput: 64000, InputPer1M: 3.0, OutputPer1M: 15.0, CacheReadPer1M: 0.3, CacheWritePer1M: 3.75, Reasoning: true, Vision: true, ToolCall: true, Source: "builtin"},
		{ID: "claude-haiku-4-5", Name: "Claude Haiku 4.5", Provider: "anthropic", ProviderName: "Anthropic", Family: "claude-haiku", ContextWindow: 200000, MaxOutput: 64000, InputPer1M: 0.8, OutputPer1M: 4.0, CacheReadPer1M: 0.08, CacheWritePer1M: 1.0, Reasoning: true, Vision: true, ToolCall: true, Source: "builtin"},
		{ID: "gpt-5.4", Name: "GPT-5.4", Provider: "openai", ProviderName: "OpenAI", Family: "gpt-5", ContextWindow: 400000, MaxOutput: 128000, InputPer1M: 2.0, OutputPer1M: 12.0, CacheReadPer1M: 0.2, CacheWritePer1M: 2.0, Reasoning: true, Vision: true, ToolCall: true, Source: "builtin"},
		{ID: "gpt-5.3-codex", Name: "GPT-5.3 Codex", Provider: "openai", ProviderName: "OpenAI", Family: "codex", ContextWindow: 272000, MaxOutput: 128000, InputPer1M: 1.75, OutputPer1M: 14.0, CacheReadPer1M: 0.175, CacheWritePer1M: 1.75, Reasoning: true, Vision: true, ToolCall: true, Source: "builtin"},
		{ID: "gpt-5", Name: "GPT-5", Provider: "openai", ProviderName: "OpenAI", Family: "gpt-5", ContextWindow: 400000, MaxOutput: 128000, InputPer1M: 1.25, OutputPer1M: 10.0, CacheReadPer1M: 0.125, CacheWritePer1M: 1.25, Reasoning: true, Vision: true, ToolCall: true, Source: "builtin"},
		{ID: "gpt-5-mini", Name: "GPT-5 Mini", Provider: "openai", ProviderName: "OpenAI", Family: "gpt-5", ContextWindow: 400000, MaxOutput: 128000, InputPer1M: 0.25, OutputPer1M: 2.0, CacheReadPer1M: 0.025, CacheWritePer1M: 0.25, Reasoning: true, Vision: true, ToolCall: true, Source: "builtin"},
		{ID: "o3", Name: "o3", Provider: "openai", ProviderName: "OpenAI", Family: "o3", ContextWindow: 200000, MaxOutput: 100000, InputPer1M: 2.0, OutputPer1M: 8.0, CacheReadPer1M: 0.5, CacheWritePer1M: 2.0, Reasoning: true, Vision: true, ToolCall: true, Source: "builtin"},
		{ID: "deepseek-r1", Name: "DeepSeek R1", Provider: "deepseek", ProviderName: "DeepSeek", Family: "deepseek-r1", ContextWindow: 128000, MaxOutput: 64000, InputPer1M: 0.55, OutputPer1M: 2.19, CacheReadPer1M: 0.14, CacheWritePer1M: 0.55, Reasoning: true, ToolCall: true, OpenWeights: true, Source: "builtin"},
		{ID: "deepseek-chat", Name: "DeepSeek V3", Provider: "deepseek", ProviderName: "DeepSeek", Family: "deepseek", ContextWindow: 128000, MaxOutput: 8192, InputPer1M: 0.27, OutputPer1M: 1.10, CacheReadPer1M: 0.07, CacheWritePer1M: 0.27, ToolCall: true, OpenWeights: true, Source: "builtin"},
		{ID: "kimi-k2", Name: "Kimi K2", Provider: "moonshot", ProviderName: "Moonshot / Kimi", Family: "kimi", ContextWindow: 256000, MaxOutput: 32768, InputPer1M: 0.6, OutputPer1M: 2.5, CacheReadPer1M: 0.15, CacheWritePer1M: 0.6, Reasoning: true, ToolCall: true, OpenWeights: true, Source: "builtin"},
		{ID: "glm-4.5", Name: "GLM-4.5", Provider: "zhipu", ProviderName: "Zhipu / GLM", Family: "glm", ContextWindow: 128000, MaxOutput: 16384, InputPer1M: 0.5, OutputPer1M: 2.0, CacheReadPer1M: 0.1, CacheWritePer1M: 0.5, Reasoning: true, ToolCall: true, OpenWeights: true, Source: "builtin"},
	}
}
