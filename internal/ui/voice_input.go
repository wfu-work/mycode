package mycodeui

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"mycode/internal/components"
	"mycode/internal/voice"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type voiceInputState struct {
	recognizer   voice.Recognizer
	session      voice.Session
	runSeq       uint64
	activeTabID  string
	isBlank      bool
	phase        string // "" | "starting" | "listening" | "finishing"
	baseDraft    string
	lastSpoken   string
	localePref   string // "auto" | "zh-CN" | "en-US"
	activeLocale string
	onDevice     bool
	startedAt    time.Time
	errTabID     string
	errCode      string
	errText      string
	targetArea   *ui.TextAreaElement
	tickerStop   chan struct{}

	revSig     *ui.Signal[int]
	levelSig   *ui.Signal[float32]
	elapsedSig *ui.Signal[int]
}

func (a *App) ensureVoiceSignals() (*ui.Signal[int], *ui.Signal[float32], *ui.Signal[int]) {
	if a.voice.revSig == nil {
		a.voice.revSig = ui.NewSignal(0)
	}
	if a.voice.levelSig == nil {
		a.voice.levelSig = ui.NewSignal(float32(0))
	}
	if a.voice.elapsedSig == nil {
		a.voice.elapsedSig = ui.NewSignal(0)
	}
	return a.voice.revSig, a.voice.levelSig, a.voice.elapsedSig
}

func (a *App) bumpVoiceRev() {
	revSig, _, _ := a.ensureVoiceSignals()
	revSig.Set(revSig.Peek() + 1)
}

func (a *App) voiceRecognizer() voice.Recognizer {
	if a.voice.recognizer != nil {
		return a.voice.recognizer
	}
	return voice.DefaultRecognizer()
}

func (a *App) isVoiceActive() bool {
	return a.voice.phase != "" && a.voice.activeTabID != ""
}

func (a *App) isVoiceActiveForTab(tabID string) bool {
	return tabID != "" && a.voice.phase != "" && a.voice.activeTabID == tabID
}

func (a *App) stopVoiceTicker() {
	if a.voice.tickerStop != nil {
		close(a.voice.tickerStop)
		a.voice.tickerStop = nil
	}
}

func (a *App) startVoiceTicker(seq uint64) {
	a.stopVoiceTicker()
	if a.Win == nil {
		return
	}
	stop := make(chan struct{})
	a.voice.tickerStop = stop
	go func() {
		ticker := time.NewTicker(1 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				return
			case <-ticker.C:
				a.runOnUI(func() {
					if a.voice.runSeq != seq || a.voice.phase == "" {
						a.stopVoiceTicker()
						return
					}
					_, _, elapsedSig := a.ensureVoiceSignals()
					sec := int(time.Since(a.voice.startedAt).Seconds())
					if sec < 0 {
						sec = 0
					}
					elapsedSig.Set(sec)
				})
			}
		}
	}()
}

func (a *App) findTabByID(tabID string) *ChatTab {
	if tabID == "" {
		return nil
	}
	for _, p := range a.Panes {
		if p == nil {
			continue
		}
		for _, tb := range p.Tabs {
			if tb != nil && tb.ID == tabID {
				return tb
			}
		}
	}
	return nil
}

func (a *App) setVoiceDraftOnTab(tab *ChatTab, isBlank bool, text string) {
	if tab == nil {
		return
	}
	if isBlank {
		tab.NewPrompt = text
		tab.ensureNewPromptSig().Set(text)
	} else {
		tab.ComposerInput = text
		tab.ensureComposerSig().Set(text)
	}
}

func (a *App) voiceLocaleBadgeLabel() string {
	loc := voice.NormalizeSpeechLocale(a.voice.localePref, a.lang())
	if strings.HasPrefix(strings.ToLower(loc), "en") {
		return a.t("voice.langEn")
	}
	if strings.HasPrefix(strings.ToLower(loc), "zh") {
		return a.t("voice.langZh")
	}
	return loc
}

func (a *App) voiceErrorMessage(code, fallback string) string {
	switch code {
	case voice.ErrCodeMicDenied:
		return a.t("voice.errMicDenied")
	case voice.ErrCodeSpeechDenied:
		return a.t("voice.errSpeechDenied")
	case voice.ErrCodeNoMic:
		return a.t("voice.errNoMic")
	case voice.ErrCodeNotAvailable, voice.ErrCodeHelperMissing, voice.ErrCodeUnsupportedOS:
		return a.t("voice.errUnavailable")
	default:
		if strings.TrimSpace(fallback) != "" {
			return fallback
		}
		return a.t("voice.errUnavailable")
	}
}

func (a *App) clearVoiceError() {
	if a.voice.errCode == "" && a.voice.errText == "" {
		return
	}
	a.voice.errTabID = ""
	a.voice.errCode = ""
	a.voice.errText = ""
	a.bumpVoiceRev()
}

func (a *App) toggleVoiceInputForTab(pane *ChatPane, tab *ChatTab, isBlank bool, area *ui.TextAreaElement) {
	if tab == nil {
		return
	}
	if pane != nil {
		a.focusPane(pane)
	}
	if a.isVoiceActiveForTab(tab.ID) {
		a.finishVoiceInput()
		return
	}
	a.startVoiceInputForTab(tab, isBlank, area)
}

func (a *App) toggleVoiceInputActiveTab() {
	if a.ShowOnboarding || a.ShowSettings || a.ShowPluginCenter {
		return
	}
	pane := a.focusedPane()
	tab := a.activeTab()
	if tab == nil || tab.isPluginTab() {
		return
	}
	a.toggleVoiceInputForTab(pane, tab, tab.ThreadID == "", nil)
}

func (a *App) startVoiceInputForTab(tab *ChatTab, isBlank bool, area *ui.TextAreaElement) {
	if tab == nil {
		return
	}
	// Commit any existing recording on another tab before starting a fresh one.
	if a.isVoiceActive() {
		a.commitVoiceSessionNow()
	}

	_, levelSig, elapsedSig := a.ensureVoiceSignals()
	var base string
	if isBlank {
		base = tab.ensureNewPromptSig().Peek()
	} else {
		base = tab.ensureComposerSig().Peek()
	}

	a.voice.runSeq++
	seq := a.voice.runSeq
	locale := voice.NormalizeSpeechLocale(a.voice.localePref, a.lang())

	a.voice.activeTabID = tab.ID
	a.voice.isBlank = isBlank
	a.voice.phase = "starting"
	a.voice.baseDraft = base
	a.voice.lastSpoken = ""
	a.voice.activeLocale = locale
	a.voice.onDevice = false
	a.voice.startedAt = time.Now()
	a.voice.errTabID = ""
	a.voice.errCode = ""
	a.voice.errText = ""
	a.voice.targetArea = area
	levelSig.Set(0)
	elapsedSig.Set(0)
	a.bumpVoiceRev()

	sess, err := a.voiceRecognizer().Start(context.Background(), voice.StartOptions{
		Locale:         locale,
		PreferOnDevice: true,
	})
	if err != nil {
		code := voice.ErrCodeAudioError
		var coded *voice.CodedError
		if errors.As(err, &coded) && coded.Code != "" {
			code = coded.Code
		}
		a.voice.phase = ""
		a.voice.activeTabID = ""
		a.voice.session = nil
		a.voice.targetArea = nil
		a.voice.errTabID = tab.ID
		a.voice.errCode = code
		a.voice.errText = a.voiceErrorMessage(code, err.Error())
		a.bumpVoiceRev()
		return
	}

	a.voice.session = sess
	go a.consumeVoiceEvents(seq, tab.ID, isBlank, sess)
}

func (a *App) consumeVoiceEvents(seq uint64, tabID string, isBlank bool, sess voice.Session) {
	for ev := range sess.Events() {
		event := ev
		a.postOnUI(func() {
			a.handleVoiceEvent(seq, tabID, isBlank, event)
		})
	}
	a.postOnUI(func() {
		if a.voice.runSeq != seq || a.voice.phase == "" {
			return
		}
		// Stream closed cleanly without an explicit final event: commit last partial.
		area := a.voice.targetArea
		tab := a.findTabByID(tabID)
		finalMerged := voice.MergeTranscript(a.voice.baseDraft, a.voice.lastSpoken)
		a.resetVoiceRuntime()
		if tab != nil && a.voice.lastSpoken != "" {
			a.setVoiceDraftOnTab(tab, isBlank, finalMerged)
		}
		a.bumpVoiceRev()
		if area != nil {
			a.focusComposerAreaAtEnd(area, finalMerged)
		}
	})
}

func (a *App) handleVoiceEvent(seq uint64, tabID string, isBlank bool, ev voice.Event) {
	if a.voice.runSeq != seq || a.voice.phase == "" {
		return
	}
	_, levelSig, _ := a.ensureVoiceSignals()
	tab := a.findTabByID(tabID)

	switch ev.Kind {
	case voice.EventReady:
		a.voice.phase = "listening"
		a.voice.onDevice = ev.OnDevice
		if strings.TrimSpace(ev.Locale) != "" {
			a.voice.activeLocale = ev.Locale
		}
		a.voice.startedAt = time.Now()
		a.startVoiceTicker(seq)
		a.bumpVoiceRev()

	case voice.EventLevel:
		lvl := ev.Level
		if lvl < 0 {
			lvl = 0
		}
		if lvl > 1 {
			lvl = 1
		}
		levelSig.Set(lvl)

	case voice.EventPartial:
		if strings.TrimSpace(ev.Text) != "" {
			a.voice.lastSpoken = ev.Text
			merged := voice.MergeTranscript(a.voice.baseDraft, ev.Text)
			a.setVoiceDraftOnTab(tab, isBlank, merged)
		}

	case voice.EventFinal:
		spoken := strings.TrimSpace(ev.Text)
		if spoken == "" {
			spoken = strings.TrimSpace(a.voice.lastSpoken)
		}
		merged := voice.MergeTranscript(a.voice.baseDraft, spoken)
		area := a.voice.targetArea
		a.resetVoiceRuntime()
		if tab != nil {
			a.setVoiceDraftOnTab(tab, isBlank, merged)
		}
		a.bumpVoiceRev()
		if area != nil {
			a.focusComposerAreaAtEnd(area, merged)
		}

	case voice.EventError:
		hadSpoken := strings.TrimSpace(a.voice.lastSpoken) != ""
		base := a.voice.baseDraft
		a.resetVoiceRuntime()
		if tab != nil && !hadSpoken {
			a.setVoiceDraftOnTab(tab, isBlank, base)
		}
		a.voice.errTabID = tabID
		a.voice.errCode = ev.Code
		a.voice.errText = a.voiceErrorMessage(ev.Code, ev.Message)
		a.bumpVoiceRev()
	}
}

func (a *App) resetVoiceRuntime() {
	a.stopVoiceTicker()
	_, levelSig, elapsedSig := a.ensureVoiceSignals()
	a.voice.session = nil
	a.voice.activeTabID = ""
	a.voice.phase = ""
	a.voice.targetArea = nil
	levelSig.Set(0)
	elapsedSig.Set(0)
}

// finishVoiceInput gracefully ends audio capture and lets Apple Speech flush
// the final transcription into the composer.
func (a *App) finishVoiceInput() {
	if !a.isVoiceActive() {
		return
	}
	sess := a.voice.session
	if sess == nil {
		a.resetVoiceRuntime()
		a.bumpVoiceRev()
		return
	}
	a.voice.phase = "finishing"
	a.stopVoiceTicker()
	a.bumpVoiceRev()
	go func() {
		_ = sess.Stop()
	}()
}

// commitVoiceSessionNow immediately stops an active voice session while keeping
// the already-transcribed text in the composer (used right before sending a prompt).
func (a *App) commitVoiceSessionNow() {
	if !a.isVoiceActive() {
		return
	}
	sess := a.voice.session
	a.voice.runSeq++
	a.resetVoiceRuntime()
	a.bumpVoiceRev()
	if sess != nil {
		go func() {
			_ = sess.Stop()
		}()
	}
}

// cancelVoiceInput aborts the active voice session and restores the pre-voice draft.
func (a *App) cancelVoiceInput() {
	if !a.isVoiceActive() {
		return
	}
	sess := a.voice.session
	tab := a.findTabByID(a.voice.activeTabID)
	isBlank := a.voice.isBlank
	base := a.voice.baseDraft
	area := a.voice.targetArea

	a.voice.runSeq++
	a.resetVoiceRuntime()
	if tab != nil {
		a.setVoiceDraftOnTab(tab, isBlank, base)
	}
	a.bumpVoiceRev()
	if sess != nil {
		go func() {
			_ = sess.Cancel()
		}()
	}
	if area != nil {
		a.focusComposerAreaAtEnd(area, base)
	}
}

func (a *App) cycleVoiceLanguageAndRestart(tab *ChatTab, isBlank bool) {
	cur := voice.NormalizeSpeechLocale(a.voice.localePref, a.lang())
	if strings.HasPrefix(strings.ToLower(cur), "zh") {
		a.voice.localePref = "en-US"
	} else {
		a.voice.localePref = "zh-CN"
	}
	area := a.voice.targetArea
	if a.isVoiceActiveForTab(tab.ID) {
		a.commitVoiceSessionNow()
		a.startVoiceInputForTab(tab, isBlank, area)
		return
	}
	a.bumpVoiceRev()
}

func (a *App) openVoicePrivacySettings() {
	target := "x-apple.systempreferences:com.apple.preference.security?Privacy_Microphone"
	if a.voice.errCode == voice.ErrCodeSpeechDenied {
		target = "x-apple.systempreferences:com.apple.preference.security?Privacy_SpeechRecognition"
	}
	a.openExternalURL(target)
}

// renderComposerVoiceButton renders the 28×28 circular microphone button directly
// to the left of the circular send button on both blank and active composers.
func (a *App) renderComposerVoiceButton(pal components.Palette, pane *ChatPane, tab *ChatTab, isBlank bool, key string, area *ui.TextAreaElement) {
	if tab == nil {
		return
	}
	revSig, _, _ := a.ensureVoiceSignals()
	ui.Dynamic(func() {
		_ = revSig.Get()
		_ = a.sig.locale.Get()
		active := a.isVoiceActiveForTab(tab.ID)
		label := a.t("voice.start")
		tooltip := label
		if chord := a.shortcutHint(shortcutToggleVoice); chord != "" {
			tooltip = label + " (" + chord + ")"
		}
		icon := icons.mic
		if active {
			label = a.t("voice.stop")
			tooltip = label
			icon = icons.stopSquare
		}

		attrs := []s.Attr{
			s.Width(28),
			s.Height(28),
			s.Radius(components.RadiusPill),
			s.Align(s.Center),
			s.Justify(s.Center),
			s.NoShrink(true),
			s.Cursor(s.CursorPointer),
			components.PressScale(0.94),
			components.HoverTransition,
		}
		fg := pal.IconMuted
		if !fg.IsSet() {
			fg = pal.TextMuted
		}
		if active {
			fg = pal.Danger
			attrs = append(attrs,
				s.Background(pal.DangerBg),
				s.BorderWidth(1),
				s.BorderColor(pal.Danger.Alpha(0.55)),
				s.TextColor(fg),
				s.Hover(s.Background(pal.Danger.Alpha(0.22)), s.Scale(1.05)),
			)
		} else {
			attrs = append(attrs,
				s.Background(s.Transparent),
				s.TextColor(fg),
				s.Hover(s.Background(pal.SurfaceHover), s.TextColor(pal.Text), s.Scale(1.05)),
			)
		}

		btn := ui.ButtonBase().Group().Key(key).Label(label).Tooltip(tooltip).Style(attrs...).OnClick(func() {
			a.toggleVoiceInputForTab(pane, tab, isBlank, area)
		})
		btn.Children(func() {
			sz := float32(15)
			if active {
				sz = 12
			}
			ui.Icon(icon).ContentTransition(ui.ContentTransition{}).Style(s.FontSize(sz), s.TextColor(fg), components.IconHoverAttr(icon))
		})
	})
}

// renderVoiceRecordingStrip renders the compact live dictation bar (waveform
// equalizer, elapsed timer, language pill, Cancel & Done) or actionable
// permission banner inside the composer surface.
func (a *App) renderVoiceRecordingStrip(pal components.Palette, pane *ChatPane, tab *ChatTab, isBlank bool) {
	if tab == nil {
		return
	}
	revSig, levelSig, elapsedSig := a.ensureVoiceSignals()
	ui.Dynamic(func() {
		_ = revSig.Get()
		_ = a.sig.locale.Get()

		if a.isVoiceActiveForTab(tab.ID) {
			phase := a.voice.phase
			statusLbl := a.t("voice.listening")
			if phase == "starting" {
				statusLbl = a.t("voice.connecting")
			} else if phase == "finishing" {
				statusLbl = a.t("voice.finishing")
			}

			ui.Row().Key("voice-strip-"+tab.ID).Style(
				s.Width(s.Fill),
				s.Padding(6, 10),
				s.Radius(10),
				s.Background(pal.SurfaceMuted),
				s.BorderWidth(1),
				s.BorderColor(pal.Danger.Alpha(0.32)),
				s.Align(s.Center),
				s.Justify(s.SpaceBetween),
				s.Gap(8),
				components.ExpandPanelTransition,
			).Children(func() {
				// Left: pulsing indicator + 5-bar live RMS waveform + phase text + tabular timer
				ui.Row().Style(s.Align(s.Center), s.Gap(8), s.Grow(1), s.MinWidth(0)).Children(func() {
					ui.Box().Style(
						s.Width(7),
						s.Height(7),
						s.Radius(components.RadiusPill),
						s.Background(pal.Danger),
						ui.LiveOpacity(components.LivePulseOpacity()),
						s.NoShrink(true),
					)

					// 5-bar reactive audio level waveform
					weights := [5]float32{0.48, 0.86, 1.0, 0.74, 0.52}
					ui.Row().Style(s.Align(s.Center), s.Gap(2), s.Height(16), s.NoShrink(true)).Children(func() {
						for i, w := range weights {
							weight := w
							ui.Box().Key(fmt.Sprintf("voice-bar-%s-%d", tab.ID, i)).Style(
								s.Width(2.5),
								s.Radius(components.RadiusPill),
								s.Background(pal.Danger),
								s.Dynamic(func() s.Attr {
									lvl := levelSig.Get()
									h := float32(4) + lvl*weight*11
									if h > 15 {
										h = 15
									}
									return s.Height(h)
								}),
								components.WaveformBarTransition,
							)
						}
					})

					ui.Text(statusLbl).Style(
						s.FontSize(12),
						s.FontWeight(components.WeightMedium),
						s.TextColor(pal.Text),
						s.SingleLine(true),
					)

					ui.Text(func() string {
						sec := elapsedSig.Get()
						return fmt.Sprintf("%02d:%02d", sec/60, sec%60)
					}).ContentTransition(ui.ContentTransition{Numeric: true}).Style(
						s.Font(pal.EffectiveMonoFont()),
						s.FontSize(11.5),
						s.FontFeatures(components.TabularNums),
						s.TextColor(pal.TextMuted),
						s.SingleLine(true),
						s.NoShrink(true),
					)
				})

				// Right: language pill + Cancel + Done
				ui.Row().Style(s.Align(s.Center), s.Gap(4), s.NoShrink(true)).Children(func() {
					langLbl := a.voiceLocaleBadgeLabel()
					langBtn := ui.ButtonBase().Key("voice-lang-"+tab.ID).Label(langLbl).Style(
						s.Height(22),
						s.Padding(0, 7),
						s.Radius(components.RadiusPill),
						s.Background(pal.Surface),
						s.BorderWidth(1),
						s.BorderColor(pal.Border),
						s.Align(s.Center),
						s.Justify(s.Center),
						s.Cursor(s.CursorPointer),
						s.Hover(s.Background(pal.SurfaceHover)),
						components.HoverTransition,
					).OnClick(func() {
						a.focusPane(pane)
						a.cycleVoiceLanguageAndRestart(tab, isBlank)
					})
					langBtn.Children(func() {
						ui.Text(langLbl).Style(s.FontSize(11), s.FontWeight(components.WeightMedium), s.TextColor(pal.TextSecondary), s.SingleLine(true))
					})

					cancelBtn := components.GhostButton(pal, a.t("voice.cancel"), nil, pal.TextMuted, false).
						Key("voice-cancel-"+tab.ID).
						Style(s.Height(24), s.Padding(0, 8)).
						OnClick(func() {
							a.focusPane(pane)
							a.cancelVoiceInput()
						})
					_ = cancelBtn

					doneBtn := ui.ButtonBase().Key("voice-done-"+tab.ID).Label(a.t("voice.done")).Style(
						s.Height(24),
						s.Padding(0, 10),
						s.Radius(components.RadiusPill),
						s.Background(pal.PrimaryBg),
						s.Align(s.Center),
						s.Justify(s.Center),
						s.Cursor(s.CursorPointer),
						s.Hover(s.Background(pal.PrimaryBg.Alpha(0.86))),
						components.PressScale(0.96),
						components.HoverTransition,
					).OnClick(func() {
						a.focusPane(pane)
						a.finishVoiceInput()
					})
					doneBtn.Children(func() {
						ui.Text(a.t("voice.done")).Style(s.FontSize(11.5), s.FontWeight(components.WeightMedium), s.TextColor(pal.PrimaryText), s.SingleLine(true))
					})
				})
			})
			return
		}

		if a.voice.errTabID == tab.ID && a.voice.errText != "" {
			needsPrivacyLink := a.voice.errCode == voice.ErrCodeMicDenied || a.voice.errCode == voice.ErrCodeSpeechDenied
			ui.Row().Key("voice-err-"+tab.ID).Style(
				s.Width(s.Fill),
				s.Padding(7, 10),
				s.Radius(10),
				s.Background(pal.WarningBg),
				s.BorderWidth(1),
				s.BorderColor(pal.Warning.Alpha(0.35)),
				s.Align(s.Center),
				s.Justify(s.SpaceBetween),
				s.Gap(8),
				components.ExpandPanelTransition,
			).Children(func() {
				ui.Row().Style(s.Align(s.Center), s.Gap(7), s.Grow(1), s.MinWidth(0)).Children(func() {
					ui.Icon(icons.alertCircle).Style(s.FontSize(13), s.TextColor(pal.Warning), s.NoShrink(true))
					ui.Text(a.voice.errText).Style(s.FontSize(11.5), s.TextColor(pal.Text), s.Grow(1), s.MinWidth(0))
				})
				ui.Row().Style(s.Align(s.Center), s.Gap(4), s.NoShrink(true)).Children(func() {
					if needsPrivacyLink {
						components.GhostButton(pal, a.t("voice.openSettings"), icons.external, pal.Link, false).
							Key("voice-open-privacy-"+tab.ID).
							Style(s.Height(24), s.Padding(0, 8)).
							OnClick(func() {
								a.openVoicePrivacySettings()
							})
					}
					components.IconButton(pal, a.t("voice.cancel"), icons.closeX, false).
						Key("voice-err-close-"+tab.ID).
						Style(s.Width(22), s.Height(22)).
						OnClick(func() {
							a.clearVoiceError()
						})
				})
			})
		}
	})
}
