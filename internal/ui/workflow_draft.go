package mycodeui

import (
	"cmp"
	"math"
	"slices"
	"strconv"
	"strings"

	"mycode/internal/core/workflow"

	"github.com/egoist/mygo/ui"
)

// Signals belong to the editor. The scheduler receives a detached specification
// so the draft can safely be edited again while an earlier run is in progress.
type workflowDraft struct {
	title, repo, parallel, tokens, cost, priority *ui.Signal[string]
	nodes                                         []*workflowNodeDraft
	serial                                        int
}

type workflowNodeDraft struct {
	stage                          string
	codeFrom, check                *ui.Signal[string]
	id                             string
	title, provider, model, prompt *ui.Signal[string]
	retries, timeout               *ui.Signal[string]
	deps                           []string
	share                          *ui.Signal[bool]
}

func (a *App) newWorkflowDraft() *workflowDraft {
	d := &workflowDraft{
		title: ui.NewSignal(""), repo: ui.NewSignal(""), priority: ui.NewSignal("0"),
		parallel: ui.NewSignal(strconv.Itoa(workflow.DefaultParallelism)),
		tokens:   ui.NewSignal(""), cost: ui.NewSignal(""),
	}
	d.add(a.preferredAgent(a.selectableAgents()).Provider, "")
	return d
}

func (d *workflowDraft) add(p Provider, parent string) string {
	// Imported IDs need not be consecutive, and can already include n1.
	var id string
	for {
		d.serial++
		id = "n" + strconv.Itoa(d.serial)
		if !slices.ContainsFunc(d.nodes, func(n *workflowNodeDraft) bool { return n.id == id }) {
			break
		}
	}
	n := &workflowNodeDraft{codeFrom: ui.NewSignal(""), check: ui.NewSignal(""),
		id:    id,
		title: ui.NewSignal(""), provider: ui.NewSignal(string(p)), model: ui.NewSignal(""), prompt: ui.NewSignal(""),
		retries: ui.NewSignal("0"), timeout: ui.NewSignal(""), share: ui.NewSignal(false),
	}
	if parent != "" {
		n.deps = []string{parent}
	}
	d.nodes = append(d.nodes, n)
	return n.id
}

func (d *workflowDraft) remove(id string) string {
	if len(d.nodes) > 1 {
		d.nodes = slices.DeleteFunc(d.nodes, func(n *workflowNodeDraft) bool { return n.id == id })
		for _, n := range d.nodes {
			n.unlink(id)
		}
	}
	return d.nodes[0].id
}

func (n *workflowNodeDraft) unlink(id string) {
	if n.codeFrom.Peek() == id {
		n.codeFrom.Set("")
	}
	n.deps = slices.DeleteFunc(n.deps, func(dep string) bool { return dep == id })
	if len(n.deps) == 0 {
		n.share.Set(false)
	}
}

// A task and its downstream closure cannot be its own prerequisites.
func (d *workflowDraft) downstream(id string) map[string]bool {
	blocked := map[string]bool{id: true}
	for changed := true; changed; {
		changed = false
		for _, n := range d.nodes {
			if !blocked[n.id] && slices.ContainsFunc(n.deps, func(dep string) bool { return blocked[dep] }) {
				blocked[n.id] = true
				changed = true
			}
		}
	}
	return blocked
}

func (a *App) workflowTaskName(i int, title string) string {
	return cmp.Or(strings.TrimSpace(title), a.tf("workflow.task", map[string]any{"number": i + 1}))
}

func (a *App) workflowGraphDraft(d *workflowDraft) []workflow.NodeState {
	nodes := make([]workflow.NodeState, len(d.nodes))
	for i, n := range d.nodes {
		nodes[i] = workflow.NodeState{
			ID: n.id, Title: a.workflowTaskName(i, n.title.Get()), Provider: n.provider.Get(), DependsOn: n.deps,
		}
	}
	return nodes
}

func readWorkflowInt(field *ui.Signal[string], fallback int) int {
	value := strings.TrimSpace(field.Peek())
	if value == "" {
		return fallback
	}
	n, err := strconv.Atoi(value)
	if err != nil {
		return -1
	}
	return n
}

func (a *App) workflowInput(d *workflowDraft) (workflow.Spec, string, string) {
	return a.workflowSpecFromDraft(d, true)
}

func (a *App) workflowSpecFromDraft(d *workflowDraft, forRun bool) (workflow.Spec, string, string) {
	spec := workflow.Spec{
		Title:  cmp.Or(strings.TrimSpace(d.title.Peek()), a.t("workflow.title")),
		RepoID: d.repo.Peek(), Parallelism: readWorkflowInt(d.parallel, workflow.DefaultParallelism), TokenBudget: readWorkflowInt(d.tokens, 0),
	}
	priority, err := strconv.Atoi(cmp.Or(strings.TrimSpace(d.priority.Peek()), "0"))
	if err != nil || priority < workflow.MinPriority || priority > workflow.MaxPriority {
		return spec, "", "workflow.priorityError"
	}
	spec.Priority = priority
	cost, err := strconv.ParseFloat(strings.ReplaceAll(cmp.Or(strings.TrimSpace(d.cost.Peek()), "0"), ",", "."), 64)
	if err != nil || math.IsNaN(cost) || math.IsInf(cost, 0) || cost < 0 || spec.TokenBudget < 0 || spec.Parallelism < 1 || spec.Parallelism > workflow.MaxParallelism {
		return spec, "", "workflow.limitsError"
	}
	spec.CostBudgetUSD = cost
	for i, n := range d.nodes {
		node := workflow.Node{Stage: n.stage, CodeFrom: n.codeFrom.Peek(), Check: strings.TrimSpace(n.check.Peek()),
			ID: n.id, Title: a.workflowTaskName(i, n.title.Peek()), Provider: n.provider.Peek(), Model: strings.TrimSpace(n.model.Peek()),
			Prompt: strings.TrimSpace(n.prompt.Peek()), DependsOn: slices.Clone(n.deps), IncludeContext: len(n.deps) > 0 && n.share.Peek(),
			Retries: readWorkflowInt(n.retries, 0), TimeoutSeconds: readWorkflowInt(n.timeout, 0),
		}
		if node.Prompt == "" || len(node.Prompt) > workflow.MaxPromptBytes {
			return spec, n.id, "workflow.promptError"
		}
		if forRun && !a.canSelectAgent(Provider(node.Provider)) {
			return spec, n.id, "cli.noAvailableAgent"
		}
		if node.Retries < 0 || node.Retries > workflow.MaxRetries || node.TimeoutSeconds < 0 || node.TimeoutSeconds > workflow.MaxTimeoutSeconds {
			return spec, n.id, "workflow.attemptError"
		}
		spec.Nodes = append(spec.Nodes, node)
	}
	if workflow.Validate(spec) != nil {
		return spec, "", "workflow.invalid"
	}
	return spec, "", ""
}
