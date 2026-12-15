package sdui

import (
	"fmt"
	"strings"
	"testing"
)

func TestIsProtectedSurfaceAndLocalizedTextResolve(t *testing.T) {
	for _, id := range []string{
		"security:remote_pairing_qr",
		"v1:security:app_update_verify",
		"slot:security:remote_pairing_qr",
	} {
		if !IsProtectedSurface(id) {
			t.Fatalf("expected %q to be protected", id)
		}
	}
	for _, id := range []string{"", "quota-card", "v1:custom-panel"} {
		if IsProtectedSurface(id) {
			t.Fatalf("expected %q not to be protected", id)
		}
	}

	lt := LocalizedText{"zh-Hans": "中文", "en": "English", "ja": "日本語"}
	if got := lt.Resolve("zh-Hans", "fb"); got != "中文" {
		t.Fatalf("Resolve(zh-Hans) = %q", got)
	}
	if got := lt.Resolve("fr", "fb"); got != "English" {
		t.Fatalf("Resolve(fr) = %q, want English fallback", got)
	}
	if got := (LocalizedText{"de": "Deutsch", "fr": "Français"}).Resolve("es", ""); got != "Deutsch" {
		t.Fatalf("Resolve deterministic sorted fallback = %q, want Deutsch", got)
	}
	if got := (LocalizedText{}).Resolve("en", "fb"); got != "fb" {
		t.Fatalf("Resolve empty = %q, want fb", got)
	}
}

func TestValidateTreeGuardrailsAndBuilders(t *testing.T) {
	if err := ValidateTree(nil); err == nil {
		t.Fatal("expected error for nil root")
	}

	// Build a rich valid tree exercising key fluent builders.
	root := Column("root", 12,
		PageHeader("hdr", Bi("标题", "Title"), Bi("副标题", "Sub"),
			ButtonL("btn-1", Bi("刷新", "Refresh"), "secondary", "refresh"),
		),
		CardL("card", Bi("概览", "Overview"), nil, Bi("正常", "OK"), ToneSuccess,
			Grid("kpis", 2, 8,
				KpiL("k1", Bi("费用", "Cost"), "$1.20", Bi("今日", "Today"), ToneAccent),
				ProgressL("p1", Bi("额度", "Budget"), "42%", 42, ToneWarning),
			),
			BarChart("bc", "vertical", 80, []BarChartItem{{Label: "Mon", Value: 10, ValueLabel: "$10"}}, nil),
			StackedBar("sb", 100, 10, []StackedBarSegment{{Label: "Input", Value: 60, Color: "#007AFF"}}),
			DataTableL("tbl", []any{"A", "B"}, [][]any{{"1", "2"}}, nil),
			ListItemL("li", Bi("项", "Item"), Bi("详情", "Sub"), Bi("状态", "OK"), ToneNeutral, "open", nil),
			CapsuleButtonL("cap", Bi("摘要", "Summary"), "open", ToneAccent, Bi("提示", "Tip"), ToneAccent),
		),
	)
	if err := ValidateTree(&root); err != nil {
		t.Fatalf("valid tree rejected: %v", err)
	}

	// Unknown node kind.
	badKind := UINode{ID: "x", Kind: NodeKind("script_tag")}
	if err := ValidateTree(&badKind); err == nil || !strings.Contains(err.Error(), "unsupported node kind") {
		t.Fatalf("expected unsupported node kind error, got %v", err)
	}

	// Protected surface ID in nested child.
	badProt := Column("ok", 4, Text("security:remote_pairing_qr", "hijack", 12, false))
	if err := ValidateTree(&badProt); err == nil || !strings.Contains(err.Error(), "protected security surface") {
		t.Fatalf("expected protected surface error, got %v", err)
	}

	// Exceed MaxTreeDepth.
	deep := Text("leaf", "end", 12, false)
	for i := 0; i < MaxTreeDepth+1; i++ {
		deep = Column(fmt.Sprintf("lvl-%d", i), 0, deep)
	}
	if err := ValidateTree(&deep); err == nil || !strings.Contains(err.Error(), "depth") {
		t.Fatalf("expected depth limit error, got %v", err)
	}

	// Exceed MaxTreeNodes.
	children := make([]UINode, MaxTreeNodes+1)
	for i := range children {
		children[i] = Divider(fmt.Sprintf("d-%d", i))
	}
	wide := Column("wide", 0, children...)
	if err := ValidateTree(&wide); err == nil || !strings.Contains(err.Error(), "node count") {
		t.Fatalf("expected node count limit error, got %v", err)
	}
}

func TestValidatePatchGuardrails(t *testing.T) {
	valid := UIPatch{
		ID:     "p1",
		Target: "sidebar.footer",
		Op:     "insert_after",
		ItemID: "custom-pill",
	}
	if err := ValidatePatch(valid); err != nil {
		t.Fatalf("valid patch failed: %v", err)
	}
	if err := ValidatePatch(UIPatch{ID: "p2"}); err == nil {
		t.Fatal("expected error for missing target/op")
	}
	if err := ValidatePatch(UIPatch{ID: "p3", Target: "security:app_update_verify", Op: "replace"}); err == nil {
		t.Fatal("expected protected target rejection")
	}
	badRepl := UINode{ID: "x", Kind: NodeKind("invalid")}
	if err := ValidatePatch(UIPatch{ID: "p4", Target: "topbar", Op: "replace", Replacement: &badRepl}); err == nil {
		t.Fatal("expected invalid replacement subtree rejection")
	}
}

// Compile the pre-FormPatch positional literal used by older SDK clients.
func TestLegacyPatchLayout(t *testing.T) {
	p := UIPatch{"p", "plugin", "slot", PatchHideItem, 5, true, "desc", "after", "item", nil, nil, nil}
	if p.ID != "p" || p.ItemID != "item" || !p.Enabled || p.Target != "slot" {
		t.Fatalf("changed patch layout: %+v", p)
	}
}
