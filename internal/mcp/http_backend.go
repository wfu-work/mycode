package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

var (
	defaultHTTPMu     sync.RWMutex
	defaultHTTPClient = &http.Client{Timeout: 30 * time.Second}
)

// SetDefaultHTTPClient configures the fallback HTTP client used by HTTPBackend
// instances that do not supply an explicit Client (e.g. to apply proxy settings).
func SetDefaultHTTPClient(client *http.Client) {
	defaultHTTPMu.Lock()
	if client == nil {
		defaultHTTPClient = &http.Client{Timeout: 30 * time.Second}
	} else {
		defaultHTTPClient = client
	}
	defaultHTTPMu.Unlock()
}

func resolveMCPHTTPClient(explicit *http.Client) *http.Client {
	if explicit != nil {
		return explicit
	}
	defaultHTTPMu.RLock()
	c := defaultHTTPClient
	defaultHTTPMu.RUnlock()
	return c
}

// HTTPBackend implements Backend against a running MyCode HTTP API
// (`mycode serve` or desktop remote bridge).
type HTTPBackend struct {
	BaseURL      string
	Token        string
	Client       *http.Client
	PollInterval time.Duration
	WaitTimeout  time.Duration
}

// NewHTTPBackend builds an HTTPBackend targeting baseURL with Bearer auth token.
func NewHTTPBackend(baseURL, token string) *HTTPBackend {
	base := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if base == "" {
		base = "http://127.0.0.1:9420"
	}
	return &HTTPBackend{
		BaseURL:      base,
		Token:        strings.TrimSpace(token),
		PollInterval: 350 * time.Millisecond,
		WaitTimeout:  5 * time.Minute,
	}
}

type apiSnapshot struct {
	Repos []struct {
		ID         string `json:"id"`
		Name       string `json:"name"`
		Path       string `json:"path"`
		BaseBranch string `json:"base_branch"`
	} `json:"repos"`
	Agents []struct {
		ID           string `json:"id"`
		Name         string `json:"name"`
		Label        string `json:"label"`
		Installed    bool   `json:"installed"`
		DefaultModel string `json:"default_model"`
	} `json:"agents"`
	Threads []apiThread `json:"threads"`
}

type apiThread struct {
	ID           string `json:"id"`
	RepoName     string `json:"repo_name"`
	Title        string `json:"title"`
	Provider     string `json:"provider"`
	Model        string `json:"model"`
	Status       string `json:"status"`
	Workspace    string `json:"workspace"`
	Branch       string `json:"branch"`
	WorktreePath string `json:"worktree_path"`
	UpdatedAt    string `json:"updated_at"`
	Messages     []struct {
		ID   string `json:"id"`
		Role string `json:"role"`
		Text string `json:"text"`
	} `json:"messages"`
}

func (t apiThread) toSummary() ThreadSummary {
	return ThreadSummary{
		ID:            t.ID,
		RepoName:      t.RepoName,
		Title:         t.Title,
		Provider:      t.Provider,
		Model:         t.Model,
		Status:        t.Status,
		WorkspaceMode: t.Workspace,
		Branch:        t.Branch,
		WorktreePath:  t.WorktreePath,
		UpdatedAt:     t.UpdatedAt,
	}
}

func (t apiThread) toDetail(limit int) ThreadDetail {
	msgs := t.Messages
	if limit > 0 && len(msgs) > limit {
		msgs = msgs[len(msgs)-limit:]
	}
	out := make([]MessageSummary, 0, len(msgs))
	for _, m := range msgs {
		role := strings.TrimSpace(m.Role)
		if role == "" {
			role = "assistant"
		}
		out = append(out, MessageSummary{
			ID:   m.ID,
			Role: role,
			Text: m.Text,
		})
	}
	return ThreadDetail{
		ThreadSummary: t.toSummary(),
		Messages:      out,
	}
}

func (b *HTTPBackend) doJSON(ctx context.Context, method, path string, body any, out any) error {
	var bodyReader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return err
		}
		bodyReader = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, b.BaseURL+path, bodyReader)
	if err != nil {
		return err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if b.Token != "" {
		req.Header.Set("Authorization", "Bearer "+b.Token)
	}
	client := resolveMCPHTTPClient(b.Client)
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	data, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var errBody struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(data, &errBody) == nil && errBody.Error != "" {
			return fmt.Errorf("server %d: %s", resp.StatusCode, errBody.Error)
		}
		return fmt.Errorf("server %d: %s", resp.StatusCode, strings.TrimSpace(string(data)))
	}
	if out != nil && len(data) > 0 {
		if err := json.Unmarshal(data, out); err != nil {
			return fmt.Errorf("decode %s: %w", path, err)
		}
	}
	return nil
}

func (b *HTTPBackend) snapshot(ctx context.Context) (apiSnapshot, error) {
	var snap apiSnapshot
	err := b.doJSON(ctx, http.MethodGet, "/api/v1/snapshot", nil, &snap)
	return snap, err
}

func (b *HTTPBackend) ListProjects(ctx context.Context) ([]ProjectSummary, error) {
	snap, err := b.snapshot(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]ProjectSummary, 0, len(snap.Repos))
	for _, r := range snap.Repos {
		out = append(out, ProjectSummary{
			ID:         r.ID,
			Name:       r.Name,
			Path:       r.Path,
			BaseBranch: r.BaseBranch,
		})
	}
	return out, nil
}

func (b *HTTPBackend) ListThreads(ctx context.Context, projectFilter, statusFilter string) ([]ThreadSummary, error) {
	snap, err := b.snapshot(ctx)
	if err != nil {
		return nil, err
	}
	pf := strings.ToLower(strings.TrimSpace(projectFilter))
	sf := strings.ToLower(strings.TrimSpace(statusFilter))
	out := make([]ThreadSummary, 0, len(snap.Threads))
	for _, th := range snap.Threads {
		if pf != "" && !strings.Contains(strings.ToLower(th.RepoName), pf) && !strings.Contains(strings.ToLower(th.WorktreePath), pf) {
			continue
		}
		if sf != "" && strings.ToLower(th.Status) != sf {
			continue
		}
		out = append(out, th.toSummary())
	}
	return out, nil
}

func (b *HTTPBackend) GetThread(ctx context.Context, threadID string, messageLimit int) (ThreadDetail, error) {
	var th apiThread
	if err := b.doJSON(ctx, http.MethodGet, "/api/v1/threads/"+url.PathEscape(threadID), nil, &th); err != nil {
		return ThreadDetail{}, err
	}
	return th.toDetail(messageLimit), nil
}

func (b *HTTPBackend) RunThread(ctx context.Context, req RunThreadRequest) (ThreadDetail, error) {
	project := strings.TrimSpace(req.Project)
	payload := map[string]any{
		"prompt":   strings.TrimSpace(req.Prompt),
		"provider": strings.TrimSpace(req.Agent),
	}
	if payload["provider"] == "" {
		payload["provider"] = "claude"
	}
	mode := strings.TrimSpace(req.WorkspaceMode)
	if project == "" {
		if mode == "" {
			mode = "quick"
		}
	} else {
		if mode == "" {
			mode = "main"
		}
		if filepath.IsAbs(project) || strings.HasPrefix(project, "~") || strings.Contains(project, string(filepath.Separator)) {
			// Ensure repo is registered; ignore harmless errors if already known.
			_ = b.doJSON(ctx, http.MethodPost, "/api/v1/repos", map[string]string{"path": project}, nil)
			payload["repo_path"] = project
		} else {
			payload["repo_name"] = project
		}
	}
	payload["workspace_mode"] = mode
	if m := strings.TrimSpace(req.Model); m != "" {
		payload["model"] = m
	}

	var created apiThread
	if err := b.doJSON(ctx, http.MethodPost, "/api/v1/threads", payload, &created); err != nil {
		return ThreadDetail{}, err
	}
	if !req.Wait {
		return created.toDetail(20), nil
	}
	return b.waitForThread(ctx, created.ID)
}

func (b *HTTPBackend) SayThread(ctx context.Context, req SayThreadRequest) (ThreadDetail, error) {
	path := "/api/v1/threads/" + url.PathEscape(strings.TrimSpace(req.ThreadID)) + "/messages"
	if err := b.doJSON(ctx, http.MethodPost, path, map[string]any{"text": strings.TrimSpace(req.Prompt)}, nil); err != nil {
		return ThreadDetail{}, err
	}
	if !req.Wait {
		return b.GetThread(ctx, req.ThreadID, 20)
	}
	return b.waitForThread(ctx, req.ThreadID)
}

func (b *HTTPBackend) ListDevices(ctx context.Context) ([]DeviceSummary, error) {
	var resp struct {
		Devices []DeviceSummary `json:"devices"`
	}
	if err := b.doJSON(ctx, http.MethodGet, "/api/v1/devices", nil, &resp); err != nil {
		return nil, err
	}
	return resp.Devices, nil
}

func (b *HTTPBackend) ListPeers(ctx context.Context) ([]PeerSummary, error) {
	snap, err := b.snapshot(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]PeerSummary, 0, len(snap.Agents))
	for _, a := range snap.Agents {
		name := a.Name
		if name == "" {
			name = a.Label
		}
		out = append(out, PeerSummary{
			ID:        a.ID,
			Name:      name,
			Installed: a.Installed,
			Version:   a.DefaultModel,
		})
	}
	return out, nil
}

func (b *HTTPBackend) AskPeer(ctx context.Context, req AskPeerRequest) (AskPeerResponse, error) {
	mode := "quick"
	if strings.TrimSpace(req.Project) != "" {
		mode = "main"
	}
	detail, err := b.RunThread(ctx, RunThreadRequest{
		Project:       req.Project,
		Prompt:        req.Prompt,
		Agent:         req.Peer,
		WorkspaceMode: mode,
		Wait:          req.Wait,
	})
	if err != nil {
		return AskPeerResponse{}, err
	}
	var reply string
	for i := len(detail.Messages) - 1; i >= 0; i-- {
		if detail.Messages[i].Role == "assistant" && strings.TrimSpace(detail.Messages[i].Text) != "" {
			reply = detail.Messages[i].Text
			break
		}
	}
	return AskPeerResponse{Thread: detail.ThreadSummary, Reply: reply}, nil
}

// CallPluginRPC forwards a domain RPC invocation (e.g. mobile.*) to an active plugin
// managed by the target MyCode host over POST /api/v1/plugins/{id}/rpc.
func (b *HTTPBackend) CallPluginRPC(ctx context.Context, pluginID, method string, params any) (json.RawMessage, error) {
	path := "/api/v1/plugins/" + url.PathEscape(strings.TrimSpace(pluginID)) + "/rpc"
	var resp struct {
		Result json.RawMessage `json:"result"`
	}
	body := map[string]any{
		"method": strings.TrimSpace(method),
	}
	if params != nil {
		body["params"] = params
	}
	if err := b.doJSON(ctx, http.MethodPost, path, body, &resp); err != nil {
		return nil, err
	}
	return resp.Result, nil
}

func (b *HTTPBackend) waitForThread(ctx context.Context, threadID string) (ThreadDetail, error) {
	timeout := b.WaitTimeout
	if timeout <= 0 {
		timeout = 5 * time.Minute
	}
	interval := b.PollInterval
	if interval <= 0 {
		interval = 350 * time.Millisecond
	}
	waitCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		detail, err := b.GetThread(waitCtx, threadID, 30)
		if err != nil {
			return ThreadDetail{}, err
		}
		if !isActiveThreadStatus(detail.Status) {
			return detail, nil
		}
		select {
		case <-waitCtx.Done():
			return detail, waitCtx.Err()
		case <-ticker.C:
		}
	}
}

func isActiveThreadStatus(status string) bool {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "running", "starting", "streaming", "queued", "pending":
		return true
	default:
		return false
	}
}
