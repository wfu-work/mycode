package mycodeui

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"mycode/internal/agent"
)

type overviewAIExtensionKind string

const (
	overviewExtUsedMCP   overviewAIExtensionKind = "used_mcp"
	overviewExtUsedSkill overviewAIExtensionKind = "used_skill"
	overviewExtUsedHook  overviewAIExtensionKind = "used_hook"
	overviewExtPlugin    overviewAIExtensionKind = "plugin"
	overviewExtSkill     overviewAIExtensionKind = "skill"
	overviewExtMCPServer overviewAIExtensionKind = "mcp"
)

type overviewAIExtension struct {
	Key       string
	Name      string
	Detail    string
	Kind      overviewAIExtensionKind
	CallCount int
	Running   bool
	SkillPath string
	SlashCmd  string
	OnClick   func()
}

type overviewSessionExtensions struct {
	ProviderName string
	Used         []overviewAIExtension
	Plugins      []overviewAIExtension
	Skills       []overviewAIExtension
	MCPServers   []overviewAIExtension
}

func (e overviewSessionExtensions) TotalCount() int {
	return len(e.Used) + len(e.Plugins) + len(e.Skills) + len(e.MCPServers)
}

type cachedProviderExtEntry struct {
	fetchedAt  time.Time
	plugins    []overviewAIExtension
	skills     []overviewAIExtension
	mcpServers []overviewAIExtension
}

var overviewProviderExtCache = struct {
	mu      sync.Mutex
	entries map[string]cachedProviderExtEntry
}{
	entries: make(map[string]cachedProviderExtEntry),
}

const overviewProviderExtCacheTTL = 10 * time.Second

func (a *App) collectOverviewSessionExtensions(th *Thread) overviewSessionExtensions {
	if th == nil {
		return overviewSessionExtensions{}
	}
	provider := th.Provider
	if provider == "" {
		provider = ProviderClaude
	}
	out := overviewSessionExtensions{
		ProviderName: a.providerDisplayName(provider),
	}

	home, _ := os.UserHomeDir()
	worktree := strings.TrimSpace(th.WorktreePath)
	if !th.IsDemo {
		plugins, skills, mcps := discoverProviderAIExtensionsCached(home, provider, worktree)
		out.Plugins = append(out.Plugins, plugins...)
		out.Skills = append(out.Skills, skills...)
		out.MCPServers = append(out.MCPServers, mcps...)
	}

	// Merge live session-advertised slash commands / skills (e.g. Codex skills/list, Claude commands).
	seenSkills := make(map[string]bool, len(out.Skills))
	for _, sk := range out.Skills {
		seenSkills[strings.ToLower(sk.Name)] = true
	}
	for _, cmd := range th.AvailableCommands {
		name := strings.TrimSpace(strings.TrimPrefix(cmd.Name, "/"))
		if name == "" {
			continue
		}
		lk := strings.ToLower(name)
		if seenSkills[lk] {
			continue
		}
		seenSkills[lk] = true
		out.Skills = append(out.Skills, overviewAIExtension{
			Key:      "cmd-" + lk,
			Name:     name,
			Detail:   strings.TrimSpace(cmd.Description),
			Kind:     overviewExtSkill,
			SlashCmd: "/" + name,
		})
	}
	sort.Slice(out.Skills, func(i, j int) bool {
		return strings.ToLower(out.Skills[i].Name) < strings.ToLower(out.Skills[j].Name)
	})

	// Collect actually invoked MCP tools, skills, and hooks from the active session's messages.
	out.Used = a.collectUsedSessionExtensions(th, seenSkills)
	return out
}

func (a *App) collectUsedSessionExtensions(th *Thread, knownSkills map[string]bool) []overviewAIExtension {
	if th == nil || len(th.Messages) == 0 {
		return nil
	}
	type agg struct {
		ext overviewAIExtension
	}
	order := make([]string, 0, 8)
	byKey := make(map[string]*agg)

	record := func(idKey, name, detail string, kind overviewAIExtensionKind, running bool, skillPath string, msg *Message) {
		k := string(kind) + ":" + strings.ToLower(strings.TrimSpace(idKey))
		if existing, ok := byKey[k]; ok {
			existing.ext.CallCount++
			if running {
				existing.ext.Running = true
			}
			if existing.ext.Detail == "" && detail != "" {
				existing.ext.Detail = detail
			}
			if existing.ext.SkillPath == "" && skillPath != "" {
				existing.ext.SkillPath = skillPath
			}
			return
		}
		m := msg
		var clickFn func()
		if m != nil {
			clickFn = func() {
				m.WorkOpen = true
				m.WorkLiveCollapsed = false
				if m.Tools != nil {
					m.Tools.Open = true
				}
				a.CloseTaskOverview()
				a.markChat()
			}
		}
		order = append(order, k)
		byKey[k] = &agg{
			ext: overviewAIExtension{
				Key:       "used-" + k,
				Name:      name,
				Detail:    detail,
				Kind:      kind,
				CallCount: 1,
				Running:   running,
				SkillPath: skillPath,
				OnClick:   clickFn,
			},
		}
	}

	// Walk newest-first so clicking an item opens the most recent matching turn.
	for mi := len(th.Messages) - 1; mi >= 0; mi-- {
		msg := th.Messages[mi]
		if msg == nil {
			continue
		}
		if msg.IsUser {
			if cmdName := extractLeadingSlashSkill(msg.Text); cmdName != "" {
				if knownSkills[strings.ToLower(cmdName)] {
					record(cmdName, cmdName, "Skill", overviewExtUsedSkill, false, "", nil)
				}
			}
			continue
		}
		if msg.Tools == nil {
			continue
		}
		for ti := len(msg.Tools.Items) - 1; ti >= 0; ti-- {
			it := msg.Tools.Items[ti]
			if it == nil {
				continue
			}
			if it.HookName != "" {
				record(it.HookName, it.HookName, "Hook", overviewExtUsedHook, it.Running, "", msg)
			}
			if skillName, skillPath := detectInvokedSkillFromTool(it); skillName != "" {
				record(skillName, skillName, "Skill", overviewExtUsedSkill, it.Running, skillPath, msg)
			}
			if srv, tool := detectInvokedMCPFromTool(it); srv != "" || tool != "" {
				display := tool
				detail := "MCP"
				if srv != "" && tool != "" {
					display = srv + " · " + tool
					detail = "MCP"
				} else if srv != "" {
					display = srv
				}
				record(display, display, detail, overviewExtUsedMCP, it.Running, "", msg)
			}
		}
	}

	out := make([]overviewAIExtension, 0, len(order))
	for _, k := range order {
		out = append(out, byKey[k].ext)
	}
	return out
}

func extractLeadingSlashSkill(text string) string {
	trimmed := strings.TrimSpace(text)
	if !strings.HasPrefix(trimmed, "/") {
		return ""
	}
	fields := strings.Fields(trimmed)
	if len(fields) == 0 {
		return ""
	}
	name := strings.TrimPrefix(fields[0], "/")
	if name == "" || strings.Contains(name, "/") {
		return ""
	}
	return name
}

func detectInvokedSkillFromTool(it *ToolCallItem) (name, skillPath string) {
	candidates := []string{it.Target, it.Label, it.Summary}
	for _, raw := range candidates {
		s := strings.TrimSpace(raw)
		if s == "" {
			continue
		}
		lower := strings.ToLower(s)
		idx := strings.Index(lower, "skill.md")
		if idx < 0 {
			continue
		}
		// Extract the path token ending with SKILL.md.
		end := idx + len("skill.md")
		start := 0
		for i := idx; i >= 0; i-- {
			if s[i] == ' ' || s[i] == '"' || s[i] == '\'' || s[i] == '(' || s[i] == '`' {
				start = i + 1
				break
			}
		}
		p := strings.TrimSpace(s[start:end])
		clean := filepath.ToSlash(filepath.Clean(p))
		dir := filepath.Base(filepath.Dir(clean))
		if dir != "" && dir != "." && dir != "/" && !strings.EqualFold(dir, "skills") {
			return dir, p
		}
		// Fallback for paths like .../android-cli-plugin/skills/SKILL.md -> use parent plugin folder.
		parent := filepath.Base(filepath.Dir(filepath.Dir(clean)))
		if parent != "" && parent != "." && parent != "/" {
			return parent, p
		}
	}
	return "", ""
}

func detectInvokedMCPFromTool(it *ToolCallItem) (server, tool string) {
	isMCP := it.Kind == "mcp" || it.Action == agent.ToolActionMCP
	raw := firstNonEmptyTrimmed(it.Target, it.Label, it.Summary)
	// Group calls by tool identity, independently of the search preview.
	if isMCP {
		raw, _, _ = strings.Cut(raw, " · ")
	}
	lower := strings.ToLower(raw)
	if !isMCP && !strings.HasPrefix(lower, "mcp_") && !strings.HasPrefix(lower, "mcp__") {
		return "", ""
	}
	if strings.HasPrefix(lower, "mcp__") {
		rest := raw[5:]
		if srv, fn, ok := strings.Cut(rest, "__"); ok {
			return strings.TrimSpace(srv), strings.TrimSpace(fn)
		}
		return "", strings.TrimSpace(rest)
	}
	if strings.HasPrefix(lower, "mcp_") {
		rest := raw[4:]
		parts := strings.SplitN(rest, "_", 3)
		if len(parts) == 3 {
			return strings.TrimSpace(parts[0]), strings.TrimSpace(parts[2])
		}
		if len(parts) == 2 {
			return strings.TrimSpace(parts[0]), strings.TrimSpace(parts[1])
		}
		return "", strings.TrimSpace(rest)
	}
	if raw == "" {
		raw = firstNonEmptyTrimmed(it.Summary, it.Label, "MCP Tool")
	}
	return "", raw
}

func firstNonEmptyTrimmed(vals ...string) string {
	for _, v := range vals {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
}

func discoverProviderAIExtensionsCached(home string, provider Provider, worktree string) (plugins, skills, mcps []overviewAIExtension) {
	cacheKey := home + "|" + string(provider) + "|" + worktree
	now := time.Now()
	overviewProviderExtCache.mu.Lock()
	if ent, ok := overviewProviderExtCache.entries[cacheKey]; ok && now.Sub(ent.fetchedAt) < overviewProviderExtCacheTTL {
		overviewProviderExtCache.mu.Unlock()
		return ent.plugins, ent.skills, ent.mcpServers
	}
	overviewProviderExtCache.mu.Unlock()

	plugins, skills, mcps = discoverProviderAIExtensions(home, provider, worktree)

	overviewProviderExtCache.mu.Lock()
	if len(overviewProviderExtCache.entries) > 64 {
		overviewProviderExtCache.entries = make(map[string]cachedProviderExtEntry)
	}
	overviewProviderExtCache.entries[cacheKey] = cachedProviderExtEntry{
		fetchedAt:  now,
		plugins:    plugins,
		skills:     skills,
		mcpServers: mcps,
	}
	overviewProviderExtCache.mu.Unlock()
	return plugins, skills, mcps
}

func discoverProviderAIExtensions(home string, provider Provider, worktree string) (plugins, skills, mcps []overviewAIExtension) {
	seenPlugins := map[string]bool{}
	seenSkills := map[string]bool{}
	seenMCP := map[string]bool{}

	addPlugin := func(name, detail string) {
		name = strings.TrimSpace(name)
		lk := strings.ToLower(name)
		if name == "" || seenPlugins[lk] {
			return
		}
		seenPlugins[lk] = true
		plugins = append(plugins, overviewAIExtension{
			Key:    "plug-" + lk,
			Name:   name,
			Detail: strings.TrimSpace(detail),
			Kind:   overviewExtPlugin,
		})
	}

	addSkill := func(name, detail, skillPath string) {
		name = strings.TrimSpace(name)
		lk := strings.ToLower(name)
		if name == "" || seenSkills[lk] {
			return
		}
		seenSkills[lk] = true
		skills = append(skills, overviewAIExtension{
			Key:       "skill-" + lk,
			Name:      name,
			Detail:    strings.TrimSpace(detail),
			Kind:      overviewExtSkill,
			SkillPath: skillPath,
		})
	}

	addMCP := func(name, source string) {
		name = strings.TrimSpace(name)
		lk := strings.ToLower(name)
		if name == "" || seenMCP[lk] {
			return
		}
		seenMCP[lk] = true
		mcps = append(mcps, overviewAIExtension{
			Key:    "mcp-" + lk,
			Name:   name,
			Detail: strings.TrimSpace(source),
			Kind:   overviewExtMCPServer,
		})
	}

	scanSkillDir := func(dir, source string) {
		if dir == "" {
			return
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			return
		}
		for _, de := range entries {
			if strings.HasPrefix(de.Name(), ".") {
				continue
			}
			if !de.IsDir() {
				continue
			}
			skillMD := filepath.Join(dir, de.Name(), "SKILL.md")
			if st, err := os.Stat(skillMD); err == nil && !st.IsDir() {
				addSkill(de.Name(), source, skillMD)
			}
		}
	}

	readJSONMCPFile := func(path, source string) {
		raw, err := os.ReadFile(path)
		if err != nil {
			return
		}
		var doc struct {
			MCPServers map[string]json.RawMessage `json:"mcpServers"`
		}
		if json.Unmarshal(raw, &doc) == nil {
			for name := range doc.MCPServers {
				addMCP(name, source)
			}
		}
	}

	// 1. Workspace-level skills & MCP servers (shared across providers).
	if worktree != "" {
		readJSONMCPFile(filepath.Join(worktree, ".mcp.json"), "project")
		scanSkillDir(filepath.Join(worktree, ".agents", "skills"), "project")
		scanSkillDir(filepath.Join(worktree, ".claude", "skills"), "project")
		scanSkillDir(filepath.Join(worktree, ".gemini", "skills"), "project")
		scanSkillDir(filepath.Join(worktree, ".codex", "skills"), "project")
		scanSkillDir(filepath.Join(worktree, ".cursor", "skills"), "project")
	}

	// 2. Shared user agent skills (~/.agents/skills).
	if home != "" {
		scanSkillDir(filepath.Join(home, ".agents", "skills"), "agents")
	}

	// 3. Provider-specific plugins, skills, and MCP servers.
	if home != "" {
		switch provider {
		case ProviderAntigravity:
			pluginsDir := filepath.Join(home, ".gemini", "config", "plugins")
			if entries, err := os.ReadDir(pluginsDir); err == nil {
				for _, de := range entries {
					if !de.IsDir() || strings.HasPrefix(de.Name(), ".") {
						continue
					}
					pDir := filepath.Join(pluginsDir, de.Name())
					displayName := de.Name()
					ver := ""
					if raw, err := os.ReadFile(filepath.Join(pDir, "plugin.json")); err == nil {
						var meta struct {
							Name        string `json:"name"`
							DisplayName string `json:"displayName"`
							Version     string `json:"version"`
						}
						if json.Unmarshal(raw, &meta) == nil {
							if strings.TrimSpace(meta.DisplayName) != "" {
								displayName = strings.TrimSpace(meta.DisplayName)
							} else if strings.TrimSpace(meta.Name) != "" {
								displayName = strings.TrimSpace(meta.Name)
							}
							if strings.TrimSpace(meta.Version) != "" {
								ver = "v" + strings.TrimPrefix(strings.TrimSpace(meta.Version), "v")
							}
						}
					}
					addPlugin(displayName, ver)
					readJSONMCPFile(filepath.Join(pDir, "mcp_config.json"), displayName)
					readJSONMCPFile(filepath.Join(pDir, ".mcp.json"), displayName)
					// Plugin-bundled skills (either skills/<name>/SKILL.md or skills/SKILL.md).
					skillsRoot := filepath.Join(pDir, "skills")
					scanSkillDir(skillsRoot, displayName)
					if st, err := os.Stat(filepath.Join(skillsRoot, "SKILL.md")); err == nil && !st.IsDir() {
						addSkill(de.Name(), displayName, filepath.Join(skillsRoot, "SKILL.md"))
					}
				}
			}
			readJSONMCPFile(filepath.Join(home, ".gemini", "antigravity", "mcp_config.json"), "antigravity")
			scanSkillDir(filepath.Join(home, ".gemini", "antigravity", "skills"), "antigravity")

		case ProviderClaude:
			disabled := map[string]bool{}
			if raw, err := os.ReadFile(filepath.Join(home, ".claude", "settings.json")); err == nil {
				var st struct {
					EnabledPlugins map[string]bool `json:"enabledPlugins"`
				}
				if json.Unmarshal(raw, &st) == nil {
					for k, on := range st.EnabledPlugins {
						if !on {
							disabled[strings.ToLower(strings.TrimSpace(k))] = true
						}
					}
				}
			}
			if raw, err := os.ReadFile(filepath.Join(home, ".claude", "plugins", "installed_plugins.json")); err == nil {
				var doc struct {
					Plugins map[string][]struct {
						Version     string `json:"version"`
						InstallPath string `json:"installPath"`
					} `json:"plugins"`
				}
				if json.Unmarshal(raw, &doc) == nil {
					for fullKey, installs := range doc.Plugins {
						if disabled[strings.ToLower(strings.TrimSpace(fullKey))] {
							continue
						}
						name, _, _ := strings.Cut(fullKey, "@")
						ver := ""
						if len(installs) > 0 {
							if v := strings.TrimSpace(installs[0].Version); v != "" {
								ver = "v" + strings.TrimPrefix(v, "v")
							}
							if p := strings.TrimSpace(installs[0].InstallPath); p != "" {
								scanSkillDir(filepath.Join(p, "skills"), name)
								readJSONMCPFile(filepath.Join(p, ".mcp.json"), name)
							}
						}
						addPlugin(name, ver)
					}
				}
			}
			// Read ~/.claude.json global + project-scoped MCP servers.
			if raw, err := os.ReadFile(filepath.Join(home, ".claude.json")); err == nil {
				var doc struct {
					MCPServers map[string]json.RawMessage `json:"mcpServers"`
					Projects   map[string]struct {
						MCPServers map[string]json.RawMessage `json:"mcpServers"`
					} `json:"projects"`
				}
				if json.Unmarshal(raw, &doc) == nil {
					for name := range doc.MCPServers {
						addMCP(name, "claude")
					}
					if worktree != "" {
						if proj, ok := doc.Projects[worktree]; ok {
							for name := range proj.MCPServers {
								addMCP(name, "project")
							}
						}
					}
				}
			}
			scanSkillDir(filepath.Join(home, ".claude", "skills"), "claude")

		case ProviderCodex:
			scanSkillDir(filepath.Join(home, ".codex", "skills"), "codex")
			if raw, err := os.ReadFile(filepath.Join(home, ".codex", "config.toml")); err == nil {
				for _, srv := range parseTOMLMCPServerNames(string(raw)) {
					addMCP(srv, "codex")
				}
			}
			if entries, err := os.ReadDir(filepath.Join(home, ".codex", "plugins")); err == nil {
				for _, de := range entries {
					if !de.IsDir() || strings.HasPrefix(de.Name(), ".") || de.Name() == "cache" {
						continue
					}
					addPlugin(de.Name(), "codex")
				}
			}

		case ProviderCursor:
			readJSONMCPFile(filepath.Join(home, ".cursor", "mcp.json"), "cursor")
			if worktree != "" {
				readJSONMCPFile(filepath.Join(worktree, ".cursor", "mcp.json"), "project")
			}
			scanSkillDir(filepath.Join(home, ".cursor", "skills"), "cursor")
		}
	}

	sort.Slice(plugins, func(i, j int) bool { return strings.ToLower(plugins[i].Name) < strings.ToLower(plugins[j].Name) })
	sort.Slice(skills, func(i, j int) bool { return strings.ToLower(skills[i].Name) < strings.ToLower(skills[j].Name) })
	sort.Slice(mcps, func(i, j int) bool { return strings.ToLower(mcps[i].Name) < strings.ToLower(mcps[j].Name) })
	return plugins, skills, mcps
}

// parseTOMLMCPServerNames extracts top-level `[mcp_servers.<name>]` section names
// from Codex's config.toml without pulling in a TOML dependency.
func parseTOMLMCPServerNames(content string) []string {
	seen := map[string]bool{}
	var out []string
	for _, line := range strings.Split(content, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "[mcp_servers.") || !strings.HasSuffix(line, "]") {
			continue
		}
		inner := strings.TrimSuffix(strings.TrimPrefix(line, "[mcp_servers."), "]")
		// Skip sub-tables like `[mcp_servers.foo.env]`.
		if strings.Contains(inner, ".") {
			continue
		}
		name := strings.Trim(inner, `"' `)
		if name == "" {
			continue
		}
		lk := strings.ToLower(name)
		if seen[lk] {
			continue
		}
		seen[lk] = true
		out = append(out, name)
	}
	return out
}

func overviewCountLabel(n int) string {
	if n <= 1 {
		return ""
	}
	return fmt.Sprintf("×%d", n)
}
