package mycodeui

import (
	"mycode/internal/components"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Suggestions are transient, per tab, and never part of a saved draft.
type composerSuggestion struct {
	threadID, messageID string
	prompts             []string
}

func (tab *ChatTab) promptSignal() *ui.Signal[*composerSuggestion] {
	if tab.nextPrompt == nil {
		tab.nextPrompt = ui.NewSignal[*composerSuggestion](nil)
	}
	return tab.nextPrompt
}

func (tab *ChatTab) clearNextPrompt() {
	if tab.nextPrompt != nil && tab.nextPrompt.Peek() != nil {
		tab.nextPrompt.Set(nil)
	}
}

func (a *App) emptyForPrompt(tab *ChatTab, t *Thread) bool {
	return tab.ThreadID == t.ID && tab.ComposerInput == "" && tab.ensureComposerSig().Peek() == "" &&
		tab.edit == nil && tab.pendingSwitch == nil && !tab.slashMenuForced &&
		len(tab.Attachments) == 0 && len(tab.QuotedRefs) == 0 && len(tab.MentionChips) == 0 &&
		!a.isVoiceActiveForTab(tab.ID)
}

// Called after queue advancement and question resolution, never for streamed
// partial answers. A foreground or background turn can finish in another tab.
func (a *App) offerNextPrompt(t *Thread, m *Message) {
	if a.DisableNextPrompt || m.workflow != nil || m.IsUser || m.ID == "" || m.ThinkingLive ||
		t.Status != StatusReady || len(t.Queue) > 0 || len(t.Messages) == 0 || t.Messages[len(t.Messages)-1] != m {
		return
	}
	if card, _ := t.findQuestion(""); card != nil {
		return
	}
	var hint *composerSuggestion
	for _, pane := range a.Panes {
		for _, tab := range pane.Tabs {
			if !a.emptyForPrompt(tab, t) {
				continue
			}
			if hint == nil {
				prompts := nextPrompts(a.currentLocaleTag(), lastUserPrompt(t), displayMessageText(t, m), m.PlanSteps, m.Suggestions)
				if len(prompts) == 0 {
					return
				}
				hint = &composerSuggestion{t.ID, m.ID, prompts}
			}
			tab.promptSignal().Set(hint)
		}
	}
}

// Both the paint and acceptance paths check the current editor and turn.
// A mouse-up from a stale frame must not apply to a different response.
func (a *App) currentPrompt(tab *ChatTab, t *Thread) *composerSuggestion {
	hint := tab.promptSignal().Get()
	if hint == nil || a.DisableNextPrompt || hint.threadID != t.ID {
		return nil
	}
	a.trackChat(&t.turnRev)
	voice, _, _ := a.ensureVoiceSignals()
	voice.Get()
	if tab.ensureComposerSig().Get() != "" || !a.emptyForPrompt(tab, t) || t.Status != StatusReady ||
		t.RunHandle != nil || len(t.tasks) > 0 || len(t.Queue) > 0 || len(t.Messages) == 0 {
		return nil
	}
	m := t.Messages[len(t.Messages)-1]
	if m.ID != hint.messageID || m.ThinkingLive || m.outcome != "" || m.IsUser {
		return nil
	}
	return hint
}

func (a *App) acceptNextPrompt(pane *ChatPane, tab *ChatTab, t *Thread, area *ui.TextAreaElement, hint *composerSuggestion, prompt string) {
	if area == nil || !area.Valid() || area.Composing() || pane.currentTab() != tab || hint == nil || a.currentPrompt(tab, t) != hint {
		return
	}
	tab.clearNextPrompt()
	a.focusPane(pane)
	area.ReplaceText(0, 0, prompt)
	a.focusComposerAreaAtEnd(area, prompt)
}

func (a *App) handlePromptKey(k ui.TextKey, pane *ChatPane, tab *ChatTab, t *Thread, area *ui.TextAreaElement) bool {
	if (k.Key != ui.KeyTab && k.Key != ui.KeyEscape) || k.Mods != 0 || k.Text() != "" || area.Composing() ||
		a.ModelPicker.Open || a.SimplePicker.Open || a.CommandPalette.Open || a.TabMenu.Open || a.TopBarMenu.Open || a.pluginUI.popover.Open {
		return false
	}
	hint := a.currentPrompt(tab, t)
	if hint == nil {
		return false
	}
	if k.Key == ui.KeyEscape {
		tab.clearNextPrompt()
	} else {
		a.acceptNextPrompt(pane, tab, t, area, hint, hint.prompts[0])
	}
	return true
}

func (a *App) renderPromptKeycap(pal components.Palette, pane *ChatPane, tab *ChatTab, t *Thread, area *ui.TextAreaElement) {
	ui.Dynamic(func() {
		hint := a.currentPrompt(tab, t)
		if hint == nil {
			return
		}
		_ = a.sig.locale.Get()
		label := a.t("chat.acceptPrompt")
		ui.ButtonBase().Key("comp-accept-"+pane.ID+"-"+tab.ID).Label(label).Tooltip(label).
			Style(s.NoShrink(true), s.Padding(0, 0, 0, 6), s.Cursor(s.CursorPointer), s.Radius(5), s.Hover(s.Background(pal.SurfaceHover))).
			OnClick(func() { a.acceptNextPrompt(pane, tab, t, area, hint, hint.prompts[0]) }).
			Children(func() { components.Keycap(pal, "Tab", false) })
	})
}
