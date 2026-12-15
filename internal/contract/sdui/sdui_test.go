package sdui

//go:generate go run ../sdkgen

import (
	"strings"
	"testing"
)

func TestLocalizedTextResolve(t *testing.T) {
	lt := LocalizedText{
		"en":      "Quota Monitor",
		"zh-Hans": "配额监控",
		"zh-Hant": "配額監控",
		"ja":      "クォータ監視",
	}

	if got := lt.Resolve("zh-Hans", "fallback"); got != "配额监控" {
		t.Fatalf("zh-Hans = %q, want 配额监控", got)
	}
	if got := lt.Resolve("zh-CN", "fallback"); got != "配额监控" {
		t.Fatalf("zh-CN = %q, want 配额监控", got)
	}
	if got := lt.Resolve("zh_TW", "fallback"); got != "配額監控" {
		t.Fatalf("zh_TW = %q, want 配額監控", got)
	}
	if got := lt.Resolve("ja-JP", "fallback"); got != "クォータ監視" {
		t.Fatalf("ja-JP = %q, want クォータ監視", got)
	}
	if got := lt.Resolve("fr-FR", "fallback"); got != "Quota Monitor" {
		t.Fatalf("fr-FR fallback to en = %q, want Quota Monitor", got)
	}
	if got := (LocalizedText{}).Resolve("en", "default-id"); got != "default-id" {
		t.Fatalf("empty map = %q, want default-id", got)
	}
}

func TestValidateTreeBoundsAndProtection(t *testing.T) {
	okTree := &UINode{
		ID:   "root",
		Kind: NodeColumn,
		Children: []UINode{
			{ID: "card-1", Kind: NodeCard, Children: []UINode{{Kind: NodeCodeBlock}, {Kind: NodeDiffViewer}}},
		},
	}
	if err := ValidateTree(okTree); err != nil {
		t.Fatalf("valid tree failed: %v", err)
	}

	// Unknown node kind rejected.
	if err := ValidateTree(&UINode{Kind: NodeKind("webview_iframe")}); err == nil {
		t.Fatal("expected unknown node kind error")
	}

	// Protected security surface rejected.
	protTree := &UINode{
		Kind: NodeColumn,
		Children: []UINode{
			{ID: "security:approval_gate", Kind: NodeCard},
		},
	}
	if err := ValidateTree(protTree); err == nil || !strings.Contains(err.Error(), "protected") {
		t.Fatalf("expected protected surface error, got: %v", err)
	}

	// Depth > MaxTreeDepth rejected.
	deep := &UINode{Kind: NodeColumn}
	cur := deep
	for range MaxTreeDepth {
		cur.Children = []UINode{{Kind: NodeColumn}}
		cur = &cur.Children[0]
	}
	if err := ValidateTree(deep); err == nil || !strings.Contains(err.Error(), "depth") {
		t.Fatalf("expected depth error, got: %v", err)
	}

	// Node count > MaxTreeNodes rejected.
	wide := &UINode{Kind: NodeColumn, Children: make([]UINode, MaxTreeNodes)}
	for i := range wide.Children {
		wide.Children[i] = UINode{Kind: NodeText}
	}
	if err := ValidateTree(wide); err == nil || !strings.Contains(err.Error(), "node count") {
		t.Fatalf("expected node count error, got: %v", err)
	}
}

func TestValidatePatchProtectsSecuritySurfaces(t *testing.T) {
	valid := UIPatch{
		ID:      "p1",
		Target:  "v1:theme:brand",
		Op:      PatchOverrideTheme,
		Enabled: true,
		Theme:   &ThemeOverride{AccentLight: "#2563EB"},
	}
	if err := ValidatePatch(valid); err != nil {
		t.Fatalf("valid patch failed: %v", err)
	}

	for _, target := range []string{
		"security:approval_gate",
		"v1:security:plugin_permission_review",
		"slot:security:worktree_delete_confirm",
	} {
		err := ValidatePatch(UIPatch{
			ID:     "bad",
			Target: target,
			Op:     PatchOverrideSlot,
			Replacement: &UINode{
				Kind: NodeCard,
			},
		})
		if err == nil {
			t.Fatalf("expected protected target %q to be rejected", target)
		}
	}
}
