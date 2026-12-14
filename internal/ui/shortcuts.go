package mycodeui

import (
	"runtime"
	"strings"

	"github.com/egoist/mygo/ui"
)

const (
	shortcutDisabledValue = "disabled"

	shortcutCommandPalette     = "command_palette"
	shortcutOpenSettings       = "open_settings"
	shortcutTaskOverview       = "task_overview"
	shortcutNavBack            = "nav_back"
	shortcutNavForward         = "nav_forward"
	shortcutNewTab             = "new_tab"
	shortcutNewChat            = "new_chat"
	shortcutCloseTab           = "close_tab"
	shortcutRenameTab          = "rename_tab"
	shortcutToggleSplit        = "toggle_split"
	shortcutToggleSidebar      = "toggle_sidebar"
	shortcutToggleRightPanel   = "toggle_right_panel"
	shortcutToggleDiff         = "toggle_diff"
	shortcutToggleTerminal     = "toggle_terminal"
	shortcutToggleVoice        = "toggle_voice"
	shortcutRightPanelLauncher = "right_panel_launcher"
	shortcutZoomIn             = "zoom_in"
	shortcutZoomOut            = "zoom_out"
	shortcutZoomReset          = "zoom_reset"
)

type shortcutCategoryDef struct {
	ID       string
	TitleKey string
	TabKey   string
}

var shortcutCategories = []shortcutCategoryDef{
	{ID: "global", TitleKey: "settings.shortcuts.catGlobal", TabKey: "settings.shortcuts.tabGlobal"},
	{ID: "tabs", TitleKey: "settings.shortcuts.catTabs", TabKey: "settings.shortcuts.tabTabs"},
	{ID: "panels", TitleKey: "settings.shortcuts.catPanels", TabKey: "settings.shortcuts.tabPanels"},
	{ID: "chat", TitleKey: "settings.shortcuts.catChat", TabKey: "settings.shortcuts.tabChat"},
	{ID: "view", TitleKey: "settings.shortcuts.catView", TabKey: "settings.shortcuts.tabView"},
}

type shortcutSpec struct {
	ID             string
	Category       string
	TitleKey       string
	DescKey        string
	DefaultChord   string
	BuiltinKeycaps []string // Static display keycaps for built-in non-rebindable entries.
	BuiltinMacCaps []string // Optional macOS-specific display keycaps when different.
	Customizable   bool
	Keywords       []string
}

type shortcutConflictState struct {
	TargetID   string
	ConflictID string
	Chord      string
}

var shortcutCatalog = []shortcutSpec{
	// Global & Navigation
	{
		ID:           shortcutCommandPalette,
		Category:     "global",
		TitleKey:     "settings.shortcuts.commandPalette",
		DescKey:      "settings.shortcuts.commandPaletteDesc",
		DefaultChord: "Cmd+K",
		Customizable: true,
		Keywords:     []string{"command", "palette", "search", "quick", "命令面板", "搜索"},
	},
	{
		ID:           shortcutOpenSettings,
		Category:     "global",
		TitleKey:     "settings.shortcuts.openSettings",
		DescKey:      "settings.shortcuts.openSettingsDesc",
		DefaultChord: "Cmd+Comma",
		Customizable: true,
		Keywords:     []string{"settings", "preferences", "设置", "偏好"},
	},
	{
		ID:           shortcutTaskOverview,
		Category:     "global",
		TitleKey:     "settings.shortcuts.taskOverview",
		DescKey:      "settings.shortcuts.taskOverviewDesc",
		DefaultChord: "Shift+Cmd+O",
		Customizable: true,
		Keywords:     []string{"overview", "tasks", "agents", "总览", "任务"},
	},
	{
		ID:           shortcutNavBack,
		Category:     "global",
		TitleKey:     "settings.shortcuts.navBack",
		DescKey:      "settings.shortcuts.navBackDesc",
		DefaultChord: "Cmd+BracketLeft",
		Customizable: true,
		Keywords:     []string{"back", "history", "navigate", "后退", "历史"},
	},
	{
		ID:           shortcutNavForward,
		Category:     "global",
		TitleKey:     "settings.shortcuts.navForward",
		DescKey:      "settings.shortcuts.navForwardDesc",
		DefaultChord: "Cmd+BracketRight",
		Customizable: true,
		Keywords:     []string{"forward", "history", "navigate", "前进", "历史"},
	},
	{
		ID:             "builtin_escape",
		Category:       "global",
		TitleKey:       "settings.shortcuts.escape",
		DescKey:        "settings.shortcuts.escapeDesc",
		BuiltinKeycaps: []string{"Esc"},
		Customizable:   false,
		Keywords:       []string{"escape", "cancel", "close", "dismiss", "取消", "关闭"},
	},

	// Tabs & Split
	{
		ID:           shortcutNewTab,
		Category:     "tabs",
		TitleKey:     "settings.shortcuts.newTab",
		DescKey:      "settings.shortcuts.newTabDesc",
		DefaultChord: "Cmd+T",
		Customizable: true,
		Keywords:     []string{"new", "tab", "chat", "新建", "标签页"},
	},
	{
		ID:           shortcutNewChat,
		Category:     "tabs",
		TitleKey:     "settings.shortcuts.newChat",
		DescKey:      "settings.shortcuts.newChatDesc",
		DefaultChord: "Cmd+N",
		Customizable: true,
		Keywords:     []string{"new", "conversation", "chat", "新对话"},
	},
	{
		ID:           shortcutCloseTab,
		Category:     "tabs",
		TitleKey:     "settings.shortcuts.closeTab",
		DescKey:      "settings.shortcuts.closeTabDesc",
		DefaultChord: "Cmd+W",
		Customizable: true,
		Keywords:     []string{"close", "tab", "关闭", "标签页"},
	},
	{
		ID:           shortcutRenameTab,
		Category:     "tabs",
		TitleKey:     "settings.shortcuts.renameTab",
		DescKey:      "settings.shortcuts.renameTabDesc",
		DefaultChord: "Cmd+R",
		Customizable: true,
		Keywords:     []string{"rename", "title", "tab", "重命名"},
	},
	{
		ID:           shortcutToggleSplit,
		Category:     "tabs",
		TitleKey:     "settings.shortcuts.toggleSplit",
		DescKey:      "settings.shortcuts.toggleSplitDesc",
		DefaultChord: "Cmd+Backslash",
		Customizable: true,
		Keywords:     []string{"split", "pane", "分屏"},
	},
	{
		ID:             "builtin_switch_tab",
		Category:       "tabs",
		TitleKey:       "settings.shortcuts.switchTab",
		DescKey:        "settings.shortcuts.switchTabDesc",
		BuiltinKeycaps: []string{"Ctrl", "1–9"},
		BuiltinMacCaps: []string{"⌘", "1–9"},
		Customizable:   false,
		Keywords:       []string{"switch", "jump", "tab", "number", "切换", "标签页"},
	},

	// Panels & Terminal
	{
		ID:           shortcutToggleSidebar,
		Category:     "panels",
		TitleKey:     "settings.shortcuts.toggleSidebar",
		DescKey:      "settings.shortcuts.toggleSidebarDesc",
		DefaultChord: "Cmd+B",
		Customizable: true,
		Keywords:     []string{"sidebar", "left", "navigation", "侧边栏"},
	},
	{
		ID:           shortcutToggleRightPanel,
		Category:     "panels",
		TitleKey:     "settings.shortcuts.toggleRightPanel",
		DescKey:      "settings.shortcuts.toggleRightPanelDesc",
		DefaultChord: "Shift+Cmd+B",
		Customizable: true,
		Keywords:     []string{"right", "panel", "inspector", "右侧栏"},
	},
	{
		ID:           shortcutToggleDiff,
		Category:     "panels",
		TitleKey:     "settings.shortcuts.toggleDiff",
		DescKey:      "settings.shortcuts.toggleDiffDesc",
		DefaultChord: "Cmd+D",
		Customizable: true,
		Keywords:     []string{"diff", "changes", "git", "变更"},
	},
	{
		ID:           shortcutToggleTerminal,
		Category:     "panels",
		TitleKey:     "settings.shortcuts.toggleTerminal",
		DescKey:      "settings.shortcuts.toggleTerminalDesc",
		DefaultChord: "Ctrl+Backquote",
		Customizable: true,
		Keywords:     []string{"terminal", "shell", "console", "终端"},
	},
	{
		ID:           shortcutRightPanelLauncher,
		Category:     "panels",
		TitleKey:     "settings.shortcuts.rightPanelLauncher",
		DescKey:      "settings.shortcuts.rightPanelLauncherDesc",
		DefaultChord: "Alt+Cmd+T",
		Customizable: true,
		Keywords:     []string{"launcher", "browser", "files", "device", "启动器", "面板"},
	},
	{
		ID:             "builtin_launcher_keys",
		Category:       "panels",
		TitleKey:       "settings.shortcuts.launcherKeys",
		DescKey:        "settings.shortcuts.launcherKeysDesc",
		BuiltinKeycaps: []string{"B", "T", "F", "M"},
		Customizable:   false,
		Keywords:       []string{"browser", "terminal", "files", "device", "mirror", "浏览器", "文件", "设备"},
	},

	// Chat & Approvals
	{
		ID:           shortcutToggleVoice,
		Category:     "chat",
		TitleKey:     "settings.shortcuts.toggleVoice",
		DescKey:      "settings.shortcuts.toggleVoiceDesc",
		DefaultChord: "Cmd+Shift+M",
		Customizable: true,
		Keywords:     []string{"voice", "mic", "dictation", "speech", "语音", "麦克风"},
	},
	{
		ID:             "builtin_send_message",
		Category:       "chat",
		TitleKey:       "settings.shortcuts.sendMessage",
		DescKey:        "settings.shortcuts.sendMessageDesc",
		BuiltinKeycaps: []string{"↵"},
		Customizable:   false,
		Keywords:       []string{"send", "submit", "enter", "message", "发送", "对话"},
	},
	{
		ID:             "builtin_insert_newline",
		Category:       "chat",
		TitleKey:       "settings.shortcuts.insertNewline",
		DescKey:        "settings.shortcuts.insertNewlineDesc",
		BuiltinKeycaps: []string{"Shift", "↵"},
		BuiltinMacCaps: []string{"⇧", "↵"},
		Customizable:   false,
		Keywords:       []string{"newline", "line break", "shift", "enter", "换行"},
	},
	{
		ID:             "builtin_approve_tool",
		Category:       "chat",
		TitleKey:       "settings.shortcuts.approveTool",
		DescKey:        "settings.shortcuts.approveToolDesc",
		BuiltinKeycaps: []string{"Ctrl", "↵"},
		BuiltinMacCaps: []string{"⌘", "↵"},
		Customizable:   false,
		Keywords:       []string{"approve", "permission", "tool", "confirm", "批准", "审批"},
	},
	{
		ID:             "builtin_palette_nav",
		Category:       "chat",
		TitleKey:       "settings.shortcuts.paletteNav",
		DescKey:        "settings.shortcuts.paletteNavDesc",
		BuiltinKeycaps: []string{"↑", "↓", "↵"},
		Customizable:   false,
		Keywords:       []string{"navigate", "arrows", "palette", "上下", "选择"},
	},

	// Display & Zoom
	{
		ID:           shortcutZoomIn,
		Category:     "view",
		TitleKey:     "settings.shortcuts.zoomIn",
		DescKey:      "settings.shortcuts.zoomInDesc",
		DefaultChord: "Cmd+Equal",
		Customizable: true,
		Keywords:     []string{"zoom", "font", "larger", "increase", "放大", "字号"},
	},
	{
		ID:           shortcutZoomOut,
		Category:     "view",
		TitleKey:     "settings.shortcuts.zoomOut",
		DescKey:      "settings.shortcuts.zoomOutDesc",
		DefaultChord: "Cmd+Minus",
		Customizable: true,
		Keywords:     []string{"zoom", "font", "smaller", "decrease", "缩小", "字号"},
	},
	{
		ID:           shortcutZoomReset,
		Category:     "view",
		TitleKey:     "settings.shortcuts.zoomReset",
		DescKey:      "settings.shortcuts.zoomResetDesc",
		DefaultChord: "Cmd+0",
		Customizable: true,
		Keywords:     []string{"zoom", "reset", "default", "font", "重置", "字号"},
	},
}

func shortcutSpecByID(id string) *shortcutSpec {
	for i := range shortcutCatalog {
		if shortcutCatalog[i].ID == id {
			return &shortcutCatalog[i]
		}
	}
	return nil
}

func isMacOSKeys() bool {
	return runtime.GOOS == "darwin"
}

var (
	keyNameToKey = map[string]ui.Key{
		"A": ui.KeyA, "B": ui.KeyB, "C": ui.KeyC, "D": ui.KeyD, "E": ui.KeyE,
		"F": ui.KeyF, "G": ui.KeyG, "H": ui.KeyH, "I": ui.KeyI, "J": ui.KeyJ,
		"K": ui.KeyK, "L": ui.KeyL, "M": ui.KeyM, "N": ui.KeyN, "O": ui.KeyO,
		"P": ui.KeyP, "Q": ui.KeyQ, "R": ui.KeyR, "S": ui.KeyS, "T": ui.KeyT,
		"U": ui.KeyU, "V": ui.KeyV, "W": ui.KeyW, "X": ui.KeyX, "Y": ui.KeyY, "Z": ui.KeyZ,
		"0": ui.Key0, "1": ui.Key1, "2": ui.Key2, "3": ui.Key3, "4": ui.Key4,
		"5": ui.Key5, "6": ui.Key6, "7": ui.Key7, "8": ui.Key8, "9": ui.Key9,
		"F1": ui.KeyF1, "F2": ui.KeyF2, "F3": ui.KeyF3, "F4": ui.KeyF4,
		"F5": ui.KeyF5, "F6": ui.KeyF6, "F7": ui.KeyF7, "F8": ui.KeyF8,
		"F9": ui.KeyF9, "F10": ui.KeyF10, "F11": ui.KeyF11, "F12": ui.KeyF12,
		"Comma": ui.KeyComma, ",": ui.KeyComma,
		"Period": ui.KeyPeriod, ".": ui.KeyPeriod,
		"Slash": ui.KeySlash, "/": ui.KeySlash,
		"Semicolon": ui.KeySemicolon, ";": ui.KeySemicolon,
		"Quote": ui.KeyQuote, "'": ui.KeyQuote,
		"Minus": ui.KeyMinus, "-": ui.KeyMinus,
		"Equal": ui.KeyEqual, "=": ui.KeyEqual, "+": ui.KeyEqual,
		"BracketLeft": ui.KeyBracketLeft, "[": ui.KeyBracketLeft,
		"BracketRight": ui.KeyBracketRight, "]": ui.KeyBracketRight,
		"Backslash": ui.KeyBackslash, "\\": ui.KeyBackslash,
		"Backquote": ui.KeyBackquote, "`": ui.KeyBackquote,
		"Space": ui.KeySpace, "Tab": ui.KeyTab, "Enter": ui.KeyEnter,
		"Up": ui.KeyUp, "Down": ui.KeyDown, "Left": ui.KeyLeft, "Right": ui.KeyRight,
		"Home": ui.KeyHome, "End": ui.KeyEnd, "PageUp": ui.KeyPageUp, "PageDown": ui.KeyPageDown,
	}
	keyToCanonicalName = map[ui.Key]string{
		ui.KeyA: "A", ui.KeyB: "B", ui.KeyC: "C", ui.KeyD: "D", ui.KeyE: "E",
		ui.KeyF: "F", ui.KeyG: "G", ui.KeyH: "H", ui.KeyI: "I", ui.KeyJ: "J",
		ui.KeyK: "K", ui.KeyL: "L", ui.KeyM: "M", ui.KeyN: "N", ui.KeyO: "O",
		ui.KeyP: "P", ui.KeyQ: "Q", ui.KeyR: "R", ui.KeyS: "S", ui.KeyT: "T",
		ui.KeyU: "U", ui.KeyV: "V", ui.KeyW: "W", ui.KeyX: "X", ui.KeyY: "Y", ui.KeyZ: "Z",
		ui.Key0: "0", ui.Key1: "1", ui.Key2: "2", ui.Key3: "3", ui.Key4: "4",
		ui.Key5: "5", ui.Key6: "6", ui.Key7: "7", ui.Key8: "8", ui.Key9: "9",
		ui.KeyF1: "F1", ui.KeyF2: "F2", ui.KeyF3: "F3", ui.KeyF4: "F4",
		ui.KeyF5: "F5", ui.KeyF6: "F6", ui.KeyF7: "F7", ui.KeyF8: "F8",
		ui.KeyF9: "F9", ui.KeyF10: "F10", ui.KeyF11: "F11", ui.KeyF12: "F12",
		ui.KeyComma: "Comma", ui.KeyPeriod: "Period", ui.KeySlash: "Slash",
		ui.KeySemicolon: "Semicolon", ui.KeyQuote: "Quote",
		ui.KeyMinus: "Minus", ui.KeyEqual: "Equal",
		ui.KeyBracketLeft: "BracketLeft", ui.KeyBracketRight: "BracketRight",
		ui.KeyBackslash: "Backslash", ui.KeyBackquote: "Backquote",
		ui.KeySpace: "Space", ui.KeyTab: "Tab", ui.KeyEnter: "Enter",
		ui.KeyUp: "Up", ui.KeyDown: "Down", ui.KeyLeft: "Left", ui.KeyRight: "Right",
		ui.KeyHome: "Home", ui.KeyEnd: "End", ui.KeyPageUp: "PageUp", ui.KeyPageDown: "PageDown",
	}
)

func isFunctionKey(k ui.Key) bool {
	switch k {
	case ui.KeyF1, ui.KeyF2, ui.KeyF3, ui.KeyF4, ui.KeyF5, ui.KeyF6,
		ui.KeyF7, ui.KeyF8, ui.KeyF9, ui.KeyF10, ui.KeyF11, ui.KeyF12:
		return true
	default:
		return false
	}
}

// formatShortcutChord encodes (mods, key) into a portable canonical string
// such as "Shift+Cmd+B" or "Ctrl+Backquote".
func formatShortcutChord(mods ui.Modifiers, key ui.Key) string {
	kName, ok := keyToCanonicalName[key]
	if !ok {
		return ""
	}
	var parts []string
	// Separate Cmd (Command on macOS, Ctrl elsewhere) cleanly from explicit Ctrl.
	hasCmd := mods&ui.Cmd != 0
	hasCtrl := mods&ui.Ctrl != 0
	if ui.Cmd == ui.Ctrl {
		// On non-macOS platforms ui.Cmd and ui.Ctrl share the same bit: store as Cmd.
		hasCtrl = false
	}
	if hasCtrl {
		parts = append(parts, "Ctrl")
	}
	if mods&ui.Alt != 0 {
		parts = append(parts, "Alt")
	}
	if mods&ui.Shift != 0 {
		parts = append(parts, "Shift")
	}
	if hasCmd {
		parts = append(parts, "Cmd")
	}
	parts = append(parts, kName)
	return strings.Join(parts, "+")
}

// parseShortcutChord decodes a canonical chord string back into MyGo Modifiers and Key.
func parseShortcutChord(raw string) (ui.Modifiers, ui.Key, bool) {
	s := strings.TrimSpace(raw)
	if s == "" || strings.EqualFold(s, shortcutDisabledValue) {
		return 0, ui.KeyUnknown, false
	}
	parts := strings.Split(s, "+")
	var mods ui.Modifiers
	var key ui.Key
	foundKey := false
	for _, p := range parts {
		tok := strings.TrimSpace(p)
		if tok == "" {
			continue
		}
		switch strings.ToLower(tok) {
		case "cmd", "cmdorctrl", "super", "meta":
			mods |= ui.Cmd
			continue
		case "ctrl", "control":
			mods |= ui.Ctrl
			continue
		case "alt", "opt", "option":
			mods |= ui.Alt
			continue
		case "shift":
			mods |= ui.Shift
			continue
		}
		if k, ok := keyNameToKey[tok]; ok {
			key = k
			foundKey = true
			continue
		}
		if k, ok := keyNameToKey[strings.ToUpper(tok)]; ok {
			key = k
			foundKey = true
			continue
		}
		return 0, ui.KeyUnknown, false
	}
	if !foundKey || key == ui.KeyUnknown {
		return 0, ui.KeyUnknown, false
	}
	return mods, key, true
}

func validateRecordedShortcut(mods ui.Modifiers, key ui.Key) (string, bool) {
	if key == ui.KeyUnknown || key == ui.KeyEscape || key == ui.KeyBackspace || key == ui.KeyDelete {
		return "", false
	}
	if _, ok := keyToCanonicalName[key]; !ok {
		return "", false
	}
	hasPrimaryMod := (mods & (ui.Cmd | ui.Ctrl | ui.Alt)) != 0
	if !hasPrimaryMod && !isFunctionKey(key) {
		return "", false
	}
	chord := formatShortcutChord(mods, key)
	return chord, chord != ""
}

func keyLabelForKeycap(keyName string, mac bool) string {
	switch keyName {
	case "Comma":
		return ","
	case "Period":
		return "."
	case "Slash":
		return "/"
	case "Semicolon":
		return ";"
	case "Quote":
		return "'"
	case "Minus":
		return "-"
	case "Equal":
		return "+"
	case "BracketLeft":
		return "["
	case "BracketRight":
		return "]"
	case "Backslash":
		return `\`
	case "Backquote":
		return "`"
	case "Enter":
		return "↵"
	case "Tab":
		if mac {
			return "⇥"
		}
		return "Tab"
	case "Up":
		return "↑"
	case "Down":
		return "↓"
	case "Left":
		return "←"
	case "Right":
		return "→"
	default:
		return keyName
	}
}

// shortcutKeycaps splits a canonical chord into individual keycap badges.
func shortcutKeycaps(chord string, mac bool) []string {
	s := strings.TrimSpace(chord)
	if s == "" || strings.EqualFold(s, shortcutDisabledValue) {
		return nil
	}
	parts := strings.Split(s, "+")
	var caps []string
	for _, p := range parts {
		tok := strings.TrimSpace(p)
		if tok == "" {
			continue
		}
		switch tok {
		case "Ctrl":
			if mac {
				caps = append(caps, "⌃")
			} else {
				caps = append(caps, "Ctrl")
			}
		case "Alt":
			if mac {
				caps = append(caps, "⌥")
			} else {
				caps = append(caps, "Alt")
			}
		case "Shift":
			if mac {
				caps = append(caps, "⇧")
			} else {
				caps = append(caps, "Shift")
			}
		case "Cmd":
			if mac {
				caps = append(caps, "⌘")
			} else {
				caps = append(caps, "Ctrl")
			}
		default:
			caps = append(caps, keyLabelForKeycap(tok, mac))
		}
	}
	return caps
}

func shortcutDisplayString(chord string, mac bool) string {
	caps := shortcutKeycaps(chord, mac)
	if len(caps) == 0 {
		return ""
	}
	if mac {
		return strings.Join(caps, "")
	}
	return strings.Join(caps, "+")
}

// shortcutAccelerator converts a canonical chord to a MyGo native menu accelerator string.
func shortcutAccelerator(chord string) string {
	s := strings.TrimSpace(chord)
	if s == "" || strings.EqualFold(s, shortcutDisabledValue) {
		return ""
	}
	parts := strings.Split(s, "+")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		switch strings.TrimSpace(p) {
		case "Cmd":
			out = append(out, "CmdOrCtrl")
		case "Ctrl":
			out = append(out, "Ctrl")
		case "Alt":
			out = append(out, "Alt")
		case "Shift":
			out = append(out, "Shift")
		case "Comma":
			out = append(out, ",")
		case "Period":
			out = append(out, ".")
		case "Slash":
			out = append(out, "/")
		case "Semicolon":
			out = append(out, ";")
		case "Quote":
			out = append(out, "'")
		case "Minus":
			out = append(out, "-")
		case "Equal":
			out = append(out, "=")
		case "BracketLeft":
			out = append(out, "[")
		case "BracketRight":
			out = append(out, "]")
		case "Backslash":
			out = append(out, `\`)
		case "Backquote":
			out = append(out, "`")
		default:
			if tok := strings.TrimSpace(p); tok != "" {
				out = append(out, tok)
			}
		}
	}
	return strings.Join(out, "+")
}

func (a *App) effectiveShortcut(id string) string {
	spec := shortcutSpecByID(id)
	if spec == nil || !spec.Customizable {
		return ""
	}
	if a.Shortcuts != nil {
		if ov, ok := a.Shortcuts[id]; ok {
			if strings.EqualFold(strings.TrimSpace(ov), shortcutDisabledValue) {
				return ""
			}
			if _, _, valid := parseShortcutChord(ov); valid {
				return strings.TrimSpace(ov)
			}
		}
	}
	return spec.DefaultChord
}

func (a *App) isShortcutCustomized(id string) bool {
	spec := shortcutSpecByID(id)
	if spec == nil || !spec.Customizable || a.Shortcuts == nil {
		return false
	}
	ov, ok := a.Shortcuts[id]
	if !ok {
		return false
	}
	return strings.TrimSpace(ov) != spec.DefaultChord
}

func (a *App) customizedShortcutCount() int {
	n := 0
	for _, sp := range shortcutCatalog {
		if sp.Customizable && a.isShortcutCustomized(sp.ID) {
			n++
		}
	}
	return n
}

func (a *App) shortcutHint(id string) string {
	return shortcutDisplayString(a.effectiveShortcut(id), isMacOSKeys())
}

// ShortcutAccelerator returns the MyGo native menu accelerator string for a
// customizable action ID (empty if unbound).
func (a *App) ShortcutAccelerator(id string) string {
	return shortcutAccelerator(a.effectiveShortcut(id))
}

func (a *App) findShortcutConflict(excludeID, chord string) *shortcutSpec {
	mods, key, ok := parseShortcutChord(chord)
	if !ok {
		return nil
	}
	for i := range shortcutCatalog {
		sp := &shortcutCatalog[i]
		if !sp.Customizable || sp.ID == excludeID {
			continue
		}
		cur := a.effectiveShortcut(sp.ID)
		cMods, cKey, cOK := parseShortcutChord(cur)
		if cOK && cMods == mods && cKey == key {
			return sp
		}
	}
	return nil
}

func (a *App) startRecordingShortcut(id string) {
	a.shortcutRecordingID = id
	a.shortcutRecordError = ""
	a.shortcutConflict = nil
	a.markSettings()
}

func (a *App) cancelRecordingShortcut() {
	if a.shortcutRecordingID == "" && a.shortcutRecordError == "" && a.shortcutConflict == nil {
		return
	}
	a.shortcutRecordingID = ""
	a.shortcutRecordError = ""
	a.shortcutConflict = nil
	a.markSettings()
}

// SetShortcutBinding assigns chord to action id. If another customizable action
// currently uses the same chord, the binding is held in a.shortcutConflict and
// the conflicting spec is returned so the UI can ask the user before replacing.
func (a *App) SetShortcutBinding(id, chord string) *shortcutSpec {
	spec := shortcutSpecByID(id)
	if spec == nil || !spec.Customizable {
		return nil
	}
	mods, key, ok := parseShortcutChord(chord)
	if !ok {
		return nil
	}
	canonical := formatShortcutChord(mods, key)
	if conflict := a.findShortcutConflict(id, canonical); conflict != nil {
		a.shortcutRecordingID = ""
		a.shortcutRecordError = ""
		a.shortcutConflict = &shortcutConflictState{
			TargetID:   id,
			ConflictID: conflict.ID,
			Chord:      canonical,
		}
		a.markSettings()
		return conflict
	}
	a.applyShortcutOverride(id, canonical)
	return nil
}

// ForceSetShortcutBinding assigns chord to id and unbinds any conflicting action.
func (a *App) ForceSetShortcutBinding(id, chord string) {
	spec := shortcutSpecByID(id)
	if spec == nil || !spec.Customizable {
		return
	}
	mods, key, ok := parseShortcutChord(chord)
	if !ok {
		return
	}
	canonical := formatShortcutChord(mods, key)
	if a.Shortcuts == nil {
		a.Shortcuts = make(map[string]string)
	}
	if conflict := a.findShortcutConflict(id, canonical); conflict != nil {
		a.Shortcuts[conflict.ID] = shortcutDisabledValue
	}
	a.applyShortcutOverride(id, canonical)
}

func (a *App) applyShortcutOverride(id, canonical string) {
	spec := shortcutSpecByID(id)
	if spec == nil || !spec.Customizable {
		return
	}
	if a.Shortcuts == nil {
		a.Shortcuts = make(map[string]string)
	}
	if canonical == spec.DefaultChord {
		delete(a.Shortcuts, id)
	} else {
		a.Shortcuts[id] = canonical
	}
	a.shortcutRecordingID = ""
	a.shortcutRecordError = ""
	a.shortcutConflict = nil
	a.savePreferences()
	a.markShortcuts()
	a.markSettings()
	if a.OnShortcutsChanged != nil {
		a.OnShortcutsChanged()
	}
}

// UnbindShortcut explicitly disables a customizable shortcut.
func (a *App) UnbindShortcut(id string) {
	spec := shortcutSpecByID(id)
	if spec == nil || !spec.Customizable {
		return
	}
	if a.Shortcuts == nil {
		a.Shortcuts = make(map[string]string)
	}
	a.Shortcuts[id] = shortcutDisabledValue
	a.shortcutRecordingID = ""
	a.shortcutRecordError = ""
	a.shortcutConflict = nil
	a.savePreferences()
	a.markShortcuts()
	a.markSettings()
	if a.OnShortcutsChanged != nil {
		a.OnShortcutsChanged()
	}
}

// ResetShortcut restores a single shortcut back to its factory default.
func (a *App) ResetShortcut(id string) {
	if a.Shortcuts == nil {
		return
	}
	if _, ok := a.Shortcuts[id]; !ok {
		return
	}
	delete(a.Shortcuts, id)
	a.shortcutRecordingID = ""
	a.shortcutRecordError = ""
	a.shortcutConflict = nil
	a.savePreferences()
	a.markShortcuts()
	a.markSettings()
	if a.OnShortcutsChanged != nil {
		a.OnShortcutsChanged()
	}
}

// ResetAllShortcuts restores every customizable shortcut to its factory default.
func (a *App) ResetAllShortcuts() {
	a.Shortcuts = nil
	a.shortcutRecordingID = ""
	a.shortcutRecordError = ""
	a.shortcutConflict = nil
	a.savePreferences()
	a.markShortcuts()
	a.markSettings()
	if a.OnShortcutsChanged != nil {
		a.OnShortcutsChanged()
	}
	a.toast(a.t("toast.shortcutsReset"))
}

func (a *App) handleShortcutRecordKey(ev ui.KeyEvent) bool {
	if a.shortcutRecordingID == "" {
		return false
	}
	if ev.Key == ui.KeyUnknown {
		return true
	}
	if ev.Key == ui.KeyEscape {
		a.cancelRecordingShortcut()
		return true
	}
	if (ev.Key == ui.KeyBackspace || ev.Key == ui.KeyDelete) && ev.Mods == 0 {
		a.UnbindShortcut(a.shortcutRecordingID)
		return true
	}
	chord, ok := validateRecordedShortcut(ev.Mods, ev.Key)
	if !ok {
		a.shortcutRecordError = a.t("settings.shortcuts.needModifier")
		a.markSettings()
		return true
	}
	a.SetShortcutBinding(a.shortcutRecordingID, chord)
	return true
}

func (a *App) registerGlobalShortcuts() {
	bind := func(id string, fn func()) {
		chord := a.effectiveShortcut(id)
		mods, key, ok := parseShortcutChord(chord)
		if !ok {
			return
		}
		ui.Shortcut(mods, key, func() {
			if a.shortcutRecordingID != "" {
				return
			}
			fn()
		})
	}

	bind(shortcutCommandPalette, func() {
		if a.ShowOnboarding {
			return
		}
		if a.CommandPalette.Open {
			a.closeCommandPalette()
		} else {
			a.OpenCommandPalette()
		}
		a.markOverlays()
	})
	bind(shortcutOpenSettings, func() {
		if a.ShowOnboarding {
			return
		}
		if a.ShowSettings {
			a.closeSettings()
		} else {
			a.OpenSettings()
		}
		a.markScreen()
	})

	zoomIn := func() {
		if a.ShowOnboarding || a.LightboxImagePath != "" {
			return
		}
		a.AdjustFontSize(1)
	}
	bind(shortcutZoomIn, zoomIn)
	// Preserve Cmd+Shift+= ("Cmd++") alias automatically when zoom_in uses default Cmd+=.
	if a.effectiveShortcut(shortcutZoomIn) == "Cmd+Equal" {
		ui.Shortcut(ui.Cmd|ui.Shift, ui.KeyEqual, func() {
			if a.shortcutRecordingID != "" {
				return
			}
			zoomIn()
		})
	}
	bind(shortcutZoomOut, func() {
		if a.ShowOnboarding || a.LightboxImagePath != "" {
			return
		}
		a.AdjustFontSize(-1)
	})
	bind(shortcutZoomReset, func() {
		if a.ShowOnboarding || a.LightboxImagePath != "" {
			return
		}
		a.ResetFontSize()
	})

	bind(shortcutToggleSidebar, a.ToggleSidebar)
	bind(shortcutToggleRightPanel, a.ToggleRightPanel)
	bind(shortcutRightPanelLauncher, a.ShowRightPanelLauncher)
	bind(shortcutToggleDiff, a.ToggleDiffPanel)

	openNewTab := func() {
		if a.ShowOnboarding || a.ShowSettings {
			return
		}
		a.openOrReuseBlankTab(a.focusedPane())
		a.markTabs()
	}
	bind(shortcutNewTab, openNewTab)
	bind(shortcutNewChat, openNewTab)
	bind(shortcutCloseTab, func() {
		if a.ShowOnboarding || a.ShowSettings {
			return
		}
		p := a.focusedPane()
		a.closeTab(p, p.ActiveTab)
		a.markPanes()
	})
	bind(shortcutRenameTab, func() {
		if a.ShowOnboarding || a.ShowSettings {
			return
		}
		p := a.focusedPane()
		if tab := p.currentTab(); tab != nil {
			a.startRenameTab(a.lang(), p, tab)
			a.markOverlays()
		}
	})
	bind(shortcutToggleSplit, func() {
		if a.ShowOnboarding || a.ShowSettings {
			return
		}
		a.toggleSplitPane()
		a.markPanes()
	})
	bind(shortcutNavBack, func() {
		if a.ShowOnboarding || a.ShowSettings || !a.canNavBack() {
			return
		}
		a.navBack()
		a.markTabs()
	})
	bind(shortcutNavForward, func() {
		if a.ShowOnboarding || a.ShowSettings || !a.canNavForward() {
			return
		}
		a.navForward()
		a.markTabs()
	})
	bind(shortcutTaskOverview, func() {
		if a.ShowOnboarding || a.ShowSettings {
			return
		}
		a.ToggleTaskOverview()
	})
	bind(shortcutToggleTerminal, func() {
		if a.ShowOnboarding || a.ShowSettings {
			return
		}
		if tab := a.activeTab(); tab != nil {
			a.toggleTerminalTrayForTab(tab)
			a.markChat()
		}
	})
	bind(shortcutToggleVoice, func() {
		a.toggleVoiceInputActiveTab()
	})
}
