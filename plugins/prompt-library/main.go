package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/wfu/mycode/sdk/plugin-go/sdui"
	"github.com/wfu/mycode/sdk/plugin-go/sidecar"
)

const (
	pluginID        = "mycode-prompt-library"
	kvCollection    = "templates"
	kvCustomListKey = "custom_v1"
)

type PromptTemplate struct {
	ID       string `json:"id"`
	Title    string `json:"title"`
	Category string `json:"category"`
	Body     string `json:"body"`
	BuiltIn  bool   `json:"built_in,omitempty"`
}

var builtinTemplates = []PromptTemplate{
	{
		ID:       "builtin-review",
		Title:    "PR Code Review",
		Category: "Review",
		Body:     "Review the current git diff thoroughly. Focus on correctness bugs, race conditions, error handling edge cases, and security issues. List findings by severity with exact file paths and minimal fix suggestions.",
		BuiltIn:  true,
	},
	{
		ID:       "builtin-rootcause",
		Title:    "Bug Root-Cause Investigation",
		Category: "Debug",
		Body:     "Reproduce and trace the root cause of this issue step by step before editing any code. Cite the exact failing condition, explain why it occurs, and propose the smallest safe fix with regression tests.",
		BuiltIn:  true,
	},
	{
		ID:       "builtin-refactor",
		Title:    "Safe Incremental Refactor Plan",
		Category: "Refactor",
		Body:     "Analyze this module for coupling, duplication, and unclear boundaries. Propose a small, behavior-preserving refactoring plan in ordered steps, keeping diffs minimal and verifying tests after each step.",
		BuiltIn:  true,
	},
	{
		ID:       "builtin-tests",
		Title:    "Table-Driven Unit Tests",
		Category: "Testing",
		Body:     "Write focused, deterministic unit tests for the recent changes covering happy paths, boundary conditions, and error branches. Avoid flaky sleeps or external network dependencies.",
		BuiltIn:  true,
	},
	{
		ID:       "builtin-commit",
		Title:    "Conventional Commit Summary",
		Category: "Git",
		Body:     "Inspect git status and git diff, then draft a concise Conventional Commits message (subject <= 72 chars + bullet summary of key behavioral changes).",
		BuiltIn:  true,
	},
}

type kvBackend interface {
	KVGet(ctx context.Context, collection, key string) ([]byte, int64, bool, error)
	KVPut(ctx context.Context, collection, key string, value []byte, expectedVer *int64, ttlSeconds int64) (int64, error)
}

type promptLibrary struct {
	mu     sync.Mutex
	kv     kvBackend
	custom []PromptTemplate
	loaded bool
}

func (pl *promptLibrary) loadLocked(ctx context.Context) {
	if pl.loaded || pl.kv == nil {
		return
	}
	pl.loaded = true
	raw, _, found, err := pl.kv.KVGet(ctx, kvCollection, kvCustomListKey)
	if err != nil || !found || len(raw) == 0 {
		return
	}
	var list []PromptTemplate
	if json.Unmarshal(raw, &list) == nil {
		pl.custom = list
	}
}

func (pl *promptLibrary) saveLocked(ctx context.Context) error {
	if pl.kv == nil {
		return nil
	}
	raw, err := json.Marshal(pl.custom)
	if err != nil {
		return err
	}
	_, err = pl.kv.KVPut(ctx, kvCollection, kvCustomListKey, raw, nil, 0)
	return err
}

func (pl *promptLibrary) allTemplates(ctx context.Context) []PromptTemplate {
	pl.mu.Lock()
	defer pl.mu.Unlock()
	pl.loadLocked(ctx)
	out := make([]PromptTemplate, 0, len(builtinTemplates)+len(pl.custom))
	out = append(out, pl.custom...)
	out = append(out, builtinTemplates...)
	return out
}

func (pl *promptLibrary) findByID(ctx context.Context, id string) (PromptTemplate, bool) {
	for _, tpl := range pl.allTemplates(ctx) {
		if tpl.ID == id {
			return tpl, true
		}
	}
	return PromptTemplate{}, false
}

func (pl *promptLibrary) addCustom(ctx context.Context, title, category, body string) (PromptTemplate, error) {
	title = strings.TrimSpace(title)
	category = strings.TrimSpace(category)
	body = strings.TrimSpace(body)
	if title == "" || body == "" {
		return PromptTemplate{}, fmt.Errorf("title and prompt content are required")
	}
	if category == "" {
		category = "Custom"
	}
	tpl := PromptTemplate{
		ID:       fmt.Sprintf("custom-%d", time.Now().UnixNano()),
		Title:    title,
		Category: category,
		Body:     body,
	}
	pl.mu.Lock()
	defer pl.mu.Unlock()
	pl.loadLocked(ctx)
	pl.custom = append([]PromptTemplate{tpl}, pl.custom...)
	if err := pl.saveLocked(ctx); err != nil {
		return PromptTemplate{}, err
	}
	return tpl, nil
}

func (pl *promptLibrary) deleteCustom(ctx context.Context, id string) bool {
	pl.mu.Lock()
	defer pl.mu.Unlock()
	pl.loadLocked(ctx)
	next := make([]PromptTemplate, 0, len(pl.custom))
	removed := false
	for _, tpl := range pl.custom {
		if tpl.ID == id {
			removed = true
			continue
		}
		next = append(next, tpl)
	}
	if !removed {
		return false
	}
	pl.custom = next
	_ = pl.saveLocked(ctx)
	return true
}

func renderTemplateList(templates []PromptTemplate) sdui.UINode {
	cards := make([]sdui.UINode, 0, len(templates))
	for _, tpl := range templates {
		tone := sdui.ToneAccent
		if tpl.BuiltIn {
			tone = sdui.ToneNeutral
		}
		actions := []sdui.UINode{
			sdui.Button("btn-insert-"+tpl.ID, "Insert into Composer", "primary", "insert:"+tpl.ID),
			sdui.Button("btn-copy-"+tpl.ID, "Copy", "secondary", "copy:"+tpl.ID),
		}
		if !tpl.BuiltIn {
			actions = append(actions, sdui.Button("btn-del-"+tpl.ID, "Delete", "ghost", "delete:"+tpl.ID))
		}
		cards = append(cards, sdui.Card("tpl-card-"+tpl.ID, tpl.Title, "",
			sdui.Row("tpl-meta-"+tpl.ID, 6, "between", "center",
				sdui.Badge("tpl-cat-"+tpl.ID, tpl.Category, tone),
				sdui.Row("tpl-acts-"+tpl.ID, 6, "end", "center", actions...),
			),
			sdui.Text("tpl-body-"+tpl.ID, tpl.Body, 12, true),
		))
	}
	return sdui.Column("prompt-list", 10, cards...)
}

func renderLibraryPage(templates []PromptTemplate) sdui.UINode {
	customCount := 0
	for _, tpl := range templates {
		if !tpl.BuiltIn {
			customCount++
		}
	}
	return sdui.Column("prompt-page-root", 14,
		sdui.Row("prompt-hdr", 8, "between", "center",
			sdui.Text("prompt-title", "Prompt Template Library", 15, false),
			sdui.Badge("prompt-count", fmt.Sprintf("%d templates (%d custom)", len(templates), customCount), sdui.ToneAccent),
		),
		sdui.Card("prompt-create-card", "New Custom Template", "Saved in isolated plugin KV storage",
			sdui.Grid("prompt-create-grid", 2, 8,
				sdui.Input("in-title", "title", "Title", "e.g. Security Audit", ""),
				sdui.Input("in-cat", "category", "Category", "e.g. Security / Review / Docs", ""),
			),
			sdui.Input("in-body", "body", "Prompt Body", "Write reusable instructions for your coding agent...", ""),
			sdui.Row("prompt-create-acts", 8, "end", "center",
				sdui.Button("btn-create", "Save Template", "primary", "create_template"),
			),
		),
		renderTemplateList(templates),
	)
}

func buildServer(in io.Reader, out io.Writer, kvOverride kvBackend) *sidecar.Server {
	srv := sidecar.NewServer(in, out)
	var kv kvBackend = srv.Host()
	if kvOverride != nil {
		kv = kvOverride
	}
	lib := &promptLibrary{kv: kv}

	srv.HandleUI(
		func(ctx context.Context, req sdui.ViewRequest) (*sdui.UIResponse, error) {
			if req.Kind == "slot" || req.SlotID == sdui.SlotChatComposerToolbar {
				root := sdui.Button("slot-open-prompts", "Prompts", "ghost", "open_library")
				return &sdui.UIResponse{Root: &root}, nil
			}
			root := renderLibraryPage(lib.allTemplates(ctx))
			return &sdui.UIResponse{Root: &root}, nil
		},
		func(ctx context.Context, ev sdui.UIEvent) (*sdui.UIResponse, error) {
			switch {
			case ev.ActionID == "open_library":
				return &sdui.UIResponse{
					OpenPluginTab: &sdui.PluginTabTarget{PluginID: pluginID, Route: "prompts"},
				}, nil
			case strings.HasPrefix(ev.ActionID, "insert:"):
				id := strings.TrimPrefix(ev.ActionID, "insert:")
				tpl, ok := lib.findByID(ctx, id)
				if !ok {
					return &sdui.UIResponse{Toast: &sdui.ToastMessage{Text: "Template not found", Tone: sdui.ToneWarning}}, nil
				}
				return &sdui.UIResponse{
					InsertPrompt: tpl.Body,
					Toast:        &sdui.ToastMessage{Text: "Inserted prompt: " + tpl.Title, Tone: sdui.ToneSuccess},
				}, nil
			case strings.HasPrefix(ev.ActionID, "copy:"):
				id := strings.TrimPrefix(ev.ActionID, "copy:")
				tpl, ok := lib.findByID(ctx, id)
				if !ok {
					return &sdui.UIResponse{Toast: &sdui.ToastMessage{Text: "Template not found", Tone: sdui.ToneWarning}}, nil
				}
				return &sdui.UIResponse{
					CopyText: tpl.Body,
					Toast:    &sdui.ToastMessage{Text: "Copied prompt: " + tpl.Title, Tone: sdui.ToneSuccess},
				}, nil
			case ev.ActionID == "create_template":
				title, _ := ev.FormValues["title"].(string)
				cat, _ := ev.FormValues["category"].(string)
				body, _ := ev.FormValues["body"].(string)
				tpl, err := lib.addCustom(ctx, title, cat, body)
				if err != nil {
					return &sdui.UIResponse{Toast: &sdui.ToastMessage{Text: err.Error(), Tone: sdui.ToneDanger}}, nil
				}
				root := renderLibraryPage(lib.allTemplates(ctx))
				return &sdui.UIResponse{
					Root:  &root,
					Toast: &sdui.ToastMessage{Text: "Saved template: " + tpl.Title, Tone: sdui.ToneSuccess},
				}, nil
			case strings.HasPrefix(ev.ActionID, "delete:"):
				id := strings.TrimPrefix(ev.ActionID, "delete:")
				if !lib.deleteCustom(ctx, id) {
					return &sdui.UIResponse{Toast: &sdui.ToastMessage{Text: "Template not found", Tone: sdui.ToneWarning}}, nil
				}
				root := renderLibraryPage(lib.allTemplates(ctx))
				return &sdui.UIResponse{
					Root:  &root,
					Toast: &sdui.ToastMessage{Text: "Deleted custom template", Tone: sdui.ToneNeutral},
				}, nil
			default:
				return &sdui.UIResponse{}, nil
			}
		},
	)
	return srv
}

func main() {
	srv := buildServer(os.Stdin, os.Stdout, nil)
	_ = srv.Serve(context.Background())
}
