package mycodeui

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"

	"mycode/internal/agent"
	"mycode/internal/components"
	"mycode/internal/contract/plugin"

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
	if input == "" {
		return "", "", 0, false
	}
	// Do not trigger if trailing char is whitespace.
	runes := []rune(input)
	if unicode.IsSpace(runes[len(runes)-1]) {
		return "", "", 0, false
	}
	// Find start of trailing whitespace-delimited token.
	idx := strings.LastIndexFunc(input, unicode.IsSpace)
	tokenStart := idx + 1
	tok := input[tokenStart:]
	if !strings.HasPrefix(tok, "@") {
		return "", "", 0, false
	}
	body := tok[1:]
	if body == "" {
		return "", "", tokenStart, true
	}
	if colon := strings.IndexByte(body, ':'); colon >= 0 {
		return strings.ToLower(strings.TrimSpace(body[:colon])), strings.TrimSpace(body[colon+1:]), tokenStart, true
	}
	return "", strings.ToLower(strings.TrimSpace(body)), tokenStart, true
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
	if composerSig != nil {
		cur = composerSig.Peek()
	}
	if tokenStart >= 0 && tokenStart <= len(cur) {
		next := strings.TrimRight(cur[:tokenStart], " ")
		if next != "" {
			next += " "
		}
		tab.ComposerInput = next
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

func (a *App) renderMentionMenu(pal components.Palette, pane *ChatPane, tab *ChatTab, t *Thread, composerSig *ui.Signal[string]) {
	if tab == nil || composerSig == nil || a.Plugins == nil || a.Plugins.SafeMode() {
		return
	}
	providers := a.Plugins.MentionProviders()
	if len(providers) == 0 {
		return
	}
	cur := composerSig.Get()
	prefix, query, tokenStart, ok := parseActiveMentionToken(cur)
	if !ok {
		return
	}

	// Only activate when user typed bare "@", a matching prefix "@issue...", or "@prefix:query".
	matchedPrefix := prefix != ""
	if !matchedPrefix {
		if query == "" {
			matchedPrefix = true
		} else {
			for _, p := range providers {
				if strings.HasPrefix(strings.ToLower(p.Spec.Prefix), query) {
					matchedPrefix = true
					break
				}
			}
		}
	}
	if !matchedPrefix {
		return
	}

	st := a.ensureMentionResults(tab, t, prefix, query)

	components.Card(pal).Key("mention-menu-"+tab.ID).Style(style.Width(style.Fill), style.Padding(8), style.Gap(6)).Children(func() {
		// Header + prefix pills
		ui.Row().Style(style.Width(style.Fill), style.Align(style.Center), style.Justify(style.SpaceBetween), style.Gap(8), style.Wrap(true)).Children(func() {
			ui.Text(a.t("chat.mentionsTitle")).
				Style(style.FontSize(11), style.FontWeight(components.WeightMedium), style.TextColor(pal.TextMuted))
			ui.Row().Style(style.Gap(4), style.Align(style.Center), style.Wrap(true)).Children(func() {
				for _, p := range providers {
					prov := p
					pf := strings.TrimPrefix(strings.TrimSpace(prov.Spec.Prefix), "@")
					active := strings.EqualFold(prefix, pf)
					components.GhostButton(pal, "@"+pf+":", nil, pal.TextSecondary, active).
						Key("mention-prefix-" + tab.ID + "-" + prov.PluginID + "-" + pf).
						OnClick(func() {
							a.focusPane(pane)
							base := cur[:tokenStart]
							next := base + "@" + pf + ":"
							tab.ComposerInput = next
							composerSig.Set(next)
							a.markChat()
						})
				}
			})
		})

		ui.Dynamic(func() {
			loading := st.loading.Get()
			_ = st.rev.Get()
			items := st.items
			if loading && len(items) == 0 {
				ui.Row().Style(style.Padding(6, 8), style.Gap(6), style.Align(style.Center)).Children(func() {
					ui.Spinner().Style(style.FontSize(11), style.TextColor(pal.TextMuted))
					ui.Text(a.t("chat.mentionsSearching")).Style(style.FontSize(11.5), style.TextColor(pal.TextMuted))
				})
				return
			}
			if len(items) == 0 {
				ui.Text(a.t("chat.mentionsEmpty")).
					Style(style.FontSize(11.5), style.TextColor(pal.TextMuted), style.Padding(4, 8))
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
	})
}

func formatMentionContextBlocks(chips []AttachedMention) string {
	var parts []string
	for _, c := range chips {
		if md := strings.TrimSpace(c.ContextMarkdown); md != "" {
			parts = append(parts, fmt.Sprintf("<context ref=\"@%s\">\n%s\n</context>", c.Token, md))
		}
	}
	if len(parts) == 0 {
		return ""
	}
	return strings.Join(parts, "\n\n") + "\n\n"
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
		tab.ComposerInput = ""
		tab.ensureComposerSig().Set("")
	}
	return true, ""
}
