package pluginhost

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"mycode/internal/contract/plugin"
	"mycode/internal/contract/sdui"
)

const (
	hostReservedCollectionPrefix = "__host_"
	defaultMaxWorkspaceReadBytes = 1 << 20 // 1 MiB
	hardMaxWorkspaceReadBytes    = 8 << 20 // 8 MiB
)

type hostCallbacks struct {
	mgr *Manager
}

var _ plugin.HostCallbacks = (*hostCallbacks)(nil)

func (h *hostCallbacks) lookupPlugin(ctx context.Context, pluginID string) (*plugin.InstalledPlugin, error) {
	if strings.TrimSpace(pluginID) == "" {
		return nil, fmt.Errorf("%w: plugin id is required", plugin.ErrInvalidInput)
	}
	return h.mgr.getInstalledCached(ctx, pluginID)
}

func hasPermission(pl *plugin.InstalledPlugin, perm plugin.Permission) bool {
	if pl == nil {
		return false
	}
	for _, p := range pl.GrantedPermissions {
		if p == perm {
			return true
		}
	}
	return false
}

func (h *hostCallbacks) KVGet(ctx context.Context, pluginID, collection, key string) ([]byte, int64, bool, error) {
	pl, err := h.lookupPlugin(ctx, pluginID)
	if err != nil {
		return nil, 0, false, err
	}
	if !hasPermission(pl, plugin.PermKVStorage) {
		return nil, 0, false, fmt.Errorf("%w: plugin %q lacks %s", plugin.ErrPermissionDenied, pluginID, plugin.PermKVStorage)
	}
	if strings.HasPrefix(collection, hostReservedCollectionPrefix) {
		return nil, 0, false, fmt.Errorf("%w: reserved collection %q", plugin.ErrPermissionDenied, collection)
	}
	rec, err := h.mgr.store.KVGet(ctx, pluginID, collection, key)
	if err != nil {
		if errors.Is(err, plugin.ErrNotFound) {
			return nil, 0, false, nil
		}
		return nil, 0, false, err
	}
	return rec.ValueJSON, rec.Version, true, nil
}

func (h *hostCallbacks) KVPut(ctx context.Context, pluginID, collection, key string, value []byte, expectedVer *int64, ttl time.Duration) (int64, error) {
	pl, err := h.lookupPlugin(ctx, pluginID)
	if err != nil {
		return 0, err
	}
	if !hasPermission(pl, plugin.PermKVStorage) {
		return 0, fmt.Errorf("%w: plugin %q lacks %s", plugin.ErrPermissionDenied, pluginID, plugin.PermKVStorage)
	}
	if strings.HasPrefix(collection, hostReservedCollectionPrefix) {
		return 0, fmt.Errorf("%w: reserved collection %q", plugin.ErrPermissionDenied, collection)
	}
	rec := &plugin.KVRecord{
		PluginID:   pluginID,
		Collection: collection,
		Key:        key,
		ValueJSON:  append([]byte(nil), value...),
	}
	if ttl > 0 {
		exp := time.Now().UTC().Add(ttl)
		rec.ExpiresAt = &exp
	}
	return h.mgr.store.KVPut(ctx, rec, expectedVer)
}

func (h *hostCallbacks) KVDelete(ctx context.Context, pluginID, collection, key string) error {
	pl, err := h.lookupPlugin(ctx, pluginID)
	if err != nil {
		return err
	}
	if !hasPermission(pl, plugin.PermKVStorage) {
		return fmt.Errorf("%w: plugin %q lacks %s", plugin.ErrPermissionDenied, pluginID, plugin.PermKVStorage)
	}
	if strings.HasPrefix(collection, hostReservedCollectionPrefix) {
		return fmt.Errorf("%w: reserved collection %q", plugin.ErrPermissionDenied, collection)
	}
	return h.mgr.store.KVDelete(ctx, pluginID, collection, key)
}

func (h *hostCallbacks) Notify(ctx context.Context, pluginID, title, body string, tone sdui.Tone) error {
	pl, err := h.lookupPlugin(ctx, pluginID)
	if err != nil {
		return err
	}
	if !hasPermission(pl, plugin.PermNotifySend) {
		return fmt.Errorf("%w: plugin %q lacks %s", plugin.ErrPermissionDenied, pluginID, plugin.PermNotifySend)
	}
	if h.mgr.cfg.OnNotify != nil {
		h.mgr.cfg.OnNotify(pluginID, title, body, tone)
	}
	return nil
}

func (h *hostCallbacks) WorkspaceInfo(ctx context.Context, pluginID string) (*plugin.WorkspaceSnapshot, error) {
	pl, err := h.lookupPlugin(ctx, pluginID)
	if err != nil {
		return nil, err
	}
	if !hasPermission(pl, plugin.PermWorkspaceRead) {
		return nil, fmt.Errorf("%w: plugin %q lacks %s", plugin.ErrPermissionDenied, pluginID, plugin.PermWorkspaceRead)
	}
	if h.mgr.cfg.WorkspaceProvider == nil {
		return &plugin.WorkspaceSnapshot{}, nil
	}
	return h.mgr.cfg.WorkspaceProvider(ctx)
}

func (h *hostCallbacks) SessionInfo(ctx context.Context, pluginID, threadID string) (*plugin.SessionSnapshot, error) {
	pl, err := h.lookupPlugin(ctx, pluginID)
	if err != nil {
		return nil, err
	}
	if !hasPermission(pl, plugin.PermSessionRead) {
		return nil, fmt.Errorf("%w: plugin %q lacks %s", plugin.ErrPermissionDenied, pluginID, plugin.PermSessionRead)
	}
	if h.mgr.cfg.SessionProvider == nil {
		return &plugin.SessionSnapshot{}, nil
	}
	return h.mgr.cfg.SessionProvider(ctx, strings.TrimSpace(threadID))
}

func (h *hostCallbacks) ListLiveSessions(ctx context.Context, pluginID string) (*plugin.LiveSessionsSnapshot, error) {
	pl, err := h.lookupPlugin(ctx, pluginID)
	if err != nil {
		return nil, err
	}
	if !hasPermission(pl, plugin.PermSessionRead) {
		return nil, fmt.Errorf("%w: plugin %q lacks %s", plugin.ErrPermissionDenied, pluginID, plugin.PermSessionRead)
	}
	if h.mgr.cfg.LiveSessionsProvider == nil {
		return &plugin.LiveSessionsSnapshot{}, nil
	}
	return h.mgr.cfg.LiveSessionsProvider(ctx)
}

func (h *hostCallbacks) RemoteBridgeEndpoint(ctx context.Context, pluginID string) (*plugin.RemoteBridgeEndpoint, error) {
	pl, err := h.lookupPlugin(ctx, pluginID)
	if err != nil {
		return nil, err
	}
	if !hasPermission(pl, plugin.PermRemoteBridge) {
		return nil, fmt.Errorf("%w: plugin %q lacks %s", plugin.ErrPermissionDenied, pluginID, plugin.PermRemoteBridge)
	}
	if h.mgr.cfg.RemoteBridgeProvider == nil {
		return nil, fmt.Errorf("%w: host remote bridge unavailable", plugin.ErrNotFound)
	}
	return h.mgr.cfg.RemoteBridgeProvider(ctx)
}

func (h *hostCallbacks) TaskDispatch(ctx context.Context, pluginID string, req plugin.TaskDispatchRequest) (*plugin.TaskDispatchResult, error) {
	pl, err := h.lookupPlugin(ctx, pluginID)
	if err != nil {
		return nil, err
	}
	if !hasPermission(pl, plugin.PermCronTask) {
		return nil, fmt.Errorf("%w: plugin %q lacks %s", plugin.ErrPermissionDenied, pluginID, plugin.PermCronTask)
	}
	if strings.TrimSpace(req.Prompt) == "" {
		return nil, fmt.Errorf("%w: prompt is required", plugin.ErrInvalidInput)
	}
	if h.mgr.cfg.TaskDispatcher == nil {
		return nil, fmt.Errorf("%w: host task dispatcher unavailable", plugin.ErrNotFound)
	}
	return h.mgr.cfg.TaskDispatcher(ctx, req)
}

// ReadWorkspaceFile reads a relative file path strictly confined within a registered
// workspace repo/worktree root, resolving all symlinks to defeat traversal escapes.
func (h *hostCallbacks) ReadWorkspaceFile(ctx context.Context, pluginID, repoOrWorktreeRoot, relPath string, maxBytes int64) ([]byte, error) {
	pl, err := h.lookupPlugin(ctx, pluginID)
	if err != nil {
		return nil, err
	}
	if !hasPermission(pl, plugin.PermWorkspaceRead) {
		return nil, fmt.Errorf("%w: plugin %q lacks %s", plugin.ErrPermissionDenied, pluginID, plugin.PermWorkspaceRead)
	}
	if strings.TrimSpace(repoOrWorktreeRoot) == "" || strings.TrimSpace(relPath) == "" {
		return nil, fmt.Errorf("%w: root and relPath are required", plugin.ErrInvalidInput)
	}
	if filepath.IsAbs(relPath) {
		return nil, fmt.Errorf("%w: relPath must be relative", plugin.ErrPermissionDenied)
	}

	allowedRoots, err := h.allowedWorkspaceRoots(ctx)
	if err != nil {
		return nil, err
	}
	resolvedRoot, err := resolveCanonicalDir(repoOrWorktreeRoot)
	if err != nil {
		return nil, fmt.Errorf("%w: invalid workspace root", plugin.ErrPermissionDenied)
	}
	rootAllowed := false
	for _, allowed := range allowedRoots {
		if pathWithinDir(allowed, resolvedRoot) {
			rootAllowed = true
			break
		}
	}
	if !rootAllowed {
		return nil, fmt.Errorf("%w: root %q is not a registered workspace directory", plugin.ErrPermissionDenied, repoOrWorktreeRoot)
	}

	candidate := filepath.Join(resolvedRoot, filepath.FromSlash(relPath))
	if !pathWithinDir(resolvedRoot, candidate) {
		return nil, fmt.Errorf("%w: path escapes workspace root", plugin.ErrPermissionDenied)
	}
	evalTarget, err := filepath.EvalSymlinks(candidate)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, plugin.ErrNotFound
		}
		return nil, err
	}
	if !pathWithinDir(resolvedRoot, evalTarget) {
		return nil, fmt.Errorf("%w: symlink escapes workspace root", plugin.ErrPermissionDenied)
	}
	st, err := os.Stat(evalTarget)
	if err != nil {
		return nil, err
	}
	if st.IsDir() {
		return nil, fmt.Errorf("%w: target is a directory", plugin.ErrInvalidInput)
	}

	limit := maxBytes
	if limit <= 0 {
		limit = defaultMaxWorkspaceReadBytes
	}
	if limit > hardMaxWorkspaceReadBytes {
		limit = hardMaxWorkspaceReadBytes
	}
	f, err := os.Open(evalTarget)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(io.LimitReader(f, limit))
}

const maxWorkspaceDirEntries = 400

// ListWorkspaceDir lists immediate children of a directory strictly confined
// within a registered workspace repo/worktree root, resolving symlinks to defeat traversal escapes.
func (h *hostCallbacks) ListWorkspaceDir(ctx context.Context, pluginID, repoOrWorktreeRoot, relDir string) ([]plugin.WorkspaceDirEntry, error) {
	pl, err := h.lookupPlugin(ctx, pluginID)
	if err != nil {
		return nil, err
	}
	if !hasPermission(pl, plugin.PermWorkspaceRead) {
		return nil, fmt.Errorf("%w: plugin %q lacks %s", plugin.ErrPermissionDenied, pluginID, plugin.PermWorkspaceRead)
	}
	if strings.TrimSpace(repoOrWorktreeRoot) == "" {
		return nil, fmt.Errorf("%w: root is required", plugin.ErrInvalidInput)
	}
	relDir = strings.TrimSpace(relDir)
	if relDir == "." || relDir == "/" {
		relDir = ""
	}
	if relDir != "" && filepath.IsAbs(relDir) {
		return nil, fmt.Errorf("%w: relDir must be relative", plugin.ErrPermissionDenied)
	}

	allowedRoots, err := h.allowedWorkspaceRoots(ctx)
	if err != nil {
		return nil, err
	}
	resolvedRoot, err := resolveCanonicalDir(repoOrWorktreeRoot)
	if err != nil {
		return nil, fmt.Errorf("%w: invalid workspace root", plugin.ErrPermissionDenied)
	}
	rootAllowed := false
	for _, allowed := range allowedRoots {
		if pathWithinDir(allowed, resolvedRoot) {
			rootAllowed = true
			break
		}
	}
	if !rootAllowed {
		return nil, fmt.Errorf("%w: root %q is not a registered workspace directory", plugin.ErrPermissionDenied, repoOrWorktreeRoot)
	}

	target := resolvedRoot
	if relDir != "" {
		target = filepath.Join(resolvedRoot, filepath.FromSlash(relDir))
		if !pathWithinDir(resolvedRoot, target) {
			return nil, fmt.Errorf("%w: path escapes workspace root", plugin.ErrPermissionDenied)
		}
	}
	evalTarget, err := filepath.EvalSymlinks(target)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, plugin.ErrNotFound
		}
		return nil, err
	}
	if !pathWithinDir(resolvedRoot, evalTarget) {
		return nil, fmt.Errorf("%w: symlink escapes workspace root", plugin.ErrPermissionDenied)
	}
	entries, err := os.ReadDir(evalTarget)
	if err != nil {
		return nil, err
	}
	sort.Slice(entries, func(i, j int) bool {
		di, dj := entries[i].IsDir(), entries[j].IsDir()
		if di != dj {
			return di
		}
		return strings.ToLower(entries[i].Name()) < strings.ToLower(entries[j].Name())
	})
	out := make([]plugin.WorkspaceDirEntry, 0, min(len(entries), maxWorkspaceDirEntries))
	cleanRelDir := filepath.ToSlash(filepath.Clean(relDir))
	if cleanRelDir == "." {
		cleanRelDir = ""
	}
	for _, de := range entries {
		if len(out) >= maxWorkspaceDirEntries {
			break
		}
		name := de.Name()
		switch name {
		case ".git", "node_modules", ".cache", ".DS_Store", "__pycache__":
			continue
		}
		rel := name
		if cleanRelDir != "" {
			rel = cleanRelDir + "/" + name
		}
		var size int64
		if !de.IsDir() {
			if info, infoErr := de.Info(); infoErr == nil {
				size = info.Size()
			}
		}
		out = append(out, plugin.WorkspaceDirEntry{
			Name:    name,
			RelPath: rel,
			IsDir:   de.IsDir(),
			Size:    size,
		})
	}
	return out, nil
}

func (h *hostCallbacks) allowedWorkspaceRoots(ctx context.Context) ([]string, error) {
	if h.mgr.cfg.WorkspaceProvider == nil {
		return nil, fmt.Errorf("%w: workspace provider not configured", plugin.ErrPermissionDenied)
	}
	snap, err := h.mgr.cfg.WorkspaceProvider(ctx)
	if err != nil {
		return nil, err
	}
	if snap == nil || (len(snap.Repos) == 0 && strings.TrimSpace(snap.ActiveWorktreePath) == "") {
		return nil, fmt.Errorf("%w: no registered workspaces", plugin.ErrPermissionDenied)
	}
	roots := make([]string, 0, len(snap.Repos)+1)
	if wt := strings.TrimSpace(snap.ActiveWorktreePath); wt != "" {
		if canonical, err := resolveCanonicalDir(wt); err == nil {
			roots = append(roots, canonical)
		}
	}
	for _, r := range snap.Repos {
		if canonical, err := resolveCanonicalDir(r.Path); err == nil {
			roots = append(roots, canonical)
		}
	}
	return roots, nil
}

func resolveCanonicalDir(dir string) (string, error) {
	abs, err := filepath.Abs(strings.TrimSpace(dir))
	if err != nil {
		return "", err
	}
	eval, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return "", err
	}
	return filepath.Clean(eval), nil
}

func pathWithinDir(root, candidate string) bool {
	rel, err := filepath.Rel(root, candidate)
	if err != nil {
		return false
	}
	if rel == "." {
		return true
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}
