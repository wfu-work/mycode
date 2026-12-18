package pricing

import (
	"strings"
	"unicode"
)

// NormalizeEffort canonicalizes thinking/reasoning effort level tokens across
// Antigravity, Claude Code, Codex, and OpenCode into a stable lowercase key.
func NormalizeEffort(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	if s == "" {
		return ""
	}
	s = strings.Trim(s, "()[]（）")
	s = strings.ReplaceAll(s, "_", "-")
	s = strings.Join(strings.Fields(s), "-")
	switch s {
	case "xhigh", "extra-high", "extrahigh", "very-high", "极高":
		return "xhigh"
	case "ultra", "究极":
		return "ultra"
	case "max", "maximum", "极限", "最大":
		return "max"
	case "high", "高":
		return "high"
	case "medium", "med", "moderate", "中":
		return "medium"
	case "low", "低":
		return "low"
	case "minimal", "min", "very-low", "极低":
		return "minimal"
	case "thinking", "think", "思考":
		return "thinking"
	default:
		return ""
	}
}

// FormatEffortLabel converts a canonical (or raw) effort level into the
// localized zh-Hans label matching MyCode's composer pill.
func FormatEffortLabel(effort string) string {
	switch NormalizeEffort(effort) {
	case "xhigh":
		return "极高"
	case "ultra":
		return "究极"
	case "max":
		return "极限"
	case "high":
		return "高"
	case "medium":
		return "中"
	case "low":
		return "低"
	case "minimal":
		return "极低"
	case "thinking":
		return "思考"
	default:
		return ""
	}
}

var modelEffortSuffixes = []struct {
	suffix string
	effort string
}{
	{"-extra-high", "xhigh"},
	{"_extra_high", "xhigh"},
	{"-extra_high", "xhigh"},
	{"-xhigh", "xhigh"},
	{"_xhigh", "xhigh"},
	{"-ultra", "ultra"},
	{"_ultra", "ultra"},
	{"-max", "max"},
	{"_max", "max"},
	{"-high", "high"},
	{"_high", "high"},
	{"-medium", "medium"},
	{"_medium", "medium"},
	{"-med", "medium"},
	{"_med", "medium"},
	{"-low", "low"},
	{"_low", "low"},
	{"-minimal", "minimal"},
	{"_minimal", "minimal"},
	{"-min", "minimal"},
	{"_min", "minimal"},
	{"-thinking", "thinking"},
	{"_thinking", "thinking"},
}

// SplitModelAndEffort separates any trailing effort qualifier encoded inside
// rawModel (such as "gemini-4-neon-xhigh", "Gemini 4 Neon (XHigh)",
// "Gemini 4 Neon · 极高", or "gpt-5.4@high") from the base model identifier.
// An explicit non-empty effort overrides the parsed suffix.
func SplitModelAndEffort(rawModel, explicitEffort string) (baseModel string, effort string) {
	base := strings.TrimSpace(rawModel)
	parsedEffort := ""

	// 1. Handle middle-dot display form: "Gemini 4 Neon · 极高"
	if idx := strings.LastIndex(base, "·"); idx > 0 {
		tail := strings.TrimSpace(base[idx+len("·"):])
		if eff := NormalizeEffort(tail); eff != "" {
			parsedEffort = eff
			base = strings.TrimSpace(base[:idx])
		}
	}

	// 2. Handle parenthesized label form: "Gemini 4 Neon (Extra High)" or "Gemini 4 Neon（极高）"
	if parsedEffort == "" {
		for _, pair := range [][2]string{{"(", ")"}, {"（", "）"}} {
			if strings.HasSuffix(base, pair[1]) {
				if open := strings.LastIndex(base, pair[0]); open > 0 {
					inside := strings.TrimSpace(base[open+len(pair[0]) : len(base)-len(pair[1])])
					if eff := NormalizeEffort(inside); eff != "" {
						parsedEffort = eff
						base = strings.TrimSpace(base[:open])
						break
					}
				}
			}
		}
	}

	// 3. Handle separator qualifiers: "gpt-5.4@xhigh" or "claude-opus-4-6#max"
	if parsedEffort == "" {
		for _, sep := range []string{"@", "#"} {
			if idx := strings.LastIndex(base, sep); idx > 0 {
				tail := strings.TrimSpace(base[idx+1:])
				if eff := NormalizeEffort(tail); eff != "" {
					parsedEffort = eff
					base = strings.TrimSpace(base[:idx])
					break
				}
			}
		}
	}

	// 4. Handle CLI model ID effort suffixes: "gemini-4-neon-xhigh", "claude-opus-5-5-medium"
	if parsedEffort == "" {
		low := strings.ToLower(base)
		for _, item := range modelEffortSuffixes {
			if strings.HasSuffix(low, item.suffix) && len(base) > len(item.suffix) {
				parsedEffort = item.effort
				base = strings.TrimSpace(base[:len(base)-len(item.suffix)])
				break
			}
		}
	}

	if exp := NormalizeEffort(explicitEffort); exp != "" {
		return base, exp
	}
	return base, parsedEffort
}

// canonicalDisplayNames maps canonical normalized model IDs to their official
// human-readable display names (matching MyCode's composer & BuiltinCatalogModels).
var canonicalDisplayNames = map[string]string{
	// Google / Antigravity
	"gemini-4-neon":     "Gemini 4 Neon",
	"gemini-4-carbon":   "Gemini 4 Carbon",
	"gemini-4-hydrogen": "Gemini 4 Hydrogen",
	"gemini-4-argon":    "Gemini 4 Argon",
	"gemini-3-pro":      "Gemini 3 Pro",
	"gemini-3-flash":    "Gemini 3 Flash",
	"gemini-2.5-pro":    "Gemini 2.5 Pro",
	"gemini-2.5-flash":  "Gemini 2.5 Flash",
	"gemini-2.0-flash":  "Gemini 2.0 Flash",
	// Anthropic Claude
	"claude-opus-5-5":   "Claude Opus 5.5",
	"claude-sonnet-5-5": "Claude Sonnet 5.5",
	"claude-opus-4-6":   "Claude Opus 4.6",
	"claude-sonnet-4-6": "Claude Sonnet 4.6",
	"claude-opus-4-5":   "Claude Opus 4.5",
	"claude-sonnet-4-5": "Claude Sonnet 4.5",
	"claude-haiku-4-5":  "Claude Haiku 4.5",
	"claude-opus-4":     "Claude Opus 4",
	"claude-sonnet-4":   "Claude Sonnet 4",
	"claude-haiku-4":    "Claude Haiku 4",
	"claude-fable":      "Claude Fable",
	"claude-3-7-sonnet": "Claude 3.7 Sonnet",
	"claude-3-5-sonnet": "Claude 3.5 Sonnet",
	"claude-3-5-haiku":  "Claude 3.5 Haiku",
	"opus":              "Claude Opus",
	"sonnet":            "Claude Sonnet",
	"haiku":             "Claude Haiku",
	"fable":             "Claude Fable",
	// OpenAI / Codex
	"gpt-5.4":       "GPT-5.4",
	"gpt-5.3-codex": "GPT-5.3 Codex",
	"gpt-5.2-codex": "GPT-5.2 Codex",
	"gpt-5-codex":   "GPT-5 Codex",
	"gpt-5":         "GPT-5",
	"gpt-5-mini":    "GPT-5 Mini",
	"gpt-4.1":       "GPT-4.1",
	"gpt-4.1-mini":  "GPT-4.1 Mini",
	"gpt-4o":        "GPT-4o",
	"gpt-4o-mini":   "GPT-4o Mini",
	"codex-mini":    "Codex Mini",
	"o4-mini":       "o4-mini",
	"o3":            "o3",
	"o3-mini":       "o3-mini",
	// DeepSeek / Kimi / GLM
	"deepseek-r1":   "DeepSeek R1",
	"deepseek-chat": "DeepSeek V3",
	"deepseek-v3":   "DeepSeek V3",
	"kimi-k2":       "Kimi K2",
	"glm-4.5":       "GLM-4.5",
}

// friendlyLabelToCanonical maps lowercased display labels back to canonical keys
// so friendly labels (e.g. "Gemini 4 Neon") and raw IDs (e.g. "gemini-4-neon-xhigh")
// collapse to the exact same canonical base model key for grouping and matching.
var friendlyLabelToCanonical = func() map[string]string {
	m := make(map[string]string, len(canonicalDisplayNames)+8)
	for id, disp := range canonicalDisplayNames {
		low := strings.ToLower(disp)
		if _, exists := m[low]; !exists {
			m[low] = id
		}
	}
	for _, cm := range BuiltinCatalogModels() {
		id := normalizeModelKey(cm.ID)
		low := strings.ToLower(strings.TrimSpace(cm.Name))
		if id != "" && low != "" {
			if _, exists := m[low]; !exists {
				m[low] = id
			}
		}
	}
	// Handle legacy inverted shorthand just in case stored records contain it.
	m["neon-4"] = "gemini-4-neon"
	m["carbon-4"] = "gemini-4-carbon"
	m["hydrogen-4"] = "gemini-4-hydrogen"
	m["argon-4"] = "gemini-4-argon"
	return m
}()

func stripReleaseDateSuffix(s string) string {
	// Strip trailing -YYYYMMDD (8 digits) or -YYYY-MM-DD (10 chars) version pins.
	if len(s) > 9 && s[len(s)-9] == '-' && isAllDigits(s[len(s)-8:]) {
		return s[:len(s)-9]
	}
	if len(s) > 11 && s[len(s)-11] == '-' && s[len(s)-6] == '-' && s[len(s)-3] == '-' &&
		isAllDigits(s[len(s)-10:len(s)-6]) && isAllDigits(s[len(s)-5:len(s)-3]) && isAllDigits(s[len(s)-2:]) {
		return s[:len(s)-11]
	}
	return s
}

func isAllDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// CanonicalModelKey normalizes a raw model ID or display name into a canonical
// effort-stripped base model key (e.g. "gemini-4-neon-xhigh", "gemini-4-neon",
// and "Gemini 4 Neon" all normalize to "gemini-4-neon").
func CanonicalModelKey(rawModel string) string {
	base, _ := SplitModelAndEffort(rawModel, "")
	if base == "" {
		return ""
	}
	lowTrim := strings.ToLower(strings.TrimSpace(base))
	if canon, ok := friendlyLabelToCanonical[lowTrim]; ok {
		return canon
	}

	norm := normalizeModelKey(base)
	for _, pref := range []string{"anthropic/", "openai/", "google/", "vertex/", "deepseek/", "moonshot/", "zhipu/"} {
		norm = strings.TrimPrefix(norm, pref)
	}
	norm = strings.TrimPrefix(norm, "model-anthropic-")
	norm = strings.TrimSuffix(norm, ":latest")
	norm = strings.TrimSuffix(norm, "-latest")
	norm = stripReleaseDateSuffix(norm)
	// Strip effort again in case a date suffix sat after it or prefixes shifted.
	norm, _ = SplitModelAndEffort(norm, "")
	norm = strings.TrimSpace(norm)

	// Collapse whitespace inside friendly names to check canonical equivalents.
	if strings.Contains(norm, " ") {
		if canon, ok := friendlyLabelToCanonical[norm]; ok {
			return canon
		}
		norm = strings.Join(strings.Fields(norm), "-")
	}
	if canon, ok := friendlyLabelToCanonical[norm]; ok {
		return canon
	}

	// Normalize common dot/dash version spellings to canonical form.
	replacements := [][2]string{
		{"claude-opus-5.5", "claude-opus-5-5"},
		{"claude-sonnet-5.5", "claude-sonnet-5-5"},
		{"claude-opus-4.6", "claude-opus-4-6"},
		{"claude-sonnet-4.6", "claude-sonnet-4-6"},
		{"claude-opus-4.5", "claude-opus-4-5"},
		{"claude-sonnet-4.5", "claude-sonnet-4-5"},
		{"claude-haiku-4.5", "claude-haiku-4-5"},
		{"claude-3.7-sonnet", "claude-3-7-sonnet"},
		{"claude-3.5-sonnet", "claude-3-5-sonnet"},
		{"claude-3.5-haiku", "claude-3-5-haiku"},
		{"gemini-2-5-", "gemini-2.5-"},
		{"gemini-2-0-", "gemini-2.0-"},
		{"gpt-5-4", "gpt-5.4"},
		{"gpt-5-3-codex", "gpt-5.3-codex"},
		{"gpt-5-2-codex", "gpt-5.2-codex"},
		{"gpt-4-1", "gpt-4.1"},
		{"glm-4-5", "glm-4.5"},
	}
	for _, r := range replacements {
		if strings.HasPrefix(norm, r[0]) {
			norm = r[1] + norm[len(r[0]):]
		}
	}
	return norm
}

// SameModelFamily reports whether two model strings resolve to the same
// canonical base model (ignoring effort suffixes and release date pins).
func SameModelFamily(a, b string) bool {
	ka := CanonicalModelKey(a)
	kb := CanonicalModelKey(b)
	return ka != "" && ka == kb
}

// HasKnownDisplayName reports whether rawModel maps to an explicit official
// display name in the synced model catalog cache or built-in canonical table.
func HasKnownDisplayName(rawModel string) bool {
	base, _ := SplitModelAndEffort(rawModel, "")
	if base == "" {
		return false
	}
	canon := CanonicalModelKey(base)
	if _, ok := LookupCachedName(canon); ok {
		return true
	}
	if _, ok := LookupCachedName(base); ok {
		return true
	}
	_, ok := canonicalDisplayNames[canon]
	return ok
}

func cleanCatalogDisplayName(raw string) string {
	clean, _ := SplitModelAndEffort(raw, "")
	for _, suf := range []string{" (latest)", " (Latest)", " (default)", " (Default)"} {
		clean = strings.TrimSuffix(clean, suf)
	}
	return strings.TrimSpace(clean)
}

// FormatDisplayModel resolves rawModel into a clean human-readable official
// model name without effort suffixes (e.g. "gemini-4-neon-xhigh" -> "Gemini 4 Neon",
// "claude-opus-4-6-20250929" -> "Claude Opus 4.6", "gpt-5.4" -> "GPT-5.4").
func FormatDisplayModel(rawModel string) string {
	base, _ := SplitModelAndEffort(rawModel, "")
	if base == "" {
		return "—"
	}
	canon := CanonicalModelKey(base)

	// 1. Explicit user overrides in model-catalog-cache.json take highest precedence.
	if name, ok := LookupCachedOverrideName(canon); ok {
		if clean := cleanCatalogDisplayName(name); clean != "" {
			return clean
		}
	}
	if name, ok := LookupCachedOverrideName(base); ok {
		if clean := cleanCatalogDisplayName(name); clean != "" {
			return clean
		}
	}

	// 2. Built-in canonical display names (matching MyCode composer & catalog cleanly).
	if name, ok := canonicalDisplayNames[canon]; ok {
		return name
	}

	// 3. Remote synced model-catalog-cache.json names for newer / third-party models.
	if name, ok := LookupCachedRemoteName(canon); ok {
		if clean := cleanCatalogDisplayName(name); clean != "" {
			return clean
		}
	}
	if name, ok := LookupCachedRemoteName(base); ok {
		if clean := cleanCatalogDisplayName(name); clean != "" {
			return clean
		}
	}

	// 4. Preserve already human-readable multi-word display names (e.g. from CLI).
	if isReadableModelName(base) {
		return base
	}

	// 5. Clean fallback beautification for unknown or newly released model IDs.
	return beautifyModelID(canon)
}

// FormatModelWithEffort formats a model and optional reasoning effort level into
// the unified MyCode display string (e.g. "Gemini 4 Neon · 极高").
func FormatModelWithEffort(rawModel, effort string) string {
	base, eff := SplitModelAndEffort(rawModel, effort)
	disp := FormatDisplayModel(base)
	if disp == "" || disp == "—" {
		return "—"
	}
	if lbl := FormatEffortLabel(eff); lbl != "" {
		return disp + " · " + lbl
	}
	return disp
}

func isReadableModelName(s string) bool {
	if !strings.Contains(s, " ") {
		return false
	}
	hasUpper := false
	for _, r := range s {
		if unicode.IsUpper(r) {
			hasUpper = true
			break
		}
	}
	return hasUpper
}

func beautifyModelID(canon string) string {
	if canon == "" {
		return "—"
	}
	parts := strings.Split(canon, "-")
	var out []string
	for i := 0; i < len(parts); i++ {
		p := parts[i]
		if p == "" {
			continue
		}
		// Keep GPT-5.4 / GLM-4.5 / o4-mini hyphenated cleanly.
		if (p == "gpt" || p == "glm") && i+1 < len(parts) && len(parts[i+1]) > 0 && parts[i+1][0] >= '0' && parts[i+1][0] <= '9' {
			out = append(out, strings.ToUpper(p)+"-"+parts[i+1])
			i++
			continue
		}
		if len(p) == 2 && p[0] == 'o' && p[1] >= '1' && p[1] <= '9' {
			if i+1 < len(parts) && parts[i+1] == "mini" {
				out = append(out, p+"-mini")
				i++
				continue
			}
			out = append(out, p)
			continue
		}
		// Merge single-digit major+minor version pairs (e.g. claude opus 4 6 -> 4.6).
		if len(p) == 1 && p[0] >= '0' && p[0] <= '9' && i+1 < len(parts) && len(parts[i+1]) == 1 && parts[i+1][0] >= '0' && parts[i+1][0] <= '9' {
			out = append(out, p+"."+parts[i+1])
			i++
			continue
		}
		switch p {
		case "gpt", "glm", "ai", "vl":
			out = append(out, strings.ToUpper(p))
		case "deepseek":
			out = append(out, "DeepSeek")
		case "openai":
			out = append(out, "OpenAI")
		default:
			if p[0] >= 'a' && p[0] <= 'z' {
				out = append(out, strings.ToUpper(p[:1])+p[1:])
			} else {
				out = append(out, p)
			}
		}
	}
	if len(out) == 0 {
		return canon
	}
	return strings.Join(out, " ")
}
