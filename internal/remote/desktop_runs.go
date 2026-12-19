package remote

import (
	"bufio"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/wfu/mycode/sdk/mobilepush/dispatch"
	"mycode/internal/agent"
	"mycode/internal/core"
	"mycode/internal/pluginhost"
)

const desktopProtocolHeader = "X-MyCode-Desktop-Protocol"
const desktopProtocolVersion = "1"

// DesktopEvent is one frame of a background run's replayable agent stream.
type DesktopEvent struct {
	RequestedAt        time.Time              `json:"requested_at,omitzero"`
	Agent              *agent.Event           `json:"agent,omitempty"`
	ApprovalID         string                 `json:"approval_id,omitempty"`
	Decision           agent.ApprovalDecision `json:"decision,omitempty"`
	QuestionID         string                 `json:"question_id,omitempty"`
	Answers            []agent.QuestionAnswer `json:"answers,omitempty"`
	QuestionReply      bool                   `json:"question_reply,omitempty"`
	StructuredQuestion bool                   `json:"structured_question,omitempty"`
	Steered            *DesktopSteer          `json:"steered,omitempty"`
	Baseline           *DesktopDiffBaseline   `json:"baseline,omitempty"`
	DaemonLost         bool                   `json:"daemon_lost,omitempty"`
}

type DesktopDiffBaseline = core.TurnDiffBaseline

type DesktopRunRequest struct {
	ExecutionID string `json:"execution_id,omitempty"`
	agent.RunRequest
	Baseline    *DesktopDiffBaseline `json:"baseline,omitempty"`
	Environment []string             `json:"environment,omitempty"`
}

type DesktopSteer struct {
	ExecutionID string `json:"execution_id,omitempty"`
	ID          string `json:"id"`
	Text        string `json:"text"`
}

// DesktopAction controls a run owned by the desktop's local serve process.
type DesktopAction struct {
	StopTask   string                 `json:"stop_task,omitempty"`
	ApprovalID string                 `json:"approval_id,omitempty"`
	Decision   agent.ApprovalDecision `json:"decision,omitempty"`
	QuestionID string                 `json:"question_id,omitempty"`
	Answers    []agent.QuestionAnswer `json:"answers,omitempty"`
	Answer     string                 `json:"answer,omitempty"`
	Cancel     bool                   `json:"cancel,omitempty"`
	Prompt     string                 `json:"prompt,omitempty"`
	Images     []string               `json:"images,omitempty"`
	Steer      *DesktopSteer          `json:"steer,omitempty"`
}

type desktopRuns struct {
	push            *dispatch.Background
	pushWG          sync.WaitGroup
	workflowHost    *core.Engine
	workflowClients int
	workflowMu      sync.Mutex
	root            string
	runner          agent.Runner
	plugins         *pluginhost.Manager
	mux             *http.ServeMux
	hooks           *agent.HookServer
	mu              sync.Mutex
	active          map[string]*desktopRun
	threads         map[string]string
	hookTokens      map[string]string
	hookThreads     map[string]string
	closed          bool
	lastActive      time.Time
	wg              sync.WaitGroup
}

type desktopQuestionRequest struct {
	agent.QuestionResponder
	items []agent.QuestionItem
}

type desktopRun struct {
	executionID string
	file        *os.File
	cancel      context.CancelFunc
	ready       chan struct{}

	steerMu     sync.Mutex
	mu          sync.Mutex
	steering    bool
	duringSteer []DesktopEvent
	changed     chan struct{}
	finished    bool
	writeErr    error
	handle      *agent.RunHandle
	questions   map[string]desktopQuestionRequest
	approvals   map[string]bool // true for blocking HTTP hooks, false for provider approvals
}

func newDesktopRuns(root string, runner agent.Runner) *desktopRuns {
	s := &desktopRuns{
		root:        root,
		lastActive:  time.Now(),
		runner:      runner,
		mux:         http.NewServeMux(),
		active:      make(map[string]*desktopRun),
		threads:     make(map[string]string),
		hookTokens:  make(map[string]string),
		hookThreads: make(map[string]string),
	}
	s.mux.HandleFunc("GET /health", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})
	s.mux.HandleFunc("PUT /runs/{id}", s.start)
	s.mux.HandleFunc("POST /workflow", s.desktopWorkflow)
	s.mux.HandleFunc("GET /runs/{id}/events", s.events)
	s.mux.HandleFunc("POST /runs/{id}/action", s.action)
	s.mux.HandleFunc("DELETE /runs/{id}", s.acknowledge)
	s.mux.HandleFunc("DELETE /threads/{id}", s.closeThread)
	s.mux.HandleFunc("POST /plugins/reload", s.reloadPlugins)
	return s
}

func (s *desktopRuns) reloadPlugins(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	pm := s.plugins
	s.mu.Unlock()
	if pm == nil {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if err := pm.Reload(r.Context()); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *desktopRuns) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set(desktopProtocolHeader, desktopProtocolVersion)
	s.mux.ServeHTTP(w, r)
}

func (s *desktopRuns) close() {
	s.mu.Lock()
	s.closed = true
	pm := s.plugins
	e := s.workflowHost
	s.plugins = nil
	for _, run := range s.active {
		run.cancel()
	}
	s.mu.Unlock()
	if e != nil {
		_ = e.Close()
	}
	s.wg.Wait()
	s.pushWG.Wait()
	if s.push != nil {
		s.push.Close()
	}
	if pm != nil {
		closeCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		_ = pm.Close(closeCtx)
		cancel()
	}
	if closer, ok := s.runner.(interface{ Close() }); ok {
		closer.Close()
	}
	if s.hooks != nil {
		_ = s.hooks.Close()
	}
}

func (s *desktopRuns) retireWhenIdle(ctx context.Context, stop context.CancelFunc) {
	const idleTimeout = 2 * time.Minute
	ticker := time.NewTicker(idleTimeout)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if s.push != nil && s.push.Pending() {
				continue
			}
			s.mu.Lock()
			// Keep a busy service through UI restarts and upgrades. When idle,
			// launchd can use the current app binary for the next command.
			idle := len(s.active) == 0 && s.workflowClients == 0 && (s.workflowHost == nil || !s.workflowHost.Workflows().Busy()) && time.Since(s.lastActive) >= idleTimeout
			if idle {
				s.closed = true
			}
			s.mu.Unlock()
			if idle {
				stop()
				return
			}
		}
	}
}

func (s *desktopRuns) runPath(id string) string {
	if len(id) != 32 {
		return ""
	}
	if _, err := hex.DecodeString(id); err != nil || id != strings.ToLower(id) {
		return ""
	}
	return filepath.Join(s.root, id+".jsonl")
}

func (s *desktopRuns) start(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	path := s.runPath(id)
	var req DesktopRunRequest
	if path == "" || json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<20)).Decode(&req) != nil ||
		req.ThreadID == "" || req.WorktreePath == "" && req.Prompt == "" {
		http.Error(w, "invalid agent run", http.StatusBadRequest)
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		http.Error(w, "agent service is shutting down", http.StatusServiceUnavailable)
		return
	}
	if err := os.MkdirAll(s.root, 0700); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if _, err := os.Stat(path); err == nil {
		w.WriteHeader(http.StatusAccepted)
		return
	}
	if _, busy := s.threads[req.ThreadID]; busy {
		http.Error(w, "this chat already has a running turn", http.StatusConflict)
		return
	}
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	ctx, cancel := context.WithCancel(context.Background())
	run := &desktopRun{
		executionID: req.ExecutionID, file: file, cancel: cancel, ready: make(chan struct{}), changed: make(chan struct{}),
		questions: make(map[string]desktopQuestionRequest), approvals: make(map[string]bool),
	}
	req.RunRequest.Environment = req.Environment
	if req.Baseline != nil {
		run.append(DesktopEvent{Baseline: req.Baseline})
	}
	req.HookURL = ""
	if s.hooks != nil {
		token := s.hookTokens[req.ThreadID]
		if token == "" {
			// Pooled provider processes retain their hook URL across turns.
			token = NewDesktopRunID()
			s.hookTokens[req.ThreadID] = token
			s.hookThreads[token] = req.ThreadID
		}
		req.HookURL = s.hooks.ThreadURL(token)
	}
	s.active[id] = run
	s.threads[req.ThreadID] = id
	s.wg.Go(func() { s.execute(ctx, id, req.RunRequest, run) })
	w.WriteHeader(http.StatusAccepted)
}

func (s *desktopRuns) execute(ctx context.Context, id string, req agent.RunRequest, run *desktopRun) {
	defer run.cancel()
	last := agent.Event{Kind: agent.EventDone, Outcome: agent.TurnInterrupted}
	service := core.TaskService{Runner: s.runner}
	attempt, err := service.Start(ctx, req, func(ev agent.Event) {
		if ev.Kind == agent.EventDone {
			last = ev
			return
		}
		run.mu.Lock()
		defer run.mu.Unlock()
		// A provider withdrawal carries no payload. Resolve it here while we
		// still have the live responders, before serializing the event.
		if ev.Kind == agent.EventQuestions && len(ev.Questions) == 0 {
			for id, q := range run.questions {
				if !q.Pending() {
					delete(run.questions, id)
					run.emit(DesktopEvent{QuestionID: id})
				}
			}
			return
		}
		if len(ev.Questions) > 0 {
			ev.Questions = agent.PublicQuestions(ev.Questions)
		}
		structured := ev.QuestionRequest != nil
		if structured {
			if ev.QuestionID == "" {
				ev.QuestionID = NewDesktopRunID()
			}
			run.questions[ev.QuestionID] = desktopQuestionRequest{ev.QuestionRequest, ev.Questions}
			ev.QuestionRequest = nil
		}
		if ev.Kind == agent.EventApproval && ev.ApprovalID != "" {
			run.approvals[ev.ApprovalID] = false
		}
		run.emit(DesktopEvent{Agent: &ev, StructuredQuestion: structured})
	})
	run.mu.Lock()
	if err == nil {
		run.handle = attempt.Handle
	}
	close(run.ready)
	run.mu.Unlock()
	if err == nil {
		attempt.WaitForExit()
	}

	run.steerMu.Lock()
	defer run.steerMu.Unlock()
	s.mu.Lock()
	run.mu.Lock()
	// Free the thread before the client sees completion and dispatches a follow-up.
	delete(s.threads, req.ThreadID)
	delete(s.active, id)
	s.lastActive = time.Now()
	if ctx.Err() != nil && last.Outcome == agent.TurnInterrupted {
		last.Outcome = agent.TurnCancelled
	}
	run.finished = true
	run.append(DesktopEvent{Agent: &last})
	_ = run.file.Close()
	execution := run.executionID
	run.mu.Unlock()
	s.mu.Unlock()
	s.recordTurn(req.ThreadID, execution, last)
}

// append is called with run.mu held so a decision is replayed before the
// provider events it unblocks, and readers never see a partial frame.
func (run *desktopRun) append(ev DesktopEvent) {
	if ev.Agent != nil && ev.Agent.Kind == agent.EventQuestions && len(ev.Agent.Questions) > 0 {
		ev.RequestedAt = time.Now().UTC()
	}
	if run.writeErr == nil {
		run.writeErr = json.NewEncoder(run.file).Encode(ev)
		if run.writeErr != nil {
			run.cancel()
		}
	}
	close(run.changed)
	run.changed = make(chan struct{})
}

func (run *desktopRun) emit(ev DesktopEvent) {
	if run.steering {
		run.duringSteer = append(run.duringSteer, ev)
		return
	}
	run.append(ev)
}

func (run *desktopRun) steer(action DesktopAction) bool {
	if action.Prompt == "" || action.Steer.ID == "" {
		return false
	}
	run.steerMu.Lock()
	defer run.steerMu.Unlock()
	run.mu.Lock()
	handle := run.handle
	if run.finished || !handle.CanSteer() {
		run.mu.Unlock()
		return false
	}
	// Some providers acknowledge a steer over the same stream delivering agent
	// events. Let their callbacks run, then place the user message before any
	// events produced while the provider was accepting the new prompt.
	run.steering = true
	run.mu.Unlock()
	accepted := handle.Steer(action.Prompt, action.Images)
	run.mu.Lock()
	defer run.mu.Unlock()
	run.steering = false
	if accepted {
		if action.Steer.ExecutionID != "" {
			run.executionID = action.Steer.ExecutionID
		}
		run.append(DesktopEvent{Steered: action.Steer})
	}
	for _, event := range run.duringSteer {
		run.append(event)
	}
	run.duringSteer = nil
	return accepted
}

func (s *desktopRuns) events(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	path := s.runPath(id)
	s.mu.Lock()
	run := s.active[id]
	file, err := os.Open(path)
	s.mu.Unlock()
	if err != nil {
		if path == "" || errors.Is(err, os.ErrNotExist) {
			http.NotFound(w, r)
		} else {
			http.Error(w, err.Error(), http.StatusInternalServerError)
		}
		return
	}
	defer file.Close()
	after, err := strconv.ParseInt(r.URL.Query().Get("after"), 10, 64)
	if r.URL.Query().Has("after") && (err != nil || after < 0) {
		http.Error(w, "invalid stream offset", http.StatusBadRequest)
		return
	}

	w.Header().Set("Content-Type", "application/x-ndjson")
	w.WriteHeader(http.StatusOK)
	controller := http.NewResponseController(w)
	_ = controller.Flush()
	reader := bufio.NewReader(file)
	var sequence int64
	for {
		var changed <-chan struct{}
		var active bool
		if run != nil {
			run.mu.Lock()
			changed = run.changed
			active = !run.finished && run.writeErr == nil
		}
		line, err := reader.ReadBytes('\n')
		if run != nil {
			run.mu.Unlock()
		}
		if err == nil {
			if sequence >= after {
				if _, err = w.Write(line); err != nil || controller.Flush() != nil {
					return
				}
			}
			sequence++
			var ev DesktopEvent
			if json.Unmarshal(line, &ev) != nil || ev.Agent != nil && ev.Agent.Kind == agent.EventDone {
				return
			}
			continue
		}
		if !active || !errors.Is(err, io.EOF) {
			// A prior service may have exited before it could record completion.
			_ = json.NewEncoder(w).Encode(DesktopEvent{
				Agent: &agent.Event{
					Kind: agent.EventDone, Outcome: agent.TurnInterrupted,
				},
				DaemonLost: true,
			})
			return
		}
		select {
		case <-changed:
		case <-r.Context().Done():
			return
		}
	}
}

func (s *desktopRuns) action(w http.ResponseWriter, r *http.Request) {
	var action DesktopAction
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<20)).Decode(&action) != nil {
		http.Error(w, "invalid agent action", http.StatusBadRequest)
		return
	}
	s.mu.Lock()
	run := s.active[r.PathValue("id")]
	s.mu.Unlock()
	if run == nil {
		http.NotFound(w, r)
		return
	}
	if action.Cancel {
		run.cancel()
		w.WriteHeader(http.StatusNoContent)
		return
	}
	select {
	case <-run.ready:
	case <-r.Context().Done():
		return
	}
	if action.StopTask != "" {
		// StopTask can wait for an RPC on the same stream that needs run.mu.
		run.mu.Lock()
		handle, finished := run.handle, run.finished
		run.mu.Unlock()
		if finished || !handle.StopTask(action.StopTask) {
			http.Error(w, "task unavailable", http.StatusConflict)
			return
		}
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if action.Steer != nil {
		if !run.steer(action) {
			http.Error(w, "agent turn cannot accept this prompt in flight", http.StatusConflict)
			return
		}
		w.WriteHeader(http.StatusNoContent)
		return
	}
	run.mu.Lock()
	defer run.mu.Unlock()
	if run.finished || !s.applyAction(run, action) {
		http.Error(w, "agent action is no longer available", http.StatusConflict)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *desktopRuns) applyAction(run *desktopRun, action DesktopAction) bool {
	switch {
	case action.ApprovalID != "":
		hook, pending := run.approvals[action.ApprovalID]
		if !pending || action.Decision < agent.ApprovalAllowOnce || action.Decision > agent.ApprovalDeny {
			return false
		}
		var accepted bool
		if hook {
			accepted = s.hooks.ResolveApproval(action.ApprovalID, action.Decision != agent.ApprovalDeny)
		} else {
			accepted = run.handle.ResolveApproval(action.ApprovalID, action.Decision)
		}
		if !accepted {
			return false
		}
		delete(run.approvals, action.ApprovalID)
		run.emit(DesktopEvent{ApprovalID: action.ApprovalID, Decision: action.Decision})
		return true
	case action.QuestionID != "":
		var answers []agent.QuestionAnswer
		if question, ok := run.questions[action.QuestionID]; ok {
			if !question.Reply(action.Answers) {
				return false
			}
			answers = agent.PublicAnswers(question.items, action.Answers)
			delete(run.questions, action.QuestionID)
		} else if !run.handle.ResolveUserInput(action.QuestionID, action.Answer) {
			return false
		}
		run.emit(DesktopEvent{QuestionID: action.QuestionID, Answers: answers, QuestionReply: action.Answers != nil || action.Answer != ""})
		return true
	default:
		return false
	}
}

func (s *desktopRuns) hook(ev agent.HookEvent) {
	s.mu.Lock()
	run := s.active[s.threads[s.hookThreads[ev.ThreadID]]]
	s.mu.Unlock()
	if run == nil {
		if ev.Blocking {
			s.hooks.ResolveApproval(ev.ApprovalID, false)
		}
		return
	}
	run.mu.Lock()
	defer run.mu.Unlock()
	if run.finished {
		if ev.Blocking {
			s.hooks.ResolveApproval(ev.ApprovalID, false)
		}
		return
	}
	switch {
	case ev.Blocking:
		run.approvals[ev.ApprovalID] = true
		run.emit(DesktopEvent{Agent: &agent.Event{
			Kind: agent.EventApproval, ApprovalID: ev.ApprovalID, ApprovalRisk: "high",
			ApprovalHeadline: strings.TrimSpace(ev.ToolName + " " + ev.Command),
		}})
	case strings.EqualFold(ev.EventName, "Stop"):
		// The streaming runner owns completion and the provider session ID.
	default:
		run.emit(DesktopEvent{Agent: &agent.Event{Kind: agent.EventLog, Text: ev.Message}})
	}
}

func (s *desktopRuns) acknowledge(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	path := s.runPath(id)
	if path == "" {
		http.NotFound(w, r)
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.active[id] != nil {
		http.Error(w, "agent turn is running", http.StatusConflict)
		return
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		http.Error(w, fmt.Sprintf("remove agent journal: %v", err), http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *desktopRuns) closeThread(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	s.mu.Lock()
	run := s.active[s.threads[id]]
	delete(s.hookThreads, s.hookTokens[id])
	delete(s.hookTokens, id)
	s.mu.Unlock()
	if run != nil {
		run.cancel()
	}
	if closer, ok := s.runner.(interface{ CloseThread(string) }); ok {
		closer.CloseThread(id)
	}
	w.WriteHeader(http.StatusNoContent)
}
