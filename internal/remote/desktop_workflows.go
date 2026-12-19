package remote

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	"mycode/internal/core"
	"mycode/internal/core/workflow"
	"mycode/internal/git"
)

// DesktopWorkflowRequest is only accepted on the private desktop Unix socket.
// The LAN API must never expose local repository paths, specs or worktree actions.
type DesktopWorkflowRequest struct {
	Action               string
	Settings             core.WorkflowDesktopSettings
	ID, NodeID           string
	Spec                 *workflow.Spec `json:",omitempty"`
	Repository           string         `json:",omitempty"`
	Tree                 core.WorkflowTreeRequest
	ApprovalID, Decision string
	QuestionID           string
	Answer               core.AnswerQuestionInput
}

type DesktopWorkflowResponse struct {
	Runs      []workflow.Snapshot `json:",omitempty"`
	Run       workflow.Snapshot
	Spec      *workflow.Spec `json:",omitempty"`
	Tree      core.WorkflowTreeResult
	Reply     string               `json:",omitempty"`
	Approvals []core.Approval      `json:",omitempty"`
	Questions []core.Questionnaire `json:",omitempty"`
}

// Never retry a mutation on transport failure. Reload the list to reconcile
// ambiguous delivery after a client disconnect or a daemon upgrade.
func (c *DesktopClient) Workflow(ctx context.Context, in DesktopWorkflowRequest) (out DesktopWorkflowResponse, err error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if err = c.ensure(ctx); err != nil {
		return out, err
	}
	resp, err := c.request(ctx, http.MethodPost, "/workflow", in)
	if err != nil {
		return out, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		var status struct {
			Code  string `json:"code"`
			Error string `json:"error"`
		}
		_ = json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&status)
		switch status.Code {
		case "workflow_invalid":
			err = core.ErrWorkflowInvalid
		case "workflow_busy":
			err = core.ErrWorkflowBusy
		case "workflow_not_pausable":
			err = core.ErrWorkflowPause
		case "workflow_not_resumable":
			err = core.ErrWorkflowResume
		case "workflow_not_found":
			err = core.ErrWorkflowNotFound
		case "repo_not_found":
			err = core.ErrRepoNotFound
		case "thread_not_found":
			err = core.ErrThreadNotFound
		case "worktree_busy":
			err = core.ErrWorktreeBusy
		case "question_closed":
			err = core.ErrQuestionClosed
		case "invalid_answer":
			err = core.ErrQuestionAnswer
		default:
			if msg := strings.TrimSpace(status.Error); msg != "" {
				err = errors.New(msg)
			} else {
				err = errors.New("local workflow service unavailable")
			}
		}
		return out, err
	}
	err = json.NewDecoder(io.LimitReader(resp.Body, 32<<20)).Decode(&out)
	return out, err
}

// Avoid opening another workspace for ordinary background chat. A separate
// profile gives the worker sole write ownership of its sessions and graph.
func (s *desktopRuns) desktopWorkflow(w http.ResponseWriter, r *http.Request) {
	var in DesktopWorkflowRequest
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 16<<20))
	if err != nil || !decodeWorkflowBody(data, &in) {
		writeJSONError(w, 400, "invalid workflow action")
		return
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		writeJSONError(w, 503, "background service stopping")
		return
	}
	s.workflowClients++
	s.wg.Add(1)
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.workflowClients--
		s.lastActive = time.Now()
		s.mu.Unlock()
		s.wg.Done()
	}()
	e, err := s.workflowEngine()
	if err != nil || e.Workflows().WaitReady(r.Context()) != nil {
		writeJSONError(w, 503, "local workflow profile unavailable")
		return
	}
	out, err := handleDesktopWorkflow(r.Context(), e, in)
	if err != nil {
		writeDesktopWorkflowError(w, err)
		return
	}
	writeJSON(w, 200, out)
}

// writeDesktopWorkflowError serves only the private desktop Unix socket, so
// local typed errors (worktree, question, git diagnostics) can be returned
// accurately while the LAN writeWorkflowError stays strictly redacted.
func writeDesktopWorkflowError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, core.ErrWorkflowNotFound):
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "workflow not found", "code": "workflow_not_found"})
	case errors.Is(err, core.ErrWorkflowBusy):
		writeJSON(w, http.StatusConflict, map[string]string{"error": "duplicate workflow or full queue", "code": "workflow_busy"})
	case errors.Is(err, core.ErrWorkflowPause):
		writeJSON(w, http.StatusConflict, map[string]string{"error": "workflow cannot be paused", "code": "workflow_not_pausable"})
	case errors.Is(err, core.ErrWorkflowResume):
		writeJSON(w, http.StatusConflict, map[string]string{"error": "workflow cannot be resumed", "code": "workflow_not_resumable"})
	case errors.Is(err, core.ErrWorkflowInvalid):
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid workflow specification", "code": "workflow_invalid"})
	case errors.Is(err, core.ErrRepoNotFound):
		writeWorkspaceError(w, http.StatusNotFound, core.ErrRepoNotFound)
	case errors.Is(err, core.ErrThreadNotFound):
		writeWorkspaceError(w, http.StatusNotFound, core.ErrThreadNotFound)
	case errors.Is(err, core.ErrWorktreeBusy):
		writeWorkspaceError(w, http.StatusConflict, core.ErrWorktreeBusy)
	case errors.Is(err, core.ErrQuestionClosed):
		writeWorkspaceError(w, http.StatusConflict, core.ErrQuestionClosed)
	case errors.Is(err, core.ErrQuestionAnswer):
		writeWorkspaceError(w, http.StatusBadRequest, core.ErrQuestionAnswer)
	default:
		writeWorkspaceError(w, http.StatusInternalServerError, err)
	}
}

func (s *desktopRuns) workflowEngine() (*core.Engine, error) {
	s.workflowMu.Lock()
	defer s.workflowMu.Unlock()
	s.mu.Lock()
	e, pm, closed := s.workflowHost, s.plugins, s.closed
	s.mu.Unlock()
	if closed {
		return nil, context.Canceled
	}
	if e != nil {
		return e, nil
	}
	path := filepath.Join(filepath.Dir(s.root), "workflows", "preferences.json")
	e, err := core.NewEngine(core.Options{PrefsPath: path, Runner: s.runner, PluginManager: pm})
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		_ = e.Close()
		return nil, context.Canceled
	}
	if s.push != nil {
		e.SetNotifier(desktopResultNotifier{s})
	}
	s.workflowHost = e
	s.mu.Unlock()
	return e, nil
}

func handleDesktopWorkflow(ctx context.Context, e *core.Engine, in DesktopWorkflowRequest) (out DesktopWorkflowResponse, err error) {
	service := e.Workflows()
	switch in.Action {
	case "list":
		out.Runs = service.List()
	case "start":
		if in.Spec == nil || workflow.Validate(*in.Spec) != nil {
			return out, core.ErrWorkflowInvalid
		}
		if id := in.Spec.RepoID; id != "" {
			if !filepath.IsAbs(in.Repository) {
				return out, core.ErrWorkflowInvalid
			}
			info, inspectErr := git.InspectRepo(ctx, in.Repository)
			if inspectErr != nil || !info.IsGit {
				return out, core.ErrWorkflowInvalid
			}
			if existing, resolveErr := e.Workspaces().Resolve(id); resolveErr == nil && existing.ID == id && filepath.Clean(existing.Path) != filepath.Clean(info.Root) {
				return out, core.ErrWorkflowInvalid
			}
			repo, _ := e.UpsertRepo(info, id)
			if repo.ID != id {
				return out, core.ErrWorkflowInvalid
			}
		}
		out.Run, err = service.StartDesktop(ctx, *in.Spec, in.Settings)
	case "pause":
		out.Run, err = service.Pause(ctx, in.ID)
	case "resume":
		out.Run, err = service.Resume(ctx, in.ID)
	case "cancel":
		err = service.Cancel(in.ID)
	case "tree":
		out.Tree, err = e.WorkflowWorktree(ctx, in.ID, in.NodeID, in.Tree)
	case "spec":
		spec, specErr := service.Spec(in.ID)
		if specErr != nil {
			return out, specErr
		}
		out.Spec = &spec
	case "node", "approval", "answer":
		g, getErr := service.Get(in.ID)
		if getErr != nil {
			return out, getErr
		}
		for _, node := range g.Nodes {
			if node.ID != in.NodeID || node.ThreadID == "" {
				continue
			}
			switch in.Action {
			case "approval":
				if in.ApprovalID == "" || (in.Decision != "approved" && in.Decision != "denied") {
					return out, core.ErrWorkflowInvalid
				}
				_, err = e.ResolveThreadApproval(node.ThreadID, in.ApprovalID, in.Decision)
			case "answer":
				th, readErr := e.ThreadPage(ctx, node.ThreadID, 1, "")
				if readErr != nil || len(th.Messages) == 0 || !th.Messages[0].IsStreaming {
					return out, core.ErrQuestionClosed
				}
				for _, q := range th.Messages[0].Questions {
					if q.ID == in.QuestionID && !q.Async {
						return out, e.AnswerQuestion(ctx, node.ThreadID, q.ID, in.Answer)
					}
				}
				return out, core.ErrQuestionClosed
			default:
				th, readErr := e.ThreadPage(ctx, node.ThreadID, 1, "")
				if readErr != nil {
					return out, readErr
				}
				if len(th.Messages) > 0 && th.Messages[0].Role == "assistant" {
					last := th.Messages[0]
					out.Reply = last.Text
					if last.IsStreaming {
						for _, q := range last.Questions {
							if !q.Async {
								out.Questions = append(out.Questions, q)
							}
						}
					}
				}
				out.Approvals = e.PendingThreadApprovals(node.ThreadID)
			}
			return out, err
		}
		err = core.ErrWorkflowNotFound
	default:
		err = core.ErrWorkflowInvalid
	}
	return out, err
}
