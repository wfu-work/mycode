package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	pluginID            = "mycode-ssh-remote"
	defaultRemoteDir    = "~/.mycode/remote"
	defaultServePort    = 9420
	maxSSHIncludeDepth  = 8
	defaultRemoteTarget = "127.0.0.1"
)

// PortForwardRule defines one local-to-remote encrypted SSH port forward (-L).
type PortForwardRule struct {
	ID         string `json:"id"`
	Label      string `json:"label"`
	LocalPort  int    `json:"local_port,omitempty"` // 0 = auto-allocate unused loopback port
	RemoteHost string `json:"remote_host,omitempty"`
	RemotePort int    `json:"remote_port"`
	AutoStart  bool   `json:"auto_start,omitempty"`
}

func (r PortForwardRule) Normalized() PortForwardRule {
	r.ID = strings.TrimSpace(r.ID)
	r.Label = strings.TrimSpace(r.Label)
	r.RemoteHost = strings.TrimSpace(r.RemoteHost)
	if r.RemoteHost == "" {
		r.RemoteHost = defaultRemoteTarget
	}
	if r.Label == "" && r.RemotePort > 0 {
		r.Label = fmt.Sprintf("Port %d", r.RemotePort)
	}
	if r.ID == "" {
		r.ID = fmt.Sprintf("pf-%d", r.RemotePort)
	}
	return r
}

func (r PortForwardRule) Validate() error {
	n := r.Normalized()
	if n.LocalPort < 0 || n.LocalPort > 65535 {
		return fmt.Errorf("ssh-remote: invalid local port %d", n.LocalPort)
	}
	if n.RemotePort <= 0 || n.RemotePort > 65535 {
		return fmt.Errorf("ssh-remote: invalid remote port %d", n.RemotePort)
	}
	if err := validateSSHToken("remote_host", n.RemoteHost, true); err != nil {
		return err
	}
	return nil
}

// HostEntry describes one managed SSH remote development machine.
type HostEntry struct {
	ID              string            `json:"id"`
	Name            string            `json:"name"`
	Host            string            `json:"host"`
	User            string            `json:"user,omitempty"`
	Port            int               `json:"port,omitempty"`
	Auth            string            `json:"auth,omitempty"` // "agent" or "key"
	IdentityFile    string            `json:"identity_file,omitempty"`
	ProxyJump       string            `json:"proxy_jump,omitempty"`
	ForwardAgent    bool              `json:"forward_agent,omitempty"`
	RemoteWorkDir   string            `json:"remote_work_dir,omitempty"`
	RemoteServeDir  string            `json:"remote_serve_dir,omitempty"`
	RemoteServePort int               `json:"remote_serve_port,omitempty"`
	Tags            []string          `json:"tags,omitempty"`
	Notes           string            `json:"notes,omitempty"`
	Source          string            `json:"source,omitempty"` // "manual" | "ssh_config" | "migrated"
	Tunnels         []PortForwardRule `json:"tunnels,omitempty"`
}

// Normalized returns a copy with sane defaults and trimmed fields.
func (h HostEntry) Normalized() HostEntry {
	h.ID = strings.TrimSpace(h.ID)
	h.Name = strings.TrimSpace(h.Name)
	h.Host = strings.TrimSpace(h.Host)
	h.User = strings.TrimSpace(h.User)
	h.Auth = strings.ToLower(strings.TrimSpace(h.Auth))
	h.IdentityFile = strings.TrimSpace(h.IdentityFile)
	h.ProxyJump = strings.TrimSpace(h.ProxyJump)
	h.RemoteWorkDir = strings.TrimSpace(h.RemoteWorkDir)
	h.RemoteServeDir = strings.TrimSpace(h.RemoteServeDir)
	h.Notes = strings.TrimSpace(h.Notes)
	h.Source = strings.TrimSpace(h.Source)

	if h.Name == "" {
		h.Name = h.Host
	}
	if h.Port == 0 {
		h.Port = 22
	}
	if h.Auth == "" {
		if h.IdentityFile != "" {
			h.Auth = "key"
		} else {
			h.Auth = "agent"
		}
	}
	if h.RemoteServeDir == "" {
		h.RemoteServeDir = defaultRemoteDir
	}
	if h.RemoteServePort <= 0 {
		h.RemoteServePort = defaultServePort
	}
	if h.Source == "" {
		h.Source = "manual"
	}
	if h.ID == "" && h.Host != "" {
		h.ID = "ssh-" + sanitizeID(h.Name)
	}
	if len(h.Tunnels) > 0 {
		normTunnels := make([]PortForwardRule, 0, len(h.Tunnels))
		for _, r := range h.Tunnels {
			normTunnels = append(normTunnels, r.Normalized())
		}
		h.Tunnels = normTunnels
	}
	return h
}

// Validate enforces strict OpenSSH argument-injection safety on all fields.
func (h HostEntry) Validate() error {
	host := strings.TrimSpace(h.Host)
	if host == "" {
		return errors.New("ssh-remote: host is required")
	}
	if err := validateSSHToken("host", host, true); err != nil {
		return err
	}
	if user := strings.TrimSpace(h.User); user != "" {
		if err := validateSSHToken("user", user, true); err != nil {
			return err
		}
	}
	if h.Port < 0 || h.Port > 65535 {
		return fmt.Errorf("ssh-remote: invalid ssh port %d", h.Port)
	}
	if h.RemoteServePort < 0 || h.RemoteServePort > 65535 {
		return fmt.Errorf("ssh-remote: invalid remote_serve_port %d", h.RemoteServePort)
	}
	if auth := strings.ToLower(strings.TrimSpace(h.Auth)); auth != "" && auth != "agent" && auth != "key" {
		return fmt.Errorf("ssh-remote: unsupported auth mode %q", h.Auth)
	}
	if idFile := strings.TrimSpace(h.IdentityFile); idFile != "" {
		if strings.HasPrefix(idFile, "-") || containsControlChar(idFile) {
			return errors.New("ssh-remote: invalid identity_file")
		}
	}
	if pj := strings.TrimSpace(h.ProxyJump); pj != "" {
		if err := validateProxyJump(pj); err != nil {
			return err
		}
	}
	if dir := strings.TrimSpace(h.RemoteServeDir); dir != "" {
		if strings.HasPrefix(dir, "-") || containsControlChar(dir) || strings.ContainsAny(dir, ";|&`$()<>'\"\n\r") {
			return errors.New("ssh-remote: remote_serve_dir contains unsafe characters")
		}
	}
	if wd := strings.TrimSpace(h.RemoteWorkDir); wd != "" {
		if containsControlChar(wd) || strings.ContainsAny(wd, "\n\r") {
			return errors.New("ssh-remote: remote_work_dir contains control characters")
		}
	}
	for _, r := range h.Tunnels {
		if err := r.Validate(); err != nil {
			return err
		}
	}
	return nil
}

// Target returns "user@host" or "host" after validation.
func (h HostEntry) Target() (string, error) {
	if err := h.Validate(); err != nil {
		return "", err
	}
	n := h.Normalized()
	if n.User != "" {
		return n.User + "@" + n.Host, nil
	}
	return n.Host, nil
}

// DisplayEndpoint returns user@host[:port] for compact UI display.
func (h HostEntry) DisplayEndpoint() string {
	n := h.Normalized()
	ep := n.Host
	if n.User != "" {
		ep = n.User + "@" + ep
	}
	if n.Port != 22 {
		ep = fmt.Sprintf("%s:%d", ep, n.Port)
	}
	return ep
}

// BuildSSHArgs builds hardened non-interactive OpenSSH args with `--` before target.
func (h HostEntry) BuildSSHArgs(extra ...string) ([]string, error) {
	target, err := h.Target()
	if err != nil {
		return nil, err
	}
	n := h.Normalized()
	args := []string{
		"-o", "BatchMode=yes",
		"-o", "StrictHostKeyChecking=accept-new",
		"-o", "ConnectTimeout=8",
		"-o", "ServerAliveInterval=25",
		"-o", "ServerAliveCountMax=3",
	}
	if n.Port != 22 {
		args = append(args, "-p", strconv.Itoa(n.Port))
	}
	if n.IdentityFile != "" {
		args = append(args, "-i", expandLocalHome(n.IdentityFile))
	}
	if n.ProxyJump != "" {
		args = append(args, "-J", n.ProxyJump)
	}
	if n.ForwardAgent {
		args = append(args, "-A")
	}
	args = append(args, "--", target)
	args = append(args, extra...)
	return args, nil
}

// BuildSCPArgs builds hardened scp arguments for uploading localSrc to remoteDst.
func (h HostEntry) BuildSCPArgs(localSrc, remoteDst string) ([]string, error) {
	target, err := h.Target()
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(localSrc) == "" || strings.HasPrefix(strings.TrimSpace(localSrc), "-") {
		return nil, errors.New("ssh-remote: invalid local source path")
	}
	if strings.TrimSpace(remoteDst) == "" || strings.HasPrefix(strings.TrimSpace(remoteDst), "-") || containsControlChar(remoteDst) {
		return nil, errors.New("ssh-remote: invalid remote destination path")
	}
	n := h.Normalized()
	args := []string{
		"-o", "BatchMode=yes",
		"-o", "StrictHostKeyChecking=accept-new",
		"-o", "ConnectTimeout=10",
	}
	if n.Port != 22 {
		args = append(args, "-P", strconv.Itoa(n.Port))
	}
	if n.IdentityFile != "" {
		args = append(args, "-i", expandLocalHome(n.IdentityFile))
	}
	if n.ProxyJump != "" {
		args = append(args, "-J", n.ProxyJump)
	}
	args = append(args, "--", localSrc, target+":"+remoteDst)
	return args, nil
}

// BuildInteractiveSSHCommand returns a copyable/launchable interactive SSH command string.
func (h HostEntry) BuildInteractiveSSHCommand() (string, error) {
	target, err := h.Target()
	if err != nil {
		return "", err
	}
	n := h.Normalized()
	parts := []string{"ssh"}
	if n.Port != 22 {
		parts = append(parts, "-p", strconv.Itoa(n.Port))
	}
	if n.IdentityFile != "" {
		parts = append(parts, "-i", shellSingleQuote(expandLocalHome(n.IdentityFile)))
	}
	if n.ProxyJump != "" {
		parts = append(parts, "-J", shellSingleQuote(n.ProxyJump))
	}
	if n.ForwardAgent {
		parts = append(parts, "-A")
	}
	if n.RemoteWorkDir != "" {
		cdExpr := remoteShellPathExpr(n.RemoteWorkDir)
		parts = append(parts, "-t", "--", shellSingleQuote(target), shellSingleQuote("cd "+cdExpr+" && exec ${SHELL:-/bin/sh} -l"))
	} else {
		parts = append(parts, "--", shellSingleQuote(target))
	}
	return strings.Join(parts, " "), nil
}

// ParseQuickSSHSpec parses user@host[:port], host[:port], or a bare alias into a validated HostEntry.
func ParseQuickSSHSpec(raw string) (HostEntry, error) {
	spec := strings.TrimSpace(raw)
	if spec == "" {
		return HostEntry{}, errors.New("ssh-remote: host is required")
	}
	var user, hostPart string
	if u, rest, ok := strings.Cut(spec, "@"); ok {
		user = strings.TrimSpace(u)
		hostPart = strings.TrimSpace(rest)
	} else {
		hostPart = spec
	}
	host := hostPart
	port := 22
	if h, pStr, err := net.SplitHostPort(hostPart); err == nil {
		host = h
		p, perr := strconv.Atoi(pStr)
		if perr != nil || p <= 0 || p > 65535 {
			return HostEntry{}, fmt.Errorf("ssh-remote: invalid ssh port %q", pStr)
		}
		port = p
	}
	entry := HostEntry{
		ID:     fmt.Sprintf("ssh-%s-%d", sanitizeID(host), time.Now().UnixNano()%100000),
		Name:   host,
		Host:   host,
		User:   user,
		Port:   port,
		Source: "manual",
	}.Normalized()
	if err := entry.Validate(); err != nil {
		return HostEntry{}, err
	}
	return entry, nil
}

// DefaultSSHConfigPath returns ~/.ssh/config.
func DefaultSSHConfigPath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".ssh", "config"), nil
}

// ParseSSHConfig parses an OpenSSH client config file recursively (supporting
// Include directives, ProxyJump, ForwardAgent, IdentityFile, User, Port, and HostName).
func ParseSSHConfig(path string) ([]HostEntry, error) {
	visited := make(map[string]bool)
	seenAliases := make(map[string]bool)
	return parseSSHConfigRecursive(expandLocalHome(path), 0, visited, seenAliases)
}

func parseSSHConfigRecursive(path string, depth int, visited, seenAliases map[string]bool) ([]HostEntry, error) {
	if depth > maxSSHIncludeDepth {
		return nil, nil
	}
	absPath, err := filepath.Abs(path)
	if err != nil {
		absPath = filepath.Clean(path)
	}
	if visited[absPath] {
		return nil, nil
	}
	visited[absPath] = true

	f, err := os.Open(absPath)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	baseDir := filepath.Dir(absPath)
	return parseSSHConfigReader(f, baseDir, depth, visited, seenAliases)
}

// ParseSSHConfigReader parses OpenSSH config directives from r without resolving relative Includes outside baseDir.
func ParseSSHConfigReader(r io.Reader) ([]HostEntry, error) {
	return parseSSHConfigReader(r, "", 0, make(map[string]bool), make(map[string]bool))
}

func parseSSHConfigReader(r io.Reader, baseDir string, depth int, visited, seenAliases map[string]bool) ([]HostEntry, error) {
	type block struct {
		aliases      []string
		hostName     string
		user         string
		port         int
		identityFile string
		proxyJump    string
		forwardAgent bool
	}

	var out []HostEntry
	var blocks []*block
	var cur *block

	scanner := bufio.NewScanner(r)
	for scanner.Scan() {
		line := strings.TrimSpace(stripSSHComment(scanner.Text()))
		if line == "" {
			continue
		}
		key, val, ok := splitSSHDirective(line)
		if !ok {
			continue
		}
		switch strings.ToLower(key) {
		case "include":
			if baseDir == "" || depth >= maxSSHIncludeDepth {
				continue
			}
			for _, pat := range splitSSHFields(val) {
				pat = expandLocalHome(pat)
				if !filepath.IsAbs(pat) {
					pat = filepath.Join(baseDir, pat)
				}
				matches, _ := filepath.Glob(pat)
				sort.Strings(matches)
				for _, m := range matches {
					info, serr := os.Stat(m)
					if serr != nil || info.IsDir() {
						continue
					}
					incHosts, _ := parseSSHConfigRecursive(m, depth+1, visited, seenAliases)
					out = append(out, incHosts...)
				}
			}
		case "match":
			cur = nil
		case "host":
			var aliases []string
			for _, tok := range splitSSHFields(val) {
				if tok == "" || strings.ContainsAny(tok, "*?!") {
					continue
				}
				aliases = append(aliases, tok)
			}
			if len(aliases) == 0 {
				cur = nil
				continue
			}
			cur = &block{aliases: aliases}
			blocks = append(blocks, cur)
		case "hostname":
			if cur != nil && cur.hostName == "" {
				cur.hostName = unquoteSSHValue(val)
			}
		case "user":
			if cur != nil && cur.user == "" {
				cur.user = unquoteSSHValue(val)
			}
		case "port":
			if cur != nil && cur.port == 0 {
				if p, err := strconv.Atoi(unquoteSSHValue(val)); err == nil && p > 0 && p <= 65535 {
					cur.port = p
				}
			}
		case "identityfile":
			if cur != nil && cur.identityFile == "" {
				cur.identityFile = unquoteSSHValue(val)
			}
		case "proxyjump":
			if cur != nil && cur.proxyJump == "" {
				pj := unquoteSSHValue(val)
				if !strings.EqualFold(pj, "none") {
					cur.proxyJump = pj
				}
			}
		case "forwardagent":
			if cur != nil {
				cur.forwardAgent = strings.EqualFold(unquoteSSHValue(val), "yes")
			}
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}

	for _, b := range blocks {
		for _, alias := range b.aliases {
			k := strings.ToLower(alias)
			if seenAliases[k] {
				continue
			}
			host := b.hostName
			if host == "" {
				host = alias
			}
			entry := HostEntry{
				ID:           "ssh-" + sanitizeID(alias),
				Name:         alias,
				Host:         host,
				User:         b.user,
				Port:         b.port,
				IdentityFile: b.identityFile,
				ProxyJump:    b.proxyJump,
				ForwardAgent: b.forwardAgent,
				Source:       "ssh_config",
			}.Normalized()
			if err := entry.Validate(); err != nil {
				continue
			}
			seenAliases[k] = true
			out = append(out, entry)
		}
	}
	return out, nil
}

// LocalSSHEnv summarizes the local machine's SSH Agent, keys, config, and terminals.
type LocalSSHEnv struct {
	SSHBinaryFound     bool     `json:"ssh_binary_found"`
	AgentAvailable     bool     `json:"agent_available"`
	AgentKeyCount      int      `json:"agent_key_count"`
	AgentSocket        string   `json:"agent_socket,omitempty"`
	ConfigPath         string   `json:"config_path,omitempty"`
	ConfigExists       bool     `json:"config_exists"`
	ConfigHostCount    int      `json:"config_host_count"`
	LocalKeys          []string `json:"local_keys,omitempty"`
	AvailableTerminals []string `json:"available_terminals,omitempty"`
}

// DiscoverLocalSSHEnv probes local ssh binary, ssh-agent keys, ~/.ssh keys/config, and terminal apps.
func DiscoverLocalSSHEnv(ctx context.Context) LocalSSHEnv {
	var env LocalSSHEnv
	if _, err := exec.LookPath("ssh"); err == nil {
		env.SSHBinaryFound = true
	}

	sock := strings.TrimSpace(os.Getenv("SSH_AUTH_SOCK"))
	env.AgentSocket = sock
	if sock != "" {
		if _, err := os.Stat(sock); err == nil {
			env.AgentAvailable = true
			probeCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
			out, err := exec.CommandContext(probeCtx, "ssh-add", "-l").CombinedOutput()
			cancel()
			if err == nil {
				for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
					line = strings.TrimSpace(line)
					if line != "" && !strings.Contains(strings.ToLower(line), "no identities") {
						env.AgentKeyCount++
					}
				}
			}
		}
	}

	if cfgPath, err := DefaultSSHConfigPath(); err == nil {
		env.ConfigPath = cfgPath
		if info, serr := os.Stat(cfgPath); serr == nil && !info.IsDir() {
			env.ConfigExists = true
			if parsed, perr := ParseSSHConfig(cfgPath); perr == nil {
				env.ConfigHostCount = len(parsed)
			}
		}
	}

	if home, err := os.UserHomeDir(); err == nil {
		sshDir := filepath.Join(home, ".ssh")
		if entries, derr := os.ReadDir(sshDir); derr == nil {
			for _, de := range entries {
				if de.IsDir() {
					continue
				}
				name := de.Name()
				low := strings.ToLower(name)
				if strings.HasSuffix(low, ".pub") || strings.HasPrefix(low, "known_hosts") || strings.HasPrefix(low, "config") || low == "authorized_keys" || low == "environment" || low == "rc" {
					continue
				}
				if strings.HasPrefix(low, "id_") || strings.HasSuffix(low, ".pem") || strings.HasSuffix(low, ".key") {
					env.LocalKeys = append(env.LocalKeys, "~/.ssh/"+name)
				}
			}
			sort.Strings(env.LocalKeys)
		}
	}

	env.AvailableTerminals = detectLocalTerminals()
	return env
}

func detectLocalTerminals() []string {
	if runtime.GOOS != "darwin" {
		return []string{"auto"}
	}
	out := []string{"auto"}
	candidates := []struct {
		id   string
		path string
	}{
		{"ghostty", "/Applications/Ghostty.app"},
		{"iterm", "/Applications/iTerm.app"},
		{"warp", "/Applications/Warp.app"},
		{"terminal", "/System/Applications/Utilities/Terminal.app"},
	}
	for _, c := range candidates {
		if _, err := os.Stat(c.path); err == nil {
			out = append(out, c.id)
		}
	}
	return out
}

// DefaultLegacyPrefsPath resolves MyCode's legacy preferences.json matching internal/config/home.go.
func DefaultLegacyPrefsPath() string {
	if custom := strings.TrimSpace(os.Getenv("MYCODE_HOME")); custom != "" {
		return filepath.Join(expandLocalHome(custom), "preferences.json")
	}
	dir, err := os.UserConfigDir()
	if err != nil {
		return ""
	}
	sub := "mycode"
	switch strings.ToLower(strings.TrimSpace(os.Getenv("MYCODE_DEV"))) {
	case "1", "true", "yes", "on":
		sub = "mycode-dev"
	}
	return filepath.Join(dir, sub, "preferences.json")
}

// LoadLegacySSHServers reads legacy `ssh_servers` from MyCode preferences.json for one-time migration.
func LoadLegacySSHServers(prefsPath string) ([]HostEntry, error) {
	if strings.TrimSpace(prefsPath) == "" {
		return nil, nil
	}
	raw, err := os.ReadFile(prefsPath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var payload struct {
		SSHServers []struct {
			ID           string `json:"id"`
			Name         string `json:"name"`
			Host         string `json:"host"`
			User         string `json:"user"`
			Port         int    `json:"port"`
			Auth         string `json:"auth"`
			IdentityFile string `json:"identity_file"`
			RemoteDir    string `json:"remote_dir"`
			RemotePort   int    `json:"remote_port"`
		} `json:"ssh_servers"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil, err
	}
	out := make([]HostEntry, 0, len(payload.SSHServers))
	for _, legacy := range payload.SSHServers {
		servePort := legacy.RemotePort
		if servePort <= 0 {
			servePort = defaultServePort
		}
		entry := HostEntry{
			ID:              legacy.ID,
			Name:            legacy.Name,
			Host:            legacy.Host,
			User:            legacy.User,
			Port:            legacy.Port,
			Auth:            legacy.Auth,
			IdentityFile:    legacy.IdentityFile,
			RemoteServeDir:  legacy.RemoteDir,
			RemoteServePort: servePort,
			Source:          "migrated",
			Tunnels: []PortForwardRule{
				{
					ID:         "pf-serve",
					Label:      "MyCode Serve",
					LocalPort:  0,
					RemoteHost: defaultRemoteTarget,
					RemotePort: servePort,
				},
			},
		}.Normalized()
		if err := entry.Validate(); err != nil {
			continue
		}
		out = append(out, entry)
	}
	return out, nil
}

func validateProxyJump(raw string) error {
	for _, hop := range strings.Split(raw, ",") {
		hop = strings.TrimSpace(hop)
		if hop == "" {
			return errors.New("ssh-remote: proxy_jump contains empty hop")
		}
		if err := validateSSHToken("proxy_jump", hop, false); err != nil {
			return err
		}
		if strings.Count(hop, "@") > 1 {
			return errors.New("ssh-remote: proxy_jump hop has multiple '@'")
		}
	}
	return nil
}

func validateSSHToken(field, value string, rejectAt bool) error {
	if strings.HasPrefix(value, "-") {
		return fmt.Errorf("ssh-remote: %s must not start with '-'", field)
	}
	if containsControlChar(value) {
		return fmt.Errorf("ssh-remote: %s contains control characters", field)
	}
	if strings.ContainsAny(value, " \t\r\n;|&`$()<>'\"\\") {
		return fmt.Errorf("ssh-remote: %s contains unsafe whitespace or shell characters", field)
	}
	if rejectAt && strings.Contains(value, "@") {
		return fmt.Errorf("ssh-remote: %s must not contain '@'", field)
	}
	return nil
}

func containsControlChar(s string) bool {
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return true
		}
	}
	return false
}

func expandLocalHome(p string) string {
	if p == "~" || strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`) {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			if p == "~" {
				return home
			}
			return filepath.Join(home, p[2:])
		}
	}
	return p
}

func shellSingleQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func remoteShellPathExpr(p string) string {
	p = strings.TrimSpace(p)
	if p == "~" {
		return `"$HOME"`
	}
	if strings.HasPrefix(p, "~/") {
		return `"$HOME"/` + shellSingleQuote(strings.TrimPrefix(p, "~/"))
	}
	return shellSingleQuote(p)
}

func stripSSHComment(line string) string {
	inQuote := false
	for i := 0; i < len(line); i++ {
		switch line[i] {
		case '"':
			inQuote = !inQuote
		case '#':
			if !inQuote {
				return line[:i]
			}
		}
	}
	return line
}

func splitSSHDirective(line string) (string, string, bool) {
	for i := 0; i < len(line); i++ {
		if line[i] == ' ' || line[i] == '\t' || line[i] == '=' {
			key := strings.TrimSpace(line[:i])
			val := strings.TrimSpace(strings.TrimLeft(line[i:], " \t="))
			return key, val, key != "" && val != ""
		}
	}
	return "", "", false
}

func splitSSHFields(val string) []string {
	var fields []string
	var cur strings.Builder
	inQuote := false
	for i := 0; i < len(val); i++ {
		ch := val[i]
		switch ch {
		case '"':
			inQuote = !inQuote
		case ' ', '\t':
			if inQuote {
				cur.WriteByte(ch)
			} else if cur.Len() > 0 {
				fields = append(fields, cur.String())
				cur.Reset()
			}
		default:
			cur.WriteByte(ch)
		}
	}
	if cur.Len() > 0 {
		fields = append(fields, cur.String())
	}
	return fields
}

func unquoteSSHValue(v string) string {
	v = strings.TrimSpace(v)
	if len(v) >= 2 && v[0] == '"' && v[len(v)-1] == '"' {
		return v[1 : len(v)-1]
	}
	return v
}

func sanitizeID(name string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(strings.TrimSpace(name)) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			b.WriteRune(r)
		} else {
			b.WriteByte('-')
		}
	}
	res := strings.Trim(b.String(), "-")
	if res == "" {
		return "host"
	}
	return res
}
