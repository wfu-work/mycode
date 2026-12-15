package mycodeui

import (
	"context"
	"reflect"
	"time"

	"mycode/internal/components"
	"mycode/internal/core"
	"mycode/internal/core/workflow"
	"mycode/internal/remote"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type workflowControl interface {
	Start(context.Context, workflow.Spec) (workflow.Snapshot, error)
	Pause(context.Context, string) (workflow.Snapshot, error)
	Resume(context.Context, string) (workflow.Snapshot, error)
	Cancel(string) error
}

type workflowClient interface {
	Workflow(context.Context, remote.DesktopWorkflowRequest) (remote.DesktopWorkflowResponse, error)
}

type backgroundControl struct {
	client   workflowClient
	repo     string
	settings core.WorkflowDesktopSettings
}

func (b backgroundControl) Start(ctx context.Context, spec workflow.Spec) (workflow.Snapshot, error) {
	res, err := b.client.Workflow(ctx, remote.DesktopWorkflowRequest{Action: "start", Spec: &spec, Repository: b.repo, Settings: b.settings})
	return res.Run, err
}
func (b backgroundControl) Pause(ctx context.Context, id string) (workflow.Snapshot, error) {
	res, err := b.client.Workflow(ctx, remote.DesktopWorkflowRequest{Action: "pause", ID: id})
	return res.Run, err
}
func (b backgroundControl) Resume(ctx context.Context, id string) (workflow.Snapshot, error) {
	res, err := b.client.Workflow(ctx, remote.DesktopWorkflowRequest{Action: "resume", ID: id})
	return res.Run, err
}
func (b backgroundControl) Cancel(id string) error {
	_, err := b.client.Workflow(context.Background(), remote.DesktopWorkflowRequest{Action: "cancel", ID: id})
	return err
}

func (a *App) workflowBackgroundSupported() bool {
	_, ok := a.background.client.(workflowClient)
	return ok && a.PrefsPath != ""
}

// Capture the repository on the UI thread. The local daemon inspects it
// independently and owns all subsequent turns, including after desktop exit.
func (a *App) workflowControl() workflowControl {
	if !a.workflows.background {
		return a.workflowService()
	}
	client, _ := a.background.client.(workflowClient)
	b := backgroundControl{client: client, settings: core.WorkflowDesktopSettings{Modes: make(map[string]string), WorktreeRoot: a.WorktreeRoot, RunSetupScript: a.RunSetupScript}}
	for _, n := range a.workflows.draft.nodes {
		provider := n.provider.Peek()
		b.settings.Modes[provider] = string(a.defaultModeFor(Provider(core.NormalizeProvider(provider))))
	}
	if r := a.repoByID(a.workflows.draft.repo.Peek()); r != nil && !r.IsDemo && !r.NonGit {
		b.repo = r.Path
	}
	return b
}

type workflowBackground struct {
	background                     bool
	bgProfile                      string
	bgSeq                          uint64
	bgRequestedID, bgRequestedNode string
	bgRuns                         []workflow.Snapshot
	bgSpecID                       string
	bgSpec                         *workflow.Spec
	bgDetailID, bgNode             string
	bgDetail                       remote.DesktopWorkflowResponse
	bgCards                        map[string]*QuestionCardState
	bgPending                      bool
}

func (a *App) workflowRuns() []workflow.Snapshot {
	if !a.workflows.background {
		return a.workflowService().List()
	}
	return a.workflows.bgRuns
}
func (a *App) workflowRun(id string) (workflow.Snapshot, error) {
	if !a.workflows.background {
		return a.workflowService().Get(id)
	}
	for _, g := range a.workflows.bgRuns {
		if g.ID == id {
			return g, nil
		}
	}
	return workflow.Snapshot{}, core.ErrWorkflowNotFound
}
func (a *App) workflowSpec(id string) (workflow.Spec, error) {
	w := &a.workflows
	if !w.background {
		return a.workflowService().Spec(id)
	}
	if w.bgSpecID == id && w.bgSpec != nil {
		return w.bgSpec.Clone(), nil
	}
	return workflow.Spec{}, core.ErrWorkflowNotFound
}

func (a *App) backgroundWorkflowWorktree(ctx context.Context, runID, nodeID string, in core.WorkflowTreeRequest) (core.WorkflowTreeResult, error) {
	client, ok := a.background.client.(workflowClient)
	if !ok {
		return core.WorkflowTreeResult{}, core.ErrWorkflowInvalid
	}
	res, err := client.Workflow(ctx, remote.DesktopWorkflowRequest{Action: "tree", ID: runID, NodeID: nodeID, Tree: in})
	return res.Tree, err
}

// Poll only the selected local profile while visible. A generation prevents
// a late list or a disconnected viewer from replacing a newer selection.
func (a *App) refreshWorkflowBackground() {
	w := &a.workflows
	if w.bgProfile != w.profile {
		w.workflowBackground = workflowBackground{background: w.background, bgProfile: w.profile, bgSeq: w.bgSeq}
	}
	w.bgSeq++
	if !w.background || !a.workflowBackgroundSupported() || a.closing.Load() {
		return
	}
	seq, profile := w.bgSeq, w.profile
	id, node := w.run.Peek(), w.selected
	w.bgRequestedID, w.bgRequestedNode = id, node
	client := a.background.client.(workflowClient)
	spec := w.bgSpec
	if w.bgSpecID != id {
		spec = nil
	}
	ctx := a.background.ctx
	go func() {
		list, err := client.Workflow(ctx, remote.DesktopWorkflowRequest{Action: "list"})
		var detail remote.DesktopWorkflowResponse
		var assigned bool
		var live bool
		for _, g := range list.Runs {
			if g.FinishedAt.IsZero() {
				live = true
			}
			if g.ID != id {
				continue
			}
			if spec == nil {
				result, _ := client.Workflow(ctx, remote.DesktopWorkflowRequest{Action: "spec", ID: id})
				spec = result.Spec
			}
			for i, n := range g.Nodes {
				if node == "" && i == 0 {
					node = n.ID
				}
				if node == n.ID && n.ThreadID != "" {
					detail, err = client.Workflow(ctx, remote.DesktopWorkflowRequest{Action: "node", ID: id, NodeID: node})
					assigned = true
					break
				}
			}
		}
		a.postOnUI(func() {
			if a.closing.Load() || w.bgSeq != seq || !w.background || profile != a.PrefsPath || !w.open.Peek() {
				return
			}
			if id != w.run.Peek() || w.selected != w.bgRequestedNode {
				a.refreshWorkflowBackground()
				return
			}
			if err != nil {
				if w.problem != "workflow.backgroundError" {
					w.problem = "workflow.backgroundError"
					bumpSig(w.rev)
				}
			} else {
				changed := !reflect.DeepEqual(w.bgRuns, list.Runs) || w.bgSpec != spec || w.bgDetailID != id || w.bgNode != node || !reflect.DeepEqual(detail, w.bgDetail)
				if w.problem == "workflow.backgroundError" {
					w.problem = ""
					changed = true
				}
				if w.bgDetailID != id || w.bgNode != node || !assigned {
					w.bgCards = nil
				}
				w.bgDetailID, w.bgNode, w.bgDetail = id, node, detail
				w.bgSpecID, w.bgSpec = id, spec
				w.bgRuns = list.Runs
				if changed {
					bumpSig(w.history)
					bumpSig(w.rev)
				}
			}
			if live || err != nil {
				time.AfterFunc(1500*time.Millisecond, func() {
					if a.closing.Load() {
						return
					}
					a.postOnUI(func() {
						if !a.closing.Load() && w.bgSeq == seq && w.open.Peek() {
							a.refreshWorkflowBackground()
						}
					})
				})
			}
		})
	}()
}

func (a *App) backgroundWorkflowDecision(req remote.DesktopWorkflowRequest) {
	w := &a.workflows
	if w.bgPending || !w.background || w.profile != a.PrefsPath {
		return
	}
	client := a.background.client.(workflowClient)
	w.bgPending = true
	profile := w.profile
	ctx := a.background.ctx
	go func() {
		_, err := client.Workflow(ctx, req)
		a.postOnUI(func() {
			if a.closing.Load() || w.profile != profile {
				return
			}
			w.bgPending = false
			if err != nil {
				w.problem = "workflow.actionError"
			} else {
				w.problem = ""
			}
			bumpSig(w.rev)
			a.refreshWorkflowBackground()
		})
	}()
}

func (a *App) renderBackgroundWorkflowNode(pal components.Palette, id string, n workflow.NodeState) {
	w := &a.workflows
	if id != w.bgDetailID || w.bgNode != n.ID {
		// A failed read renders its error and retries on a timer. It must not
		// create a render -> refresh -> error loop on an unavailable helper.
		if id != w.bgRequestedID || w.bgRequestedNode != w.selected {
			a.refreshWorkflowBackground()
		}
		return
	}
	for _, ap := range w.bgDetail.Approvals {
		components.Inset(pal).Key("workflow-approval-"+ap.ID).Style(s.Padding(12), s.Gap(8), s.Width(s.Fill)).Children(func() {
			ui.Text(ap.ToolName).Style(s.FontSize(13), s.TextColor(pal.Text))
			ui.Text(ap.Command).Style(s.FontSize(12), s.TextColor(pal.TextSecondary), s.Width(s.Fill))
			decide := func(decision string) {
				a.backgroundWorkflowDecision(remote.DesktopWorkflowRequest{Action: "approval", ID: id, NodeID: n.ID, ApprovalID: ap.ID, Decision: decision})
			}
			ui.Row().Style(s.Gap(8)).Children(func() {
				components.SecondaryButton(pal, a.t("chat.deny"), nil).Key("workflow-deny-" + ap.ID).OnClick(func() { decide("denied") })
				components.PrimaryButton(pal, a.t("chat.approve"), icons.check).Key("workflow-approve-" + ap.ID).OnClick(func() { decide("approved") })
			})
		})
	}
	for _, q := range w.bgDetail.Questions {
		if w.bgCards == nil {
			w.bgCards = make(map[string]*QuestionCardState)
		}
		card := w.bgCards[q.ID]
		if card == nil || !reflect.DeepEqual(card.Questions, q.Items) {
			card = newQuestionCardState(q.Items, true)
			card.ID = q.ID
			w.bgCards[q.ID] = card
		}
		a.renderQuestionCardWithAction(pal, a.focusedPane(), nil, nil, &Message{ID: n.ThreadID}, card, true, q.CanCancel, func(cancel bool) {
			in := core.AnswerQuestionInput{Cancel: cancel}
			if !cancel {
				in.Answers = card.questionAnswers()
			}
			a.backgroundWorkflowDecision(remote.DesktopWorkflowRequest{Action: "answer", ID: id, NodeID: n.ID, QuestionID: q.ID, Answer: in})
		})
	}
	if reply := w.bgDetail.Reply; reply != "" {
		ui.Text(reply).Key("workflow-reply-"+n.ID).Style(s.Width(s.Fill), s.FontSize(13), s.TextColor(pal.Text))
	}
}
