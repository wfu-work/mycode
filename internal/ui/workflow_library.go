package mycodeui

import (
	"cmp"
	"encoding/json/v2"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"

	"mycode/internal/core/workflow"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

const (
	workflowJSONLimit         = 4 << 20
	workflowTemplateLimit     = 32
	workflowTemplatesPluginID = "mycode-workflow-templates"
)

// Preserve incomplete inputs, including an unfinished decimal. A draft must
// pass the normal validation path before it becomes an executable Spec.
type workflowDraftData struct {
	Title, Repo, Parallel, Priority, Tokens, Cost string
	Nodes                                         []workflowNodeData
}

type workflowNodeData struct {
	Stage, CodeFrom, Check                               string
	ID, Title, Provider, Model, Prompt, Retries, Timeout string
	Deps                                                 []string
	Share                                                bool
}

func (d *workflowDraft) data() workflowDraftData {
	raw := workflowDraftData{
		Title: d.title.Get(), Repo: d.repo.Get(), Parallel: d.parallel.Get(),
		Priority: d.priority.Get(), Tokens: d.tokens.Get(), Cost: d.cost.Get(),
	}
	for _, n := range d.nodes {
		raw.Nodes = append(raw.Nodes, workflowNodeData{Stage: n.stage, CodeFrom: n.codeFrom.Get(), Check: n.check.Get(),
			ID: n.id, Title: n.title.Get(), Provider: n.provider.Get(), Model: n.model.Get(),
			Prompt: n.prompt.Get(), Retries: n.retries.Get(), Timeout: n.timeout.Get(),
			Deps: slices.Clone(n.deps), Share: n.share.Get(),
		})
	}
	return raw
}

func workflowOptionalInt(n int) string {
	if n == 0 {
		return ""
	}
	return strconv.Itoa(n)
}

func draftFromWorkflow(spec workflow.Spec) *workflowDraft {
	raw := workflowDraftData{Title: spec.Title, Repo: spec.RepoID,
		Parallel: strconv.Itoa(cmp.Or(spec.Parallelism, workflow.DefaultParallelism)), Priority: strconv.Itoa(spec.Priority), Tokens: workflowOptionalInt(spec.TokenBudget)}
	if spec.CostBudgetUSD != 0 {
		raw.Cost = strconv.FormatFloat(spec.CostBudgetUSD, 'f', -1, 64)
	}
	for _, n := range spec.Nodes {
		raw.Nodes = append(raw.Nodes, workflowNodeData{
			Stage: n.Stage, CodeFrom: n.CodeFrom, Check: n.Check, ID: n.ID, Title: n.Title, Provider: n.Provider, Model: n.Model, Prompt: n.Prompt,
			Retries: strconv.Itoa(n.Retries), Timeout: workflowOptionalInt(n.TimeoutSeconds), Deps: n.DependsOn, Share: n.IncludeContext,
		})
	}
	return raw.draft()
}

func (d workflowDraftData) draft() *workflowDraft {
	out := &workflowDraft{
		title: ui.NewSignal(d.Title), repo: ui.NewSignal(d.Repo), priority: ui.NewSignal(d.Priority),
		parallel: ui.NewSignal(d.Parallel), tokens: ui.NewSignal(d.Tokens), cost: ui.NewSignal(d.Cost),
	}
	for _, n := range d.Nodes {
		out.nodes = append(out.nodes, &workflowNodeDraft{stage: n.Stage, codeFrom: ui.NewSignal(n.CodeFrom), check: ui.NewSignal(n.Check),
			id: n.ID, title: ui.NewSignal(n.Title), provider: ui.NewSignal(n.Provider), model: ui.NewSignal(n.Model),
			prompt: ui.NewSignal(n.Prompt), retries: ui.NewSignal(n.Retries), timeout: ui.NewSignal(n.Timeout),
			deps: slices.Clone(n.Deps), share: ui.NewSignal(n.Share),
		})
	}
	return out
}

func (d workflowDraftData) validGraph() bool {
	// Even an unfinished graph must have safe widget IDs and no cycles.
	var graph workflow.Spec
	for _, n := range d.Nodes {
		graph.Nodes = append(graph.Nodes, workflow.Node{ID: n.ID, DependsOn: n.Deps, Provider: "-", Prompt: "-"})
	}
	return workflow.Validate(graph) == nil
}

type workflowLibrary struct {
	path                                   string
	templates                              []workflow.Spec
	last                                   workflowDraftData
	revision                               atomic.Uint64
	loading, loadFailed, saving, importing bool
	draftPinned                            bool
	manage                                 bool
	replace                                *workflowDraft
	confirmDelete                          int // index + 1
	notice                                 string
}

var errWorkflowFile = errors.New("invalid workflow file")

func readWorkflowFile(path string, target any, limit int64) error {
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil {
		return err
	}
	if int64(len(data)) > limit {
		return errWorkflowFile
	}
	return json.Unmarshal(data, target, json.RejectUnknownMembers(true))
}

func writeWorkflowFile(path string, src any, limit int) error {
	data, err := json.Marshal(src)
	if err != nil {
		return err
	}
	if len(data) > limit {
		return errWorkflowFile
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".workflow-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(data); err == nil {
		err = f.Sync()
	}
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

func (a *App) openWorkflowLibrary(path string) {
	w := &a.workflows
	lib := &workflowLibrary{path: path}
	w.library = lib
	w.draft = a.newWorkflowDraft()
	if path == "" {
		return
	}
	lib.loading = true
	a.enqueuePersist(func() {
		var draft workflowDraftData
		var templates []workflow.Spec
		err := readWorkflowFile(path+".workflow-draft.json", &draft, workflowJSONLimit)
		present := !errors.Is(err, os.ErrNotExist)
		badDraft := present && (err != nil || !draft.validGraph())
		err = readWorkflowFile(path+".workflow-templates.json", &templates, workflowTemplateLimit*workflowJSONLimit)
		badTemplates := (err != nil && !errors.Is(err, os.ErrNotExist)) || len(templates) > workflowTemplateLimit ||
			slices.ContainsFunc(templates, func(spec workflow.Spec) bool { return workflow.Validate(spec) != nil })
		a.postOnUI(func() {
			if a.closing.Load() || w.library != lib || a.PrefsPath != path {
				return
			}
			lib.loading, lib.loadFailed = false, badDraft || badTemplates
			if !badTemplates {
				lib.templates = templates
			}
			if present && !badDraft && !lib.draftPinned {
				w.draft = draft.draft()
			}
			if lib.draftPinned {
				a.flushWorkflowDraft()
			} else {
				lib.last = ui.Untrack(w.draft.data)
			}
			bumpSig(w.rev)
		})
	})
}

// The desktop persistence queue serializes writes and drains on Close.
// Coalesce stale keystrokes while an earlier fsync is in progress.
func (a *App) flushWorkflowDraft() {
	w := &a.workflows
	lib := w.library
	if lib == nil || lib.path == "" || lib.loading || lib.loadFailed || w.draft == nil {
		return
	}
	a.persistWorkflowDraft(lib, ui.Untrack(w.draft.data))
}

func (a *App) persistWorkflowDraft(lib *workflowLibrary, raw workflowDraftData) {
	w := &a.workflows
	if reflect.DeepEqual(lib.last, raw) {
		return
	}
	lib.last = raw
	rev := lib.revision.Add(1)
	a.enqueuePersist(func() {
		if lib.revision.Load() != rev {
			return
		}
		if err := writeWorkflowFile(lib.path+".workflow-draft.json", raw, workflowJSONLimit); err != nil {
			a.postOnUI(func() {
				if !a.closing.Load() && w.library == lib && lib.revision.Load() == rev {
					lib.loadFailed = true
					w.problem = "workflow.saveFailed"
					bumpSig(w.rev)
				}
			})
		}
	})
}

func (a *App) writeWorkflowTemplates(next []workflow.Spec) {
	w := &a.workflows
	lib := w.library
	if lib.saving || lib.loadFailed {
		return
	}
	lib.saving = true
	lib.confirmDelete = 0
	bumpSig(w.rev)
	a.enqueuePersist(func() {
		var err error
		if lib.path != "" {
			err = writeWorkflowFile(lib.path+".workflow-templates.json", next, workflowTemplateLimit*workflowJSONLimit)
		}
		a.postOnUI(func() {
			if a.closing.Load() || w.library != lib {
				return
			}
			lib.saving = false
			if err != nil {
				w.problem = "workflow.saveFailed"
			} else {
				lib.templates = next
				w.problem = ""
			}
			bumpSig(w.rev)
		})
	})
}

func (a *App) saveWorkflowTemplate() {
	w := &a.workflows
	lib := w.library
	if len(lib.templates) >= workflowTemplateLimit {
		w.problem = "workflow.templateLimit"
		bumpSig(w.rev)
		return
	}
	spec, id, key := a.workflowSpecFromDraft(w.draft, false)
	if key != "" {
		w.selected, w.problem = id, key
		bumpSig(w.rev)
		return
	}
	a.writeWorkflowTemplates(append([]workflow.Spec{spec}, lib.templates...))
	if w.templateTab != nil {
		w.templateTab.Set(1)
	}
}

func (a *App) replaceWorkflowDraft(d *workflowDraft) {
	w := &a.workflows
	w.draft = d
	w.library.draftPinned = true
	w.library.manage = false
	w.library.replace = nil
	w.run.Set("")
	w.graphScroll.ScrollTo(0, 0)
	w.choose("")
	a.flushWorkflowDraft()
}

func (a *App) workflowTemplatesPluginEntry() *pluginSettingsEntry {
	for _, entry := range a.allPluginSettingsEntries() {
		if entry.PluginID == workflowTemplatesPluginID && entry.HasSDUI && entry.Tab != nil {
			cp := entry
			return &cp
		}
	}
	return nil
}

func (a *App) workflowTemplatesSettingsKey() string {
	if entry := a.workflowTemplatesPluginEntry(); entry != nil {
		return entry.Key
	}
	return ""
}

func (a *App) openWorkflowTemplatesPlugin() bool {
	key := a.workflowTemplatesSettingsKey()
	if key == "" {
		return false
	}
	w := &a.workflows
	if w.open != nil {
		w.open.Set(false)
	}
	a.OpenSettings()
	a.selectPluginSettingsEntry(key)
	a.Sync()
	return true
}

// loadWorkflowDraftFromPluginJSON validates a workflow.Spec JSON payload emitted
// by a plugin (e.g. mycode-workflow-templates), resolves any missing or
// unavailable node provider to the user's preferred installed agent, loads it
// into the native Workflow Panel draft editor, and opens the Workflow Panel
// without auto-starting execution.
func (a *App) loadWorkflowDraftFromPluginJSON(raw string) error {
	raw = strings.TrimSpace(raw)
	if raw == "" || len(raw) > workflowJSONLimit {
		return errWorkflowFile
	}
	var spec workflow.Spec
	if err := json.Unmarshal([]byte(raw), &spec, json.RejectUnknownMembers(true)); err != nil {
		return err
	}
	fallbackProvider := string(a.preferredAgent(a.selectableAgents()).Provider)
	for i := range spec.Nodes {
		prov := strings.TrimSpace(spec.Nodes[i].Provider)
		if prov == "" || strings.EqualFold(prov, "default") || strings.EqualFold(prov, "auto") || !a.canSelectAgent(Provider(prov)) {
			if fallbackProvider != "" {
				spec.Nodes[i].Provider = fallbackProvider
				spec.Nodes[i].Model = ""
			}
		}
	}
	if spec.Parallelism <= 0 {
		spec.Parallelism = workflow.DefaultParallelism
	}
	if err := workflow.Validate(spec); err != nil {
		return err
	}
	a.ShowSettings = false
	a.ShowPluginCenter = false
	a.markScreen()
	a.openWorkflowPanel()
	w := &a.workflows
	if w.library == nil {
		w.library = &workflowLibrary{path: a.PrefsPath}
	}
	w.background = false
	w.problem = ""
	a.replaceWorkflowDraft(draftFromWorkflow(spec))
	a.Sync()
	return nil
}

func (a *App) pickWorkflowFile(export *workflow.Spec) {
	w := &a.workflows
	lib := w.library
	if lib.importing {
		return
	}
	lib.importing = true
	lib.notice, w.problem = "", ""
	bumpSig(w.rev)
	pick, save, win := a.pickFilesFunc, a.saveFileFunc, a.Win
	title := a.t("workflow.importJSON")
	if export != nil {
		title = a.t("workflow.exportJSON")
	}
	go func() {
		const name = "workflow.json"
		filters := []mygo.FileFilter{{Name: "JSON", Extensions: []string{"json"}}}
		var path string
		var err error
		var imported workflow.Spec
		if export != nil {
			if save != nil {
				path, err = save(name)
			} else if win != nil {
				path, err = mygo.Dialog.Save(mygo.SaveDialogOptions{Parent: win, Title: title, DefaultPath: name, Filters: filters})
			}
			if err == nil && path != "" {
				err = writeWorkflowFile(path, *export, workflowJSONLimit)
			}
		} else {
			var paths []string
			if pick != nil {
				paths, err = pick()
			} else if win != nil {
				paths, err = mygo.Dialog.Open(mygo.OpenDialogOptions{Parent: win, Title: title, Filters: filters})
			}
			if err == nil && len(paths) > 0 && paths[0] != "" {
				path = paths[0]
				if err = readWorkflowFile(path, &imported, workflowJSONLimit); err == nil {
					err = workflow.Validate(imported)
				}
			}
		}
		a.postOnUI(func() {
			if a.closing.Load() || w.library != lib || lib.path != a.PrefsPath {
				return
			}
			lib.importing = false
			switch {
			case err != nil:
				w.problem = "workflow.fileError"
			case path == "": // dismissed the native picker
			case export != nil:
				lib.notice = "workflow.exported"
			default:
				lib.replace = draftFromWorkflow(imported)
			}
			bumpSig(w.rev)
		})
	}()
}
