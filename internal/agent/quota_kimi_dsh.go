package agent

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"
)

const (
	kimiQuotaPath  = "/coding/v1/usages"
	dshBalanceURL  = "https://api.deepseek.com/user/balance"
	kimiChinaHost  = "api.kimi.com"
	kimiGlobalHost = "api.kimi.ai"
)

func (s quotaSource) kimi(ctx context.Context) (Quota, error) {
	host, token := s.kimiCredentials()
	if token == "" {
		return Quota{}, ErrQuotaUnavailable
	}
	return s.fetch(ctx, "https://"+host+kimiQuotaPath, token, nil, parseKimiQuota)
}

func (s quotaSource) kimiCredentials() (string, string) {
	defaultHost := firstNonEmpty(kimiQuotaHost(s.getenv("KIMI_CODE_BASE_URL")), kimiChinaHost)
	var dirs []string
	switch {
	case strings.TrimSpace(s.getenv("KIMI_CODE_HOME")) != "":
		dirs = append(dirs, s.dir("KIMI_CODE_HOME"))
	case strings.TrimSpace(s.getenv("KIMI_SHARE_DIR")) != "":
		dirs = append(dirs, s.dir("KIMI_SHARE_DIR"))
	case s.home != "":
		dirs = append(dirs, filepath.Join(s.home, ".kimi-code"), filepath.Join(s.home, ".kimi"))
	}

	var preferredHost, configHost, configKey string
	for _, dir := range dirs {
		host := defaultHost
		var oauthName string
		if raw, err := os.ReadFile(filepath.Join(dir, "config.toml")); err == nil && len(raw) > 0 {
			h, k, name := parseKimiConfigAuth(raw)
			if h != "" {
				host = h
				preferredHost = firstNonEmpty(preferredHost, h)
			}
			oauthName = name
			if k != "" && configKey == "" {
				configHost, configKey = host, k
			}
		}
		oauthName = firstNonEmpty(oauthName, "kimi-code")
		paths := []string{filepath.Join("credentials", oauthName+".json")}
		if oauthName == "kimi-code" {
			paths = append(paths, "credentials/managed:kimi-code.json")
		}
		paths = append(paths, "credentials.json", "oauth.json", "auth.json")
		for _, path := range paths {
			if tok := readKimiJSONToken(filepath.Join(dir, path)); tok != "" {
				return host, tok
			}
		}
	}
	if configKey != "" {
		return configHost, configKey
	}
	return firstNonEmpty(preferredHost, defaultHost), firstNonEmpty(s.getenv("KIMI_API_KEY"), s.getenv("MOONSHOT_API_KEY"))
}

func kimiQuotaHost(rawURL string) string {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return ""
	}
	switch strings.ToLower(u.Hostname()) {
	case kimiGlobalHost:
		return kimiGlobalHost
	case kimiChinaHost:
		return kimiChinaHost
	default:
		return ""
	}
}

func parseKimiConfigAuth(raw []byte) (host, apiKey, oauthName string) {
	unquote := func(s string) string {
		s = strings.TrimSpace(s)
		if idx := strings.Index(s, " #"); idx >= 0 {
			s = strings.TrimSpace(s[:idx])
		}
		return strings.Trim(s, `"'`)
	}
	var inKimiProvider, inOAuth bool
	for _, line := range strings.Split(string(raw), "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		if strings.HasPrefix(trimmed, "[") && strings.HasSuffix(trimmed, "]") {
			hdr := strings.ToLower(strings.TrimSpace(trimmed[1 : len(trimmed)-1]))
			inKimiProvider = strings.HasPrefix(hdr, "providers.") && (strings.Contains(hdr, "kimi") || strings.Contains(hdr, "moonshot"))
			inOAuth = strings.HasSuffix(hdr, ".oauth")
			continue
		}
		if !inKimiProvider {
			continue
		}
		key, val, ok := strings.Cut(trimmed, "=")
		if !ok {
			continue
		}
		key = strings.TrimSpace(key)
		v := unquote(val)
		if inOAuth {
			if key == "key" {
				oauthName = kimiOAuthName(v)
			}
			continue
		}
		switch key {
		case "base_url":
			if h := kimiQuotaHost(v); h != "" {
				host = h
			}
		case "api_key":
			if v != "" && apiKey == "" {
				apiKey = v
			}
		}
	}
	return host, apiKey, oauthName
}

func kimiOAuthName(key string) string {
	// Limit credential references to the managed Kimi login files.
	key = strings.TrimPrefix(key, "oauth/")
	if key == "kimi-code" {
		return key
	}
	if suffix, ok := strings.CutPrefix(key, "kimi-code-env-"); ok && len(suffix) == 16 {
		if _, err := hex.DecodeString(suffix); err == nil {
			return key
		}
	}
	return ""
}

func readKimiJSONToken(path string) string {
	raw, ok := quotaJSON[map[string]any](path)
	if !ok {
		return ""
	}
	for _, k := range []string{"access_token", "accessToken", "token", "api_key", "apiKey"} {
		if v, ok := raw[k].(string); ok && strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	for _, nested := range []string{"oauth", "kimi", "credentials"} {
		if sub, ok := raw[nested].(map[string]any); ok {
			for _, k := range []string{"access_token", "accessToken", "token", "api_key", "apiKey"} {
				if v, ok := sub[k].(string); ok && strings.TrimSpace(v) != "" {
					return strings.TrimSpace(v)
				}
			}
		}
	}
	return ""
}

func parseKimiQuota(data []byte) (Quota, error) {
	type managedBucket struct {
		UsedRatio json.RawMessage `json:"used_ratio"`
		ResetTime string          `json:"reset_time"`
	}
	type bucket struct {
		Limit     json.RawMessage `json:"limit"`
		Used      json.RawMessage `json:"used"`
		Remaining json.RawMessage `json:"remaining"`
		ResetTime string          `json:"resetTime"`
	}
	var reply struct {
		User struct {
			Membership struct {
				Level string `json:"level"`
			} `json:"membership"`
		} `json:"user"`
		Usages struct {
			FiveHours managedBucket `json:"limit_5h"`
			Weekly    managedBucket `json:"limit_7d"`
			Monthly   managedBucket `json:"limit_month_total"`
			Code      managedBucket `json:"limit_month_code"`
		} `json:"usages"`
		Usage  *bucket `json:"usage"`
		Limits []struct {
			Window struct {
				Duration int    `json:"duration"`
				TimeUnit string `json:"timeUnit"`
			} `json:"window"`
			Detail bucket `json:"detail"`
		} `json:"limits"`
		Parallel *struct {
			Limit json.RawMessage `json:"limit"`
		} `json:"parallel"`
	}
	if err := json.Unmarshal(data, &reply); err != nil {
		return Quota{}, err
	}

	parseNum := func(raw json.RawMessage) (float64, bool) {
		value := strings.TrimSpace(strings.Trim(string(raw), `"`))
		v, err := strconv.ParseFloat(value, 64)
		return v, err == nil
	}
	q := Quota{Plan: formatKimiPlan(reply.User.Membership.Level)}
	for _, window := range []struct {
		name    string
		minutes int
		bucket  managedBucket
	}{
		{"", quotaFiveHours, reply.Usages.FiveHours},
		{"", quotaWeek, reply.Usages.Weekly},
		{"Kimi", quotaMonth, reply.Usages.Monthly},
		{"Kimi Code", quotaMonth, reply.Usages.Code},
	} {
		if ratio, ok := parseNum(window.bucket.UsedRatio); ok {
			percent := ratio * 100
			q.addWindow(window.name, window.minutes, &percent, quotaTime(window.bucket.ResetTime))
		}
	}
	if len(q.Windows) > 0 {
		return q, nil
	}

	bucketPercent := func(b bucket) *float64 {
		limit, okL := parseNum(b.Limit)
		if !okL || limit <= 0 {
			return nil
		}
		if used, okU := parseNum(b.Used); okU {
			pct := used / limit * 100
			return &pct
		}
		if rem, okR := parseNum(b.Remaining); okR {
			pct := (limit - rem) / limit * 100
			return &pct
		}
		return nil
	}

	for _, lim := range reply.Limits {
		mins := lim.Window.Duration
		switch strings.ToUpper(strings.TrimSpace(lim.Window.TimeUnit)) {
		case "TIME_UNIT_HOUR":
			mins *= 60
		case "TIME_UNIT_DAY":
			mins *= 1440
		case "TIME_UNIT_SECOND":
			mins /= 60
		}
		if mins <= 0 {
			mins = quotaFiveHours
		}
		q.addWindow("", mins, bucketPercent(lim.Detail), quotaTime(lim.Detail.ResetTime))
	}
	if reply.Usage != nil {
		if pct := bucketPercent(*reply.Usage); pct != nil {
			q.addWindow("", quotaWeek, pct, quotaTime(reply.Usage.ResetTime))
		}
	}
	return q.reading()
}

func formatKimiPlan(level string) string {
	s := strings.TrimSpace(level)
	s = strings.TrimPrefix(strings.ToUpper(s), "LEVEL_")
	if s == "" {
		return ""
	}
	lower := strings.ToLower(s)
	return strings.ToUpper(lower[:1]) + lower[1:]
}

func (s quotaSource) dsh(ctx context.Context) (Quota, error) {
	token := s.dshToken()
	if token == "" {
		return Quota{}, ErrQuotaUnavailable
	}
	return s.fetch(ctx, dshBalanceURL, token, nil, parseDSHQuota)
}

func (s quotaSource) dshToken() string {
	dshHome := s.dir("DSH_HOME", ".dsh")
	if dshHome != "" {
		if raw, err := os.ReadFile(filepath.Join(dshHome, ".credentials.yaml")); err == nil {
			if key := parseDSHCredentialsKey(raw); key != "" {
				return key
			}
		}
	}
	if key := strings.TrimSpace(s.getenv("DEEPSEEK_API_KEY")); key != "" {
		return key
	}
	if dshHome == "" {
		return ""
	}
	raw, err := os.ReadFile(filepath.Join(dshHome, ".env"))
	if err != nil {
		return ""
	}
	var key string
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSpace(line)
		line = strings.TrimPrefix(line, "export ")
		name, value, ok := strings.Cut(line, "=")
		if ok && strings.TrimSpace(name) == "DEEPSEEK_API_KEY" {
			key = dshCredentialValue(value)
		}
	}
	return key
}

func parseDSHCredentialsKey(raw []byte) string {
	var doc map[string]yaml.Node
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		return ""
	}
	if refs, ok := doc["refs"]; ok {
		// Plugin records can carry their own keys. Only refs selects the managed DeepSeek key.
		var keys map[string]string
		if refs.Decode(&keys) == nil {
			return strings.TrimSpace(keys["DEEPSEEK_API_KEY"])
		}
		return ""
	}
	if doc["version"].Kind != 0 || doc["records"].Kind != 0 {
		return ""
	}
	// Older credential files did not have a refs table.
	for _, line := range strings.Split(string(raw), "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		k, v, ok := strings.Cut(trimmed, ":")
		if !ok {
			continue
		}
		key := strings.ToLower(strings.TrimSpace(k))
		if key != "apikey" && key != "api_key" && key != "deepseek_api_key" {
			continue
		}
		if val := dshCredentialValue(v); val != "" {
			return val
		}
	}
	return ""
}

func dshCredentialValue(value string) string {
	value = strings.TrimSpace(value)
	if strings.HasPrefix(value, "'") || strings.HasPrefix(value, `"`) {
		unquoted, _, ok := strings.Cut(value[1:], value[:1])
		if !ok {
			return ""
		}
		return unquoted
	}
	value, _, _ = strings.Cut(value, " #")
	return strings.TrimSpace(value)
}

func parseDSHQuota(data []byte) (Quota, error) {
	var reply struct {
		IsAvailable  *bool `json:"is_available"`
		BalanceInfos []struct {
			Currency        string `json:"currency"`
			TotalBalance    string `json:"total_balance"`
			GrantedBalance  string `json:"granted_balance"`
			ToppedUpBalance string `json:"topped_up_balance"`
		} `json:"balance_infos"`
	}
	if err := json.Unmarshal(data, &reply); err != nil {
		return Quota{}, err
	}
	if reply.IsAvailable == nil && len(reply.BalanceInfos) == 0 {
		return Quota{}, ErrQuotaUnavailable
	}
	q := Quota{}
	for _, info := range reply.BalanceInfos {
		bal := strings.TrimSpace(info.TotalBalance)
		cur := strings.ToUpper(strings.TrimSpace(info.Currency))
		if bal == "" {
			continue
		}
		if cur != "" {
			q.Details = append(q.Details, fmt.Sprintf("Balance: %s %s", bal, cur))
		} else {
			q.Details = append(q.Details, "Balance: "+bal)
		}
	}
	if len(q.Details) == 0 && reply.IsAvailable != nil && !*reply.IsAvailable {
		q.Details = append(q.Details, "Balance unavailable")
	}
	return q.reading()
}
