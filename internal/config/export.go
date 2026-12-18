package config

import (
	"encoding/json"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

const exportSchemaVersion = 1

// ExportBundle wraps portable MyCode workspace settings for backup and migration.
type ExportBundle struct {
	Version     int         `json:"version"`
	ExportedAt  string      `json:"exported_at"`
	Preferences Preferences `json:"preferences"`
}

// applyPortablePreferences copies sanitized portable fields from src onto dst.
// When overwriteAll is false (import merge), empty strings/maps/nil pointers
// keep dst's existing values so partial backups never clobber local settings.
func applyPortablePreferences(dst *Preferences, src Preferences, overwriteAll bool) {
	dst.Onboarded = true
	dst.Locale = src.Locale
	if overwriteAll || len(src.EnabledAgents) > 0 {
		dst.EnabledAgents = slices.Clone(src.EnabledAgents)
	}
	if overwriteAll || len(src.QuotaAgents) > 0 {
		dst.QuotaAgents = slices.Clone(src.QuotaAgents)
	}
	if overwriteAll || src.QuotaTopBarWindowsSet || len(src.QuotaTopBarWindows) > 0 {
		dst.QuotaTopBarWindows = slices.Clone(src.QuotaTopBarWindows)
		dst.QuotaTopBarWindowsSet = src.QuotaTopBarWindowsSet || len(src.QuotaTopBarWindows) > 0
	}
	if overwriteAll || src.QuotaTopBarMetric != "" {
		dst.QuotaTopBarMetric = src.QuotaTopBarMetric
	}
	if overwriteAll || src.LastProvider != "" {
		dst.LastProvider = src.LastProvider
	}
	if overwriteAll || len(src.DefaultModels) > 0 {
		dst.DefaultModels = maps.Clone(src.DefaultModels)
	}
	if overwriteAll || len(src.DefaultEfforts) > 0 {
		dst.DefaultEfforts = maps.Clone(src.DefaultEfforts)
	}
	if overwriteAll || len(src.DefaultModes) > 0 {
		dst.DefaultModes = maps.Clone(src.DefaultModes)
	}
	if overwriteAll || len(src.LastBaseBranches) > 0 {
		dst.LastBaseBranches = maps.Clone(src.LastBaseBranches)
	}
	if overwriteAll || strings.TrimSpace(src.WorkspaceName) != "" {
		dst.WorkspaceName = strings.TrimSpace(src.WorkspaceName)
	}
	dst.ExternalEditor = src.ExternalEditor
	dst.ExternalEditorID = strings.TrimSpace(src.ExternalEditorID)
	dst.CustomEditorCmd = strings.TrimSpace(src.CustomEditorCmd)
	dst.TerminalShell = strings.TrimSpace(src.TerminalShell)
	dst.TerminalPosition = NormalizeTerminalPosition(src.TerminalPosition)
	dst.ExternalTerminal = strings.TrimSpace(src.ExternalTerminal)
	dst.ThemeMode = src.ThemeMode
	dst.CompactDensity = src.CompactDensity
	if overwriteAll || src.FloatingCanvas != nil {
		dst.FloatingCanvas = cloneBoolPtr(src.FloatingCanvas)
	}
	dst.DiffLayout = src.DiffLayout
	if overwriteAll || src.FontSize > 0 {
		dst.FontSize = ClampFontSize(src.FontSize)
	}
	dst.UIFont = strings.TrimSpace(src.UIFont)
	dst.MonoFont = strings.TrimSpace(src.MonoFont)
	if overwriteAll || strings.TrimSpace(src.WorktreeRoot) != "" {
		dst.WorktreeRoot = src.WorktreeRoot
	}
	if overwriteAll || strings.TrimSpace(src.BaseBranch) != "" {
		dst.BaseBranch = src.BaseBranch
	}
	dst.RunSetupScript = src.RunSetupScript
	dst.TmuxPersist = src.TmuxPersist
	dst.NotifyApproval = src.NotifyApproval
	dst.NotifyComplete = src.NotifyComplete
	if overwriteAll || src.NotifyError != nil {
		dst.NotifyError = cloneBoolPtr(src.NotifyError)
	}
	dst.NotifyOnlyBackground = src.NotifyOnlyBackground
	if overwriteAll || src.NotifySound != nil {
		dst.NotifySound = cloneBoolPtr(src.NotifySound)
	}
	dst.NotifyLevel = src.NotifyLevel
	dst.NotifyHidePreview = src.NotifyHidePreview
	dst.NotifyQuietEnabled = src.NotifyQuietEnabled
	if overwriteAll || strings.TrimSpace(src.NotifyQuietStart) != "" {
		dst.NotifyQuietStart = strings.TrimSpace(src.NotifyQuietStart)
	}
	if overwriteAll || strings.TrimSpace(src.NotifyQuietEnd) != "" {
		dst.NotifyQuietEnd = strings.TrimSpace(src.NotifyQuietEnd)
	}
	if overwriteAll || src.DockBadgeEnabled != nil {
		dst.DockBadgeEnabled = cloneBoolPtr(src.DockBadgeEnabled)
	}
	dst.DockBadgeScope = src.DockBadgeScope
	dst.DockBounce = src.DockBounce
	if overwriteAll || strings.TrimSpace(src.HookPort) != "" {
		dst.HookPort = src.HookPort
	}
	dst.HideHookOutput = src.HideHookOutput
	if overwriteAll || strings.TrimSpace(src.ThinkingDisplayMode) != "" {
		dst.ThinkingDisplayMode = NormalizeThinkingDisplayMode(src.ThinkingDisplayMode)
	}
	dst.DisableAutoUpdate = src.DisableAutoUpdate
	if overwriteAll || src.BackgroundRuns != nil {
		dst.BackgroundRuns = cloneBoolPtr(src.BackgroundRuns)
	}
	dst.RestartRecoveryMode = NormalizeRestartRecoveryMode(src.RestartRecoveryMode)
	if overwriteAll || src.KeepInMenuBar != nil {
		dst.KeepInMenuBar = cloneBoolPtr(src.KeepInMenuBar)
	}
	dst.LaunchAtLogin = src.LaunchAtLogin
	dst.PreventSleep = src.PreventSleep
	dst.StartupBehavior = src.StartupBehavior
	dst.ConfirmOnQuit = src.ConfirmOnQuit
	dst.DisableNextPrompt = src.DisableNextPrompt
	dst.ProxyMode = NormalizeProxyMode(src.ProxyMode)
	dst.ProxyURL = strings.TrimSpace(src.ProxyURL)
	dst.NoProxy = strings.TrimSpace(src.NoProxy)
	if overwriteAll {
		dst.Shortcuts = maps.Clone(src.Shortcuts)
	} else if len(src.Shortcuts) > 0 {
		if dst.Shortcuts == nil {
			dst.Shortcuts = make(map[string]string, len(src.Shortcuts))
		}
		for k, v := range src.Shortcuts {
			if strings.TrimSpace(k) != "" && strings.TrimSpace(v) != "" {
				dst.Shortcuts[strings.TrimSpace(k)] = strings.TrimSpace(v)
			}
		}
	}
	if overwriteAll || src.MobileSyncEnabled != nil {
		dst.MobileSyncEnabled = cloneBoolPtr(src.MobileSyncEnabled)
	}
	if overwriteAll || src.MobileSyncNetwork != "" {
		dst.MobileSyncNetwork = src.MobileSyncNetwork
	}
	if overwriteAll || strings.TrimSpace(src.CustomSyncURL) != "" {
		dst.CustomSyncURL = strings.TrimSpace(src.CustomSyncURL)
	}
	dst.RelayEnabled = src.RelayEnabled
	if overwriteAll || strings.TrimSpace(src.RelayURL) != "" {
		dst.RelayURL = strings.TrimSpace(src.RelayURL)
	}
}

// SanitizeForExport produces a portable copy of p containing settings, projects,
// and SSH host configs while excluding ephemeral session transcripts, layouts,
// and host-bound relay identifiers.
func SanitizeForExport(p Preferences) Preferences {
	var out Preferences
	applyPortablePreferences(&out, p, true)
	out.Repos = make([]SavedRepo, 0, len(p.Repos))
	for _, r := range p.Repos {
		rc := r
		rc.SubRepos = slices.Clone(r.SubRepos)
		out.Repos = append(out.Repos, rc)
	}
	out.SSHServers = slices.Clone(p.SSHServers)
	return out
}

func cloneBoolPtr(v *bool) *bool {
	if v == nil {
		return nil
	}
	c := *v
	return &c
}

// MarshalExport serializes portable settings as a formatted JSON export bundle.
func MarshalExport(p Preferences) ([]byte, error) {
	bundle := ExportBundle{
		Version:     exportSchemaVersion,
		ExportedAt:  time.Now().UTC().Format(time.RFC3339),
		Preferences: SanitizeForExport(p),
	}
	return json.MarshalIndent(bundle, "", "  ")
}

// UnmarshalImport parses either an ExportBundle or a raw Preferences JSON payload.
func UnmarshalImport(raw []byte) (Preferences, error) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || !strings.HasPrefix(trimmed, "{") {
		return Preferences{}, fmt.Errorf("invalid settings JSON")
	}
	var envelope struct {
		Version     int              `json:"version"`
		Preferences *json.RawMessage `json:"preferences"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return Preferences{}, err
	}
	target := raw
	if envelope.Preferences != nil {
		target = *envelope.Preferences
	}
	var p Preferences
	if err := json.Unmarshal(target, &p); err != nil {
		return Preferences{}, err
	}
	return SanitizeForExport(p), nil
}

// MergeImportedPreferences applies imported portable settings onto cur while
// preserving existing conversation threads, pane layout, and local host IDs.
func MergeImportedPreferences(cur, imported Preferences) Preferences {
	merged := cur
	applyPortablePreferences(&merged, imported, false)

	// Merge repos deduplicated by cleaned path while preserving existing entries.
	seenRepoPath := make(map[string]bool, len(merged.Repos))
	for _, r := range merged.Repos {
		if strings.TrimSpace(r.Path) != "" {
			seenRepoPath[filepath.Clean(r.Path)] = true
		}
	}
	for _, r := range imported.Repos {
		clean := filepath.Clean(strings.TrimSpace(r.Path))
		if clean == "" || clean == "." || seenRepoPath[clean] {
			continue
		}
		seenRepoPath[clean] = true
		rc := r
		rc.SubRepos = slices.Clone(r.SubRepos)
		merged.Repos = append(merged.Repos, rc)
	}

	// Merge SSH servers deduplicated by host alias.
	seenSSH := make(map[string]bool, len(merged.SSHServers))
	for _, s := range merged.SSHServers {
		seenSSH[strings.ToLower(strings.TrimSpace(s.Host))] = true
	}
	for _, s := range imported.SSHServers {
		key := strings.ToLower(strings.TrimSpace(s.Host))
		if key == "" || seenSSH[key] {
			continue
		}
		seenSSH[key] = true
		merged.SSHServers = append(merged.SSHServers, s)
	}
	return merged
}
