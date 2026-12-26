package mycodeui

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"os"
	"slices"
	"sync/atomic"

	"mycode/internal/agent"
	"mycode/internal/config"
	"mycode/internal/core"
	"mycode/internal/remote"
	"mycode/internal/turnreview"
)

type backgroundClient interface {
	Start(context.Context, string, remote.DesktopRunRequest) error
	Watch(context.Context, string, func(remote.DesktopEvent)) error
	Action(context.Context, string, remote.DesktopAction) error
	Acknowledge(string)
	CloseThread(string)
}

type backgroundRuntime struct {
	client                 backgroundClient
	ctx                    context.Context
	disconnect             context.CancelFunc
	sessionCacheGeneration string
}

type backgroundRun struct {
	observer     core.ReviewObserver
	executionID  string
	id           string
	ctx          context.Context
	done         chan struct{}
	ready        chan struct{}
	stop         atomic.Bool
	started      atomic.Bool
	reconnecting atomic.Bool
	restart      *QueuedMessage
	steering     map[string]QueuedMessage
	actions      map[string]bool
	request      agent.RunRequest
}

// EnableBackgroundRuns connects eligible desktop chat turns to the local serve process.
func (a *App) EnableBackgroundRuns(client backgroundClient) {
	ctx, disconnect := context.WithCancel(context.Background())
	a.background = backgroundRuntime{
		client: client, ctx: ctx, disconnect: disconnect,
		sessionCacheGeneration: rand.Text(),
	}
}

func (a *App) setBackgroundRuns(on bool) {
	a.BackgroundRuns = on
	// Each runtime can retain an idle ACP process with this session ID. A
	// subsequent turn after a switch must load the latest provider history.
	a.background.sessionCacheGeneration = rand.Text()
	a.SaveSettings()
}

// ResumeBackgroundRuns attaches to the original processes after the window opens.
// The current setting applies at submission time, so previously submitted turns still reconnect.
func (a *App) ResumeBackgroundRuns() {
	if a.background.client == nil {
		return
	}
	for _, th := range a.Threads {
		if th.background != nil {
			continue
		}
		for _, msg := range th.Messages {
			if msg.backgroundRun == nil {
				continue
			}
			th.StartedAt = msg.backgroundRun.StartedAt
			run := a.attachBackgroundRun(th, msg)
			run.reconnecting.Store(true)
			_ = json.Unmarshal(msg.backgroundRun.Request, &run.request)
			run.started.Store(true)
			close(run.ready)
			go a.watchBackgroundRun(th, msg, run, turnDiffBaseline{}, true, nil)
			break
		}
	}
}

func (a *App) attachBackgroundRun(th *Thread, msg *Message) *backgroundRun {
	run := &backgroundRun{
		observer:    core.ReviewObserver{Store: turnreview.For(a.PrefsPath), Thread: th.ID, Run: executionID(th, msg)},
		executionID: executionID(th, msg), id: msg.backgroundRun.ID, ctx: a.background.ctx,
		done: make(chan struct{}), ready: make(chan struct{}),
		steering: make(map[string]QueuedMessage), actions: make(map[string]bool),
	}
	client := a.background.client
	th.background = run
	th.runningMessage = msg
	th.Status = StatusRunning
	msg.ThinkingLive = true
	th.tasks = nil
	th.RunHandle = agent.NewRunHandle(func() {
		if run.stop.Swap(true) {
			return
		}
		go func() {
			<-run.ready
			if run.started.Load() {
				err := client.Action(run.ctx, run.id, remote.DesktopAction{Cancel: true})
				if err != nil && !errors.Is(err, remote.ErrDesktopRunMissing) {
					run.stop.Store(false)
					a.runOnUI(func() {
						if th.background == run && run.ctx.Err() == nil && !errors.Is(err, remote.ErrDesktopRunMissing) {
							a.pendingToast = a.tf("toast.agentError", map[string]any{"err": err.Error()})
						}
					})
				}
			}
		}()
	}, run.done).WithTaskStop(func(id string) bool {
		return client.Action(run.ctx, run.id, remote.DesktopAction{StopTask: id}) == nil
	})
	return run
}

func (a *App) launchBackgroundRun(th *Thread, msg *Message, req agent.RunRequest, terminalDone <-chan struct{}, capture func(context.Context) turnDiffBaseline) {
	req.HookURL = ""
	// Store the submission before dispatch so a quit during cold launch can
	// retry the same run ID. The provider environment is supplied in memory.
	request, marshalErr := json.Marshal(req)
	msg.backgroundRun = &config.SavedAgentRun{
		ID: remote.NewDesktopRunID(), StartedAt: th.StartedAt, Request: request,
	}
	run := a.attachBackgroundRun(th, msg)
	saved := make(chan error, 1)
	// The service must not start until a fresh desktop can find the run ID.
	a.saveThreadAfter(th, func(err error) { saved <- err })
	go func() {
		if terminalDone != nil {
			select {
			case <-terminalDone:
			case <-run.ctx.Done():
			}
		}
		err := errors.Join(marshalErr, <-saved)
		var baseline turnDiffBaseline
		if err == nil && !run.stop.Load() && run.ctx.Err() == nil {
			baseline = capture(run.ctx)
			if !run.stop.Load() && run.ctx.Err() == nil {
				dispatchReq := req
				if dispatchReq.SessionMCP == nil {
					dispatchReq.SessionMCP = a.buildSessionMCPConfig(run.ctx, th.IsDemo, dispatchReq.ThreadID, dispatchReq.Provider, dispatchReq.Mode)
				}
				wireBaseline := remote.DesktopDiffBaseline(baseline)
				err = a.background.client.Start(run.ctx, run.id, remote.DesktopRunRequest{
					ExecutionID: run.executionID, RunRequest: dispatchReq,
					Baseline:    &wireBaseline,
					Environment: dispatchReq.Environment,
				})
				run.started.Store(err == nil || errors.Is(err, remote.ErrDesktopStartUnknown))
			}
		}
		close(run.ready)
		if !run.started.Load() && run.stop.Load() {
			a.runOnUI(func() {
				if th.background == run && run.ctx.Err() == nil {
					a.finishBackgroundRun(th, msg, run, baseline, agent.Event{
						Kind: agent.EventDone, Outcome: agent.TurnCancelled,
					})
				}
			})
			close(run.done)
			return
		}
		a.watchBackgroundRun(th, msg, run, baseline, false, err)
	}()
}

func (a *App) watchBackgroundRun(th *Thread, msg *Message, run *backgroundRun, baseline turnDiffBaseline, replay bool, startErr error) {
	defer close(run.done)
	wasReconnect := replay
	var deltas streamDeltas
	emit := func(ev remote.DesktopEvent) {
		// Journal metadata must be applied at its original stream position.
		delta := ev.Agent
		if delta != nil && !wasReconnect {
			run.observer.Observe(run.ctx, *delta)
		}
		if ev.Baseline != nil || ev.Steered != nil || ev.ApprovalID != "" || ev.QuestionID != "" || ev.StructuredQuestion || ev.DaemonLost {
			delta = nil
		}
		batch, joined := deltas.add(delta)
		if joined {
			return
		}
		a.postOnUI(func() {
			if th.background != run || run.ctx.Err() != nil || a.threadByID(th.ID) != th {
				return
			}
			if run.reconnecting.Swap(false) && a.canSyncSignals() {
				bumpSig(th.outputRev)
			}
			// Journal operations can change the message list and waiting state
			// independently of the agent event carried by this entry.
			if a.canSyncSignals() && (replay || ev.Steered != nil || ev.ApprovalID != "" || ev.QuestionID != "") {
				defer func() {
					// A decision can refer to an earlier reply after steering.
					for _, reply := range backgroundReplies(th, msg) {
						bumpSig(reply.activityRev)
					}
					a.syncThreadTurn(th)
				}()
			}
			if replay {
				// Only the journal's own replies can be replayed. Another host
				// may already have appended an unrelated turn after this one.
				*msg = Message{
					ID: msg.ID, ThinkingLive: true, backgroundRun: msg.backgroundRun,
					recovery: msg.recovery, execution: msg.execution, startedAt: msg.startedAt,
					textSig: msg.textSig, doneSig: msg.doneSig, activityRev: msg.activityRev,
				}
				if a.canSyncSignals() {
					bumpSig(th.sessionRev)
				}
				replay = false
			}
			if ev.Baseline != nil {
				baseline = turnDiffBaseline(*ev.Baseline)
			}
			if ev.Steered != nil {
				a.applyBackgroundSteer(th, run, *ev.Steered)
			}
			target := th.runningMessage
			if ev.ApprovalID != "" || ev.QuestionID != "" {
				a.applyBackgroundDecision(th, msg, run, ev)
			}
			if ev.Agent == nil {
				return
			}
			event := *ev.Agent
			if batch != nil {
				event.Text = deltas.take(batch)
			}
			if event.Kind == agent.EventDone {
				daemonLost := ev.DaemonLost || (wasReconnect && event.Outcome == agent.TurnInterrupted && !run.stop.Load() && event.Text == "")
				a.finishBackgroundRunWithRecovery(th, msg, run, baseline, event, daemonLost)
				return
			}
			if ev.StructuredQuestion {
				event.QuestionRequest = backgroundQuestion{reply: func(answers []agent.QuestionAnswer) bool {
					return a.sendBackgroundAction(th, remote.DesktopAction{QuestionID: event.QuestionID, Answers: answers})
				}}
			}
			a.applyAgentEventWithBaseline(th, target, event, baseline)
			if target != nil && !ev.RequestedAt.IsZero() && event.Kind == agent.EventQuestions && len(event.Questions) > 0 {
				if ev.StructuredQuestion || event.AsyncQuestionID != "" {
					if n := len(target.LiveQuestions); n > 0 {
						target.LiveQuestions[n-1].requestedAt = ev.RequestedAt
					}
				} else if target.Questions != nil {
					target.Questions.requestedAt = ev.RequestedAt
				}
			}

		})
	}
	err := startErr
	if err == nil || errors.Is(err, remote.ErrDesktopStartUnknown) {
		err = a.background.client.Watch(run.ctx, run.id, emit)
	}
	if errors.Is(err, remote.ErrDesktopRunMissing) && run.request.ThreadID != "" && !run.stop.Load() {
		// The service releases its journal only after the final transcript commits.
		// A missing journal with a pending request is safe to submit under its old ID.
		retryReq := remote.DesktopRunRequest{ExecutionID: run.executionID, RunRequest: run.request}
		if a.ProxyMode != config.ProxyModeSystem {
			retryReq.Environment = config.ApplyProxyEnv(os.Environ(), a.ProxyMode, a.ProxyURL, a.NoProxy)
		}
		startErr = a.background.client.Start(run.ctx, run.id, retryReq)
		err = startErr
		if startErr == nil || errors.Is(startErr, remote.ErrDesktopStartUnknown) {
			if run.stop.Load() {
				_ = a.background.client.Action(run.ctx, run.id, remote.DesktopAction{Cancel: true})
			}
			err = a.background.client.Watch(run.ctx, run.id, emit)
		}
	}
	if err == nil || run.ctx.Err() != nil {
		return
	}
	a.runOnUI(func() {
		if th.background != run || run.ctx.Err() != nil || a.threadByID(th.ID) != th {
			return
		}
		if run.stop.Load() && errors.Is(err, remote.ErrDesktopRunMissing) {
			a.finishBackgroundRun(th, msg, run, baseline, agent.Event{Kind: agent.EventDone, Outcome: agent.TurnCancelled})
			return
		}
		outcome := agent.TurnInterrupted
		if startErr != nil {
			outcome = agent.TurnFailed
			err = startErr
		}
		a.applyAgentEventWithBaseline(th, th.runningMessage, agent.Event{Kind: agent.EventError, Err: err.Error(), Outcome: outcome}, baseline)
		a.finishBackgroundRunWithRecovery(th, msg, run, baseline, agent.Event{Kind: agent.EventDone, Outcome: outcome}, outcome == agent.TurnInterrupted && !run.stop.Load())
	})
}

func (a *App) finishBackgroundRun(th *Thread, msg *Message, run *backgroundRun, baseline turnDiffBaseline, event agent.Event) {
	a.finishBackgroundRunWithRecovery(th, msg, run, baseline, event, false)
}

func (a *App) finishBackgroundRunWithRecovery(th *Thread, msg *Message, run *backgroundRun, baseline turnDiffBaseline, event agent.Event, daemonLost bool) {
	run.reconnecting.Store(false)
	msg.backgroundRun = nil
	th.background = nil
	target := th.runningMessage
	if target == nil {
		target = msg
	}
	for _, reply := range backgroundReplies(th, msg) {
		reply.clearAgentRequests()
		if len(reply.Approvals) > 0 {
			// Steering can leave a cancelled approval between the first
			// reply and the current one, outside the live tail.
			th.dirtyMessage(reply)
		}
	}
	a.applyAgentEventWithBaseline(th, target, event, baseline)
	th.dirtyMessage(msg)
	// Retain the journal until the completed reply and cleared run ID are on disk.
	a.saveThreadAfter(th, func(err error) {
		if err == nil {
			go a.background.client.Acknowledge(run.id)
		}
	})
	if daemonLost && !th.IsDemo && th.Status != StatusRunning && run.restart == nil {
		a.handleBackgroundDaemonLost(th, target, run)
		return
	}
	if run.restart != nil && th.RunHandle == nil {
		a.dispatchQueuedMessage(nil, th, *run.restart)
	}
}

type backgroundQuestion struct {
	reply func([]agent.QuestionAnswer) bool
}

func (q backgroundQuestion) Pending() bool { return true }

func (q backgroundQuestion) Reply(answers []agent.QuestionAnswer) bool { return q.reply(answers) }

func (a *App) sendBackgroundAction(th *Thread, action remote.DesktopAction) bool {
	run := th.background
	id := action.ApprovalID + action.QuestionID
	if run == nil || run.actions[id] {
		return false
	}
	run.actions[id] = true
	go func() {
		if err := a.background.client.Action(run.ctx, run.id, action); err != nil {
			a.runOnUI(func() {
				if th.background == run && run.ctx.Err() == nil {
					delete(run.actions, id)
					a.pendingToast = a.tf("toast.agentError", map[string]any{"err": err.Error()})
				}
			})
		}
	}()
	return true
}

func (a *App) steerBackgroundRun(th *Thread, prompt QueuedMessage) {
	run := th.background
	if run.stop.Load() {
		a.enqueueMessage(th, prompt)
		return
	}
	monitoring := th.monitoringTasks()
	if prompt.PermissionMode != "" && prompt.PermissionMode != th.Mode {
		run.restart = &prompt
		th.RunHandle.Cancel()
		return
	}
	display := formatPromptDisplay(prompt.Text, prompt.QuotedRefs)
	text, images := buildAgentPromptWithAttachments(display, prompt.Attachments)
	id := remote.NewDesktopRunID()
	run.steering[id] = prompt
	var execution string
	if !codexGoalCommand(th, prompt.Text) {
		execution = firstNonEmptyStr(prompt.ID, "msg-u-"+id)
	}
	go func() {
		<-run.ready
		if run.ctx.Err() != nil {
			return
		}
		err := a.background.client.Action(run.ctx, run.id, remote.DesktopAction{
			Steer: &remote.DesktopSteer{ID: id, ExecutionID: execution, Text: display}, Prompt: text, Images: images,
		})
		if err == nil {
			return
		}
		a.runOnUI(func() {
			if run.ctx.Err() != nil || a.threadByID(th.ID) != th {
				return
			}
			delete(run.steering, id)
			if codexGoalCommand(th, prompt.Text) {
				if th.background == run {
					a.finishGoalControl(th, th.goalControlKey(prompt.Text))
				}
				a.pendingToast = a.t("goal.failed")
				return
			}
			if errors.Is(err, remote.ErrDesktopActionUnavailable) || errors.Is(err, remote.ErrDesktopRunMissing) {
				if monitoring && th.background == run {
					if prompt.ID == "" {
						prompt.ID = a.nextID("qm")
					}
					a.enqueueMessage(th, prompt)
					return
				}
				if prompt.asyncAnswer != nil {
					a.sendOrQueuePrompt(nil, th, prompt.Text, prompt.QuotedRefs, prompt.Attachments)
					return
				}
				switch {
				case th.background == run && !run.stop.Load():
					run.restart = &prompt
					th.RunHandle.Cancel()
				case th.RunHandle == nil:
					a.dispatchQueuedMessage(nil, th, prompt)
				default:
					a.enqueueMessage(th, prompt)
				}
				return
			}
			// A transport failure can leave delivery unconfirmed. Keep the
			// selection editable without automatically sending a second copy.
			if prompt.asyncAnswer != nil {
				prompt.asyncAnswer.Submitted = false
			}
			a.pendingToast = a.tf("toast.agentError", map[string]any{"err": err.Error()})
		})
	}()
}

func (a *App) applyBackgroundSteer(th *Thread, run *backgroundRun, steer remote.DesktopSteer) {
	// Steering advances the reply, but the provider may still need a decision
	// on a tool approval or question from an earlier reply in this run.
	if codexGoalCommand(th, steer.Text) {
		if th.background == run {
			a.finishGoalControl(th, th.goalControlKey(steer.Text))
		}
		delete(run.steering, steer.ID)
		return
	}
	previous := th.runningMessage
	index := slices.Index(th.Messages, previous)
	if previous == nil || index < 0 {
		return
	}
	previous.finishOutput()
	previous.recovery = nil
	prompt := run.steering[steer.ID]
	delete(run.steering, steer.ID)
	user := &Message{ID: "msg-u-" + steer.ID, IsUser: true, Text: steer.Text, SentAt: a.sidebarNow(), Attachments: prompt.Attachments}
	reply := &Message{ID: "msg-a-" + steer.ID, ThinkingLive: true}
	// A persisted steer pair is replaced only on exact journal ID matches.
	// New journal entries belong before any later, independent messages.
	at := index + 1
	if at+1 < len(th.Messages) && th.Messages[at].ID == user.ID && th.Messages[at+1].ID == reply.ID {
		user = th.Messages[at]
		reply.execution = th.Messages[at+1].execution
		th.Messages[at+1] = reply
		th.dirtyRow(at + 1)
	} else {
		th.savePrefix = min(th.savePrefix, index)
		th.Messages = slices.Insert(th.Messages, at, user, reply)
	}
	if reply.execution.ID == "" {
		reply.execution = core.NewExecution(firstNonEmptyStr(steer.ExecutionID, prompt.ID, user.ID), string(th.Provider), th.ModelID, th.ModelLabel, "")
	}
	previous.finishedAt = user.SentAt
	reply.startedAt = user.SentAt
	th.runningMessage = reply
	th.refreshRequestStatus()
	a.saveReply(th, previous)
	a.events().MessageCreated(th.ID, nil)
}

func backgroundReplies(th *Thread, first *Message) []*Message {
	if i := slices.Index(th.Messages, first); i >= 0 {
		last := slices.Index(th.Messages[i:], th.runningMessage)
		return th.Messages[i : i+max(last, 0)+1]
	}
	return nil
}

func (a *App) applyBackgroundDecision(th *Thread, first *Message, run *backgroundRun, ev remote.DesktopEvent) {
	delete(run.actions, ev.ApprovalID+ev.QuestionID)
	for _, reply := range backgroundReplies(th, first) {
		if ev.ApprovalID != "" {
			for _, ap := range reply.Approvals {
				if ap.HookApprovalID == ev.ApprovalID && ap.State == ApprovalPending {
					a.applyApprovalDecision(th, reply, ap, ev.Decision)
					return
				}
			}
		} else {
			for _, card := range reply.questionCards() {
				if card.QuestionID == ev.QuestionID && card.backgroundPending {
					a.applyQuestionDecision(th, card, ev.Answers, !ev.QuestionReply)
					return
				}
			}
		}
	}
}

// stopBackgroundBefore asks the service to stop active tasks before a caller
// removes their conversation records. Those records remain available if the
// desktop exits while the cancellation is still being delivered.
func (a *App) stopBackgroundBefore(proceed func(), threads ...*Thread) bool {
	var active []<-chan struct{}
	for _, th := range threads {
		if th.background != nil {
			active = append(active, th.background.done)
			th.RunHandle.Cancel()
		}
	}
	if len(active) == 0 {
		return false
	}
	ctx := a.background.ctx
	go func() {
		for _, done := range active {
			select {
			case <-done:
			case <-ctx.Done():
				return
			}
		}
		a.runOnUI(func() {
			if ctx.Err() == nil {
				proceed()
			}
		})
	}()
	return true
}

func (a *App) closeBackgroundThread(th *Thread) {
	if !th.IsDemo && a.background.client != nil {
		go a.background.client.CloseThread(th.ID)
	}
}
