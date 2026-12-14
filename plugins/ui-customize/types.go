package main

import (
	"fmt"
	"strings"

	"github.com/wfu/mycode/sdk/plugin-go/sdui"
)

type accentPreset struct {
	ID         string
	NameZH     string
	NameEN     string
	LightHex   string // empty for default means no override
	DarkHex    string
	DisplayHex string
}

var accentPresets = []accentPreset{
	{ID: "default", NameZH: "默认极简蓝", NameEN: "Apple Blue", LightHex: "", DarkHex: "", DisplayHex: "#007AFF"},
	{ID: "emerald", NameZH: "翡翠青绿", NameEN: "Emerald", LightHex: "#059669", DarkHex: "#34D399", DisplayHex: "#059669"},
	{ID: "violet", NameZH: "星云紫罗兰", NameEN: "Violet", LightHex: "#6D28D9", DarkHex: "#A78BFA", DisplayHex: "#6D28D9"},
	{ID: "amber", NameZH: "日落琥珀", NameEN: "Amber", LightHex: "#D97706", DarkHex: "#FBBF24", DisplayHex: "#D97706"},
	{ID: "rose", NameZH: "玫瑰绯红", NameEN: "Rose", LightHex: "#E11D48", DarkHex: "#FB7185", DisplayHex: "#E11D48"},
	{ID: "slate", NameZH: "深邃石墨", NameEN: "Graphite", LightHex: "#3F3F46", DarkHex: "#A1A1AA", DisplayHex: "#3F3F46"},
	{ID: "custom", NameZH: "自定义 HEX", NameEN: "Custom HEX", LightHex: "", DarkHex: "", DisplayHex: "Custom"},
}

func presetIndexByID(id string) int {
	for i, p := range accentPresets {
		if p.ID == id {
			return i
		}
	}
	return 0
}

func presetByID(id string) accentPreset {
	return accentPresets[presetIndexByID(id)]
}

type customizeConfig struct {
	// Brand & Theme
	AccentPreset string `json:"accent_preset"`
	AccentLight  string `json:"accent_light,omitempty"`
	AccentDark   string `json:"accent_dark,omitempty"`
	AppName      string `json:"app_name,omitempty"`
	FooterText   string `json:"footer_text,omitempty"`

	// Sidebar Sections & Navigation
	HideProjects   bool   `json:"hide_projects,omitempty"`
	RenameProjects string `json:"rename_projects,omitempty"`
	HideChats      bool   `json:"hide_chats,omitempty"`
	RenameChats    string `json:"rename_chats,omitempty"`
	HidePinned     bool   `json:"hide_pinned,omitempty"`
	RenamePinned   string `json:"rename_pinned,omitempty"`
	RenameNewChat  string `json:"rename_new_chat,omitempty"`
	RenamePlugins  string `json:"rename_plugins,omitempty"`
	HideScheduled  bool   `json:"hide_scheduled,omitempty"`

	// Welcome / New Chat Screen
	WelcomeTitle    string `json:"welcome_title,omitempty"`
	WelcomeSubtitle string `json:"welcome_subtitle,omitempty"`
	HidePrompts     bool   `json:"hide_prompts,omitempty"`
	HideShortcuts   bool   `json:"hide_shortcuts,omitempty"`
	Prompt1         string `json:"prompt_1,omitempty"`
	Prompt2         string `json:"prompt_2,omitempty"`
	Prompt3         string `json:"prompt_3,omitempty"`
	Prompt4         string `json:"prompt_4,omitempty"`
}

func defaultCustomizeConfig() customizeConfig {
	return customizeConfig{
		AccentPreset: "default",
	}
}

type uiState struct {
	ActiveTab int // 0=brand, 1=sidebar, 2=welcome, 3=patches
}

func normalizeHex(raw string) (string, bool) {
	v := strings.TrimSpace(raw)
	if v == "" {
		return "", true
	}
	if !strings.HasPrefix(v, "#") {
		v = "#" + v
	}
	if len(v) != 7 {
		return "", false
	}
	for i := 1; i < 7; i++ {
		c := v[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return "", false
		}
	}
	return strings.ToUpper(v), true
}

func (c customizeConfig) effectiveAccents() (lightHex, darkHex string) {
	if c.AccentPreset == "custom" {
		l, _ := normalizeHex(c.AccentLight)
		d, _ := normalizeHex(c.AccentDark)
		return l, d
	}
	p := presetByID(c.AccentPreset)
	return p.LightHex, p.DarkHex
}

func singleText(v string) sdui.LocalizedText {
	t := strings.TrimSpace(v)
	return sdui.LocalizedText{
		"en":      t,
		"zh-Hans": t,
		"zh-Hant": t,
		"ja":      t,
		"ko":      t,
		"de":      t,
		"es":      t,
		"fr":      t,
	}
}

// buildPatches compiles customizeConfig into live Arc SDUI UIPatch instructions.
func (c customizeConfig) buildPatches() []sdui.UIPatch {
	var patches []sdui.UIPatch
	prio := 10
	nextPrio := func() int {
		p := prio
		prio += 10
		return p
	}

	// 1. Brand & Theme Override
	lHex, dHex := c.effectiveAccents()
	appName := strings.TrimSpace(c.AppName)
	footer := strings.TrimSpace(c.FooterText)
	if appName != "" || footer != "" || lHex != "" || dHex != "" {
		var parts []string
		if lHex != "" {
			parts = append(parts, "强调色 "+lHex)
		}
		if appName != "" {
			parts = append(parts, "品牌名 "+appName)
		}
		if footer != "" {
			parts = append(parts, "底部标识 "+footer)
		}
		patches = append(patches, sdui.UIPatch{
			ID:          "brand-theme",
			Target:      "v1:theme:brand",
			Op:          sdui.PatchOverrideTheme,
			Priority:    nextPrio(),
			Enabled:     true,
			Description: strings.Join(parts, " · "),
			Theme: &sdui.ThemeOverride{
				AppName:     appName,
				AccentLight: lHex,
				AccentDark:  dHex,
				FooterText:  footer,
			},
		})
	}

	// 2. Sidebar Sections
	addSection := func(itemID, labelZH string, hide bool, rename string) {
		if hide {
			patches = append(patches, sdui.UIPatch{
				ID:          "hide-sec-" + itemID,
				Target:      "v1:sidebar:sections",
				Op:          sdui.PatchHideItem,
				Priority:    nextPrio(),
				Enabled:     true,
				Description: fmt.Sprintf("隐藏侧栏「%s」分区", labelZH),
				ItemID:      itemID,
			})
		} else if r := strings.TrimSpace(rename); r != "" {
			patches = append(patches, sdui.UIPatch{
				ID:          "rename-sec-" + itemID,
				Target:      "v1:sidebar:sections",
				Op:          sdui.PatchRenameItem,
				Priority:    nextPrio(),
				Enabled:     true,
				Description: fmt.Sprintf("将侧栏「%s」重命名为「%s」", labelZH, r),
				ItemID:      itemID,
				Label:       singleText(r),
			})
		}
	}
	addSection("projects", "项目", c.HideProjects, c.RenameProjects)
	addSection("chats", "对话", c.HideChats, c.RenameChats)
	addSection("pinned", "置顶", c.HidePinned, c.RenamePinned)

	// 3. Sidebar Navigation
	if r := strings.TrimSpace(c.RenameNewChat); r != "" {
		patches = append(patches, sdui.UIPatch{
			ID:          "rename-nav-new-chat",
			Target:      "v1:sidebar:nav",
			Op:          sdui.PatchRenameItem,
			Priority:    nextPrio(),
			Enabled:     true,
			Description: fmt.Sprintf("将「新对话」重命名为「%s」", r),
			ItemID:      "new_chat",
			Label:       singleText(r),
		})
	}
	if r := strings.TrimSpace(c.RenamePlugins); r != "" {
		patches = append(patches, sdui.UIPatch{
			ID:          "rename-nav-plugins",
			Target:      "v1:sidebar:nav",
			Op:          sdui.PatchRenameItem,
			Priority:    nextPrio(),
			Enabled:     true,
			Description: fmt.Sprintf("将「插件中心」重命名为「%s」", r),
			ItemID:      "plugin_center",
			Label:       singleText(r),
		})
	}
	if c.HideScheduled {
		patches = append(patches, sdui.UIPatch{
			ID:          "hide-nav-scheduled",
			Target:      "v1:sidebar:nav",
			Op:          sdui.PatchHideItem,
			Priority:    nextPrio(),
			Enabled:     true,
			Description: "隐藏侧栏「定时任务」入口",
			ItemID:      "mycode-scheduled-tasks",
		})
	}

	// 4. Welcome / New Chat Screen
	addWelcomeRename := func(itemID, descLabel, val string) {
		if r := strings.TrimSpace(val); r != "" {
			patches = append(patches, sdui.UIPatch{
				ID:          "welcome-" + itemID,
				Target:      "v1:welcome:home",
				Op:          sdui.PatchRenameItem,
				Priority:    nextPrio(),
				Enabled:     true,
				Description: fmt.Sprintf("自定义欢迎页%s", descLabel),
				ItemID:      itemID,
				Label:       singleText(r),
			})
		}
	}
	addWelcomeRename("title", "主标题", c.WelcomeTitle)
	addWelcomeRename("subtitle", "副标题", c.WelcomeSubtitle)
	if c.HidePrompts {
		patches = append(patches, sdui.UIPatch{
			ID:          "welcome-hide-prompts",
			Target:      "v1:welcome:home",
			Op:          sdui.PatchHideItem,
			Priority:    nextPrio(),
			Enabled:     true,
			Description: "隐藏欢迎页 4 张快捷提示卡片",
			ItemID:      "prompts",
		})
	} else {
		addWelcomeRename("prompt_1", "快捷提示 #1", c.Prompt1)
		addWelcomeRename("prompt_2", "快捷提示 #2", c.Prompt2)
		addWelcomeRename("prompt_3", "快捷提示 #3", c.Prompt3)
		addWelcomeRename("prompt_4", "快捷提示 #4", c.Prompt4)
	}
	if c.HideShortcuts {
		patches = append(patches, sdui.UIPatch{
			ID:          "welcome-hide-shortcuts",
			Target:      "v1:welcome:home",
			Op:          sdui.PatchHideItem,
			Priority:    nextPrio(),
			Enabled:     true,
			Description: "隐藏欢迎页底部快捷键提示栏",
			ItemID:      "shortcuts",
		})
	}

	return patches
}
