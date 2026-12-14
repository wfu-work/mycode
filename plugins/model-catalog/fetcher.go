package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/wfu/mycode/sdk/plugin-go/pricing"
)

const (
	defaultModelsDevURL   = "https://models.dev/api.json"
	defaultLiteLLMURL     = "https://raw.githubusercontent.com/BerriAI/litellm/main/model_prices_and_context_window.json"
	defaultLiteLLMMirror  = "https://cdn.jsdelivr.net/gh/BerriAI/litellm@main/model_prices_and_context_window.json"
	maxRemotePayloadBytes = 24 << 20 // 24 MiB safety bound
)

type syncResult struct {
	Models       []pricing.CatalogModel
	SourceLabel  string
	ModelsDevCnt int
	LiteLLMCnt   int
	CustomCnt    int
	NotModified  bool
	ETag         string
	Warnings     []string
}

func (s *catalogService) fetchRemoteCatalog(ctx context.Context, cfg SyncConfig, prevETag string) (*syncResult, error) {
	mode := normalizeSourceMode(cfg.SourceMode)
	res := &syncResult{}

	switch mode {
	case "models_dev":
		url := s.modelsDevURL
		if url == "" {
			url = defaultModelsDevURL
		}
		raw, etag, notMod, err := s.httpGetJSON(ctx, url, prevETag)
		if err != nil {
			return nil, fmt.Errorf("models.dev 拉取失败: %w", err)
		}
		if notMod {
			res.NotModified = true
			res.SourceLabel = "models.dev"
			res.ETag = prevETag
			return res, nil
		}
		mods, err := parseModelsDevJSON(raw)
		if err != nil {
			return nil, fmt.Errorf("models.dev 解析失败: %w", err)
		}
		res.Models = mergeCatalogModels(mods, nil, pricing.BuiltinCatalogModels())
		res.SourceLabel = "models.dev"
		res.ModelsDevCnt = len(mods)
		res.ETag = etag
		return res, nil

	case "litellm":
		mods, etag, notMod, err := s.fetchLiteLLM(ctx, prevETag)
		if err != nil {
			return nil, err
		}
		if notMod {
			res.NotModified = true
			res.SourceLabel = "LiteLLM"
			res.ETag = prevETag
			return res, nil
		}
		res.Models = mergeCatalogModels(nil, mods, pricing.BuiltinCatalogModels())
		res.SourceLabel = "LiteLLM"
		res.LiteLLMCnt = len(mods)
		res.ETag = etag
		return res, nil

	case "custom":
		u := strings.TrimSpace(cfg.CustomURL)
		if u == "" {
			return nil, errors.New("请先填写自定义数据源 URL")
		}
		raw, etag, notMod, err := s.httpGetJSON(ctx, u, prevETag)
		if err != nil {
			return nil, fmt.Errorf("自定义数据源拉取失败: %w", err)
		}
		if notMod {
			res.NotModified = true
			res.SourceLabel = "自定义数据源"
			res.ETag = prevETag
			return res, nil
		}
		mods, err := parseAnyCatalogJSON(raw, "custom_url")
		if err != nil {
			return nil, fmt.Errorf("自定义数据源解析失败: %w", err)
		}
		res.Models = mergeCatalogModels(mods, nil, pricing.BuiltinCatalogModels())
		res.SourceLabel = "自定义数据源"
		res.CustomCnt = len(mods)
		res.ETag = etag
		return res, nil

	default: // "both": fetch models.dev and LiteLLM concurrently (fast CDN first).
		var (
			wg       sync.WaitGroup
			mu       sync.Mutex
			mdModels []pricing.CatalogModel
			llModels []pricing.CatalogModel
		)
		mdURL := s.modelsDevURL
		if mdURL == "" {
			mdURL = defaultModelsDevURL
		}

		wg.Add(2)
		go func() {
			defer wg.Done()
			subCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
			defer cancel()
			if raw, _, _, err := s.httpGetJSON(subCtx, mdURL, ""); err != nil {
				mu.Lock()
				res.Warnings = append(res.Warnings, "models.dev: "+err.Error())
				mu.Unlock()
			} else if parsed, perr := parseModelsDevJSON(raw); perr != nil {
				mu.Lock()
				res.Warnings = append(res.Warnings, "models.dev 解析: "+perr.Error())
				mu.Unlock()
			} else {
				mu.Lock()
				mdModels = parsed
				res.ModelsDevCnt = len(parsed)
				mu.Unlock()
			}
		}()

		go func() {
			defer wg.Done()
			subCtx, cancel := context.WithTimeout(ctx, 35*time.Second)
			defer cancel()
			if parsed, _, _, err := s.fetchLiteLLM(subCtx, ""); err != nil {
				mu.Lock()
				res.Warnings = append(res.Warnings, "LiteLLM: "+err.Error())
				mu.Unlock()
			} else {
				mu.Lock()
				llModels = parsed
				res.LiteLLMCnt = len(parsed)
				alreadyHaveMD := len(mdModels) > 0
				mu.Unlock()
				// Progressive early publish: if LiteLLM finishes quickly (~8s via CDN)
				// while models.dev is still streaming, write cache & refresh UI right away.
				if !alreadyHaveMD && len(parsed) > 0 {
					s.publishPartialLiteLLM(parsed)
				}
			}
		}()
		wg.Wait()

		if len(mdModels) == 0 && len(llModels) == 0 {
			return nil, fmt.Errorf("双源同步均失败（%s）", strings.Join(res.Warnings, "; "))
		}
		switch {
		case len(mdModels) > 0 && len(llModels) > 0:
			res.SourceLabel = "models.dev + LiteLLM"
		case len(mdModels) > 0:
			res.SourceLabel = "models.dev"
		default:
			res.SourceLabel = "LiteLLM"
		}
		res.Models = mergeCatalogModels(mdModels, llModels, pricing.BuiltinCatalogModels())
		return res, nil
	}
}

func (s *catalogService) fetchLiteLLM(ctx context.Context, prevETag string) ([]pricing.CatalogModel, string, bool, error) {
	// Prefer fast jsDelivr CDN mirror first, falling back to raw.githubusercontent.com.
	urls := []string{defaultLiteLLMMirror, defaultLiteLLMURL}
	if s.liteLLMURL != "" {
		urls = []string{s.liteLLMURL}
	}
	var lastErr error
	for _, u := range urls {
		raw, etag, notMod, err := s.httpGetJSON(ctx, u, prevETag)
		if err != nil {
			lastErr = err
			continue
		}
		if notMod {
			return nil, prevETag, true, nil
		}
		mods, perr := parseLiteLLMJSON(raw)
		if perr != nil {
			lastErr = perr
			continue
		}
		return mods, etag, false, nil
	}
	if lastErr == nil {
		lastErr = errors.New("unavailable")
	}
	return nil, "", false, fmt.Errorf("LiteLLM 拉取失败: %w", lastErr)
}

func (s *catalogService) httpGetJSON(ctx context.Context, targetURL, etag string) ([]byte, string, bool, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
	if err != nil {
		return nil, "", false, err
	}
	req.Header.Set("User-Agent", "MyCode-ModelCatalog/1.0")
	req.Header.Set("Accept", "application/json")
	if strings.TrimSpace(etag) != "" {
		req.Header.Set("If-None-Match", strings.TrimSpace(etag))
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return nil, "", false, err
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotModified {
		return nil, etag, true, nil
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		snippet, _ := io.ReadAll(io.LimitReader(resp.Body, 256))
		return nil, "", false, fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(snippet)))
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxRemotePayloadBytes))
	if err != nil {
		return nil, "", false, err
	}
	return raw, strings.TrimSpace(resp.Header.Get("ETag")), false, nil
}

// ==================== models.dev Parser ====================

type modelsDevProvider struct {
	ID     string                    `json:"id"`
	Name   string                    `json:"name"`
	Models map[string]modelsDevModel `json:"models"`
}

type modelsDevModel struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Family      string `json:"family"`
	Type        string `json:"type"`
	Status      string `json:"status"`
	Reasoning   bool   `json:"reasoning"`
	ToolCall    bool   `json:"tool_call"`
	Attachment  bool   `json:"attachment"`
	OpenWeights bool   `json:"open_weights"`
	ReleaseDate string `json:"release_date"`
	Modalities  struct {
		Input  []string `json:"input"`
		Output []string `json:"output"`
	} `json:"modalities"`
	Limit struct {
		Context int `json:"context"`
		Output  int `json:"output"`
	} `json:"limit"`
	Cost struct {
		Input      float64 `json:"input"`
		Output     float64 `json:"output"`
		CacheRead  float64 `json:"cache_read"`
		CacheWrite float64 `json:"cache_write"`
	} `json:"cost"`
}

// canonicalModelsDevProviders restricts models.dev ingestion to primary model
// creators so reseller mirrors (openrouter, vercel, cloudflare, etc.) don't
// flood the table with thousands of duplicate rows.
var canonicalModelsDevProviders = map[string]struct {
	Key  string
	Name string
}{
	"anthropic":     {"anthropic", "Anthropic"},
	"openai":        {"openai", "OpenAI"},
	"google":        {"google", "Google"},
	"deepseek":      {"deepseek", "DeepSeek"},
	"moonshotai":    {"moonshot", "Moonshot / Kimi"},
	"moonshotai-cn": {"moonshot", "Moonshot / Kimi"},
	"zhipuai":       {"zhipu", "Zhipu / GLM"},
	"zai":           {"zhipu", "Zhipu / GLM"},
	"xai":           {"xai", "xAI"},
	"alibaba":       {"qwen", "Qwen / Alibaba"},
	"alibaba-cn":    {"qwen", "Qwen / Alibaba"},
	"qwen":          {"qwen", "Qwen / Alibaba"},
	"mistral":       {"mistral", "Mistral"},
	"minimax":       {"minimax", "MiniMax"},
	"minimax-cn":    {"minimax", "MiniMax"},
	"meta":          {"meta", "Meta"},
	"cohere":        {"cohere", "Cohere"},
	"stepfun":       {"stepfun", "StepFun"},
	"baichuan":      {"baichuan", "Baichuan"},
	"01-ai":         {"yi", "01.AI / Yi"},
	"volcengine":    {"doubao", "ByteDance / Doubao"},
	"siliconflow":   {"other", "SiliconFlow"},
}

func parseModelsDevJSON(raw []byte) ([]pricing.CatalogModel, error) {
	var top map[string]modelsDevProvider
	if err := json.Unmarshal(raw, &top); err != nil {
		return nil, err
	}
	seen := make(map[string]int)
	var out []pricing.CatalogModel
	for rawProvKey, prov := range top {
		canon, ok := canonicalModelsDevProviders[strings.ToLower(strings.TrimSpace(rawProvKey))]
		if !ok {
			continue
		}
		for mapKey, m := range prov.Models {
			typ := strings.ToLower(strings.TrimSpace(m.Type))
			if typ != "" && typ != "chat" && typ != "text" && typ != "llm" {
				continue
			}
			id := strings.TrimSpace(m.ID)
			if id == "" {
				id = strings.TrimSpace(mapKey)
			}
			if id == "" || isNonChatModelID(id) {
				continue
			}
			if m.Limit.Context <= 0 && m.Cost.Input <= 0 && m.Cost.Output <= 0 {
				continue
			}
			name := strings.TrimSpace(m.Name)
			if name == "" {
				name = id
			}
			vision := m.Attachment
			for _, mod := range m.Modalities.Input {
				if strings.EqualFold(mod, "image") || strings.EqualFold(mod, "video") {
					vision = true
					break
				}
			}
			cm := pricing.CatalogModel{
				ID:              id,
				Name:            name,
				Provider:        canon.Key,
				ProviderName:    canon.Name,
				Family:          strings.TrimSpace(m.Family),
				ContextWindow:   m.Limit.Context,
				MaxOutput:       m.Limit.Output,
				InputPer1M:      roundPrice(m.Cost.Input),
				OutputPer1M:     roundPrice(m.Cost.Output),
				CacheReadPer1M:  roundPrice(m.Cost.CacheRead),
				CacheWritePer1M: roundPrice(m.Cost.CacheWrite),
				Reasoning:       m.Reasoning,
				Vision:          vision,
				ToolCall:        m.ToolCall,
				OpenWeights:     m.OpenWeights,
				ReleaseDate:     strings.TrimSpace(m.ReleaseDate),
				Source:          "models.dev",
				Deprecated:      strings.EqualFold(strings.TrimSpace(m.Status), "deprecated"),
			}
			norm := strings.ToLower(id)
			if idx, dup := seen[norm]; dup {
				// Prefer non-deprecated or higher-metadata entry.
				if out[idx].Deprecated && !cm.Deprecated {
					out[idx] = cm
				}
				continue
			}
			seen[norm] = len(out)
			out = append(out, cm)
		}
	}
	if len(out) == 0 {
		return nil, errors.New("no chat models found in models.dev payload")
	}
	return out, nil
}

// ==================== LiteLLM Parser ====================

type liteLLMModelEntry struct {
	Provider        string  `json:"litellm_provider"`
	Mode            string  `json:"mode"`
	MaxInputTokens  int     `json:"max_input_tokens"`
	MaxTokens       int     `json:"max_tokens"`
	MaxOutputTokens int     `json:"max_output_tokens"`
	InputCost       float64 `json:"input_cost_per_token"`
	OutputCost      float64 `json:"output_cost_per_token"`
	CacheReadCost   float64 `json:"cache_read_input_token_cost"`
	CacheWriteCost  float64 `json:"cache_creation_input_token_cost"`
	Reasoning       bool    `json:"supports_reasoning"`
	Vision          bool    `json:"supports_vision"`
	ToolCall        bool    `json:"supports_function_calling"`
	DeprecationDate string  `json:"deprecation_date"`
}

var canonicalLiteLLMProviders = map[string]struct {
	Key  string
	Name string
}{
	"anthropic":   {"anthropic", "Anthropic"},
	"openai":      {"openai", "OpenAI"},
	"gemini":      {"google", "Google"},
	"google":      {"google", "Google"},
	"deepseek":    {"deepseek", "DeepSeek"},
	"moonshot":    {"moonshot", "Moonshot / Kimi"},
	"zhipu":       {"zhipu", "Zhipu / GLM"},
	"zai":         {"zhipu", "Zhipu / GLM"},
	"xai":         {"xai", "xAI"},
	"dashscope":   {"qwen", "Qwen / Alibaba"},
	"qwen":        {"qwen", "Qwen / Alibaba"},
	"mistral":     {"mistral", "Mistral"},
	"minimax":     {"minimax", "MiniMax"},
	"cohere_chat": {"cohere", "Cohere"},
	"cohere":      {"cohere", "Cohere"},
	"volcengine":  {"doubao", "ByteDance / Doubao"},
}

func parseLiteLLMJSON(raw []byte) ([]pricing.CatalogModel, error) {
	var top map[string]json.RawMessage
	if err := json.Unmarshal(raw, &top); err != nil {
		return nil, err
	}
	seen := make(map[string]int)
	var out []pricing.CatalogModel

	for rawKey, val := range top {
		if rawKey == "sample_spec" || strings.HasPrefix(rawKey, "_") {
			continue
		}
		var e liteLLMModelEntry
		if err := json.Unmarshal(val, &e); err != nil {
			continue
		}
		mode := strings.ToLower(strings.TrimSpace(e.Mode))
		if mode != "" && mode != "chat" && mode != "responses" && mode != "completion" {
			continue
		}
		canon, ok := canonicalLiteLLMProviders[strings.ToLower(strings.TrimSpace(e.Provider))]
		if !ok {
			continue
		}
		cleanID := strings.TrimSpace(rawKey)
		// Strip leading provider prefix like "deepseek/deepseek-chat" or "gemini/gemini-2.5-pro".
		if slash := strings.IndexByte(cleanID, '/'); slash > 0 && slash+1 < len(cleanID) {
			prefix := strings.ToLower(cleanID[:slash])
			if _, isProvPrefix := canonicalLiteLLMProviders[prefix]; isProvPrefix {
				cleanID = cleanID[slash+1:]
			} else {
				// Skip multi-hop regional reseller paths like "us.anthropic..." / "azure/..."
				continue
			}
		}
		if cleanID == "" || isNonChatModelID(cleanID) {
			continue
		}
		ctxWin := e.MaxInputTokens
		if ctxWin <= 0 {
			ctxWin = e.MaxTokens
		}
		maxOut := e.MaxOutputTokens
		if maxOut <= 0 && e.MaxTokens > 0 && e.MaxTokens < ctxWin {
			maxOut = e.MaxTokens
		}
		in1M := roundPrice(e.InputCost * 1_000_000)
		out1M := roundPrice(e.OutputCost * 1_000_000)
		if ctxWin <= 0 && in1M <= 0 && out1M <= 0 {
			continue
		}
		cm := pricing.CatalogModel{
			ID:              cleanID,
			Name:            prettifyModelID(cleanID),
			Provider:        canon.Key,
			ProviderName:    canon.Name,
			ContextWindow:   ctxWin,
			MaxOutput:       maxOut,
			InputPer1M:      in1M,
			OutputPer1M:     out1M,
			CacheReadPer1M:  roundPrice(e.CacheReadCost * 1_000_000),
			CacheWritePer1M: roundPrice(e.CacheWriteCost * 1_000_000),
			Reasoning:       e.Reasoning,
			Vision:          e.Vision,
			ToolCall:        e.ToolCall,
			Source:          "litellm",
		}
		norm := strings.ToLower(cleanID)
		if idx, dup := seen[norm]; dup {
			// Prefer the entry with pricing or larger context info.
			if (out[idx].InputPer1M == 0 && cm.InputPer1M > 0) || (out[idx].ContextWindow == 0 && cm.ContextWindow > 0) {
				out[idx] = cm
			}
			continue
		}
		seen[norm] = len(out)
		out = append(out, cm)
	}
	if len(out) == 0 {
		return nil, errors.New("no chat models found in LiteLLM payload")
	}
	return out, nil
}

// parseAnyCatalogJSON auto-detects MyCode CatalogCache, models.dev, or LiteLLM JSON format.
func parseAnyCatalogJSON(raw []byte, sourceTag string) ([]pricing.CatalogModel, error) {
	// 1. Check native CatalogCache `{ "models": [...] }`
	var native pricing.CatalogCache
	if err := json.Unmarshal(raw, &native); err == nil && len(native.Models) > 0 {
		for i := range native.Models {
			if native.Models[i].Source == "" {
				native.Models[i].Source = sourceTag
			}
			if native.Models[i].Provider == "" {
				native.Models[i].Provider = inferProviderKey(native.Models[i].ID)
			}
			if native.Models[i].ProviderName == "" {
				native.Models[i].ProviderName = providerDisplayName(native.Models[i].Provider)
			}
		}
		return native.Models, nil
	}
	// 2. Try models.dev format
	if mods, err := parseModelsDevJSON(raw); err == nil && len(mods) > 0 {
		for i := range mods {
			mods[i].Source = sourceTag
		}
		return mods, nil
	}
	// 3. Try LiteLLM format
	if mods, err := parseLiteLLMJSON(raw); err == nil && len(mods) > 0 {
		for i := range mods {
			mods[i].Source = sourceTag
		}
		return mods, nil
	}
	return nil, errors.New("无法识别的 JSON 格式（支持 models.dev、LiteLLM 或 MyCode Catalog JSON）")
}

// mergeCatalogModels merges models.dev (primary), LiteLLM (supplement), and
// MyCode built-in baseline models into a deduplicated, cleanly sorted slice.
func mergeCatalogModels(primary, secondary, builtin []pricing.CatalogModel) []pricing.CatalogModel {
	byID := make(map[string]pricing.CatalogModel, len(primary)+len(secondary)+len(builtin))

	insertOrEnrich := func(m pricing.CatalogModel, overwrite bool) {
		key := strings.ToLower(strings.TrimSpace(m.ID))
		if key == "" {
			return
		}
		cur, exists := byID[key]
		if !exists {
			byID[key] = m
			return
		}
		if overwrite {
			// Fill any missing fields from existing before overwriting.
			if m.CacheReadPer1M == 0 && cur.CacheReadPer1M > 0 {
				m.CacheReadPer1M = cur.CacheReadPer1M
			}
			if m.CacheWritePer1M == 0 && cur.CacheWritePer1M > 0 {
				m.CacheWritePer1M = cur.CacheWritePer1M
			}
			if m.MaxOutput == 0 && cur.MaxOutput > 0 {
				m.MaxOutput = cur.MaxOutput
			}
			byID[key] = m
			return
		}
		// Enrich missing fields only.
		if cur.ContextWindow == 0 && m.ContextWindow > 0 {
			cur.ContextWindow = m.ContextWindow
		}
		if cur.MaxOutput == 0 && m.MaxOutput > 0 {
			cur.MaxOutput = m.MaxOutput
		}
		if cur.InputPer1M == 0 && m.InputPer1M > 0 {
			cur.InputPer1M = m.InputPer1M
		}
		if cur.OutputPer1M == 0 && m.OutputPer1M > 0 {
			cur.OutputPer1M = m.OutputPer1M
		}
		if cur.CacheReadPer1M == 0 && m.CacheReadPer1M > 0 {
			cur.CacheReadPer1M = m.CacheReadPer1M
		}
		if cur.CacheWritePer1M == 0 && m.CacheWritePer1M > 0 {
			cur.CacheWritePer1M = m.CacheWritePer1M
		}
		cur.Reasoning = cur.Reasoning || m.Reasoning
		cur.Vision = cur.Vision || m.Vision
		cur.ToolCall = cur.ToolCall || m.ToolCall
		byID[key] = cur
	}

	for _, m := range builtin {
		insertOrEnrich(m, true)
	}
	for _, m := range secondary {
		insertOrEnrich(m, false)
	}
	for _, m := range primary {
		insertOrEnrich(m, true)
	}

	out := make([]pricing.CatalogModel, 0, len(byID))
	for _, m := range byID {
		out = append(out, m)
	}
	sortCatalogModels(out, "default")
	return out
}

func sortCatalogModels(list []pricing.CatalogModel, mode string) {
	sort.SliceStable(list, func(i, j int) bool {
		a, b := list[i], list[j]
		switch mode {
		case "context_desc":
			if a.ContextWindow != b.ContextWindow {
				return a.ContextWindow > b.ContextWindow
			}
		case "input_asc":
			ai, bi := a.InputPer1M, b.InputPer1M
			if ai <= 0 {
				ai = 1e9
			}
			if bi <= 0 {
				bi = 1e9
			}
			if ai != bi {
				return ai < bi
			}
		case "output_asc":
			ao, bo := a.OutputPer1M, b.OutputPer1M
			if ao <= 0 {
				ao = 1e9
			}
			if bo <= 0 {
				bo = 1e9
			}
			if ao != bo {
				return ao < bo
			}
		default:
			if a.Deprecated != b.Deprecated {
				return !a.Deprecated
			}
			ra, rb := providerSortRank(a.Provider), providerSortRank(b.Provider)
			if ra != rb {
				return ra < rb
			}
			if a.ReleaseDate != b.ReleaseDate {
				return a.ReleaseDate > b.ReleaseDate
			}
			if a.ContextWindow != b.ContextWindow {
				return a.ContextWindow > b.ContextWindow
			}
		}
		return strings.ToLower(a.ID) < strings.ToLower(b.ID)
	})
}

func providerSortRank(p string) int {
	switch strings.ToLower(p) {
	case "custom":
		return 0
	case "anthropic":
		return 10
	case "openai":
		return 20
	case "google":
		return 30
	case "deepseek":
		return 40
	case "moonshot":
		return 50
	case "zhipu":
		return 55
	case "qwen":
		return 60
	case "minimax":
		return 65
	case "doubao":
		return 68
	case "xai":
		return 70
	case "mistral":
		return 80
	case "meta":
		return 85
	default:
		return 100
	}
}

func isNonChatModelID(id string) bool {
	low := strings.ToLower(id)
	for _, bad := range []string{
		"embed", "whisper", "tts", "dall-e", "imagen", "veo", "sora",
		"moderation", "rerank", "transcribe", "speech", "audio-preview",
		"realtime", "babbage", "davinci", "ada-002", "text-similarity",
		"computer-use-preview", "ft:", "batch",
	} {
		if strings.Contains(low, bad) {
			return true
		}
	}
	return false
}

func roundPrice(v float64) float64 {
	if v <= 0 {
		return 0
	}
	// Keep up to 4 decimal places cleanly.
	return float64(int64(v*10000+0.5)) / 10000
}

func prettifyModelID(id string) string {
	parts := strings.Split(id, "-")
	for i, p := range parts {
		if p == "" {
			continue
		}
		low := strings.ToLower(p)
		switch low {
		case "gpt":
			parts[i] = "GPT"
		case "glm":
			parts[i] = "GLM"
		case "o1", "o3", "o4":
			parts[i] = low
		default:
			if len(p) > 0 && p[0] >= 'a' && p[0] <= 'z' {
				parts[i] = strings.ToUpper(p[:1]) + p[1:]
			}
		}
	}
	return strings.Join(parts, " ")
}

func inferProviderKey(id string) string {
	low := strings.ToLower(id)
	switch {
	case strings.Contains(low, "claude"):
		return "anthropic"
	case strings.Contains(low, "gpt") || strings.Contains(low, "codex") || strings.HasPrefix(low, "o1") || strings.HasPrefix(low, "o3") || strings.HasPrefix(low, "o4"):
		return "openai"
	case strings.Contains(low, "gemini") || strings.Contains(low, "neon") || strings.Contains(low, "carbon") || strings.Contains(low, "hydrogen"):
		return "google"
	case strings.Contains(low, "deepseek"):
		return "deepseek"
	case strings.Contains(low, "kimi") || strings.Contains(low, "moonshot"):
		return "moonshot"
	case strings.Contains(low, "glm"):
		return "zhipu"
	case strings.Contains(low, "qwen"):
		return "qwen"
	case strings.Contains(low, "grok"):
		return "xai"
	case strings.Contains(low, "mistral"):
		return "mistral"
	case strings.Contains(low, "minimax"):
		return "minimax"
	default:
		return "custom"
	}
}

func providerDisplayName(key string) string {
	switch strings.ToLower(key) {
	case "anthropic":
		return "Anthropic"
	case "openai":
		return "OpenAI"
	case "google":
		return "Google"
	case "deepseek":
		return "DeepSeek"
	case "moonshot":
		return "Moonshot / Kimi"
	case "zhipu":
		return "Zhipu / GLM"
	case "qwen":
		return "Qwen / Alibaba"
	case "xai":
		return "xAI"
	case "mistral":
		return "Mistral"
	case "minimax":
		return "MiniMax"
	case "doubao":
		return "ByteDance / Doubao"
	case "meta":
		return "Meta"
	case "cohere":
		return "Cohere"
	default:
		return "Custom"
	}
}

func isDomesticProvider(key string) bool {
	switch strings.ToLower(key) {
	case "deepseek", "moonshot", "zhipu", "qwen", "minimax", "doubao", "stepfun", "baichuan", "yi":
		return true
	default:
		return false
	}
}

func normalizeSourceMode(mode string) string {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "models_dev", "models.dev":
		return "models_dev"
	case "litellm":
		return "litellm"
	case "custom":
		return "custom"
	default:
		return "both"
	}
}
