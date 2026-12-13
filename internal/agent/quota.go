package agent

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const (
	maxQuotaResponse = 1024 * 1024
	quotaHTTPTimeout = 10 * time.Second
	codexUsageURL    = "https://chatgpt.com/backend-api/wham/usage"
	claudeUsageURL   = "https://api.anthropic.com/api/oauth/usage"
	openCodeUsageURL = "https://opencode.ai/zen/go/v1/usage"
	grokUsageURL     = "https://cli-chat-proxy.grok.com/v1/billing"
	zcodeUsagePath   = "/api/monitor/usage/quota/limit"
)

var (
	errQuotaRead = errors.New("could not read account usage")
	errQuotaSize = errors.New("account usage response too large")
	errQuotaAuth = fmt.Errorf("%w: sign-in required", ErrQuotaUnavailable)
)

// QuotaRateLimit reports when a provider allows another usage request.
type QuotaRateLimit struct{ RetryAt time.Time }

func (e *QuotaRateLimit) Error() string { return "account usage temporarily rate limited" }

type quotaSource struct {
	home   string
	getenv func(string) string
	run    func(context.Context, string, []string, ...string) ([]byte, error)
	http   *http.Client
}

func ReadQuota(ctx context.Context, cli CLIStatus) (Quota, error) {
	if prov, ok := DefaultRegistry().Get(cli.Provider); ok && isExternalProvider(prov) {
		if !prov.Descriptor().Capabilities.SupportsQuota {
			return Quota{}, ErrQuotaUnavailable
		}
		return prov.ProbeQuota(ctx, cli)
	}
	return builtinReadQuota(ctx, cli)
}

func builtinReadQuota(ctx context.Context, cli CLIStatus) (Quota, error) {
	// The native quota sources can read credentials belonging to a different
	// account from the one used in the WSL distribution.
	if !cli.Installed || cli.InWSL() {
		return Quota{}, ErrQuotaUnavailable
	}
	home, _ := os.UserHomeDir()
	source := quotaSource{home: home, getenv: os.Getenv, run: runQuotaCommand, http: http.DefaultClient}
	return source.read(ctx, cli)
}

func (s quotaSource) read(ctx context.Context, cli CLIStatus) (Quota, error) {
	if read := s.quotaReader(cli); read != nil {
		return read(ctx)
	}
	return Quota{}, ErrQuotaUnavailable
}

// SupportsQuota reports whether MyCode has an account usage reader for the provider.
func SupportsQuota(provider Provider) bool {
	if prov, ok := DefaultRegistry().Get(provider); ok && isExternalProvider(prov) {
		return prov.Descriptor().Capabilities.SupportsQuota
	}
	return (quotaSource{}).quotaReader(CLIStatus{Provider: provider}) != nil
}

func (s quotaSource) quotaReader(cli CLIStatus) func(context.Context) (Quota, error) {
	switch cli.Provider {
	case ProviderCodex:
		return func(ctx context.Context) (Quota, error) { return s.codex(ctx, cli.Path) }
	case ProviderClaude:
		return s.claude
	case ProviderAntigravity:
		return func(ctx context.Context) (Quota, error) { return s.antigravity(ctx, cli.Path) }
	case ProviderOpenCode:
		return s.openCode
	case ProviderHermes:
		return func(ctx context.Context) (Quota, error) { return s.hermes(ctx, cli.Path) }
	case ProviderZCode:
		return s.zcode
	case ProviderPi:
		return s.pi
	case ProviderGrok:
		return s.grok
	case ProviderKimi:
		return s.kimi
	case ProviderDSH:
		return s.dsh
	case ProviderDroid:
		return s.droid
	default:
		return nil
	}
}

func (s quotaSource) dir(variable string, fallback ...string) string {
	dir := strings.TrimSpace(s.getenv(variable))
	if dir == "~" {
		return s.home
	}
	if rel, ok := strings.CutPrefix(dir, "~/"); ok {
		return filepath.Join(s.home, rel)
	}
	if dir != "" {
		return dir
	}
	if s.home == "" {
		return ""
	}
	return filepath.Join(append([]string{s.home}, fallback...)...)
}

func quotaJSON[T any](path string) (T, bool) {
	var value T
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxQuotaResponse {
		return value, false
	}
	file, err := os.Open(path)
	if err != nil {
		return value, false
	}
	defer file.Close()
	raw, err := readQuotaBytes(file)
	if err != nil || json.Unmarshal(raw, &value) != nil {
		var zero T
		return zero, false
	}
	return value, true
}

func readQuotaBytes(r io.Reader) ([]byte, error) {
	raw, err := io.ReadAll(io.LimitReader(r, maxQuotaResponse+1))
	if len(raw) > maxQuotaResponse {
		return nil, errQuotaSize
	}
	return raw, err
}

func (s quotaSource) fetch(ctx context.Context, url, token string, headers map[string]string, parse func([]byte) (Quota, error)) (Quota, error) {
	if strings.TrimSpace(token) == "" || strings.ContainsAny(token, "\r\n") {
		return Quota{}, ErrQuotaUnavailable
	}
	ctx, cancel := context.WithTimeout(ctx, quotaHTTPTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return Quota{}, errQuotaRead
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	for key, value := range headers {
		req.Header.Set(key, value)
	}
	// The local login is scoped to the provider's fixed endpoint, including on redirects.
	client := *s.http
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	res, err := client.Do(req)
	if err != nil {
		return Quota{}, errQuotaRead
	}
	defer res.Body.Close()
	switch res.StatusCode {
	case http.StatusUnauthorized, http.StatusForbidden:
		return Quota{}, errQuotaAuth
	case http.StatusTooManyRequests:
		return Quota{}, &QuotaRateLimit{RetryAt: quotaRetryAt(res.Header.Get("Retry-After"), time.Now())}
	case http.StatusOK:
	default:
		return Quota{}, errQuotaRead
	}
	data, err := readQuotaBytes(res.Body)
	if err != nil {
		return Quota{}, errQuotaRead
	}
	q, err := parse(data)
	if err != nil && !errors.Is(err, ErrQuotaUnavailable) {
		return Quota{}, errQuotaRead
	}
	return q, err
}

func quotaRetryAt(value string, now time.Time) time.Time {
	if seconds, err := strconv.ParseInt(value, 10, 32); err == nil && seconds > 0 {
		return now.Add(time.Duration(seconds) * time.Second)
	}
	if date, err := http.ParseTime(value); err == nil && date.After(now) {
		return date
	}
	return now.Add(5 * time.Minute)
}

func quotaCommand(ctx context.Context, bin string, env []string, args ...string) *agentProcess {
	cmd := newAgentProcess(exec.CommandContext(ctx, bin, args...))
	cmd.Env = append(cmd.Environ(), env...)
	// Read-time probes should not inherit repository-specific agent configuration.
	cmd.Dir, _ = os.UserHomeDir()
	cmd.WaitDelay = time.Second
	return cmd
}

type quotaOutput struct{ bytes.Buffer }

func (w *quotaOutput) Write(p []byte) (int, error) {
	if len(p) > maxQuotaResponse-w.Len() {
		return 0, errQuotaSize
	}
	return w.Buffer.Write(p)
}

func runQuotaCommand(ctx context.Context, bin string, env []string, args ...string) ([]byte, error) {
	cmd := quotaCommand(ctx, bin, env, args...)
	var out quotaOutput
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil {
		return nil, errQuotaRead
	}
	return out.Bytes(), nil
}

func (s quotaSource) codex(ctx context.Context, bin string) (Quota, error) {
	dir := s.dir("CODEX_HOME", ".codex")
	if dir == "" {
		return Quota{}, ErrQuotaUnavailable
	}
	type credentials struct {
		Mode   string `json:"auth_mode"`
		APIKey string `json:"OPENAI_API_KEY"`
		Tokens struct {
			Access  string `json:"access_token"`
			Account string `json:"account_id"`
		} `json:"tokens"`
	}
	auth, _ := quotaJSON[credentials](filepath.Join(dir, "auth.json"))
	if auth.Mode == "apikey" || (auth.Tokens.Access == "" && (auth.APIKey != "" || s.getenv("OPENAI_API_KEY") != "")) {
		return Quota{}, ErrQuotaUnavailable
	}
	if bin != "" {
		q, err := probeCodexQuota(ctx, bin)
		if err == nil {
			return q, nil
		}
		if auth.Tokens.Access == "" {
			return Quota{}, err
		}
	}
	return s.codexWeb(ctx, auth.Tokens.Access, auth.Tokens.Account)
}

func (s quotaSource) codexWeb(ctx context.Context, token, account string) (Quota, error) {
	headers := map[string]string{"User-Agent": "codex_cli_rs"}
	if account != "" {
		headers["ChatGPT-Account-Id"] = account
	}
	return s.fetch(ctx, codexUsageURL, token, headers, parseCodexWebQuota)
}

func probeCodexQuota(ctx context.Context, bin string) (Quota, error) {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	cmd := quotaCommand(ctx, bin, nil, "-c", "approval_policy=never", "-c", "features.plugins=false", "app-server", "--stdio")
	in, err := cmd.StdinPipe()
	if err != nil {
		return Quota{}, errQuotaRead
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		in.Close()
		return Quota{}, errQuotaRead
	}
	if err := cmd.Start(); err != nil {
		in.Close()
		out.Close()
		return Quota{}, errQuotaRead
	}
	defer func() {
		in.Close()
		_ = cmd.kill()
		_ = cmd.Wait()
	}()
	return readCodexQuotaRPC(out, in)
}

func readCodexQuotaRPC(out io.Reader, in io.Writer) (Quota, error) {
	enc := json.NewEncoder(in)
	scan := bufio.NewScanner(out)
	scan.Buffer(make([]byte, 4096), maxQuotaResponse)
	send := func(method, id string, params json.RawMessage) error {
		return enc.Encode(codexRPCMessage{JSONRPC: "2.0", Method: method, ID: json.RawMessage(id), Params: params})
	}
	read := func(id string) (json.RawMessage, error) {
		for scan.Scan() {
			var msg codexRPCMessage
			if json.Unmarshal(scan.Bytes(), &msg) != nil || msg.Method != "" || string(msg.ID) != id {
				continue
			}
			if msg.Error != nil {
				return nil, ErrQuotaUnavailable
			}
			return msg.Result, nil
		}
		return nil, errQuotaRead
	}
	const initialize = `{"clientInfo":{"name":"mycode","version":"1.0.0"},"capabilities":{"experimentalApi":true}}`
	if err := send("initialize", "1", json.RawMessage(initialize)); err != nil {
		return Quota{}, errQuotaRead
	}
	if _, err := read("1"); err != nil {
		return Quota{}, err
	}
	if send("initialized", "", json.RawMessage("{}")) != nil || send("account/rateLimits/read", "2", json.RawMessage("{}")) != nil {
		return Quota{}, errQuotaRead
	}
	result, err := read("2")
	if err != nil {
		return Quota{}, err
	}
	q, err := parseCodexQuota(result)
	if err != nil && !errors.Is(err, ErrQuotaUnavailable) {
		return Quota{}, errQuotaRead
	}
	return q, err
}

func (s quotaSource) antigravity(ctx context.Context, bin string) (Quota, error) {
	if bin == "" {
		return Quota{}, ErrQuotaUnavailable
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	versionCtx, cancelVersion := context.WithTimeout(ctx, 5*time.Second)
	defer cancelVersion()
	env := []string{"AGY_CLI_DISABLE_AUTO_UPDATE=true"}
	version, err := s.run(versionCtx, bin, env, "--version")
	if err != nil {
		return Quota{}, err
	}
	// Older agy versions send /usage as a model prompt.
	if v := ExtractVersion(string(version)); v == "" || IsNewerVersion(v, "1.1.11") {
		return Quota{}, ErrQuotaUnavailable
	}
	out, err := s.run(ctx, bin, env, "-p", "/usage", "--output-format", "json", "--print-timeout", "20s")
	if err != nil {
		return Quota{}, ErrQuotaUnavailable
	}
	return parseAntigravityQuota(out)
}

func (s quotaSource) hermes(ctx context.Context, bin string) (Quota, error) {
	if bin == "" {
		return Quota{}, ErrQuotaUnavailable
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	out, err := s.run(ctx, bin, nil, "usage", "--json")
	if err != nil {
		return Quota{}, ErrQuotaUnavailable
	}
	q, err := parseHermesQuota(out)
	if err != nil && !errors.Is(err, ErrQuotaUnavailable) {
		return Quota{}, errQuotaRead
	}
	return q, err
}
