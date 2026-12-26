// The Universal provider is an agent.provider sidecar. Endpoint credentials
// travel over host RPC, never via command line, model identifiers or history.
package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	kit "github.com/wfu/mycode/sdk/plugin-go/agentkit"
	"github.com/wfu/mycode/sdk/plugin-go/sidecar"
)

type object = map[string]any
type hostAPI interface {
	ConfigGet(context.Context, string) (object, error)
	KVGet(context.Context, string, string) ([]byte, int64, bool, error)
	KVPut(context.Context, string, string, []byte, *int64, int64) (int64, error)
}
type agent struct {
	kit.BaseAgent
	host          hostAPI
	client        *http.Client
	mu            sync.Mutex
	busy          map[string]bool
	catalogs      map[string]catalog
	noStreamUsage map[usageKey]time.Time
}
type catalog struct {
	at     time.Time
	models []model
}
type model struct {
	ID           string   `json:"id"`
	Supported    []string `json:"supported_parameters"`
	Modalities   []string `json:"output_modalities"`
	Capabilities struct {
		Tools     *bool `json:"tools"`
		ToolCall  *bool `json:"tool_call"`
		Reasoning bool  `json:"reasoning"`
		Vision    *bool `json:"vision"`
	} `json:"capabilities"`
}
type endpoint struct {
	base, key, protocol, name, route, slot string
	manual                                 []string
}

const (
	chat      = "Chat Completions"
	responses = "Responses"
	anthropic = "Anthropic Messages"
)

func newAgent(host hostAPI) *agent {
	return &agent{
		BaseAgent: kit.BaseAgent{Desc: kit.Descriptor{ProviderID: "universal", DisplayName: "Universal API"}},
		host:      host, client: &http.Client{Timeout: 10 * time.Minute, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
		busy: map[string]bool{}, catalogs: map[string]catalog{},
		noStreamUsage: make(map[usageKey]time.Time),
	}
}
func main() {
	s := sidecar.NewServer(nil, nil)
	a := newAgent(s.Host())
	kit.MountAgent(s, a)
	s.Handle("agent.usage_status", func(ctx context.Context, raw json.RawMessage) (any, error) {
		var req struct {
			Slot  string
			Reset bool
		}
		if err := json.Unmarshal(raw, &req); err != nil {
			return nil, err
		}
		if req.Reset {
			a.resetCompatibility()
			return object{"ok": true}, nil
		}
		return a.usageStatus(ctx, req.Slot)
	})
	s.Handle("agent.favorite", func(ctx context.Context, raw json.RawMessage) (any, error) {
		var req struct{ ID string }
		if json.Unmarshal(raw, &req) != nil || !strings.HasPrefix(req.ID, "u:") || len(req.ID) > 550 {
			return nil, errors.New("invalid model")
		}
		_, err := a.toggleFavorite(ctx, req.ID)
		return object{"ok": err == nil}, err
	})
	if err := s.Serve(context.Background()); err != nil && !errors.Is(err, io.EOF) {
		os.Exit(1)
	}
}

func text(v any) string      { s, _ := v.(string); return s }
func obj(v any) object       { o, _ := v.(object); return o }
func array(v any) []any      { a, _ := v.([]any); return a }
func num(v any) int          { n, _ := v.(float64); return int(n) }
func digest(s string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(s)))[:24] }
func (a *agent) endpoints(ctx context.Context) ([]endpoint, error) {
	cfg, err := a.host.ConfigGet(ctx, "")
	if err != nil {
		return nil, err
	}
	var suffixes []string
	for k := range cfg {
		if k == "base_url" || strings.HasPrefix(k, "base_url_") {
			suffixes = append(suffixes, k[len("base_url"):])
		}
	}
	sort.Strings(suffixes)
	var es []endpoint
	for _, suffix := range suffixes {
		get := func(k string) string { return strings.TrimSpace(text(cfg[k+suffix])) }
		base := strings.TrimRight(get("base_url"), "/")
		if base == "" {
			continue
		}
		host, ok := kit.APIBaseHost(base)
		if !ok {
			return nil, errors.New("Universal API: use an HTTPS base URL without credentials or query parameters (HTTP is allowed on loopback)")
		}
		e := endpoint{slot: suffix, base: base, key: get("api_key"), protocol: get("protocol"), name: get("name"), route: digest(suffix + "|" + base)}
		if e.name == "" {
			e.name = host
		}
		if e.protocol == "" {
			e.protocol = chat
		}
		if e.protocol != chat && e.protocol != responses && e.protocol != anthropic {
			return nil, errors.New("unsupported API protocol")
		}
		e.manual = strings.FieldsFunc(get("models"), func(r rune) bool { return r == ',' || r == '，' || r == '\n' })
		es = append(es, e)
	}
	if len(es) == 0 {
		return nil, errors.New("Universal API: configure an API address and key in plugin settings")
	}
	return es, nil
}
func (a *agent) ProbeAuth(ctx context.Context) (kit.AuthResult, error) {
	es, err := a.endpoints(ctx)
	if err != nil {
		return kit.AuthResult{State: "unauthenticated"}, nil
	}
	for _, e := range es {
		if e.key != "" {
			return kit.AuthResult{State: "authenticated", Source: "API key"}, nil
		}
	}
	return kit.AuthResult{State: "unknown"}, nil
}

var errStreamOptions = errors.New("gateway does not support stream_options")

// Only learn an explicitly rejected field. A value error, a different
// rejected parameter or a request echoed in a generic error is not evidence.
var unsupportedUsage = regexp.MustCompile(
	`(?i)\b(?:unsupported|unrecognized|unknown|unexpected|does not support|doesn't support)\s+` +
		`(?:(?:request|extra)\s+)?(?:parameters?|arguments?(?: supplied)?|fields?|keys?)?[\s:"'\x60\[]*stream_options(?:$|[\s"'\x60\],:])` +
		`|(?i)\bstream_options["'\x60]?\s+(?:is\s+)?(?:not supported|unsupported|not permitted|not allowed)\b`)

func rejectsStreamOptions(body []byte) bool {
	var response struct {
		Error *struct{ Param, Code, Message string }
	}
	if json.Unmarshal(body, &response) == nil && response.Error != nil {
		e := response.Error
		if e.Param != "" && e.Param != "stream_options" {
			return false
		}
		if e.Param == "stream_options" && (e.Code == "unsupported_parameter" || e.Code == "unknown_parameter") {
			return true
		}
		body = []byte(e.Message)
	}
	return unsupportedUsage.Match(body)
}

// cacheKey isolates account, service slot and protocol without retaining credentials.
type usageKey struct{ endpoint, model string }

func (a *agent) omitStreamUsage(key usageKey) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return time.Now().Before(a.noStreamUsage[key])
}

const compatibilityTTL = 30 * time.Minute

func (a *agent) resetCompatibility() {
	a.mu.Lock()
	defer a.mu.Unlock()
	clear(a.noStreamUsage)
	clear(a.catalogs)
}

// Never return endpoint fingerprints or the gateway's raw error text to the UI.
type usageStatus struct {
	Model    string
	Verified time.Time
}

func (a *agent) usageStatus(ctx context.Context, slot string) ([]usageStatus, error) {
	es, err := a.endpoints(ctx)
	if err != nil {
		return nil, err
	}
	var result []usageStatus
	for _, e := range es {
		if e.slot != slot {
			continue
		}
		key := e.cacheKey()
		a.mu.Lock()
		for k, until := range a.noStreamUsage {
			if k.endpoint == key && time.Now().Before(until) {
				result = append(result, usageStatus{k.model, until.Add(-compatibilityTTL)})
			}
		}
		a.mu.Unlock()
	}
	sort.Slice(result, func(i, j int) bool { return result[i].Model < result[j].Model })
	return result, nil
}

func (a *agent) rememberNoStreamUsage(key usageKey) {
	a.mu.Lock()
	defer a.mu.Unlock()
	// A sidecar may serve many custom model IDs. Evict the oldest entry first.
	if _, exists := a.noStreamUsage[key]; !exists && len(a.noStreamUsage) >= 256 {
		oldest, expiry := key, time.Time{}
		for k, until := range a.noStreamUsage {
			if expiry.IsZero() || until.Before(expiry) {
				oldest, expiry = k, until
			}
		}
		delete(a.noStreamUsage, oldest)
	}
	a.noStreamUsage[key] = time.Now().Add(compatibilityTTL)
}

func (a *agent) request(ctx context.Context, e endpoint, path string, body io.Reader) (*http.Response, error) {
	method := "GET"
	if body != nil {
		method = "POST"
	}
	req, err := http.NewRequestWithContext(ctx, method, e.base+"/"+path, body)
	if err != nil {
		return nil, errors.New("invalid API URL")
	}
	req.Header.Set("Content-Type", "application/json")
	if e.protocol == anthropic {
		req.Header.Set("anthropic-version", "2023-06-01")
		if e.key != "" {
			req.Header.Set("x-api-key", e.key)
		}
	} else if e.key != "" {
		req.Header.Set("Authorization", "Bearer "+e.key)
	}
	res, err := a.client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errors.New("API connection failed. Check address, TLS, and proxy settings")
	}
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		defer res.Body.Close()
		// Only retry a field-level rejection, never a timeout, 5xx, or an
		// interrupted generation. Error bodies may echo credentials.
		if path == "chat/completions" && (res.StatusCode == 400 || res.StatusCode == 422) {
			b, _ := io.ReadAll(io.LimitReader(res.Body, 8192))
			hint := strings.ToLower(string(b))
			if rejectsStreamOptions(b) {
				return nil, errStreamOptions
			}
			if strings.Contains(hint, "tools") || strings.Contains(hint, "tool_choice") {
				return nil, fmt.Errorf("API rejected tool parameters (HTTP %d). Try /ask followed by your prompt", res.StatusCode)
			}
		}
		return nil, fmt.Errorf("API %s: HTTP %d %s", path, res.StatusCode, http.StatusText(res.StatusCode))
	}
	return res, nil
}
func validID(id string) bool {
	return id != "" && len(id) <= 512 && !strings.ContainsAny(id, "\r\n\t\x00")
}
func chatModel(m model) bool {
	if len(m.Modalities) > 0 {
		for _, mode := range m.Modalities {
			if mode == "text" {
				return true
			}
		}
		return false
	}
	id := strings.ToLower(m.ID)
	for _, token := range []string{"embedding", "whisper", "tts-", "dall-e", "gpt-image", "moderation", "rerank", "text-to-speech", "stable-diffusion"} {
		if strings.Contains(id, token) {
			return false
		}
	}
	return true
}
func (m model) tools() bool {
	if m.Capabilities.Tools != nil {
		return *m.Capabilities.Tools
	}
	if m.Capabilities.ToolCall != nil {
		return *m.Capabilities.ToolCall
	}
	if len(m.Supported) > 0 {
		for _, s := range m.Supported {
			if s == "tools" || s == "tool_choice" {
				return true
			}
		}
		return false
	}
	return true // unknown support, allow explicit chat-only mode
}
func (m model) efforts(e endpoint) []kit.EffortOption {
	id := strings.ToLower(m.ID)
	enabled := m.Capabilities.Reasoning || (e.protocol == anthropic && (strings.Contains(id, "3-7") || strings.Contains(id, "sonnet-4") || strings.Contains(id, "opus-4"))) || strings.Contains(id, "gpt-5") || strings.HasPrefix(id, "o3") || strings.HasPrefix(id, "o4")
	for _, s := range m.Supported {
		if s == "reasoning" || s == "reasoning_effort" {
			enabled = true
		}
	}
	if !enabled {
		return nil
	}
	return []kit.EffortOption{{Level: "default", Label: "Default"}, {Level: "low", Label: "Low"}, {Level: "medium", Label: "Medium"}, {Level: "high", Label: "High"}}
}
func (e endpoint) cacheKey() string {
	return digest(e.route + e.key + e.protocol + strings.Join(e.manual, ","))
}
func (a *agent) cached(e endpoint) catalog {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.catalogs[e.cacheKey()]
}
func (a *agent) discover(ctx context.Context, e endpoint) ([]model, error) {
	old := a.cached(e)
	if time.Since(old.at) < 30*time.Second && len(old.models) > 0 {
		return old.models, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 7*time.Second)
	defer cancel()
	var data struct {
		Data []json.RawMessage `json:"data"`
	}
	res, err := a.request(ctx, e, "models", nil)
	if err == nil {
		defer res.Body.Close()
		err = json.NewDecoder(io.LimitReader(res.Body, 8<<20)).Decode(&data)
	}
	if err != nil && len(old.models) > 0 {
		return old.models, nil
	}
	var list []model
	seen := map[string]bool{}
	add := func(m model) {
		m.ID = strings.TrimSpace(m.ID)
		if validID(m.ID) && !seen[m.ID] {
			seen[m.ID] = true
			list = append(list, m)
		}
	}
	if err == nil {
		for _, raw := range data.Data {
			var m model
			if json.Unmarshal(raw, &m) != nil {
				// Some compatible catalogs return strings or vendor-specific
				// capability formats. Preserve valid IDs even in mixed lists.
				var row struct{ ID string }
				if json.Unmarshal(raw, &row) != nil {
					_ = json.Unmarshal(raw, &row.ID)
				}
				m = model{ID: row.ID}
			}
			if chatModel(m) {
				add(m)
			}
		}
	}
	for _, id := range e.manual {
		add(model{ID: id})
	}
	if len(list) == 0 {
		if err == nil {
			err = errors.New("no chat models found; add a model ID manually")
		}
		return nil, err
	}
	sort.Slice(list, func(i, j int) bool { return list[i].ID < list[j].ID })
	a.mu.Lock()
	a.catalogs[e.cacheKey()] = catalog{time.Now(), list}
	a.mu.Unlock()
	return list, nil
}
func (a *agent) ListModels(ctx context.Context, _, _ string) ([]kit.ModelChoice, error) {
	es, err := a.endpoints(ctx)
	if err != nil {
		return nil, err
	}
	lists := make([][]model, len(es))
	errs := make([]error, len(es))
	var wg sync.WaitGroup
	for i, e := range es {
		wg.Go(func() { lists[i], errs[i] = a.discover(ctx, e) })
	}
	wg.Wait()
	var out []kit.ModelChoice
	for i, e := range es {
		for _, m := range lists[i] {
			label := m.ID
			if len(es) > 1 {
				label = e.name + " · " + m.ID
			}
			if !m.tools() {
				label += " · Chat"
			}
			out = append(out, kit.ModelChoice{ID: "u:" + e.route + ":" + m.ID, Label: label, IconKind: "universal", Efforts: m.efforts(e)})
		}
	}
	if len(out) == 0 {
		return nil, errors.Join(errs...)
	}
	a.sortModels(ctx, out)
	return out, nil
}
func (a *agent) resolve(ctx context.Context, id string) (endpoint, model, error) {
	es, err := a.endpoints(ctx)
	if err != nil {
		return endpoint{}, model{}, err
	}
	e := es[0]
	routed := strings.HasPrefix(id, "u:")
	if routed {
		route, raw, ok := strings.Cut(id[2:], ":")
		found := false
		for _, target := range es {
			if target.route == route {
				e = target
				found = true
				break
			}
		}
		if !ok || !found || !validID(raw) {
			return e, model{}, errors.New("API address changed. Select a model again")
		}
		id = raw
	}
	list := a.cached(e).models
	if routed && len(list) == 0 {
		list, _ = a.discover(ctx, e)
	}
	if id == "" {
		list, err = a.discover(ctx, e)
		if err != nil {
			return e, model{}, err
		}
		return e, list[0], nil
	}
	for _, m := range list {
		if m.ID == id {
			return e, m, nil
		}
	}
	if !validID(id) {
		return e, model{}, errors.New("invalid model ID")
	}
	return e, model{ID: id}, nil
}
