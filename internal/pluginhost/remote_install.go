package pluginhost

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"time"

	"mycode/internal/contract/plugin"
	"mycode/internal/pluginhost/signing"
	"mycode/internal/pluginhost/wasm"
)

const (
	maxRemoteChecksumBytes int64 = 1 << 20 // 1 MiB
	maxRemoteManifestBytes int64 = 1 << 20 // 1 MiB
	maxRemoteAssetBytes    int64 = 512 << 10
	remoteStagingDirName         = "staging"
	remoteStaleStagingAge        = 24 * time.Hour
)

var (
	ErrInvalidRemoteSource     = errors.New("pluginhost: invalid remote plugin URL or GitHub repository")
	ErrHTTPSRequired           = errors.New("pluginhost: remote plugin installation requires https:// URL")
	ErrGitHubRateLimited       = errors.New("pluginhost: GitHub API rate limit exceeded; provide a GitHub token or paste a direct .mcpkg release URL")
	ErrNoPluginAssetsInRelease = errors.New("pluginhost: GitHub release contains no .mcpkg plugin packages")
	ErrNoMatchingPlatformAsset = errors.New("pluginhost: no .mcpkg package in release matches this OS/architecture")
	ErrSourceRepoNeedsRelease  = errors.New("pluginhost: repository contains compiled plugin source without a published .mcpkg GitHub Release")
)

var (
	githubOwnerRepoPattern = regexp.MustCompile(`^[A-Za-z0-9](?:[A-Za-z0-9._-]{0,98}[A-Za-z0-9])?/[A-Za-z0-9._-]+$`)
	sha256HexPattern       = regexp.MustCompile(`^[a-fA-F0-9]{64}$`)
)

// RemoteDownloadProgress reports coarse stage & byte progress during remote resolution and download.
type RemoteDownloadProgress struct {
	Stage      string // "resolving" | "downloading" | "verifying" | "building"
	Message    string
	Downloaded int64
	Total      int64 // -1 if Content-Length is unknown
}

// RemoteInstallOptions configures remote URL / GitHub resolution and staging.
type RemoteInstallOptions struct {
	GitHubToken    string // optional Bearer token (falls back to GITHUB_TOKEN / GH_TOKEN)
	ExpectedSHA256 string // optional 64-hex SHA-256 override enforced against downloaded .mcpkg
	TargetOS       string // defaults to runtime.GOOS
	TargetArch     string // defaults to runtime.GOARCH
	OnProgress     func(RemoteDownloadProgress)
}

// DeclarativeRepoSource identifies a zero-binary acp_spec/ui_patch plugin directory
// inside a GitHub repository when no prepackaged .mcpkg release asset exists.
type DeclarativeRepoSource struct {
	Owner    string
	Repo     string
	Ref      string
	Subdir   string
	Manifest plugin.Manifest
}

// RemoteCandidate describes one installable plugin artifact resolved from a remote URL or GitHub Release.
type RemoteCandidate struct {
	PluginID        string
	Name            string
	Version         string
	Description     string
	Runtime         plugin.RuntimeKind
	ArchiveFilename string
	OS              string
	Arch            string
	DownloadURL     string
	APIAssetURL     string // GitHub Releases API asset URL for authenticated private repo downloads
	ExpectedSHA256  string
	SizeBytes       int64
	Source          string // "github" | "remote_url"
	SourceURL       string // canonical origin URL (e.g. https://github.com/owner/repo)
	ReleaseTag      string
	DeclarativeRepo *DeclarativeRepoSource
}

// RemoteResolution holds the parsed origin and one or more platform-compatible candidates.
type RemoteResolution struct {
	Kind         string // "direct_mcpkg" | "catalog" | "github_release" | "github_declarative"
	Source       string // "github" | "remote_url"
	SourceURL    string
	DisplayLabel string
	ReleaseTag   string
	Candidates   []RemoteCandidate
}

// StagedRemotePlugin represents a downloaded, SHA-256-checked, and manifest-inspected
// .mcpkg archive ready for mandatory security:plugin_permission_review before installation.
type StagedRemotePlugin struct {
	Entry         plugin.CatalogEntry
	StagedPath    string
	ArchiveSHA256 string
	DisplaySource string
}

type parsedRemoteInput struct {
	kind         string // "direct_mcpkg" | "catalog" | "github_release" | "github_tree"
	rawURL       string
	owner        string
	repo         string
	tag          string
	ref          string
	subdir       string
	source       string
	sourceURL    string
	displayLabel string
}

// LooksLikeRemotePluginSource returns true if raw appears to be a remote URL or
// GitHub shorthand (owner/repo[@tag], github.com/owner/repo, https://...).
func LooksLikeRemotePluginSource(raw string) bool {
	s := strings.TrimSpace(raw)
	if s == "" {
		return false
	}
	lower := strings.ToLower(s)
	if strings.HasPrefix(lower, "https://") || strings.HasPrefix(lower, "http://") {
		return true
	}
	if strings.HasPrefix(lower, "github.com/") || strings.HasPrefix(lower, "www.github.com/") {
		return true
	}
	if strings.HasPrefix(s, ".") || strings.HasPrefix(s, "/") || strings.HasPrefix(s, "~") || strings.Contains(s, `\`) {
		return false
	}
	if strings.HasSuffix(lower, ".mcpkg") {
		return false
	}
	repoPart := s
	if at := strings.Index(s, "@"); at > 0 {
		repoPart = s[:at]
	}
	return githubOwnerRepoPattern.MatchString(repoPart)
}

func parseRemoteInput(raw string, allowPrivate bool) (*parsedRemoteInput, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, fmt.Errorf("%w: empty input", ErrInvalidRemoteSource)
	}

	// 1. GitHub shorthand: owner/repo or owner/repo@tag
	if !strings.Contains(trimmed, "://") {
		lower := strings.ToLower(trimmed)
		if strings.HasPrefix(lower, "github.com/") || strings.HasPrefix(lower, "www.github.com/") {
			trimmed = "https://" + trimmed
		} else if !strings.HasPrefix(trimmed, ".") && !strings.HasPrefix(trimmed, "/") && !strings.Contains(trimmed, `\`) {
			repoPart := trimmed
			tag := ""
			if at := strings.Index(trimmed, "@"); at > 0 {
				repoPart = trimmed[:at]
				tag = strings.TrimSpace(trimmed[at+1:])
			}
			repoPart = strings.TrimSuffix(repoPart, ".git")
			if githubOwnerRepoPattern.MatchString(repoPart) {
				parts := strings.SplitN(repoPart, "/", 2)
				owner, repo := parts[0], parts[1]
				sourceURL := fmt.Sprintf("https://github.com/%s/%s", owner, repo)
				display := fmt.Sprintf("github.com/%s/%s", owner, repo)
				if tag != "" {
					sourceURL = fmt.Sprintf("https://github.com/%s/%s/releases/tag/%s", owner, repo, url.PathEscape(tag))
					display += "@" + tag
				}
				return &parsedRemoteInput{
					kind:         "github_release",
					rawURL:       sourceURL,
					owner:        owner,
					repo:         repo,
					tag:          tag,
					source:       "github",
					sourceURL:    sourceURL,
					displayLabel: display,
				}, nil
			}
		}
	}

	u, err := validateRemoteInstallURL(trimmed, allowPrivate)
	if err != nil {
		return nil, err
	}

	host := strings.ToLower(u.Hostname())
	cleanPath := strings.Trim(u.Path, "/")
	segs := splitNonEmptyPath(cleanPath)

	// 2. github.com URLs
	if host == "github.com" || host == "www.github.com" {
		if len(segs) < 2 {
			return nil, fmt.Errorf("%w: GitHub URL must include owner/repo", ErrInvalidRemoteSource)
		}
		owner := segs[0]
		repo := strings.TrimSuffix(segs[1], ".git")
		if owner == "" || repo == "" {
			return nil, fmt.Errorf("%w: invalid GitHub owner/repo", ErrInvalidRemoteSource)
		}
		repoHome := fmt.Sprintf("https://github.com/%s/%s", owner, repo)

		// /owner/repo
		if len(segs) == 2 {
			return &parsedRemoteInput{
				kind:         "github_release",
				rawURL:       repoHome,
				owner:        owner,
				repo:         repo,
				source:       "github",
				sourceURL:    repoHome,
				displayLabel: fmt.Sprintf("github.com/%s/%s", owner, repo),
			}, nil
		}

		// /owner/repo/releases...
		if strings.EqualFold(segs[2], "releases") {
			if len(segs) == 3 || (len(segs) == 4 && strings.EqualFold(segs[3], "latest")) {
				return &parsedRemoteInput{
					kind:         "github_release",
					rawURL:       u.String(),
					owner:        owner,
					repo:         repo,
					source:       "github",
					sourceURL:    repoHome,
					displayLabel: fmt.Sprintf("github.com/%s/%s", owner, repo),
				}, nil
			}
			// /owner/repo/releases/tag/<tag...>
			if len(segs) >= 5 && strings.EqualFold(segs[3], "tag") {
				tag := strings.Join(segs[4:], "/")
				if unesc, uerr := url.PathUnescape(tag); uerr == nil {
					tag = unesc
				}
				return &parsedRemoteInput{
					kind:         "github_release",
					rawURL:       u.String(),
					owner:        owner,
					repo:         repo,
					tag:          tag,
					source:       "github",
					sourceURL:    fmt.Sprintf("%s/releases/tag/%s", repoHome, url.PathEscape(tag)),
					displayLabel: fmt.Sprintf("github.com/%s/%s@%s", owner, repo, tag),
				}, nil
			}
			// /owner/repo/releases/download/<tag>/<file> OR /owner/repo/releases/latest/download/<file>
			if (len(segs) >= 6 && strings.EqualFold(segs[3], "download")) ||
				(len(segs) >= 6 && strings.EqualFold(segs[3], "latest") && strings.EqualFold(segs[4], "download")) {
				tag := ""
				if strings.EqualFold(segs[3], "download") {
					tag = segs[4]
				}
				file := segs[len(segs)-1]
				kind := "direct_mcpkg"
				if strings.HasSuffix(strings.ToLower(file), ".json") {
					kind = "catalog"
				}
				display := fmt.Sprintf("github.com/%s/%s", owner, repo)
				if tag != "" {
					display += "@" + tag
				}
				return &parsedRemoteInput{
					kind:         kind,
					rawURL:       u.String(),
					owner:        owner,
					repo:         repo,
					tag:          tag,
					source:       "github",
					sourceURL:    repoHome,
					displayLabel: display,
				}, nil
			}
		}

		// /owner/repo/tree/<ref>/<subdir...> or /owner/repo/blob/<ref>/<path...>
		if len(segs) >= 4 && (strings.EqualFold(segs[2], "tree") || strings.EqualFold(segs[2], "blob")) {
			ref := segs[3]
			sub := ""
			if len(segs) > 4 {
				tail := segs[4:]
				if strings.EqualFold(segs[2], "blob") && strings.EqualFold(tail[len(tail)-1], "manifest.json") {
					tail = tail[:len(tail)-1]
				}
				sub = strings.Join(tail, "/")
			}
			return &parsedRemoteInput{
				kind:         "github_tree",
				rawURL:       u.String(),
				owner:        owner,
				repo:         repo,
				ref:          ref,
				subdir:       sub,
				source:       "github",
				sourceURL:    u.String(),
				displayLabel: fmt.Sprintf("github.com/%s/%s@%s", owner, repo, ref),
			}, nil
		}
	}

	// 3. raw.githubusercontent.com/<owner>/<repo>/<ref>/<path...>
	if host == "raw.githubusercontent.com" && len(segs) >= 4 {
		owner, repo, ref := segs[0], segs[1], segs[2]
		last := strings.ToLower(segs[len(segs)-1])
		if last == "manifest.json" {
			sub := ""
			if len(segs) > 4 {
				sub = strings.Join(segs[3:len(segs)-1], "/")
			}
			return &parsedRemoteInput{
				kind:         "github_tree",
				rawURL:       u.String(),
				owner:        owner,
				repo:         repo,
				ref:          ref,
				subdir:       sub,
				source:       "github",
				sourceURL:    fmt.Sprintf("https://github.com/%s/%s", owner, repo),
				displayLabel: fmt.Sprintf("github.com/%s/%s@%s", owner, repo, ref),
			}, nil
		}
	}

	// 4. Generic HTTPS catalog.json or direct .mcpkg link
	lowerPath := strings.ToLower(u.Path)
	kind := "direct_mcpkg"
	if strings.HasSuffix(lowerPath, ".json") {
		kind = "catalog"
	}
	return &parsedRemoteInput{
		kind:         kind,
		rawURL:       u.String(),
		source:       "remote_url",
		sourceURL:    u.String(),
		displayLabel: host,
	}, nil
}

func splitNonEmptyPath(p string) []string {
	raw := strings.Split(p, "/")
	out := make([]string, 0, len(raw))
	for _, s := range raw {
		if s != "" {
			out = append(out, s)
		}
	}
	return out
}

func validateRemoteInstallURL(rawURL string, allowPrivate bool) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidRemoteSource, err)
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme == "http" {
		return nil, ErrHTTPSRequired
	}
	if scheme != "https" {
		return nil, fmt.Errorf("%w: unsupported scheme %q (use https:// or owner/repo)", ErrInvalidRemoteSource, u.Scheme)
	}
	if u.User != nil {
		return nil, fmt.Errorf("%w: embedded credentials are not allowed", ErrInvalidRemoteSource)
	}
	host := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(u.Hostname())), ".")
	if host == "" {
		return nil, fmt.Errorf("%w: missing host", ErrInvalidRemoteSource)
	}
	if isCloudMetadataHostName(host) {
		return nil, fmt.Errorf("%w: cloud metadata target %s is blocked", wasm.ErrPrivateIPDenied, host)
	}
	if !allowPrivate {
		if addr, err := netip.ParseAddr(host); err == nil {
			if wasm.IsBlockedPrivateIP(net.IP(addr.AsSlice())) {
				return nil, fmt.Errorf("%w: private/loopback IP %s is blocked", wasm.ErrPrivateIPDenied, host)
			}
		}
		if host == "localhost" ||
			host == "localhost.localdomain" ||
			strings.HasSuffix(host, ".localhost") ||
			strings.HasSuffix(host, ".internal") ||
			strings.HasSuffix(host, ".local") {
			return nil, fmt.Errorf("%w: local host %s is blocked", wasm.ErrPrivateIPDenied, host)
		}
	}
	return u, nil
}

func isCloudMetadataHostName(host string) bool {
	if host == "metadata.google.internal" ||
		host == "metadata.goog" ||
		strings.HasSuffix(host, ".metadata.google.internal") ||
		strings.HasSuffix(host, ".metadata.goog") {
		return true
	}
	if addr, err := netip.ParseAddr(host); err == nil {
		return wasm.IsCloudMetadataIP(net.IP(addr.AsSlice()))
	}
	return false
}

func isGitHubAuthHost(host string) bool {
	switch strings.ToLower(strings.TrimSuffix(strings.TrimSpace(host), ".")) {
	case "api.github.com", "github.com", "www.github.com", "raw.githubusercontent.com":
		return true
	default:
		return false
	}
}

func resolveGitHubToken(explicit string) string {
	if tok := strings.TrimSpace(explicit); tok != "" {
		return tok
	}
	if tok := strings.TrimSpace(os.Getenv("GITHUB_TOKEN")); tok != "" {
		return tok
	}
	return strings.TrimSpace(os.Getenv("GH_TOKEN"))
}

func (m *Manager) remoteHTTPClient() *http.Client {
	if m != nil {
		if c := m.httpClient.Load(); c != nil {
			return c
		}
		if m.cfg.HTTPClient != nil {
			return m.cfg.HTTPClient
		}
	}
	allowPrivate := m != nil && m.cfg.AllowPrivateHosts
	dialer := &net.Dialer{
		Timeout:   15 * time.Second,
		KeepAlive: 30 * time.Second,
	}
	transport := &http.Transport{
		Proxy: http.ProxyFromEnvironment,
		DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(address)
			if err != nil {
				return nil, err
			}
			// Always protect cloud metadata endpoints regardless of proxy settings.
			if isCloudMetadataHostName(strings.ToLower(host)) {
				return nil, fmt.Errorf("%w: %s", wasm.ErrPrivateIPDenied, host)
			}
			ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
			if err != nil {
				return nil, err
			}
			for _, ipAddr := range ips {
				if wasm.IsCloudMetadataIP(ipAddr.IP) {
					return nil, fmt.Errorf("%w: %s resolved to cloud metadata IP", wasm.ErrPrivateIPDenied, host)
				}
			}
			var lastErr error
			for _, ipAddr := range ips {
				conn, derr := dialer.DialContext(ctx, network, net.JoinHostPort(ipAddr.String(), port))
				if derr == nil {
					return conn, nil
				}
				lastErr = derr
				if ctx.Err() != nil {
					break
				}
			}
			return nil, lastErr
		},
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          8,
		IdleConnTimeout:       30 * time.Second,
		TLSHandshakeTimeout:   15 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
	}
	return &http.Client{
		Transport: transport,
		Timeout:   90 * time.Second,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 5 {
				return errors.New("pluginhost: stopped after 5 redirects")
			}
			if _, err := validateRemoteInstallURL(req.URL.String(), allowPrivate); err != nil {
				return err
			}
			// Never forward GitHub tokens to third-party or signed object-storage CDN hosts.
			if !isGitHubAuthHost(req.URL.Hostname()) {
				req.Header.Del("Authorization")
			}
			return nil
		},
	}
}

func (m *Manager) newRemoteRequest(ctx context.Context, targetURL, accept, ghToken string) (*http.Request, error) {
	allowPrivate := m != nil && m.cfg.AllowPrivateHosts
	if _, err := validateRemoteInstallURL(targetURL, allowPrivate); err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "MyCode-PluginHost")
	if accept != "" {
		req.Header.Set("Accept", accept)
	}
	if ghToken != "" && isGitHubAuthHost(req.URL.Hostname()) {
		req.Header.Set("Authorization", "Bearer "+ghToken)
		if strings.EqualFold(req.URL.Hostname(), "api.github.com") {
			req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
		}
	}
	return req, nil
}

func emitRemoteProgress(opts RemoteInstallOptions, p RemoteDownloadProgress) {
	if opts.OnProgress != nil {
		opts.OnProgress(p)
	}
}

// ResolveRemoteSource parses rawInput (GitHub repo/tag, .mcpkg URL, or catalog.json URL)
// and resolves one or more platform-compatible plugin candidates ready to stage.
func (m *Manager) ResolveRemoteSource(ctx context.Context, rawInput string, opts RemoteInstallOptions) (*RemoteResolution, error) {
	allowPrivate := m != nil && m.cfg.AllowPrivateHosts
	parsed, err := parseRemoteInput(rawInput, allowPrivate)
	if err != nil {
		return nil, err
	}
	if exp := strings.TrimSpace(opts.ExpectedSHA256); exp != "" && !sha256HexPattern.MatchString(exp) {
		return nil, fmt.Errorf("%w: expected SHA-256 must be 64 hexadecimal characters", ErrInvalidRemoteSource)
	}
	targetOS := strings.ToLower(strings.TrimSpace(opts.TargetOS))
	if targetOS == "" {
		targetOS = runtime.GOOS
	}
	targetArch := strings.ToLower(strings.TrimSpace(opts.TargetArch))
	if targetArch == "" {
		targetArch = runtime.GOARCH
	}
	token := resolveGitHubToken(opts.GitHubToken)

	emitRemoteProgress(opts, RemoteDownloadProgress{
		Stage:   "resolving",
		Message: parsed.displayLabel,
		Total:   -1,
	})

	switch parsed.kind {
	case "direct_mcpkg":
		filename := path.Base(parsed.rawURL)
		if idx := strings.IndexAny(filename, "?#"); idx >= 0 {
			filename = filename[:idx]
		}
		if filename == "" || filename == "." || filename == "/" {
			filename = "plugin.mcpkg"
		}
		name, ver := inferNameVersionFromFilename(filename)
		return &RemoteResolution{
			Kind:         "direct_mcpkg",
			Source:       parsed.source,
			SourceURL:    parsed.sourceURL,
			DisplayLabel: parsed.displayLabel,
			ReleaseTag:   parsed.tag,
			Candidates: []RemoteCandidate{{
				Name:            name,
				Version:         ver,
				ArchiveFilename: filename,
				DownloadURL:     parsed.rawURL,
				ExpectedSHA256:  strings.ToLower(strings.TrimSpace(opts.ExpectedSHA256)),
				Source:          parsed.source,
				SourceURL:       parsed.sourceURL,
				ReleaseTag:      parsed.tag,
			}},
		}, nil

	case "catalog":
		return m.resolveRemoteCatalogURL(ctx, parsed, targetOS, targetArch, token)

	case "github_tree":
		return m.resolveGitHubDeclarative(ctx, parsed.owner, parsed.repo, parsed.ref, parsed.subdir, parsed.sourceURL, parsed.displayLabel, token)

	case "github_release":
		return m.resolveGitHubRelease(ctx, parsed, targetOS, targetArch, token)

	default:
		return nil, fmt.Errorf("%w: unsupported remote source", ErrInvalidRemoteSource)
	}
}

func (m *Manager) resolveRemoteCatalogURL(ctx context.Context, parsed *parsedRemoteInput, targetOS, targetArch, token string) (*RemoteResolution, error) {
	req, err := m.newRemoteRequest(ctx, parsed.rawURL, "application/json", token)
	if err != nil {
		return nil, err
	}
	resp, err := m.remoteHTTPClient().Do(req)
	if err != nil {
		return nil, fmt.Errorf("pluginhost: fetch catalog %s: %w", parsed.displayLabel, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("pluginhost: fetch catalog HTTP %d", resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxCatalogIndexBytes+1))
	if err != nil {
		return nil, fmt.Errorf("pluginhost: read catalog: %w", err)
	}
	if int64(len(raw)) > maxCatalogIndexBytes {
		return nil, fmt.Errorf("pluginhost: remote catalog exceeds %d bytes", maxCatalogIndexBytes)
	}
	var idx CatalogIndex
	if err := json.Unmarshal(raw, &idx); err != nil {
		return nil, fmt.Errorf("pluginhost: decode remote catalog: %w", err)
	}

	baseURL, _ := url.Parse(parsed.rawURL)
	candidates, availablePlatforms := buildCandidatesFromCatalog(idx, baseURL, nil, nil, parsed.source, parsed.sourceURL, parsed.tag, targetOS, targetArch)
	if len(candidates) == 0 {
		if len(availablePlatforms) > 0 {
			return nil, fmt.Errorf("%w: need %s/%s (available: %s)", ErrNoMatchingPlatformAsset, targetOS, targetArch, strings.Join(availablePlatforms, ", "))
		}
		return nil, ErrNoPluginAssetsInRelease
	}
	return &RemoteResolution{
		Kind:         "catalog",
		Source:       parsed.source,
		SourceURL:    parsed.sourceURL,
		DisplayLabel: parsed.displayLabel,
		ReleaseTag:   parsed.tag,
		Candidates:   candidates,
	}, nil
}

type githubReleaseDTO struct {
	TagName    string           `json:"tag_name"`
	Name       string           `json:"name"`
	HTMLURL    string           `json:"html_url"`
	Draft      bool             `json:"draft"`
	Prerelease bool             `json:"prerelease"`
	Assets     []githubAssetDTO `json:"assets"`
}

type githubAssetDTO struct {
	Name               string `json:"name"`
	Size               int64  `json:"size"`
	URL                string `json:"url"`
	BrowserDownloadURL string `json:"browser_download_url"`
}

func (m *Manager) resolveGitHubRelease(ctx context.Context, parsed *parsedRemoteInput, targetOS, targetArch, token string) (*RemoteResolution, error) {
	rel, err := m.fetchGitHubRelease(ctx, parsed.owner, parsed.repo, parsed.tag, token)
	if err != nil {
		// If the repository has no published releases yet (404), check whether it is a
		// zero-binary declarative acp_spec/ui_patch repository before failing.
		if errors.Is(err, ErrNoPluginAssetsInRelease) {
			if decl, derr := m.resolveGitHubDeclarative(ctx, parsed.owner, parsed.repo, parsed.tag, "", parsed.sourceURL, parsed.displayLabel, token); derr == nil {
				return decl, nil
			} else if errors.Is(derr, ErrSourceRepoNeedsRelease) {
				return nil, derr
			}
		}
		return nil, err
	}

	tag := strings.TrimSpace(rel.TagName)
	sourceURL := parsed.sourceURL
	display := parsed.displayLabel
	if tag != "" {
		sourceURL = fmt.Sprintf("https://github.com/%s/%s/releases/tag/%s", parsed.owner, parsed.repo, url.PathEscape(tag))
		display = fmt.Sprintf("github.com/%s/%s@%s", parsed.owner, parsed.repo, tag)
	}

	assetByName := make(map[string]githubAssetDTO, len(rel.Assets))
	var (
		catalogAsset  *githubAssetDTO
		checksumAsset *githubAssetDTO
		mcpkgAssets   []githubAssetDTO
	)
	for i := range rel.Assets {
		a := rel.Assets[i]
		lower := strings.ToLower(strings.TrimSpace(a.Name))
		assetByName[a.Name] = a
		switch {
		case lower == "catalog.json":
			cp := a
			catalogAsset = &cp
		case lower == "sha256sums.txt" || lower == "sha256sums":
			cp := a
			checksumAsset = &cp
		case strings.HasSuffix(lower, ".mcpkg"):
			mcpkgAssets = append(mcpkgAssets, a)
		}
	}

	checksums := map[string]string{}
	if checksumAsset != nil {
		if parsedSums, serr := m.fetchGitHubChecksums(ctx, *checksumAsset, token); serr == nil {
			checksums = parsedSums
		}
	}

	// 1. Prefer catalog.json when bundled alongside the GitHub Release (standard pluginpack layout).
	if catalogAsset != nil {
		if idx, cerr := m.fetchGitHubReleaseCatalog(ctx, *catalogAsset, token); cerr == nil && len(idx.Plugins) > 0 {
			candidates, availablePlatforms := buildCandidatesFromCatalog(*idx, nil, assetByName, checksums, "github", sourceURL, tag, targetOS, targetArch)
			if len(candidates) > 0 {
				return &RemoteResolution{
					Kind:         "github_release",
					Source:       "github",
					SourceURL:    sourceURL,
					DisplayLabel: display,
					ReleaseTag:   tag,
					Candidates:   candidates,
				}, nil
			}
			if len(availablePlatforms) > 0 {
				return nil, fmt.Errorf("%w: need %s/%s (available: %s)", ErrNoMatchingPlatformAsset, targetOS, targetArch, strings.Join(availablePlatforms, ", "))
			}
		}
	}

	// 2. Otherwise match .mcpkg release assets directly by platform tag.
	if len(mcpkgAssets) > 0 {
		var (
			candidates     []RemoteCandidate
			availablePlats = map[string]bool{}
		)
		for _, a := range mcpkgAssets {
			osTag, archTag, hasPlatform := parseArchivePlatform(a.Name)
			if hasPlatform {
				availablePlats[osTag+"/"+archTag] = true
				if osTag != targetOS || archTag != targetArch {
					continue
				}
			}
			name, ver := inferNameVersionFromFilename(a.Name)
			expectedSHA := checksums[a.Name]
			if expectedSHA == "" {
				if sumAsset, ok := assetByName[a.Name+".sha256"]; ok {
					if parsedSums, serr := m.fetchGitHubChecksums(ctx, sumAsset, token); serr == nil {
						if h := parsedSums[a.Name]; h != "" {
							expectedSHA = h
						} else if h := parsedSums["*"]; h != "" {
							expectedSHA = h
						}
					}
				}
			}
			candidates = append(candidates, RemoteCandidate{
				Name:            name,
				Version:         ver,
				ArchiveFilename: a.Name,
				OS:              osTag,
				Arch:            archTag,
				DownloadURL:     a.BrowserDownloadURL,
				APIAssetURL:     a.URL,
				ExpectedSHA256:  expectedSHA,
				SizeBytes:       a.Size,
				Source:          "github",
				SourceURL:       sourceURL,
				ReleaseTag:      tag,
			})
		}
		if len(candidates) > 0 {
			sort.Slice(candidates, func(i, j int) bool {
				return candidates[i].ArchiveFilename < candidates[j].ArchiveFilename
			})
			return &RemoteResolution{
				Kind:         "github_release",
				Source:       "github",
				SourceURL:    sourceURL,
				DisplayLabel: display,
				ReleaseTag:   tag,
				Candidates:   candidates,
			}, nil
		}
		plats := make([]string, 0, len(availablePlats))
		for p := range availablePlats {
			plats = append(plats, p)
		}
		sort.Strings(plats)
		return nil, fmt.Errorf("%w: need %s/%s (available: %s)", ErrNoMatchingPlatformAsset, targetOS, targetArch, strings.Join(plats, ", "))
	}

	// 3. No .mcpkg assets in the release — attempt declarative repo fallback at this release tag.
	if decl, derr := m.resolveGitHubDeclarative(ctx, parsed.owner, parsed.repo, tag, "", sourceURL, display, token); derr == nil {
		return decl, nil
	} else if errors.Is(derr, ErrSourceRepoNeedsRelease) {
		return nil, derr
	}
	return nil, ErrNoPluginAssetsInRelease
}

func (m *Manager) fetchGitHubRelease(ctx context.Context, owner, repo, tag, token string) (*githubReleaseDTO, error) {
	client := m.remoteHTTPClient()
	var apiURL string
	if tag != "" {
		apiURL = fmt.Sprintf("https://api.github.com/repos/%s/%s/releases/tags/%s", url.PathEscape(owner), url.PathEscape(repo), url.PathEscape(tag))
	} else {
		apiURL = fmt.Sprintf("https://api.github.com/repos/%s/%s/releases/latest", url.PathEscape(owner), url.PathEscape(repo))
	}

	req, err := m.newRemoteRequest(ctx, apiURL, "application/vnd.github+json", token)
	if err != nil {
		return nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("pluginhost: query GitHub release: %w", err)
	}
	defer resp.Body.Close()

	if isGitHubRateLimitResponse(resp) {
		return nil, ErrGitHubRateLimited
	}
	if resp.StatusCode == http.StatusOK {
		var rel githubReleaseDTO
		if err := json.NewDecoder(io.LimitReader(resp.Body, maxCatalogIndexBytes)).Decode(&rel); err != nil {
			return nil, fmt.Errorf("pluginhost: decode GitHub release: %w", err)
		}
		return &rel, nil
	}
	if resp.StatusCode == http.StatusNotFound && tag == "" {
		// Fall back to /releases list (handles repos that only publish prereleases).
		listURL := fmt.Sprintf("https://api.github.com/repos/%s/%s/releases?per_page=5", url.PathEscape(owner), url.PathEscape(repo))
		lreq, lerr := m.newRemoteRequest(ctx, listURL, "application/vnd.github+json", token)
		if lerr != nil {
			return nil, lerr
		}
		lresp, lerr := client.Do(lreq)
		if lerr != nil {
			return nil, fmt.Errorf("pluginhost: list GitHub releases: %w", lerr)
		}
		defer lresp.Body.Close()
		if isGitHubRateLimitResponse(lresp) {
			return nil, ErrGitHubRateLimited
		}
		if lresp.StatusCode == http.StatusOK {
			var rels []githubReleaseDTO
			if derr := json.NewDecoder(io.LimitReader(lresp.Body, maxCatalogIndexBytes)).Decode(&rels); derr == nil {
				for i := range rels {
					if !rels[i].Draft {
						return &rels[i], nil
					}
				}
			}
			return nil, ErrNoPluginAssetsInRelease
		}
		if lresp.StatusCode == http.StatusNotFound {
			return nil, ErrNoPluginAssetsInRelease
		}
		return nil, fmt.Errorf("pluginhost: GitHub releases HTTP %d", lresp.StatusCode)
	}
	if resp.StatusCode == http.StatusNotFound {
		return nil, ErrNoPluginAssetsInRelease
	}
	return nil, fmt.Errorf("pluginhost: GitHub release HTTP %d", resp.StatusCode)
}

func isGitHubRateLimitResponse(resp *http.Response) bool {
	if resp == nil {
		return false
	}
	if resp.StatusCode == http.StatusTooManyRequests {
		return true
	}
	return resp.StatusCode == http.StatusForbidden && strings.TrimSpace(resp.Header.Get("X-RateLimit-Remaining")) == "0"
}

func (m *Manager) downloadGitHubAssetBytes(ctx context.Context, asset githubAssetDTO, token string, limit int64) ([]byte, error) {
	targetURL := asset.BrowserDownloadURL
	accept := ""
	if token != "" && strings.TrimSpace(asset.URL) != "" {
		targetURL = asset.URL
		accept = "application/octet-stream"
	}
	req, err := m.newRemoteRequest(ctx, targetURL, accept, token)
	if err != nil {
		return nil, err
	}
	resp, err := m.remoteHTTPClient().Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(raw)) > limit {
		return nil, fmt.Errorf("asset %s exceeds size limit", asset.Name)
	}
	return raw, nil
}

func (m *Manager) fetchGitHubReleaseCatalog(ctx context.Context, asset githubAssetDTO, token string) (*CatalogIndex, error) {
	raw, err := m.downloadGitHubAssetBytes(ctx, asset, token, maxCatalogIndexBytes)
	if err != nil {
		return nil, err
	}
	var idx CatalogIndex
	if err := json.Unmarshal(raw, &idx); err != nil {
		return nil, err
	}
	return &idx, nil
}

func (m *Manager) fetchGitHubChecksums(ctx context.Context, asset githubAssetDTO, token string) (map[string]string, error) {
	raw, err := m.downloadGitHubAssetBytes(ctx, asset, token, maxRemoteChecksumBytes)
	if err != nil {
		return nil, err
	}
	return parseSHA256Sums(string(raw)), nil
}

func parseSHA256Sums(body string) map[string]string {
	out := make(map[string]string)
	sc := bufio.NewScanner(strings.NewReader(body))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) == 1 && sha256HexPattern.MatchString(fields[0]) {
			out["*"] = strings.ToLower(fields[0])
			continue
		}
		if len(fields) >= 2 && sha256HexPattern.MatchString(fields[0]) {
			name := strings.TrimPrefix(fields[1], "*")
			name = path.Base(strings.ReplaceAll(name, `\`, "/"))
			out[name] = strings.ToLower(fields[0])
		}
	}
	return out
}

func buildCandidatesFromCatalog(
	idx CatalogIndex,
	catalogBaseURL *url.URL,
	releaseAssets map[string]githubAssetDTO,
	checksums map[string]string,
	source, sourceURL, releaseTag, targetOS, targetArch string,
) ([]RemoteCandidate, []string) {
	var (
		out            []RemoteCandidate
		availablePlats = map[string]bool{}
		seenID         = map[string]bool{}
	)
	for _, entry := range idx.Plugins {
		if err := plugin.ValidateManifest(entry.Manifest); err != nil {
			continue
		}
		osTag := strings.ToLower(strings.TrimSpace(entry.OS))
		archTag := strings.ToLower(strings.TrimSpace(entry.Arch))
		if osTag == "" && archTag == "" {
			if po, pa, ok := parseArchivePlatform(entry.ArchiveFilename); ok {
				osTag, archTag = po, pa
			}
		}
		if osTag != "" && archTag != "" {
			availablePlats[osTag+"/"+archTag] = true
		}
		if !catalogEntryMatchesPlatform(entry, targetOS, targetArch) {
			continue
		}
		if seenID[entry.Manifest.ID] {
			continue
		}

		filename := strings.TrimSpace(entry.ArchiveFilename)
		if filename == "" && strings.TrimSpace(entry.DownloadURL) != "" {
			filename = path.Base(entry.DownloadURL)
		}

		dlURL := strings.TrimSpace(entry.DownloadURL)
		apiAssetURL := ""
		sizeBytes := entry.SizeBytes
		if releaseAssets != nil && filename != "" {
			if a, ok := releaseAssets[filename]; ok {
				dlURL = a.BrowserDownloadURL
				apiAssetURL = a.URL
				if a.Size > 0 {
					sizeBytes = a.Size
				}
			}
		}
		if dlURL != "" && catalogBaseURL != nil && !strings.Contains(dlURL, "://") {
			if rel, err := url.Parse(dlURL); err == nil {
				dlURL = catalogBaseURL.ResolveReference(rel).String()
			}
		}
		if dlURL == "" && catalogBaseURL != nil && filename != "" {
			if rel, err := url.Parse(filename); err == nil {
				dlURL = catalogBaseURL.ResolveReference(rel).String()
			}
		}
		if dlURL == "" {
			continue
		}

		expectedSHA := strings.ToLower(strings.TrimSpace(entry.ArchiveSHA256))
		if expectedSHA == "" && checksums != nil && filename != "" {
			expectedSHA = checksums[filename]
		}
		seenID[entry.Manifest.ID] = true
		out = append(out, RemoteCandidate{
			PluginID:        entry.Manifest.ID,
			Name:            entry.Manifest.Name.Resolve("en", entry.Manifest.ID),
			Version:         entry.Manifest.Version,
			Description:     entry.Manifest.Description.Resolve("en", ""),
			Runtime:         entry.Manifest.Runtime,
			ArchiveFilename: filename,
			OS:              osTag,
			Arch:            archTag,
			DownloadURL:     dlURL,
			APIAssetURL:     apiAssetURL,
			ExpectedSHA256:  expectedSHA,
			SizeBytes:       sizeBytes,
			Source:          source,
			SourceURL:       sourceURL,
			ReleaseTag:      releaseTag,
		})
	}
	plats := make([]string, 0, len(availablePlats))
	for p := range availablePlats {
		plats = append(plats, p)
	}
	sort.Strings(plats)
	return out, plats
}

func (m *Manager) resolveGitHubDeclarative(ctx context.Context, owner, repo, ref, subdir, sourceURL, displayLabel, token string) (*RemoteResolution, error) {
	refs := []string{}
	if strings.TrimSpace(ref) != "" {
		refs = append(refs, strings.TrimSpace(ref))
	} else {
		if defBranch := m.fetchGitHubDefaultBranch(ctx, owner, repo, token); defBranch != "" {
			refs = append(refs, defBranch)
		}
		refs = append(refs, "main", "master")
	}

	tried := map[string]bool{}
	cleanSub := strings.Trim(path.Clean("/"+subdir), "/")
	for _, r := range refs {
		if r == "" || tried[r] {
			continue
		}
		tried[r] = true
		relPath := "manifest.json"
		if cleanSub != "" {
			relPath = cleanSub + "/manifest.json"
		}
		rawURL := fmt.Sprintf("https://raw.githubusercontent.com/%s/%s/%s/%s",
			url.PathEscape(owner), url.PathEscape(repo), url.PathEscape(r), relPath)
		req, err := m.newRemoteRequest(ctx, rawURL, "application/json", token)
		if err != nil {
			continue
		}
		resp, err := m.remoteHTTPClient().Do(req)
		if err != nil {
			continue
		}
		raw, rerr := io.ReadAll(io.LimitReader(resp.Body, maxRemoteManifestBytes+1))
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK || rerr != nil || int64(len(raw)) > maxRemoteManifestBytes {
			continue
		}
		var mf plugin.Manifest
		if err := json.Unmarshal(raw, &mf); err != nil {
			continue
		}
		if err := signing.ValidateManifest(mf); err != nil {
			continue
		}
		if mf.Runtime != plugin.RuntimeACPSpec && mf.Runtime != plugin.RuntimeUIPatch {
			return nil, fmt.Errorf("%w (detected runtime=%s, id=%s)", ErrSourceRepoNeedsRelease, mf.Runtime, mf.ID)
		}
		cand := RemoteCandidate{
			PluginID:        mf.ID,
			Name:            mf.Name.Resolve("en", mf.ID),
			Version:         mf.Version,
			Description:     mf.Description.Resolve("en", ""),
			Runtime:         mf.Runtime,
			ArchiveFilename: fmt.Sprintf("%s-%s.mcpkg", mf.ID, mf.Version),
			DownloadURL:     rawURL,
			Source:          "github",
			SourceURL:       sourceURL,
			ReleaseTag:      r,
			DeclarativeRepo: &DeclarativeRepoSource{
				Owner:    owner,
				Repo:     repo,
				Ref:      r,
				Subdir:   cleanSub,
				Manifest: mf,
			},
		}
		return &RemoteResolution{
			Kind:         "github_declarative",
			Source:       "github",
			SourceURL:    sourceURL,
			DisplayLabel: displayLabel,
			ReleaseTag:   r,
			Candidates:   []RemoteCandidate{cand},
		}, nil
	}
	return nil, ErrNoPluginAssetsInRelease
}

func (m *Manager) fetchGitHubDefaultBranch(ctx context.Context, owner, repo, token string) string {
	apiURL := fmt.Sprintf("https://api.github.com/repos/%s/%s", url.PathEscape(owner), url.PathEscape(repo))
	req, err := m.newRemoteRequest(ctx, apiURL, "application/vnd.github+json", token)
	if err != nil {
		return ""
	}
	resp, err := m.remoteHTTPClient().Do(req)
	if err != nil {
		return ""
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return ""
	}
	var body struct {
		DefaultBranch string `json:"default_branch"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 256<<10)).Decode(&body); err != nil {
		return ""
	}
	return strings.TrimSpace(body.DefaultBranch)
}

func inferNameVersionFromFilename(filename string) (name, version string) {
	stem := strings.TrimSuffix(filename, ".mcpkg")
	if osTag, archTag, ok := parseArchivePlatform(filename); ok {
		stem = strings.TrimSuffix(stem, "-"+osTag+"-"+archTag)
	}
	if idx := strings.LastIndex(stem, "-"); idx > 0 && idx+1 < len(stem) {
		candVer := strings.TrimPrefix(stem[idx+1:], "v")
		if len(candVer) > 0 && candVer[0] >= '0' && candVer[0] <= '9' {
			return stem[:idx], candVer
		}
	}
	return stem, ""
}

// StageRemoteCandidate downloads (or builds for zero-binary declarative repos) cand into
// <DataDir>/staging/, enforces size & SHA-256 checks, and inspects the archive manifest
// without installing it, so the caller can show the mandatory permission review modal.
func (m *Manager) StageRemoteCandidate(ctx context.Context, cand RemoteCandidate, opts RemoteInstallOptions) (*StagedRemotePlugin, error) {
	if m == nil {
		return nil, errors.New("pluginhost: manager is nil")
	}
	expectedSHA := strings.ToLower(strings.TrimSpace(opts.ExpectedSHA256))
	if expectedSHA != "" && !sha256HexPattern.MatchString(expectedSHA) {
		return nil, fmt.Errorf("%w: expected SHA-256 must be 64 hexadecimal characters", ErrInvalidRemoteSource)
	}
	if expectedSHA == "" {
		expectedSHA = strings.ToLower(strings.TrimSpace(cand.ExpectedSHA256))
	}

	stagingDir := m.remoteStagingDir()
	if err := os.MkdirAll(stagingDir, 0o700); err != nil {
		return nil, fmt.Errorf("pluginhost: create staging dir: %w", err)
	}
	tmpFile, err := os.CreateTemp(stagingDir, "remote-*.mcpkg")
	if err != nil {
		return nil, fmt.Errorf("pluginhost: create temp archive: %w", err)
	}
	stagedPath := tmpFile.Name()
	keepFile := false
	defer func() {
		_ = tmpFile.Close()
		if !keepFile {
			_ = os.Remove(stagedPath)
		}
	}()

	token := resolveGitHubToken(opts.GitHubToken)
	var actualSHA string

	if cand.DeclarativeRepo != nil {
		emitRemoteProgress(opts, RemoteDownloadProgress{
			Stage:   "building",
			Message: cand.Name,
			Total:   -1,
		})
		digest, berr := m.buildDeclarativeRepoArchive(ctx, tmpFile, cand.DeclarativeRepo, token)
		if berr != nil {
			return nil, berr
		}
		actualSHA = digest
	} else {
		dlURL := strings.TrimSpace(cand.DownloadURL)
		accept := "application/octet-stream"
		if token != "" && strings.TrimSpace(cand.APIAssetURL) != "" {
			dlURL = strings.TrimSpace(cand.APIAssetURL)
		}
		req, rerr := m.newRemoteRequest(ctx, dlURL, accept, token)
		if rerr != nil {
			return nil, rerr
		}
		emitRemoteProgress(opts, RemoteDownloadProgress{
			Stage:   "downloading",
			Message: cand.ArchiveFilename,
			Total:   cand.SizeBytes,
		})
		resp, derr := m.remoteHTTPClient().Do(req)
		if derr != nil {
			return nil, fmt.Errorf("pluginhost: download %s: %w", cand.ArchiveFilename, derr)
		}
		defer resp.Body.Close()
		if isGitHubRateLimitResponse(resp) {
			return nil, ErrGitHubRateLimited
		}
		if resp.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("pluginhost: download %s HTTP %d", cand.ArchiveFilename, resp.StatusCode)
		}

		total := resp.ContentLength
		if total <= 0 && cand.SizeBytes > 0 {
			total = cand.SizeBytes
		}
		if total > signing.MaxArchiveBytes {
			return nil, signing.ErrArchiveTooLarge
		}

		hasher := sha256.New()
		mw := io.MultiWriter(tmpFile, hasher)
		buf := make([]byte, 32<<10)
		var written int64
		for {
			n, rerr := resp.Body.Read(buf)
			if n > 0 {
				written += int64(n)
				if written > signing.MaxArchiveBytes {
					return nil, signing.ErrArchiveTooLarge
				}
				if _, werr := mw.Write(buf[:n]); werr != nil {
					return nil, fmt.Errorf("pluginhost: write staged archive: %w", werr)
				}
				emitRemoteProgress(opts, RemoteDownloadProgress{
					Stage:      "downloading",
					Message:    cand.ArchiveFilename,
					Downloaded: written,
					Total:      total,
				})
			}
			if errors.Is(rerr, io.EOF) {
				break
			}
			if rerr != nil {
				return nil, fmt.Errorf("pluginhost: read download stream: %w", rerr)
			}
		}
		actualSHA = hex.EncodeToString(hasher.Sum(nil))
	}

	if err := tmpFile.Close(); err != nil {
		return nil, fmt.Errorf("pluginhost: flush staged archive: %w", err)
	}

	emitRemoteProgress(opts, RemoteDownloadProgress{
		Stage:   "verifying",
		Message: cand.ArchiveFilename,
		Total:   -1,
	})

	if expectedSHA != "" && !strings.EqualFold(actualSHA, expectedSHA) {
		return nil, fmt.Errorf("%w: expected %s got %s", ErrArchiveDigestMismatch, expectedSHA, actualSHA)
	}

	entry, err := m.InspectArchiveFile(stagedPath)
	if err != nil {
		return nil, fmt.Errorf("pluginhost: inspect downloaded archive: %w", err)
	}
	if cand.Source != "" {
		entry.Source = cand.Source
	} else {
		entry.Source = "remote_url"
	}
	entry.SourceURL = cand.SourceURL
	entry.DownloadURL = cand.DownloadURL
	entry.ArchiveFilename = cand.ArchiveFilename
	entry.LocalPath = stagedPath

	keepFile = true
	display := cand.SourceURL
	if display == "" {
		display = cand.DownloadURL
	}
	return &StagedRemotePlugin{
		Entry:         *entry,
		StagedPath:    stagedPath,
		ArchiveSHA256: entry.ArchiveSHA256,
		DisplaySource: display,
	}, nil
}

func (m *Manager) buildDeclarativeRepoArchive(ctx context.Context, w io.Writer, src *DeclarativeRepoSource, token string) (string, error) {
	mf := src.Manifest
	// Strip any signature fields because the locally assembled declarative archive is unsigned.
	mf.SignatureHex = ""
	mf.PublicKeyHex = ""
	mf.FilesSHA256 = nil

	var files []signing.PackageFile
	if mf.Agent != nil && strings.TrimSpace(mf.Agent.BrandSVGFile) != "" {
		svgRel := path.Clean(strings.TrimPrefix(strings.TrimSpace(mf.Agent.BrandSVGFile), "/"))
		rawPath := svgRel
		if src.Subdir != "" {
			rawPath = src.Subdir + "/" + svgRel
		}
		svgURL := fmt.Sprintf("https://raw.githubusercontent.com/%s/%s/%s/%s",
			url.PathEscape(src.Owner), url.PathEscape(src.Repo), url.PathEscape(src.Ref), rawPath)
		req, err := m.newRemoteRequest(ctx, svgURL, "image/svg+xml,*/*", token)
		if err == nil {
			resp, derr := m.remoteHTTPClient().Do(req)
			if derr == nil {
				data, rerr := io.ReadAll(io.LimitReader(resp.Body, maxRemoteAssetBytes+1))
				_ = resp.Body.Close()
				if resp.StatusCode == http.StatusOK && rerr == nil && int64(len(data)) <= maxRemoteAssetBytes {
					files = append(files, signing.PackageFile{
						Name: svgRel,
						Data: data,
						Mode: 0o644,
					})
				}
			}
		}
	}
	return signing.BuildArchive(w, mf, files)
}

func (m *Manager) remoteStagingDir() string {
	return filepath.Join(m.dataDir, remoteStagingDirName)
}

// CleanupStagedArchive removes a previously staged remote .mcpkg file if and only if
// it resides inside <DataDir>/staging/. Safe to call with empty or non-staged paths.
func (m *Manager) CleanupStagedArchive(stagedPath string) {
	if m == nil || strings.TrimSpace(stagedPath) == "" {
		return
	}
	baseDir := filepath.Clean(m.remoteStagingDir())
	cleanTarget := filepath.Clean(stagedPath)
	rel, err := filepath.Rel(baseDir, cleanTarget)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return
	}
	_ = os.Remove(cleanTarget)
}

// cleanupStaleRemoteStaging deletes abandoned remote-*.mcpkg staging files older than 24h.
func (m *Manager) cleanupStaleRemoteStaging() {
	if m == nil {
		return
	}
	dir := m.remoteStagingDir()
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	cutoff := time.Now().Add(-remoteStaleStagingAge)
	for _, de := range entries {
		if de.IsDir() || !strings.HasPrefix(de.Name(), "remote-") || !strings.HasSuffix(de.Name(), ".mcpkg") {
			continue
		}
		if info, err := de.Info(); err == nil && info.ModTime().Before(cutoff) {
			_ = os.Remove(filepath.Join(dir, de.Name()))
		}
	}
}
