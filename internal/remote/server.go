package remote

import (
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"mycode/internal/core"
	"mycode/internal/git"
)

// Server exposes MyCode's workspace backend over authenticated REST and SSE endpoints.
type Server struct {
	engine        WorkspaceBackend
	auth          *AuthStore
	handler       http.Handler
	pairMu        sync.Mutex
	pairTries     map[string][]time.Time
	workflowLists workflowListCache
	submissions   core.Submissions
	push          *headlessPush
}

// NewServer constructs an HTTP handler wiring /api/v1/* to backend and auth.
func NewServer(engine WorkspaceBackend, auth *AuthStore) *Server {
	s := &Server{
		engine:    engine,
		auth:      auth,
		pairTries: make(map[string][]time.Time),
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/health", s.handleHealth)
	mux.HandleFunc("POST /api/v1/pair", s.handlePair)

	mux.HandleFunc("GET /api/v1/capabilities", s.requireAuth(s.handleCapabilities))
	mux.HandleFunc("GET /api/v1/repos/{id}/memory", s.requireAuth(s.handleMemory))
	mux.HandleFunc("PUT /api/v1/repos/{id}/memory", s.requireAuth(s.handleMemory))
	mux.HandleFunc("POST /api/v1/search", s.requireAuth(s.handleSearch))
	mux.HandleFunc("GET /api/v1/diagnostics", s.requireAuth(s.handleDiagnostics))
	mux.HandleFunc("GET /api/v1/snapshot", s.requireAuth(s.handleSnapshot))
	mux.HandleFunc("GET /api/v1/submissions/{action}/{request}", s.requireAuth(s.handleSubmissionStatus))
	mux.HandleFunc("GET /api/v1/models", s.requireAuth(s.handleModels))
	mux.HandleFunc("GET /api/v1/quotas", s.requireAuth(s.handleGetQuotas))
	mux.HandleFunc("GET /api/v1/events", s.requireAuth(s.handleEventsSSE))
	mux.HandleFunc("GET /api/v1/desktop/subscribe", s.requireAuth(s.handleDesktopSubscribe))
	mux.HandleFunc("POST /api/v1/desktop/rpc", s.requireAuth(s.handleDesktopRPC))
	mux.HandleFunc("GET /api/v1/fs/list", s.requireAuth(s.handleListDir))
	mux.HandleFunc("GET /api/v1/fs/file", s.requireAuth(s.handleDownloadWorkspaceFile))
	mux.HandleFunc("POST /api/v1/repos", s.requireAuth(s.handleRegisterRepo))
	mux.HandleFunc("POST /api/v1/threads", s.requireAuth(s.handleCreateThread))
	mux.HandleFunc("GET /api/v1/threads/{id}", s.requireAuth(s.handleGetThread))
	mux.HandleFunc("POST /api/v1/threads/{id}/insights", s.requireAuth(s.handleSessionInsights))
	mux.HandleFunc("POST /api/v1/threads/{id}/rules", s.requireAuth(s.handleProjectRules))
	mux.HandleFunc("GET /api/v1/threads/{id}/rules", s.requireAuth(s.handleProjectRules))
	mux.HandleFunc("GET /api/v1/threads/{id}/reviews", s.requireAuth(s.handleTurnReviews))
	mux.HandleFunc("POST /api/v1/threads/{id}/reviews", s.requireAuth(s.handleTurnReviews))
	mux.HandleFunc("GET /api/v1/threads/{id}/task", s.requireAuth(s.handleGetThreadTask))
	mux.HandleFunc("PATCH /api/v1/threads/{id}", s.requireAuth(s.handleUpdateThread))
	mux.HandleFunc("PUT /api/v1/threads/{id}/unread", s.requireAuth(s.handleUpdateThread))
	mux.HandleFunc("DELETE /api/v1/threads/{id}", s.requireAuth(s.handleDeleteThread))
	mux.HandleFunc("GET /api/v1/threads/{id}/messages/{message}/images/{image}", s.requireAuth(s.handleMessageImage))
	mux.HandleFunc("GET /api/v1/threads/{id}/messages/{message}/visualizations/{visualization}", s.requireAuth(s.handleVisualization))
	mux.HandleFunc("GET /api/v1/threads/{id}/messages/{message}/files/{file}", s.requireAuth(s.handleMessageFile))
	mux.HandleFunc("GET /api/v1/threads/{id}/diff", s.requireAuth(s.handleGetThreadDiff))
	mux.HandleFunc("POST /api/v1/threads/{id}/messages", s.requireAuth(s.handleSendMessage))
	mux.HandleFunc("POST /api/v1/threads/{id}/messages/attachments", s.requireAuth(s.handleSendAttachmentMessage))
	mux.HandleFunc("POST /api/v1/threads/{id}/handoff/preview", s.requireAuth(s.handlePreviewHandoff))
	mux.HandleFunc("POST /api/v1/threads/{id}/handoff", s.requireAuth(s.handleCreateHandoff))
	mux.HandleFunc("POST /api/v1/threads/{id}/queue/{message}/{action}", s.requireAuth(s.handleQueueAction))
	mux.HandleFunc("POST /api/v1/threads/{id}/cancel", s.requireAuth(s.handleCancelThread))
	mux.HandleFunc("POST /api/v1/threads/{id}/git/commit", s.requireAuth(s.handleCommitAndPush))
	mux.HandleFunc("POST /api/v1/threads/{id}/git/pr", s.requireAuth(s.handleCreatePR))
	mux.HandleFunc("POST /api/v1/threads/{id}/questions/{question}", s.requireAuth(s.handleAnswerQuestion))
	mux.HandleFunc("POST /api/v1/approvals/{id}", s.requireAuth(s.handleResolveApproval))
	mux.HandleFunc("POST /api/v1/devices/push-tokens", s.requireAuth(s.handleRegisterPushTokens))
	mux.HandleFunc("GET /api/v1/devices", s.requireAuth(s.handleListDevices))
	mux.HandleFunc("DELETE /api/v1/devices/{id}", s.requireAuth(s.handleRevokeDevice))
	mux.HandleFunc("POST /api/v1/workflows", s.requireAuth(s.handleWorkflows))
	mux.HandleFunc("GET /api/v1/workflows", s.requireAuth(s.handleWorkflows))
	mux.HandleFunc("GET /api/v1/workflows/{id}", s.requireAuth(s.handleWorkflows))
	mux.HandleFunc("POST /api/v1/workflows/{id}/cancel", s.requireAuth(s.handleWorkflows))
	mux.HandleFunc("POST /api/v1/workflows/{id}/pause", s.requireAuth(s.handleWorkflows))
	mux.HandleFunc("POST /api/v1/workflows/{id}/resume", s.requireAuth(s.handleWorkflows))
	s.registerPluginRoutes(mux)
	mux.HandleFunc("/api/v1/devices/mypush/", s.handleMobilePush)

	s.handler = gzipJSONMiddleware(mux)
	return s
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.handler.ServeHTTP(w, r)
}

type authedHandler func(w http.ResponseWriter, r *http.Request, dev PairedDevice)

func (s *Server) requireAuth(next authedHandler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		token := extractBearerToken(r)
		dev, err := s.auth.Authenticate(token)
		if err != nil {
			writeJSONError(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		next(w, r, dev)
	}
}

func extractBearerToken(r *http.Request) string {
	hdr := strings.TrimSpace(r.Header.Get("Authorization"))
	if strings.HasPrefix(strings.ToLower(hdr), "bearer ") {
		return strings.TrimSpace(hdr[7:])
	}
	// Allow EventSource clients that cannot set custom headers to pass token in query,
	// restricted strictly to SSE endpoints so bearer tokens never leak via query logs elsewhere.
	if r.URL != nil && (r.URL.Path == "/api/v1/events" || r.URL.Path == "/api/v1/desktop/subscribe") {
		if q := strings.TrimSpace(r.URL.Query().Get("token")); q != "" {
			return q
		}
	}
	return ""
}

func (s *Server) allowPairAttempt(remoteAddr string) bool {
	host := remoteAddr
	if h, _, err := net.SplitHostPort(remoteAddr); err == nil && h != "" {
		host = h
	}
	if host == "" {
		host = "unknown"
	}
	now := time.Now()
	cutoff := now.Add(-time.Minute)

	s.pairMu.Lock()
	defer s.pairMu.Unlock()
	if s.pairTries == nil {
		s.pairTries = make(map[string][]time.Time)
	}
	if len(s.pairTries) > 1024 {
		for k, times := range s.pairTries {
			if len(times) == 0 || times[len(times)-1].Before(cutoff) {
				delete(s.pairTries, k)
			}
		}
	}
	recent := s.pairTries[host][:0]
	for _, ts := range s.pairTries[host] {
		if ts.After(cutoff) {
			recent = append(recent, ts)
		}
	}
	const maxAttemptsPerMinute = 10
	if len(recent) >= maxAttemptsPerMinute {
		s.pairTries[host] = recent
		return false
	}
	s.pairTries[host] = append(recent, now)
	return true
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	snap := s.engine.Snapshot()
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":             true,
		"host_id":        snap.Host.ID,
		"host_name":      snap.Host.Name,
		"tailscale_host": snap.Host.TailscaleHost,
		"version":        snap.Host.Version,
		"os":             snap.Host.OS,
		"event_seq":      snap.EventSeq,
		"time":           time.Now().UTC(),
	})
}

func (s *Server) handlePair(w http.ResponseWriter, r *http.Request) {
	if !s.allowPairAttempt(r.RemoteAddr) {
		writeJSONError(w, http.StatusTooManyRequests, "too many pairing attempts; try again later")
		return
	}
	var body struct {
		Code       string `json:"code"`
		DeviceName string `json:"device_name"`
		ClientID   string `json:"client_id"`
	}
	if err := decodeJSON(w, r, &body); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid json")
		return
	}
	dev, token, err := s.auth.ExchangePairingCodeForClient(body.Code, body.DeviceName, body.ClientID)
	if err == ErrInvalidPairCode {
		writeJSONError(w, http.StatusUnauthorized, err.Error())
		return
	}
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "could not save pairing")
		return
	}
	snap := s.engine.Snapshot()
	writeJSON(w, http.StatusOK, map[string]any{
		"device_id":   dev.ID,
		"device_name": dev.Name,
		"token":       token,
		"host":        snap.Host,
	})
}

func (s *Server) handleSnapshot(w http.ResponseWriter, r *http.Request, dev PairedDevice) {
	if r.URL.Query().Get("refresh") == "1" {
		s.engine.RefreshAllThreadDiffs(r.Context())
	}
	snap := s.engine.Snapshot()
	snap.SubmissionIDs = true
	snap.SubmissionScope = core.SubmissionScope(r.Context(), s.engine, dev.ID)
	writeJSON(w, http.StatusOK, snap)
}

func (s *Server) handleModels(w http.ResponseWriter, r *http.Request, _ PairedDevice) {
	backend, ok := s.engine.(core.ModelBackend)
	if !ok {
		writeJSONError(w, http.StatusNotImplemented, "model discovery unsupported")
		return
	}
	values := r.URL.Query()
	q := core.ModelQuery{
		Provider: strings.TrimSpace(values.Get("provider")),
		ThreadID: strings.TrimSpace(values.Get("thread_id")),
		RepoID:   strings.TrimSpace(values.Get("repo_id")),
	}
	if q.Provider == "" || (q.ThreadID != "" && q.RepoID != "") {
		writeJSONError(w, http.StatusBadRequest, "expected provider and at most one workspace scope")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
	defer cancel()
	models, err := backend.Models(ctx, q)
	switch {
	case errors.Is(err, core.ErrThreadNotFound), errors.Is(err, core.ErrRepoNotFound):
		writeJSONError(w, http.StatusNotFound, "model workspace not found")
	case err != nil:
		writeJSONError(w, http.StatusServiceUnavailable, "model catalog unavailable")
	default:
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, http.StatusOK, models)
	}
}

func (s *Server) handleGetQuotas(w http.ResponseWriter, r *http.Request, _ PairedDevice) {
	refresh := r.URL.Query().Get("refresh") == "1" || strings.EqualFold(r.URL.Query().Get("refresh"), "true")
	if qb, ok := s.engine.(quotaBackend); ok {
		snap := qb.AccountQuotas(r.Context(), refresh)
		if snap.Providers == nil {
			snap.Providers = []core.AccountQuotaProvider{}
		}
		writeJSON(w, http.StatusOK, snap)
		return
	}
	writeJSON(w, http.StatusOK, core.AccountQuotasSnapshot{
		Providers: []core.AccountQuotaProvider{},
	})
}

func (s *Server) handleListDir(w http.ResponseWriter, r *http.Request, _ PairedDevice) {
	dirPath := r.URL.Query().Get("path")
	includeFiles := r.URL.Query().Get("include_files") == "1" || strings.EqualFold(r.URL.Query().Get("include_files"), "true")
	var (
		listing core.DirListing
		err     error
	)
	if includeFiles {
		if lb, ok := s.engine.(listEntriesBackend); ok {
			listing, err = lb.ListDirectoryEntries(dirPath, true)
		} else {
			listing, err = core.ListDirectoryWithOptions(dirPath, true)
		}
	} else {
		listing, err = s.engine.ListDirectory(dirPath)
	}
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, listing)
}

func (s *Server) handleRegisterRepo(w http.ResponseWriter, r *http.Request, _ PairedDevice) {
	var body struct {
		Path string `json:"path"`
	}
	if err := decodeJSON(w, r, &body); err != nil || strings.TrimSpace(body.Path) == "" {
		writeJSONError(w, http.StatusBadRequest, "path is required")
		return
	}
	repo, err := s.engine.RegisterRepo(r.Context(), body.Path)
	if err != nil {
		writeWorkspaceError(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusCreated, repo)
}

func (s *Server) handleCreateThread(w http.ResponseWriter, r *http.Request, dev PairedDevice) {
	var in core.CreateThreadInput
	if err := decodeJSON(w, r, &in); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid json")
		return
	}
	th, err := s.submissions.Create(r.Context(), s.engine, dev.ID, in)
	if err != nil {
		status := http.StatusInternalServerError
		if errors.Is(err, core.ErrRepoNotFound) {
			status = http.StatusNotFound
		} else if errors.Is(err, core.ErrInvalidWorkspaceMode) {
			status = http.StatusBadRequest
		}
		writeWorkspaceError(w, status, err)
		return
	}
	writeJSON(w, http.StatusCreated, th)
}

func (s *Server) handlePreviewHandoff(w http.ResponseWriter, r *http.Request, _ PairedDevice) {
	backend, ok := s.engine.(handoffBackend)
	if !ok {
		writeJSONError(w, http.StatusNotImplemented, "handoff is not supported by this host")
		return
	}
	var in core.HandoffPreviewInput
	if r.Body != nil && r.ContentLength != 0 {
		if err := decodeJSON(w, r, &in); err != nil && !errors.Is(err, io.EOF) {
			writeJSONError(w, http.StatusBadRequest, "invalid json")
			return
		}
	}
	preview, err := backend.PreviewHandoff(r.Context(), r.PathValue("id"), in)
	if err != nil {
		status := http.StatusInternalServerError
		if errors.Is(err, core.ErrThreadNotFound) {
			status = http.StatusNotFound
		}
		writeWorkspaceError(w, status, err)
		return
	}
	writeJSON(w, http.StatusOK, preview)
}

func (s *Server) handleCreateHandoff(w http.ResponseWriter, r *http.Request, dev PairedDevice) {
	_, ok := s.engine.(handoffBackend)
	if !ok {
		writeJSONError(w, http.StatusNotImplemented, "handoff is not supported by this host")
		return
	}
	var in core.HandoffInput
	if err := decodeJSON(w, r, &in); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid json")
		return
	}
	th, err := s.submissions.Handoff(r.Context(), s.engine, dev.ID, r.PathValue("id"), in)
	if err != nil {
		status := http.StatusInternalServerError
		if errors.Is(err, core.ErrThreadNotFound) {
			status = http.StatusNotFound
		}
		writeWorkspaceError(w, status, err)
		return
	}
	s.writeThreadDetail(w, http.StatusCreated, th, nil)
}

func (s *Server) handleGetThread(w http.ResponseWriter, r *http.Request, _ PairedDevice) {
	id := r.PathValue("id")
	query := r.URL.Query()
	tail, parseErr := strconv.Atoi(strings.TrimSpace(query.Get("tail")))
	if parseErr != nil || tail < 0 {
		tail = 0
	}
	tail = min(tail, maxThreadTail)
	before := strings.TrimSpace(query.Get("before"))
	var th core.Thread
	var err error
	if h, ok := s.engine.(sessionReader); ok {
		th, err = h.Sessions().Detail(r.Context(), id, tail, before, query.Get("include_diff_lines") == "0")
	} else if paged, ok := s.engine.(core.ThreadPageBackend); ok {
		th, err = paged.ThreadPage(r.Context(), id, tail, before)
	} else {
		th, err = s.engine.ThreadByID(id)
		if err == nil {
			err = th.SelectPage(r.Context(), "", tail, before)
		}
	}
	if err != nil {
		status := http.StatusNotFound
		if !errors.Is(err, core.ErrThreadNotFound) {
			status = http.StatusInternalServerError
		}
		writeWorkspaceError(w, status, err)
		return
	}
	if query.Get("include_diff_lines") == "0" {
		stripThreadDiffLines(&th)
	}
	var prompt *core.NextPrompt
	if query.Get("include_next_prompt") == "1" && before == "" && th.NextPrompt != nil &&
		th.Status == "ready" && len(th.QueuedMessages) == 0 && len(th.Messages) > 0 {
		last := th.Messages[len(th.Messages)-1]
		if last.Role == "assistant" && last.ID == th.NextPrompt.MessageID && !last.IsStreaming && last.Outcome == "" && len(last.Questions) == 0 {
			prompt = th.NextPrompt
		}
	}
	s.writeThreadDetail(w, http.StatusOK, th, prompt)
}

func stripThreadDiffLines(th *core.Thread) {
	for i := range th.Diffs {
		if len(th.Diffs[i].Lines) > 0 {
			if th.Diffs[i].TotalLines < len(th.Diffs[i].Lines) {
				th.Diffs[i].TotalLines = len(th.Diffs[i].Lines)
			}
			th.Diffs[i].Lines = nil
			th.Diffs[i].Truncated = true
		}
	}
}

func (s *Server) writeThreadDetail(w http.ResponseWriter, status int, th core.Thread, prompt *core.NextPrompt) {
	repoPaths := sync.OnceValue(s.registeredRepoPaths)
	for i := range th.Messages {
		message := &th.Messages[i]
		addVisualizationAssets(th, message)
		for _, image := range messageImages(th, *message) {
			message.Images = append(message.Images, image.MessageImage)
		}
		if !strings.Contains(message.Text, "[") && !strings.Contains(strings.ToLower(message.Text), "file://") {
			continue
		}
		for _, file := range messageFiles(th, *message, repoPaths()) {
			message.Files = append(message.Files, file.MessageFile)
		}
	}
	writeJSON(w, status, struct {
		core.Thread
		Prompt *core.NextPrompt `json:"next_prompt,omitempty"`
	}{th, prompt})
}

func (s *Server) handleUpdateThread(w http.ResponseWriter, r *http.Request, _ PairedDevice) {
	id := r.PathValue("id")
	var in core.UpdateThreadInput
	if err := decodeJSON(w, r, &in); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid json")
		return
	}
	query := r.URL.Query()
	if query.Get("include_messages") == "0" || query.Get("metadata_only") == "1" {
		in.MetadataOnly = true
	}
	if r.Method == http.MethodPut && in.Unread == nil {
		writeJSONError(w, http.StatusBadRequest, "missing unread")
		return
	}
	th, err := s.engine.UpdateThread(r.Context(), id, in)
	if err != nil {
		status := http.StatusInternalServerError
		if errors.Is(err, core.ErrThreadNotFound) {
			status = http.StatusNotFound
		} else if errors.Is(err, core.ErrDesktopRunPending) {
			status = http.StatusConflict
		}
		writeWorkspaceError(w, status, err)
		return
	}
	if in.MetadataOnly {
		th.Messages = nil
		stripThreadDiffLines(&th)
	} else if query.Get("include_diff_lines") == "0" {
		stripThreadDiffLines(&th)
	}
	s.writeThreadDetail(w, http.StatusOK, th, nil)
}

func (s *Server) handleDeleteThread(w http.ResponseWriter, r *http.Request, _ PairedDevice) {
	id := r.PathValue("id")
	query := r.URL.Query()
	removeWT := query.Get("remove_worktree") == "1"
	discardIgnored := removeWT && query.Get("discard_ignored") == "1"
	if err := s.engine.DeleteThread(r.Context(), id, removeWT, discardIgnored); err != nil {
		var ignored *git.WorktreeIgnoredError
		if errors.As(err, &ignored) {
			writeJSON(w, http.StatusConflict, map[string]any{"error": err.Error(), "code": "worktree_ignored_files", "ignored_paths": ignored.Count})
			return
		}
		status := http.StatusInternalServerError
		switch {
		case errors.Is(err, core.ErrThreadNotFound):
			status = http.StatusNotFound
		case errors.Is(err, core.ErrDesktopRunPending), errors.Is(err, core.ErrWorktreeBusy), errors.Is(err, git.ErrWorktreeDirty), errors.Is(err, git.ErrDetachedWorktree):
			status = http.StatusConflict
		}
		writeWorkspaceError(w, status, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleGetThreadDiff(w http.ResponseWriter, r *http.Request, _ PairedDevice) {
	id := r.PathValue("id")
	file := strings.TrimSpace(r.URL.Query().Get("file"))
	if file == "" {
		diffs, err := s.engine.RefreshThreadDiffs(r.Context(), id)
		if err != nil {
			status := http.StatusInternalServerError
			if errors.Is(err, core.ErrThreadNotFound) {
				status = http.StatusNotFound
			}
			writeWorkspaceError(w, status, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"files": diffs})
		return
	}
	rawOffset := strings.TrimSpace(r.URL.Query().Get("offset"))
	rawLimit := strings.TrimSpace(r.URL.Query().Get("limit"))
	hasPaging := rawOffset != "" || rawLimit != ""
	var (
		df  core.DiffFile
		err error
	)
	if hasPaging {
		offset := 0
		if rawOffset != "" {
			if v, parseErr := strconv.Atoi(rawOffset); parseErr == nil && v >= 0 {
				offset = v
			}
		}
		limit := core.MaxDiffPageLines
		if rawLimit != "" {
			if v, parseErr := strconv.Atoi(rawLimit); parseErr == nil && v > 0 {
				limit = v
			}
		}
		if limit > core.MaxDiffPageLines {
			limit = core.MaxDiffPageLines
		}
		if pb, ok := s.engine.(pagedDiffBackend); ok {
			df, err = pb.ThreadFileDiffPage(r.Context(), id, file, offset, limit)
		} else {
			df, err = s.engine.ThreadFileDiff(r.Context(), id, file)
			if err == nil {
				df = core.SliceDiffFile(df, offset, limit)
			}
		}
	} else {
		df, err = s.engine.ThreadFileDiff(r.Context(), id, file)
	}
	if err != nil {
		status := http.StatusNotFound
		if errors.Is(err, core.ErrInvalidFilePath) {
			status = http.StatusBadRequest
		}
		writeWorkspaceError(w, status, err)
		return
	}
	writeJSON(w, http.StatusOK, df)
}

func (s *Server) handleSendMessage(w http.ResponseWriter, r *http.Request, dev PairedDevice) {
	id := r.PathValue("id")
	var in core.SendMessageInput
	if err := decodeJSON(w, r, &in); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid json")
		return
	}
	if len(in.Attachments) != 0 {
		writeJSONError(w, http.StatusBadRequest, "use the attachment message endpoint")
		return
	}
	s.sendMessage(w, r, dev.ID, id, in)
}

func (s *Server) handleSendAttachmentMessage(w http.ResponseWriter, r *http.Request, dev PairedDevice) {
	defer r.Body.Close()
	// Allow base64 overhead and room for JSON metadata while bounding allocation.
	body := http.MaxBytesReader(w, r.Body, 15<<20)
	var in core.SendMessageInput
	decoder := json.NewDecoder(body)
	if err := decoder.Decode(&in); err != nil || len(in.Attachments) == 0 {
		writeJSONError(w, http.StatusBadRequest, "invalid attachment message")
		return
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		writeJSONError(w, http.StatusBadRequest, "invalid attachment message")
		return
	}
	s.sendMessage(w, r, dev.ID, r.PathValue("id"), in)
}

func (s *Server) sendMessage(w http.ResponseWriter, r *http.Request, device, id string, in core.SendMessageInput) {
	msg, err := s.submissions.Send(r.Context(), s.engine, device, id, in)
	// Once the turn exists, a runner startup error belongs in the transcript. Retrying would duplicate the turn.
	if err != nil {
		status := http.StatusBadRequest
		switch {
		case errors.Is(err, core.ErrThreadNotFound):
			status = http.StatusNotFound
		case errors.Is(err, core.ErrQuestionPending), errors.Is(err, core.ErrInvalidRetry), errors.Is(err, core.ErrDesktopRunPending):
			status = http.StatusConflict
		}
		writeWorkspaceError(w, status, err)
		return
	}
	writeJSON(w, http.StatusAccepted, msg)
}

func (s *Server) handleQueueAction(w http.ResponseWriter, r *http.Request, _ PairedDevice) {
	action := r.PathValue("action")
	switch action {
	case "promote", "send", "remove":
	default:
		writeJSONError(w, http.StatusBadRequest, "unknown queue action")
		return
	}

	backend, ok := s.engine.(queueBackend)
	if !ok {
		writeJSONError(w, http.StatusNotImplemented, "this host does not support queue actions")
		return
	}
	found, err := backend.UpdateQueue(r.Context(), r.PathValue("id"), r.PathValue("message"), action)
	switch {
	case err != nil:
		writeWorkspaceError(w, http.StatusConflict, err)
	case !found:
		writeJSONError(w, http.StatusNotFound, "queued message no longer exists")
	default:
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	}
}

func (s *Server) handleCancelThread(w http.ResponseWriter, r *http.Request, _ PairedDevice) {
	id := r.PathValue("id")
	if err := s.engine.CancelThread(id); err != nil {
		status := http.StatusNotFound
		if errors.Is(err, core.ErrDesktopRunPending) {
			status = http.StatusConflict
		}
		writeWorkspaceError(w, status, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleAnswerQuestion(w http.ResponseWriter, r *http.Request, _ PairedDevice) {
	var in core.AnswerQuestionInput
	if err := decodeJSON(w, r, &in); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid json")
		return
	}
	err := s.engine.AnswerQuestion(r.Context(), r.PathValue("id"), r.PathValue("question"), in)
	switch {
	case err == nil:
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	case errors.Is(err, core.ErrThreadNotFound):
		writeWorkspaceError(w, http.StatusNotFound, err)
	case errors.Is(err, core.ErrQuestionAnswer):
		writeWorkspaceError(w, http.StatusBadRequest, err)
	case errors.Is(err, core.ErrQuestionClosed), errors.Is(err, core.ErrDesktopRunPending):
		writeWorkspaceError(w, http.StatusConflict, err)
	default:
		writeWorkspaceError(w, http.StatusInternalServerError, err)
	}
}

func (s *Server) handleResolveApproval(w http.ResponseWriter, r *http.Request, _ PairedDevice) {
	id := r.PathValue("id")
	var body struct {
		Decision string `json:"decision"` // "approved", "always_allowed", "denied"
	}
	if err := decodeJSON(w, r, &body); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid json")
		return
	}
	ap, err := s.engine.ResolveApproval(id, body.Decision)
	if err != nil {
		writeJSONError(w, http.StatusNotFound, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, ap)
}

func (s *Server) handleCommitAndPush(w http.ResponseWriter, r *http.Request, _ PairedDevice) {
	id := r.PathValue("id")
	var body struct {
		Message string `json:"message"`
	}
	if err := decodeJSON(w, r, &body); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid json")
		return
	}
	out, err := s.engine.CommitAndPush(r.Context(), id, body.Message)
	if err != nil {
		status := http.StatusInternalServerError
		if errors.Is(err, core.ErrThreadNotFound) {
			status = http.StatusNotFound
		} else if errors.Is(err, core.ErrDesktopRunPending) {
			status = http.StatusConflict
		}
		writeWorkspaceError(w, status, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "output": out})
}

func (s *Server) handleCreatePR(w http.ResponseWriter, r *http.Request, _ PairedDevice) {
	id := r.PathValue("id")
	var body struct {
		Title string `json:"title"`
		Body  string `json:"body"`
	}
	if err := decodeJSON(w, r, &body); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid json")
		return
	}
	pr, err := s.engine.CreatePR(r.Context(), id, body.Title, body.Body)
	if err != nil {
		status := http.StatusInternalServerError
		if errors.Is(err, core.ErrThreadNotFound) {
			status = http.StatusNotFound
		} else if errors.Is(err, core.ErrDesktopRunPending) {
			status = http.StatusConflict
		}
		writeWorkspaceError(w, status, err)
		return
	}
	writeJSON(w, http.StatusCreated, pr)
}

func (s *Server) handleRegisterPushTokens(w http.ResponseWriter, r *http.Request, dev PairedDevice) {
	var body struct {
		APNSDeviceToken       string `json:"apns_device_token"`
		WorkflowNotifications *bool  `json:"workflow_notifications"`
		LiveActivityPushToken string `json:"live_activity_push_token"`
	}
	if err := decodeJSON(w, r, &body); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid json")
		return
	}
	if err := s.auth.updatePushSettings(dev.ID, body.APNSDeviceToken, body.LiveActivityPushToken, body.WorkflowNotifications); err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleListDevices(w http.ResponseWriter, r *http.Request, _ PairedDevice) {
	writeJSON(w, http.StatusOK, map[string]any{"devices": s.auth.ListDevices()})
}

func (s *Server) handleRevokeDevice(w http.ResponseWriter, r *http.Request, _ PairedDevice) {
	id := r.PathValue("id")
	revoked, err := s.auth.revokeDevice(id)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "could not save revocation")
		return
	}
	if !revoked {
		writeJSONError(w, http.StatusNotFound, "device not found")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleEventsSSE(w http.ResponseWriter, r *http.Request, _ PairedDevice) {
	s.streamWorkspaceEvents(w, r, false)
}

func decodeJSON(w http.ResponseWriter, r *http.Request, dst any) error {
	defer r.Body.Close()
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<20))
	return dec.Decode(dst)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeJSONError(w http.ResponseWriter, status int, msg string) {
	body := map[string]string{"error": msg}
	if code := statusCodes[status]; code != "" {
		body["code"] = code
	}
	writeJSON(w, status, body)
}

var gzipWriterPool = sync.Pool{
	New: func() any {
		zw, _ := gzip.NewWriterLevel(io.Discard, gzip.BestSpeed)
		return zw
	},
}

type gzipJSONResponseWriter struct {
	http.ResponseWriter
	zw          *gzip.Writer
	wroteHeader bool
	compressing bool
}

func (g *gzipJSONResponseWriter) Unwrap() http.ResponseWriter {
	return g.ResponseWriter
}

func (g *gzipJSONResponseWriter) WriteHeader(code int) {
	if g.wroteHeader {
		return
	}
	g.wroteHeader = true
	ct := strings.ToLower(g.Header().Get("Content-Type"))
	if code != http.StatusNoContent && code != http.StatusNotModified &&
		strings.HasPrefix(ct, "application/json") &&
		g.Header().Get("Content-Disposition") == "" &&
		g.Header().Get("Content-Encoding") == "" {
		g.Header().Del("Content-Length")
		g.Header().Set("Content-Encoding", "gzip")
		g.Header().Add("Vary", "Accept-Encoding")
		zw := gzipWriterPool.Get().(*gzip.Writer)
		zw.Reset(g.ResponseWriter)
		g.zw = zw
		g.compressing = true
	}
	g.ResponseWriter.WriteHeader(code)
}

func (g *gzipJSONResponseWriter) Write(p []byte) (int, error) {
	if !g.wroteHeader {
		g.WriteHeader(http.StatusOK)
	}
	if g.compressing && g.zw != nil {
		return g.zw.Write(p)
	}
	return g.ResponseWriter.Write(p)
}

func (g *gzipJSONResponseWriter) Close() {
	if g.zw != nil {
		_ = g.zw.Close()
		g.zw.Reset(io.Discard)
		gzipWriterPool.Put(g.zw)
		g.zw = nil
	}
}

func gzipJSONMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.Contains(strings.ToLower(r.Header.Get("Accept-Encoding")), "gzip") ||
			strings.EqualFold(r.Header.Get("Upgrade"), "websocket") ||
			r.URL.Path == "/api/v1/events" ||
			r.URL.Path == "/api/v1/desktop/subscribe" {
			next.ServeHTTP(w, r)
			return
		}
		gw := &gzipJSONResponseWriter{ResponseWriter: w}
		defer gw.Close()
		next.ServeHTTP(gw, r)
	})
}

// ServeWithGracefulShutdown runs srv until ctx is canceled, then drains in-flight
// HTTP requests cleanly within 3 seconds.
func ServeWithGracefulShutdown(ctx context.Context, srv *http.Server) error {
	return serveWithGracefulShutdown(ctx, srv, srv.ListenAndServe)
}

func serveWithGracefulShutdown(ctx context.Context, srv *http.Server, serve func() error) error {
	errCh := make(chan error, 1)
	go func() {
		if err := serve(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
		close(errCh)
	}()

	select {
	case <-ctx.Done():
		shutCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutCtx)
		return nil
	case err := <-errCh:
		return err
	}
}

func (s *Server) handleSubmissionStatus(w http.ResponseWriter, r *http.Request, dev PairedDevice) {
	w.Header().Set("Cache-Control", "no-store")
	receipt, found, err := s.submissions.Lookup(r.Context(), s.engine, dev.ID, r.PathValue("action"), r.PathValue("request"))
	switch {
	case errors.Is(err, core.ErrSubmissionPending):
		writeWorkspaceError(w, http.StatusConflict, err)
	case errors.Is(err, core.ErrRequestID):
		writeWorkspaceError(w, http.StatusBadRequest, err)
	case err != nil:
		writeJSONError(w, http.StatusInternalServerError, "submission lookup unavailable")
	case !found:
		writeJSONError(w, http.StatusNotFound, "submission not found")
	default:
		writeJSON(w, http.StatusOK, receipt)
	}
}

func (s *Server) handleTurnReviews(w http.ResponseWriter, r *http.Request, _ PairedDevice) {
	var in core.ReviewCommand
	if r.Method == http.MethodPost && decodeJSON(w, r, &in) != nil {
		writeJSONError(w, 400, "invalid_review")
		return
	}
	page, err := core.ReviewTurn(r.Context(), s.engine, r.PathValue("id"), in)
	if err != nil {
		writeJSONError(w, 409, "review_changed")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, 200, page)
}

func (s *Server) handleProjectRules(w http.ResponseWriter, r *http.Request, _ PairedDevice) {
	var in core.RuleCommand
	if r.Method == http.MethodPost && decodeJSON(w, r, &in) != nil {
		writeJSONError(w, 400, "invalid_rules")
		return
	}
	page, err := core.ProjectRules(r.Context(), s.engine, r.PathValue("id"), in)
	if err != nil {
		switch {
		case errors.Is(err, core.ErrProjectAssist):
			writeJSONError(w, 502, "assist_failed")
		case errors.Is(err, core.ErrRuleConflict):
			writeJSONError(w, 409, "rules_changed")
		case errors.Is(err, core.ErrRepoNotFound), errors.Is(err, core.ErrThreadNotFound):
			writeJSONError(w, 404, "missing_project")
		default:
			writeJSONError(w, 400, "invalid_rules")
		}
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, 200, page)
}
