package i18n

import (
	"encoding/json"
	"regexp"
	"slices"
	"strings"
	"testing"
)

var placeholderRe = regexp.MustCompile(`\{[a-zA-Z0-9_]+\}`)

func readLocaleMap(t *testing.T, tag string) map[string]string {
	t.Helper()
	raw, err := localeFiles.ReadFile("locales/" + tag + ".json")
	if err != nil {
		t.Fatalf("read locales/%s.json: %v", tag, err)
	}
	var m map[string]string
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("unmarshal locales/%s.json: %v", tag, err)
	}
	return m
}

func extractPlaceholders(s string) []string {
	matches := placeholderRe.FindAllString(s, -1)
	slices.Sort(matches)
	return matches
}

func TestCatalogKeyAndPlaceholderParity(t *testing.T) {
	if len(AllLocales()) != len(Supported) {
		t.Fatalf("AllLocales() len=%d != Supported len=%d", len(AllLocales()), len(Supported))
	}

	en := readLocaleMap(t, "en")
	for _, loc := range AllLocales() {
		if loc.Tag == "" || loc.NativeName == "" || loc.ShortLabel == "" {
			t.Errorf("incomplete LocaleInfo metadata: %+v", loc)
		}
		got := readLocaleMap(t, loc.Tag)

		for k, enVal := range en {
			if strings.HasPrefix(k, "@") {
				continue
			}
			val, ok := got[k]
			if !ok {
				t.Errorf("key %q present in en.json but missing in %s.json", k, loc.Tag)
				continue
			}
			if strings.TrimSpace(val) == "" {
				t.Errorf("key %q is empty in %s.json", k, loc.Tag)
				continue
			}
			enPh := extractPlaceholders(enVal)
			gotPh := extractPlaceholders(val)
			if !slices.Equal(enPh, gotPh) {
				t.Errorf("placeholder mismatch for key %q in %s.json: en=%v got=%v", k, loc.Tag, enPh, gotPh)
			}
		}

		for k := range got {
			if strings.HasPrefix(k, "@") {
				continue
			}
			if _, ok := en[k]; !ok {
				t.Errorf("extra key %q present in %s.json but missing in en.json", k, loc.Tag)
			}
		}
	}
}

func TestTerminologyConsistencyZhHans(t *testing.T) {
	zh := readLocaleMap(t, "zh-Hans")
	forbidden := []string{
		"工作树",
		"折叠侧边栏",
		"暂无未合并改动",
		"(EN / 中文)",
		"聊天",
	}
	for k, v := range zh {
		if strings.HasPrefix(k, "@") {
			continue
		}
		for _, bad := range forbidden {
			if strings.Contains(v, bad) {
				t.Errorf("zh-Hans.json key %q contains deprecated/inconsistent term %q: %q", k, bad, v)
			}
		}
	}
	if zh["settings.nav.agents"] != "智能体" {
		t.Errorf("expected settings.nav.agents to be %q, got %q", "智能体", zh["settings.nav.agents"])
	}
	if zh["settings.group.workspace"] != "开发与智能体" {
		t.Errorf("expected settings.group.workspace to be %q, got %q", "开发与智能体", zh["settings.group.workspace"])
	}
	if zh["newWorktree.agentLabel"] != "Agent" {
		t.Errorf("expected newWorktree.agentLabel to be %q, got %q", "Agent", zh["newWorktree.agentLabel"])
	}
}

func TestNormalizeNextLocaleAndFormat(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"zh_CN.UTF-8", "zh-Hans"},
		{"zh-SG", "zh-Hans"},
		{"zh", "zh-Hans"},
		{"zh_TW.UTF-8", "zh-Hant"},
		{"zh-HK", "zh-Hant"},
		{"zh-MO", "zh-Hant"},
		{"zh-Hant-TW", "zh-Hant"},
		{"ja-JP", "ja"},
		{"ko_KR.UTF-8", "ko"},
		{"es-MX", "es"},
		{"fr-CA", "fr"},
		{"de-AT", "de"},
		{"en-US", "en"},
		{"", "en"},
		{"pt-BR", "en"},
	}
	for _, tc := range cases {
		if got := Normalize(tc.in); got != tc.want {
			t.Errorf("Normalize(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}

	// Verify NextLocale visits every supported locale in order and wraps around.
	cur := Supported[0]
	for i := 1; i <= len(Supported); i++ {
		cur = NextLocale(cur)
		want := Supported[i%len(Supported)]
		if cur != want {
			t.Fatalf("NextLocale step %d = %q, want %q", i, cur, want)
		}
	}

	if got := NativeName("zh-TW"); got != "繁體中文" {
		t.Fatalf("NativeName(zh-TW) = %q, want 繁體中文", got)
	}
	if got := ShortLabel("ja-JP"); got != "日本語" {
		t.Fatalf("ShortLabel(ja-JP) = %q, want 日本語", got)
	}

	if got := Tf("en", "tab.diffCount", map[string]any{"count": 3}); got != "Diff 3" {
		t.Fatalf("unexpected en formatted diffCount: %q", got)
	}
	if got := Tf("zh-Hans", "menu.splitAriaPrefix", map[string]any{"dir": "下"}); got != "移至拆分 下" {
		t.Fatalf("unexpected zh-Hans formatted splitAriaPrefix: %q", got)
	}
	if got := T("zh-Hans", "menu.moveToSplit"); got != "将标签页移至拆分" {
		t.Fatalf("unexpected zh-Hans menu.moveToSplit: %q", got)
	}
	if got := T("ja", "settings.title"); got != "設定" {
		t.Fatalf("unexpected ja settings.title: %q", got)
	}
	if got := T("ko", "settings.title"); got != "설정" {
		t.Fatalf("unexpected ko settings.title: %q", got)
	}
	if got := T("es", "settings.title"); got != "Configuración" {
		t.Fatalf("unexpected es settings.title: %q", got)
	}
	if got := T("fr", "settings.title"); got != "Paramètres" {
		t.Fatalf("unexpected fr settings.title: %q", got)
	}
	if got := T("de", "settings.title"); got != "Einstellungen" {
		t.Fatalf("unexpected de settings.title: %q", got)
	}
}
