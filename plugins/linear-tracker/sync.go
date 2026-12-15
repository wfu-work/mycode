package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

type apiEndpoints struct {
	linearURL     string
	githubBaseURL string
	gitlabBaseURL string
}

func defaultAPIEndpoints() apiEndpoints {
	return apiEndpoints{
		linearURL:     "https://api.linear.app/graphql",
		githubBaseURL: "https://api.github.com",
		gitlabBaseURL: "https://gitlab.com/api/v4",
	}
}

func (tp *trackerPlugin) testConnection(ctx context.Context, kind sourceKind, cfg sourceConfig) (string, error) {
	switch kind {
	case sourceLinear:
		return tp.testLinear(ctx, cfg)
	case sourceGitHub:
		return tp.testGitHub(ctx, cfg)
	case sourceGitLab:
		return tp.testGitLab(ctx, cfg)
	case sourceLocal:
		return "本地工单库已就绪（离线免配置）", nil
	default:
		return "", fmt.Errorf("不支持的数据源: %s", kind)
	}
}

func (tp *trackerPlugin) syncSource(ctx context.Context, kind sourceKind, cfg sourceConfig) ([]trackerRecord, string, error) {
	switch kind {
	case sourceLinear:
		return tp.syncLinear(ctx, cfg)
	case sourceGitHub:
		return tp.syncGitHub(ctx, cfg)
	case sourceGitLab:
		return tp.syncGitLab(ctx, cfg)
	case sourceLocal:
		tp.mu.RLock()
		n := len(tp.localRecords)
		tp.mu.RUnlock()
		return nil, fmt.Sprintf("本地工单库共 %d 条", n), nil
	default:
		return nil, "", fmt.Errorf("不支持的数据源: %s", kind)
	}
}

func (tp *trackerPlugin) testLinear(ctx context.Context, cfg sourceConfig) (string, error) {
	token := strings.TrimSpace(cfg.APIToken)
	if token == "" {
		return "", errors.New("请先填写 Linear Personal API Key")
	}
	payload := map[string]any{
		"query": `query { viewer { name email } teams(first: 10) { nodes { key name } } }`,
	}
	var resp struct {
		Data struct {
			Viewer struct {
				Name  string `json:"name"`
				Email string `json:"email"`
			} `json:"viewer"`
			Teams struct {
				Nodes []struct {
					Key  string `json:"key"`
					Name string `json:"name"`
				} `json:"nodes"`
			} `json:"teams"`
		} `json:"data"`
		Errors []struct {
			Message string `json:"message"`
		} `json:"errors"`
	}
	if err := tp.doJSON(ctx, http.MethodPost, tp.endpoints.linearURL, map[string]string{
		"Authorization": token,
		"Content-Type":  "application/json",
	}, payload, &resp); err != nil {
		return "", err
	}
	if len(resp.Errors) > 0 {
		return "", errors.New(resp.Errors[0].Message)
	}
	var teamKeys []string
	for _, t := range resp.Data.Teams.Nodes {
		if t.Key != "" {
			teamKeys = append(teamKeys, t.Key)
		}
	}
	who := resp.Data.Viewer.Name
	if who == "" {
		who = resp.Data.Viewer.Email
	}
	if who == "" {
		who = "Linear Workspace"
	}
	if len(teamKeys) > 0 {
		return fmt.Sprintf("%s（团队: %s）", who, strings.Join(teamKeys, ", ")), nil
	}
	return who, nil
}

func (tp *trackerPlugin) syncLinear(ctx context.Context, cfg sourceConfig) ([]trackerRecord, string, error) {
	token := strings.TrimSpace(cfg.APIToken)
	if token == "" {
		return nil, "", errors.New("请先填写 Linear Personal API Key")
	}
	limit := cfg.effectiveLimit()
	teamKey := strings.TrimSpace(cfg.Target)

	filterParts := []string{}
	if !cfg.IncludeClosed {
		filterParts = append(filterParts, `state: { type: { nin: ["completed", "canceled"] } }`)
	}
	if teamKey != "" {
		filterParts = append(filterParts, fmt.Sprintf(`team: { key: { eqIgnoreCase: %q } }`, teamKey))
	}
	filterClause := ""
	if len(filterParts) > 0 {
		filterClause = ", filter: { " + strings.Join(filterParts, ", ") + " }"
	}
	query := fmt.Sprintf(`query {
  issues(first: %d%s, orderBy: updatedAt) {
    nodes {
      identifier
      title
      description
      url
      priorityLabel
      updatedAt
      state { name }
      assignee { name }
    }
  }
}`, limit, filterClause)

	var resp struct {
		Data struct {
			Issues struct {
				Nodes []struct {
					Identifier    string `json:"identifier"`
					Title         string `json:"title"`
					Description   string `json:"description"`
					URL           string `json:"url"`
					PriorityLabel string `json:"priorityLabel"`
					UpdatedAt     string `json:"updatedAt"`
					State         *struct {
						Name string `json:"name"`
					} `json:"state"`
					Assignee *struct {
						Name string `json:"name"`
					} `json:"assignee"`
				} `json:"nodes"`
			} `json:"issues"`
		} `json:"data"`
		Errors []struct {
			Message string `json:"message"`
		} `json:"errors"`
	}
	if err := tp.doJSON(ctx, http.MethodPost, tp.endpoints.linearURL, map[string]string{
		"Authorization": token,
		"Content-Type":  "application/json",
	}, map[string]any{"query": query}, &resp); err != nil {
		return nil, "", err
	}
	if len(resp.Errors) > 0 {
		return nil, "", errors.New(resp.Errors[0].Message)
	}

	out := make([]trackerRecord, 0, len(resp.Data.Issues.Nodes))
	for _, n := range resp.Data.Issues.Nodes {
		if strings.TrimSpace(n.Identifier) == "" {
			continue
		}
		status := "Todo"
		if n.State != nil && strings.TrimSpace(n.State.Name) != "" {
			status = strings.TrimSpace(n.State.Name)
		}
		assignee := "unassigned"
		if n.Assignee != nil && strings.TrimSpace(n.Assignee.Name) != "" {
			assignee = strings.TrimSpace(n.Assignee.Name)
		}
		prio := strings.TrimSpace(n.PriorityLabel)
		if prio == "" {
			prio = "Medium"
		}
		ts, _ := time.Parse(time.RFC3339, n.UpdatedAt)
		out = append(out, trackerRecord{
			Kind:        "issue",
			ID:          strings.TrimSpace(n.Identifier),
			Title:       strings.TrimSpace(n.Title),
			Status:      status,
			Priority:    prio,
			Assignee:    assignee,
			Description: truncateText(strings.TrimSpace(n.Description), 400),
			URL:         strings.TrimSpace(n.URL),
			Source:      sourceLinear,
			UpdatedAt:   ts,
		})
	}
	summary := fmt.Sprintf("Linear 已同步 %d 条工单", len(out))
	return out, summary, nil
}

func (tp *trackerPlugin) githubHeaders(token string) map[string]string {
	h := map[string]string{
		"Accept":     "application/vnd.github+json",
		"User-Agent": "MyCode-Issue-Tracker/2.0",
	}
	if tok := strings.TrimSpace(token); tok != "" {
		h["Authorization"] = "Bearer " + tok
	}
	return h
}

func cleanRepoTarget(raw string) (string, error) {
	t := strings.TrimSpace(raw)
	t = strings.TrimPrefix(t, "https://github.com/")
	t = strings.TrimPrefix(t, "http://github.com/")
	t = strings.TrimPrefix(t, "https://gitlab.com/")
	t = strings.TrimPrefix(t, "http://gitlab.com/")
	t = strings.TrimSuffix(t, ".git")
	t = strings.Trim(t, "/")
	if t == "" {
		return "", errors.New("请先填写仓库路径（如 owner/repo）")
	}
	return t, nil
}

func (tp *trackerPlugin) testGitHub(ctx context.Context, cfg sourceConfig) (string, error) {
	repo, err := cleanRepoTarget(cfg.Target)
	if err != nil {
		return "", err
	}
	parts := strings.Split(repo, "/")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return "", errors.New("GitHub 仓库路径需为 owner/repo 格式")
	}
	endpoint := fmt.Sprintf("%s/repos/%s/%s", strings.TrimRight(tp.endpoints.githubBaseURL, "/"), url.PathEscape(parts[0]), url.PathEscape(parts[1]))
	var info struct {
		FullName        string `json:"full_name"`
		Private         bool   `json:"private"`
		OpenIssuesCount int    `json:"open_issues_count"`
	}
	if err := tp.doJSON(ctx, http.MethodGet, endpoint, tp.githubHeaders(cfg.APIToken), nil, &info); err != nil {
		return "", err
	}
	vis := "公开"
	if info.Private {
		vis = "私有"
	}
	return fmt.Sprintf("%s（%s · 开放 %d 项）", info.FullName, vis, info.OpenIssuesCount), nil
}

func (tp *trackerPlugin) syncGitHub(ctx context.Context, cfg sourceConfig) ([]trackerRecord, string, error) {
	repo, err := cleanRepoTarget(cfg.Target)
	if err != nil {
		return nil, "", err
	}
	parts := strings.Split(repo, "/")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return nil, "", errors.New("GitHub 仓库路径需为 owner/repo 格式")
	}
	state := "open"
	if cfg.IncludeClosed {
		state = "all"
	}
	endpoint := fmt.Sprintf("%s/repos/%s/%s/issues?state=%s&per_page=%d&sort=updated&direction=desc",
		strings.TrimRight(tp.endpoints.githubBaseURL, "/"),
		url.PathEscape(parts[0]),
		url.PathEscape(parts[1]),
		state,
		cfg.effectiveLimit(),
	)
	var rawItems []struct {
		Number  int    `json:"number"`
		Title   string `json:"title"`
		State   string `json:"state"`
		Body    string `json:"body"`
		HTMLURL string `json:"html_url"`
		User    *struct {
			Login string `json:"login"`
		} `json:"user"`
		Assignee *struct {
			Login string `json:"login"`
		} `json:"assignee"`
		Labels []struct {
			Name string `json:"name"`
		} `json:"labels"`
		PullRequest *struct {
			URL string `json:"url"`
		} `json:"pull_request"`
		UpdatedAt string `json:"updated_at"`
	}
	if err := tp.doJSON(ctx, http.MethodGet, endpoint, tp.githubHeaders(cfg.APIToken), nil, &rawItems); err != nil {
		return nil, "", err
	}

	out := make([]trackerRecord, 0, len(rawItems))
	issueCnt, prCnt := 0, 0
	for _, it := range rawItems {
		kind := "issue"
		id := fmt.Sprintf("GH-%d", it.Number)
		status := "Open"
		if strings.EqualFold(it.State, "closed") {
			status = "Done"
		}
		prio := "Medium"
		if it.PullRequest != nil {
			kind = "pr"
			id = fmt.Sprintf("%d", it.Number)
			prio = "Review"
			prCnt++
		} else {
			issueCnt++
		}
		for _, lb := range it.Labels {
			low := strings.ToLower(lb.Name)
			switch {
			case strings.Contains(low, "p0") || strings.Contains(low, "urgent") || strings.Contains(low, "critical"):
				prio = "Urgent"
			case strings.Contains(low, "p1") || strings.Contains(low, "high") || strings.Contains(low, "bug"):
				prio = "High"
			case strings.Contains(low, "low"):
				prio = "Low"
			}
		}
		assignee := "unassigned"
		if it.Assignee != nil && it.Assignee.Login != "" {
			assignee = it.Assignee.Login
		} else if it.User != nil && it.User.Login != "" {
			assignee = it.User.Login
		}
		ts, _ := time.Parse(time.RFC3339, it.UpdatedAt)
		out = append(out, trackerRecord{
			Kind:        kind,
			ID:          id,
			Title:       strings.TrimSpace(it.Title),
			Status:      status,
			Priority:    prio,
			Assignee:    assignee,
			Description: truncateText(strings.TrimSpace(it.Body), 400),
			URL:         strings.TrimSpace(it.HTMLURL),
			Source:      sourceGitHub,
			UpdatedAt:   ts,
		})
	}
	return out, fmt.Sprintf("GitHub 已同步 %d 工单 · %d PR", issueCnt, prCnt), nil
}

func (tp *trackerPlugin) gitlabHeaders(token string) map[string]string {
	h := map[string]string{
		"Accept":     "application/json",
		"User-Agent": "MyCode-Issue-Tracker/2.0",
	}
	if tok := strings.TrimSpace(token); tok != "" {
		h["PRIVATE-TOKEN"] = tok
	}
	return h
}

func (tp *trackerPlugin) testGitLab(ctx context.Context, cfg sourceConfig) (string, error) {
	proj, err := cleanRepoTarget(cfg.Target)
	if err != nil {
		return "", errors.New("请先填写 GitLab 项目路径或 Project ID")
	}
	endpoint := fmt.Sprintf("%s/projects/%s", strings.TrimRight(tp.endpoints.gitlabBaseURL, "/"), url.PathEscape(proj))
	var info struct {
		PathWithNamespace string `json:"path_with_namespace"`
		Name              string `json:"name"`
		Visibility        string `json:"visibility"`
	}
	if err := tp.doJSON(ctx, http.MethodGet, endpoint, tp.gitlabHeaders(cfg.APIToken), nil, &info); err != nil {
		return "", err
	}
	name := info.PathWithNamespace
	if name == "" {
		name = info.Name
	}
	return fmt.Sprintf("%s（%s）", name, info.Visibility), nil
}

func (tp *trackerPlugin) syncGitLab(ctx context.Context, cfg sourceConfig) ([]trackerRecord, string, error) {
	proj, err := cleanRepoTarget(cfg.Target)
	if err != nil {
		return nil, "", errors.New("请先填写 GitLab 项目路径或 Project ID")
	}
	encProj := url.PathEscape(proj)
	state := "opened"
	if cfg.IncludeClosed {
		state = "all"
	}
	limit := cfg.effectiveLimit()
	base := strings.TrimRight(tp.endpoints.gitlabBaseURL, "/")

	var issues []struct {
		IID         int      `json:"iid"`
		Title       string   `json:"title"`
		State       string   `json:"state"`
		Description string   `json:"description"`
		WebURL      string   `json:"web_url"`
		Labels      []string `json:"labels"`
		Assignee    *struct {
			Username string `json:"username"`
		} `json:"assignee"`
		UpdatedAt string `json:"updated_at"`
	}
	issueURL := fmt.Sprintf("%s/projects/%s/issues?state=%s&per_page=%d&order_by=updated_at&sort=desc", base, encProj, state, limit)
	if err := tp.doJSON(ctx, http.MethodGet, issueURL, tp.gitlabHeaders(cfg.APIToken), nil, &issues); err != nil {
		return nil, "", err
	}

	var mrs []struct {
		IID         int    `json:"iid"`
		Title       string `json:"title"`
		State       string `json:"state"`
		Description string `json:"description"`
		WebURL      string `json:"web_url"`
		Author      *struct {
			Username string `json:"username"`
		} `json:"author"`
		UpdatedAt string `json:"updated_at"`
	}
	mrURL := fmt.Sprintf("%s/projects/%s/merge_requests?state=%s&per_page=%d&order_by=updated_at&sort=desc", base, encProj, state, limit)
	_ = tp.doJSON(ctx, http.MethodGet, mrURL, tp.gitlabHeaders(cfg.APIToken), nil, &mrs)

	out := make([]trackerRecord, 0, len(issues)+len(mrs))
	for _, it := range issues {
		status := "Open"
		if strings.EqualFold(it.State, "closed") {
			status = "Done"
		}
		assignee := "unassigned"
		if it.Assignee != nil && it.Assignee.Username != "" {
			assignee = it.Assignee.Username
		}
		ts, _ := time.Parse(time.RFC3339, it.UpdatedAt)
		out = append(out, trackerRecord{
			Kind:        "issue",
			ID:          fmt.Sprintf("GL-%d", it.IID),
			Title:       strings.TrimSpace(it.Title),
			Status:      status,
			Priority:    "Medium",
			Assignee:    assignee,
			Description: truncateText(strings.TrimSpace(it.Description), 400),
			URL:         strings.TrimSpace(it.WebURL),
			Source:      sourceGitLab,
			UpdatedAt:   ts,
		})
	}
	for _, mr := range mrs {
		status := "Open"
		if strings.EqualFold(mr.State, "merged") {
			status = "Merged"
		} else if strings.EqualFold(mr.State, "closed") {
			status = "Closed"
		}
		author := "unassigned"
		if mr.Author != nil && mr.Author.Username != "" {
			author = mr.Author.Username
		}
		ts, _ := time.Parse(time.RFC3339, mr.UpdatedAt)
		out = append(out, trackerRecord{
			Kind:        "pr",
			ID:          fmt.Sprintf("!%d", mr.IID),
			Title:       strings.TrimSpace(mr.Title),
			Status:      status,
			Priority:    "Review",
			Assignee:    author,
			Description: truncateText(strings.TrimSpace(mr.Description), 400),
			URL:         strings.TrimSpace(mr.WebURL),
			Source:      sourceGitLab,
			UpdatedAt:   ts,
		})
	}
	return out, fmt.Sprintf("GitLab 已同步 %d 工单 · %d MR", len(issues), len(mrs)), nil
}

func (tp *trackerPlugin) doJSON(ctx context.Context, method, targetURL string, headers map[string]string, body any, out any) error {
	var r io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		r = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, targetURL, r)
	if err != nil {
		return err
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	client := tp.client
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("网络请求失败: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		msg := strings.TrimSpace(string(raw))
		if len(msg) > 180 {
			msg = msg[:180] + "…"
		}
		switch resp.StatusCode {
		case http.StatusUnauthorized:
			return fmt.Errorf("认证失败 (HTTP 401)：请检查 API Token 是否有效或已过期")
		case http.StatusForbidden:
			return fmt.Errorf("权限不足或触发限流 (HTTP 403)：%s", msg)
		case http.StatusNotFound:
			return fmt.Errorf("未找到目标仓库或项目 (HTTP 404)：请检查路径拼写及私有仓库访问权限")
		default:
			return fmt.Errorf("接口返回 HTTP %d：%s", resp.StatusCode, msg)
		}
	}
	if out != nil && len(raw) > 0 {
		if err := json.Unmarshal(raw, out); err != nil {
			return fmt.Errorf("解析响应 JSON 失败: %w", err)
		}
	}
	return nil
}

func truncateText(s string, maxRunes int) string {
	s = strings.Join(strings.Fields(s), " ")
	runes := []rune(s)
	if len(runes) <= maxRunes {
		return s
	}
	return string(runes[:maxRunes]) + "…"
}
