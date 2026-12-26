package core

import (
	"context"
	"strings"

	"mycode/internal/contract/task"
	"mycode/internal/core/workflow"
	"mycode/internal/turnreview"
)

func workflowInput(ctx context.Context, host WorkflowHost, repo string, a workflow.Attempt) (*turnreview.Input, error) {
	if a.Node.CodeFrom == "" {
		return nil, nil
	}
	reader, ok := host.(ThreadPageBackend)
	if !ok || repo == "" || a.SourceThread == "" || a.SourceRun == "" {
		return nil, ErrWorkflowInvalid
	}
	th, err := reader.ThreadPage(ctx, a.SourceThread, 1, "")
	if err != nil || th.RepoID != repo || th.Status != "ready" || th.Workspace != "worktree" || len(th.Messages) == 0 || th.Messages[len(th.Messages)-1].Execution.ID != a.SourceRun {
		return nil, turnreview.ErrStale
	}
	input, err := turnreview.For(th.ProfilePath).Input(ctx, th.ID, a.SourceRun, expandHomeDir(th.WorktreePath))
	if err != nil || a.InputVersion != "" && input.Version != a.InputVersion {
		return nil, turnreview.ErrStale
	}
	input.Editable = a.Node.Stage == workflow.Repair
	return input, nil
}

// A review/verification node must leave the supplied code intact. A declared
// check additionally needs a matching tool exit on the final local version.
func validateWorkflowResult(ctx context.Context, host WorkflowHost, input *turnreview.Input, check string, r workflow.Result) workflow.Result {
	if r.Status != task.Succeeded || input == nil && check == "" {
		return r
	}
	fail := func(reason string) workflow.Result {
		r.Status, r.Reason, r.NoRetry, r.Reply = task.Failed, reason, true, ""
		return r
	}
	reader, ok := host.(ThreadPageBackend)
	if !ok {
		return fail("session_changed")
	}
	th, err := reader.ThreadPage(ctx, r.ThreadID, 1, "")
	if err != nil || th.Status != "ready" || len(th.Messages) == 0 || th.Messages[len(th.Messages)-1].Execution.ID != r.RunID {
		return fail("session_changed")
	}
	dir := expandHomeDir(th.WorktreePath)
	store := turnreview.For(th.ProfilePath)
	result, err := store.Result(ctx, r.ThreadID, r.RunID, dir)
	if err != nil || input != nil && !input.Editable && !input.Matches(ctx, dir) {
		return fail("session_changed")
	}
	if check != "" && (result.Check != check || result.ExitCode == nil || *result.ExitCode != 0 || result.Verified != result.Version) {
		return fail("check_failed")
	}
	return r
}

// A local, editable proposal. Producing one never reserves an agent or starts a run.
func DeliveryDraft(repo, provider, goal, check string, zh bool) (workflow.Spec, error) {
	goal, check = strings.TrimSpace(goal), strings.TrimSpace(check)
	if goal == "" || repo == "" || len(goal) > 16000 {
		return workflow.Spec{}, ErrWorkflowInvalid
	}
	label := func(cn, en string) string {
		if zh {
			return cn
		}
		return en
	}
	review := label("独立审查当前代码是否满足以下需求，列出问题和依据。保持代码不变。", "Review the current implementation independently against the requirements below. Report findings with evidence. Leave the code unchanged.")
	verify := label("验证当前实现，列出实际测试结果、未覆盖部分和供用户验收的步骤。保持代码不变，等待用户验收。", "Verify the implementation. Report actual results, gaps and acceptance steps for the user. Leave the code unchanged and await user review.")
	title := strings.Join(strings.Fields(goal), " ")
	spec := workflow.Spec{RepoID: repo, Title: string([]rune(title)[:min(52, len([]rune(title)))]), Parallelism: 1, Nodes: []workflow.Node{
		{ID: "implement", Provider: provider, Title: label("实现", "Implement"), Prompt: goal},
		{ID: "review", Provider: provider, Title: label("独立审查", "Independent review"), Prompt: review + "\n\n" + goal, DependsOn: []string{"implement"}, CodeFrom: "implement"},
		{ID: "verify", Provider: provider, Title: label("验证并交给用户验收", "Verify for user acceptance"), Prompt: verify + "\n\n" + goal, DependsOn: []string{"implement", "review"}, CodeFrom: "implement", Check: check},
	}}
	return spec, workflow.Validate(spec)
}
