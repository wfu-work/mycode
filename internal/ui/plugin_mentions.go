package mycodeui

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"mycode/internal/agent"
	"mycode/internal/components"
	"mycode/internal/contract/plugin"
	"mycode/internal/core"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// AttachedMention represents one selected plugin @mention chip attached to a composer draft.
type AttachedMention struct {
	PluginID        string
	Prefix          string
	ID              string
	Token           string
	Label           string
	ContextMarkdown string
}

type mentionTabState struct {
	lastKey string
	seq     int64
	loading *ui.Signal[bool]
	rev     *ui.Signal[int]
	items   []plugin.MentionItem
}

func (a *App) mentionStateForTab(tabID string) *mentionTabState {
	if a.pluginUI.mentions == nil {
		a.pluginUI.mentions = make(map[string]*mentionTabState)
	}
	st, ok := a.pluginUI.mentions[tabID]
	if !ok {
		st = &mentionTabState{
			loading: ui.NewSignal(false),
			rev:     ui.NewSignal(0),
		}
		a.pluginUI.mentions[tabID] = st
	}
	return st
}

func (st *mentionTabState) setItems(items []plugin.MentionItem) {
	st.items = items
	st.rev.Set(st.rev.Peek() + 1)
}

// parseActiveMentionToken inspects the trailing token of input for an active @mention
// expression (e.g. "@", "@issue", "@issue:", "@issue:auth", "@doc:mcp").
func parseActiveMentionToken(input string) (prefix, query string, startIdx int, ok bool) {
	return core.ParseActiveMentionToken(input)
}

func (a *App) ensureMentionResults(tab *ChatTab, t *Thread, prefix, query string) *mentionTabState {
	st := a.mentionStateForTab(tab.ID)
	key := prefix + "\x00" + query
	if st.lastKey == key {
		return st
	}
	st.lastKey = key
	st.seq++
	reqSeq := st.seq

	req := plugin.MentionSearchRequest{
		Prefix: prefix,
		Query:  query,
		Limit:  8,
	}
	if t != nil {
		req.ThreadID = t.ID
		req.WorktreePath = t.WorktreePath
		if r := a.repoByID(t.RepoID); r != nil {
			req.RepoPath = r.Path
		}
	} else if tab != nil && tab.NewSessionMode == NewSessionMainRepo && len(a.Repos) > 0 {
		r := a.Repos[tab.NewRepoIdx%len(a.Repos)]
		req.RepoPath = r.Path
		req.WorktreePath = r.Path
	}

	mgr := a.Plugins
	if mgr == nil || mgr.SafeMode() {
		st.loading.Set(false)
		st.setItems(nil)
		return st
	}

	if a.Win != nil {
		st.loading.Set(true)
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			items, _ := mgr.SearchMentions(ctx, req)
			cancel()
			a.runOnUI(func() {
				if st.seq != reqSeq {
					return
				}
				st.loading.Set(false)
				st.setItems(items)
			})
		}()
		return st
	}

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	items, _ := mgr.SearchMentions(ctx, req)
	cancel()
	st.loading.Set(false)
	st.setItems(items)
	return st
}

func (a *App) attachMentionItem(tab *ChatTab, t *Thread, item plugin.MentionItem, tokenStart int, composerSig *ui.Signal[string]) {
	if tab == nil {
		return
	}
	ctxMD := strings.TrimSpace(item.ContextMarkdown)
	if ctxMD == "" && a.Plugins != nil && item.PluginID != "" {
		workDir := ""
		if t != nil {
			workDir = t.WorktreePath
		}
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		res, err := a.Plugins.ResolveMention(ctx, item.PluginID, plugin.MentionResolveRequest{
			Prefix:       item.Prefix,
			ID:           item.ID,
			Token:        item.Token,
			WorktreePath: workDir,
		})
		cancel()
		if err == nil && res != nil {
			ctxMD = strings.TrimSpace(res.ContextMarkdown)
		}
	}

	tok := strings.TrimSpace(item.Token)
	if tok == "" {
		tok = item.Prefix + ":" + item.ID
	}
	dup := slices.ContainsFunc(tab.MentionChips, func(m AttachedMention) bool {
		return m.Token == tok
	})
	if !dup {
		tab.MentionChips = append(tab.MentionChips, AttachedMention{
			PluginID:        item.PluginID,
			Prefix:          item.Prefix,
			ID:              item.ID,
			Token:           tok,
			Label:           item.Label,
			ContextMarkdown: ctxMD,
		})
	}

	cur := tab.ComposerInput
	if t == nil {
		cur = tab.NewPrompt
	}
	if composerSig != nil {
		cur = composerSig.Peek()
	}
	if tokenStart >= 0 && tokenStart <= len(cur) {
		next := strings.TrimRight(cur[:tokenStart], " ")
		if next != "" {
			next += " "
		}
		if t == nil {
			tab.NewPrompt = next
		} else {
			tab.ComposerInput = next
		}
		if composerSig != nil {
			composerSig.Set(next)
		}
	}
	if st := a.mentionStateForTab(tab.ID); st != nil {
		st.lastKey = ""
		st.setItems(nil)
	}
	a.markChat()
}

func (a *App) removeMentionChipFromTab(tab *ChatTab, token string) {
	if tab == nil {
		return
	}
	tab.MentionChips = slices.DeleteFunc(tab.MentionChips, func(m AttachedMention) bool {
		return m.Token == token
	})
}

func (a *App) renderMentionChips(pal components.Palette, tab *ChatTab) {
	if tab == nil || len(tab.MentionChips) == 0 {
		return
	}
	for _, mc := range tab.MentionChips {
		chip := mc
		components.RemovableChip(pal, "mention-chip-"+tab.ID+"-"+chip.Token, "@"+chip.Token, icons.closeX).
			OnClick(func() {
				a.removeMentionChipFromTab(tab, chip.Token)
				a.markChat()
			})
	}
}

type builtinMentionOption struct {
	Ref   string
	Label string
}

func (a *App) builtinMentionOptions(tab *ChatTab, t *Thread, prefix, query string) []builtinMentionOption {
	if prefix != "" {
		return nil
	}
	q := strings.ToLower(strings.TrimSpace(query))
	var out []builtinMentionOption
	if a.tabCanAttachGitDiff(tab, t) {
		label := a.t("chat.contextGitDiff")
		if q == "" || strings.Contains("git-diff", q) || strings.Contains(strings.ToLower(label), q) {
			out = append(out, builtinMentionOption{Ref: "git-diff", Label: label})
		}
	}
	if t != nil {
		const maxFiles = 5
		added := 0
		for _, f := range t.Files {
			if f == nil || strings.TrimSpace(f.Path) == "" {
				continue
			}
			if q == "" || strings.Contains(strings.ToLower(f.Path), q) {
				out = append(out, builtinMentionOption{Ref: f.Path, Label: f.Path})
				added++
				if added >= maxFiles {
					break
				}
			}
		}
	}
	return out
}

func (a *App) renderMentionMenu(pal components.Palette, pane *ChatPane, tab *ChatTab, t *Thread, composerSig *ui.Signal[string]) {
	if tab == nil || composerSig == nil {
		return
	}
	cur := composerSig.Get()
	prefix, query, tokenStart, ok := parseActiveMentionToken(cur)
	if !ok {
		return
	}

	type mentionProviderPill struct {
		PluginID string
		Prefix   string
	}
	var providers []mentionProviderPill
	if a.Plugins != nil && !a.Plugins.SafeMode() {
		for _, p := range a.Plugins.MentionProviders() {
			pf := strings.TrimPrefix(strings.TrimSpace(p.Spec.Prefix), "@")
			if pf != "" {
				providers = append(providers, mentionProviderPill{PluginID: p.PluginID, Prefix: pf})
			}
		}
	}
	builtins := a.builtinMentionOptions(tab, t, prefix, query)

	// Only activate when user typed bare "@", a matching built-in ref, a matching plugin prefix "@issue...", or "@prefix:query".
	matchedPluginPrefix := false
	if len(providers) > 0 {
		if prefix != "" || query == "" {
			matchedPluginPrefix = true
		} else {
			for _, p := range providers {
				if strings.HasPrefix(strings.ToLower(p.Prefix), query) {
					matchedPluginPrefix = true
					break
				}
			}
		}
	}
	if !matchedPluginPrefix && len(builtins) == 0 {
		return
	}

	var st *mentionTabState
	if matchedPluginPrefix {
		st = a.ensureMentionResults(tab, t, prefix, query)
	}

	components.Card(pal).Key("mention-menu-"+tab.ID).Style(style.Width(style.Fill), style.Padding(8), style.Gap(6), components.PopoverUpTransition).Children(func() {
		// Header + prefix pills
		ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Justify(style.SpaceBetween), style.Gap(8), style.Wrap(true)).Children(func() {
			ui.Text(a.t("chat.mentionsTitle")).
				Style(style.FontSize(11), style.FontWeight(components.WeightMedium), style.TextColor(pal.TextMuted))
			if len(providers) > 0 {
				ui.Row().Style(style.Gap(4), style.Align(style.Center), style.Wrap(true)).Children(func() {
					for _, p := range providers {
						prov := p
						pf := prov.Prefix
						active := strings.EqualFold(prefix, pf)
						components.GhostButton(pal, "@"+pf+":", nil, pal.TextSecondary, active).
							Key("mention-prefix-" + tab.ID + "-" + prov.PluginID + "-" + pf).
							OnClick(func() {
								a.focusPane(pane)
								base := cur[:tokenStart]
								next := base + "@" + pf + ":"
								if t == nil {
									tab.NewPrompt = next
								} else {
									tab.ComposerInput = next
								}
								composerSig.Set(next)
								a.markChat()
							})
					}
				})
			}
		})

		for idx, opt := range builtins {
			b := opt
			row := ui.ButtonBase().Key(fmt.Sprintf("mention-builtin-%s-%d", tab.ID, idx)).
				Label("@"+b.Ref+" "+b.Label).
				Style(
					style.Width(style.Fill),
					style.Padding(6, 8),
					style.Radius(8),
					style.Justify(style.SpaceBetween),
					style.Align(style.Center),
					style.Gap(10),
					style.Cursor(style.CursorPointer),
					style.Hover(style.Background(pal.SurfaceHover)),
					components.HoverTransition,
				).
				OnClick(func() {
					a.focusPane(pane)
					a.addQuoteRefToTab(tab, b.Ref)
					if tokenStart >= 0 && tokenStart <= len(cur) {
						next := strings.TrimRight(cur[:tokenStart], " ")
						if next != "" {
							next += " "
						}
						if t == nil {
							tab.NewPrompt = next
						} else {
							tab.ComposerInput = next
						}
						composerSig.Set(next)
					}
					a.markChat()
				})
			row.Children(func() {
				ui.Row().Style(style.Gap(8), style.Align(style.Center), style.Grow(1), style.MinWidth(0)).Children(func() {
					components.Badge(pal.SurfaceMuted, pal.Link, "@"+b.Ref)
					if b.Label != "" && b.Label != b.Ref {
						ui.Text(b.Label).Style(style.FontSize(12), style.FontWeight(components.WeightMedium), style.TextColor(pal.Text), style.SingleLine(true), style.Grow(1), style.MinWidth(0))
					}
				})
			})
		}

		if st != nil {
			ui.Dynamic(func() {
				loading := st.loading.Get()
				_ = st.rev.Get()
				items := st.items
				if loading && len(items) == 0 && len(builtins) == 0 {
					ui.Row().Style(style.Padding(6, 8), style.Gap(6), style.Align(style.Center)).Children(func() {
						ui.Spinner().Style(style.FontSize(11), style.TextColor(pal.TextMuted))
						ui.Text(a.t("chat.mentionsSearching")).Style(style.FontSize(11.5), style.TextColor(pal.TextMuted))
					})
					return
				}
				if len(items) == 0 {
					if len(builtins) == 0 {
						ui.Text(a.t("chat.mentionsEmpty")).
							Style(style.FontSize(11.5), style.TextColor(pal.TextMuted), style.Padding(4, 8))
					}
					return
				}
				for idx, it := range items {
					item := it
					row := ui.ButtonBase().Key(fmt.Sprintf("mention-opt-%s-%s-%d", tab.ID, item.Token, idx)).
						Label("@"+item.Token+" "+item.Label).
						Style(
							style.Width(style.Fill),
							style.Padding(6, 8),
							style.Radius(8),
							style.Justify(style.SpaceBetween),
							style.Align(style.Center),
							style.Gap(10),
							style.Cursor(style.CursorPointer),
							style.Hover(style.Background(pal.SurfaceHover)),
							components.HoverTransition,
						).
						OnClick(func() {
							a.focusPane(pane)
							a.attachMentionItem(tab, t, item, tokenStart, composerSig)
						})
					row.Children(func() {
						ui.Row().Style(style.Gap(8), style.Align(style.Center), style.Grow(1), style.MinWidth(0)).Children(func() {
							components.Badge(pal.SurfaceMuted, pal.Link, "@"+item.Token)
							ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(1)).Children(func() {
								ui.Text(item.Label).Style(style.FontSize(12), style.FontWeight(components.WeightMedium), style.TextColor(pal.Text), style.SingleLine(true))
								if item.Subtitle != "" {
									ui.Text(item.Subtitle).Style(style.FontSize(11), style.TextColor(pal.TextMuted), style.SingleLine(true))
								}
							})
						})
						if item.Badge != "" {
							components.Badge(pal.SurfaceMuted, pal.TextSecondary, item.Badge)
						}
					})
				}
			})
		}
	})
}

func formatMentionContextBlocks(chips []AttachedMention) string {
	if len(chips) == 0 {
		return ""
	}
	refs := make([]core.MentionRef, 0, len(chips))
	for _, c := range chips {
		refs = append(refs, core.MentionRef{
			PluginID:        c.PluginID,
			Prefix:          c.Prefix,
			ID:              c.ID,
			Token:           c.Token,
			Label:           c.Label,
			ContextMarkdown: c.ContextMarkdown,
		})
	}
	return core.FormatMentionContextBlocks(refs)
}

func attachedMentionsFromCore(refs []core.MentionRef) []AttachedMention {
	if len(refs) == 0 {
		return nil
	}
	out := make([]AttachedMention, 0, len(refs))
	for _, r := range refs {
		out = append(out, AttachedMention{
			PluginID:        r.PluginID,
			Prefix:          r.Prefix,
			ID:              r.ID,
			Token:           r.Token,
			Label:           r.Label,
			ContextMarkdown: r.ContextMarkdown,
		})
	}
	return out
}

func (a *App) tryInvokePluginComposerCommand(tab *ChatTab, t *Thread, text string) (handled bool, rewrittenPrompt string) {
	if a.Plugins == nil || a.Plugins.SafeMode() {
		return false, text
	}
	name, args := agent.SplitSlashCommand(text)
	if name == "" {
		return false, text
	}
	var targetPlugin string
	for _, cmd := range a.Plugins.ComposerCommands() {
		if strings.EqualFold(strings.TrimPrefix(cmd.Spec.Name, "/"), name) {
			targetPlugin = cmd.PluginID
			break
		}
	}
	if targetPlugin == "" {
		return false, text
	}
	req := plugin.ComposerCommandInvokeRequest{
		Name: name,
		Args: args,
	}
	if t != nil {
		req.ThreadID = t.ID
		req.WorktreePath = t.WorktreePath
	} else if tab != nil && tab.NewSessionMode == NewSessionMainRepo && len(a.Repos) > 0 {
		r := a.Repos[tab.NewRepoIdx%len(a.Repos)]
		req.WorktreePath = r.Path
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	resp, err := a.Plugins.InvokeComposerCommand(ctx, targetPlugin, req)
	cancel()
	if err != nil {
		a.toast(err.Error())
		return true, ""
	}
	if resp == nil || !resp.Handled {
		return false, text
	}
	if resp.Toast != nil && strings.TrimSpace(resp.Toast.Text) != "" {
		a.toast(strings.TrimSpace(resp.Toast.Text))
	}
	if resp.OpenPluginTab != nil {
		a.OpenPluginTab(resp.OpenPluginTab.PluginID, resp.OpenPluginTab.Route)
	}
	if resp.OpenInspector != nil {
		a.OpenPluginInspector(resp.OpenInspector.PluginID, resp.OpenInspector.PanelID)
	}
	if strings.TrimSpace(resp.Prompt) != "" {
		return false, strings.TrimSpace(resp.Prompt)
	}
	if tab != nil {
		tab.slashMenuForced = false
		if t == nil {
			tab.NewPrompt = ""
			tab.ensureNewPromptSig().Set("")
		} else {
			tab.ComposerInput = ""
			tab.ensureComposerSig().Set("")
		}
	}
	return true, ""
}
