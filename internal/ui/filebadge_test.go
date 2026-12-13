package mycodeui

import "testing"

func TestParseToolFileRef(t *testing.T) {
	cases := []struct {
		in       string
		wantName string
		wantDir  string
		wantLine string
		wantNote string
	}{
		{"internal/ui/chat.go:1-200", "chat.go", "internal/ui", "#L1-200", ""},
		{"internal/ui/chat.go:42+", "chat.go", "internal/ui", "#L42+", ""},
		{"src/jobs/market-etf-flows-update.ts #L120-271", "market-etf-flows-update.ts", "src/jobs", "#L120-271", ""},
		{"service.ts#L1-120", "service.ts", "", "#L1-120", ""},
		{"internal/agent/tool_semantic.go", "tool_semantic.go", "internal/agent", "", ""},
		{"README.md", "README.md", "", "", ""},
		{"internal/ui/chat.go (+2)", "chat.go", "internal/ui", "", "(+2)"},
		{"./src/App.tsx:10", "App.tsx", "src", "#L10", ""},
	}
	for _, tc := range cases {
		got, ok := parseToolFileRef(tc.in)
		if !ok {
			t.Fatalf("parseToolFileRef(%q) returned ok=false", tc.in)
		}
		if got.Name != tc.wantName || got.Dir != tc.wantDir || got.LineAnchor != tc.wantLine || got.Note != tc.wantNote {
			t.Errorf("parseToolFileRef(%q) = %+v, want name=%q dir=%q line=%q note=%q",
				tc.in, got, tc.wantName, tc.wantDir, tc.wantLine, tc.wantNote)
		}
		wantRel := tc.wantName
		if tc.wantDir != "" {
			wantRel = tc.wantDir + "/" + tc.wantName
		}
		if got.RelPath != wantRel {
			t.Errorf("parseToolFileRef(%q).RelPath = %q, want %q", tc.in, got.RelPath, wantRel)
		}
	}

	if _, ok := parseToolFileRef(""); ok {
		t.Fatal("expected empty string to return ok=false")
	}
	if _, ok := parseToolFileRef("."); ok {
		t.Fatal("expected '.' to return ok=false")
	}
	for _, truncated := range []string{"internal/ui/…", "internal/age…", "internal/ui/...", "~/go/pkg/mod/github.com/egoist/mygo@v1.0.0…"} {
		if ref, ok := parseToolFileRef(truncated); ok {
			t.Fatalf("expected truncated legacy path %q to return ok=false, got %+v", truncated, ref)
		}
	}
}

func TestFileTypeBadgeFor(t *testing.T) {
	cases := []struct {
		name      string
		wantText  string
		wantIsTst bool
	}{
		{"market-etf-flows-update.ts", "TS", false},
		{"market-etf-flows-update.test.ts", "TS", true},
		{"market-charts.spec.ts", "TS", true},
		{"DataTable.tsx", "TSX", false},
		{"chat.go", "GO", false},
		{"chat_test.go", "GO", true},
		{"index.js", "JS", false},
		{"index.test.js", "JS", true},
		{"main.py", "PY", false},
		{"test_main.py", "PY", true},
		{"lib.rs", "RS", false},
		{"package.json", "{}", false},
		{"README.md", "MD", false},
		{"release.yml", "YML", false},
		{"styles.css", "CSS", false},
		{"index.html", "<>", false},
		{"deploy.sh", "SH", false},
		{"schema.sql", "SQL", false},
		{"Dockerfile", "DKR", false},
		{"preview.png", "IMG", false},
		{"report.pdf", "PDF", false},
		{"metrics.csv", "CSV", false},
		{"notes.unknownext", "", false},
	}
	for _, tc := range cases {
		spec := fileTypeSpecFor(tc.name)
		if spec.Glyph != tc.wantText || spec.IsTest != tc.wantIsTst {
			t.Errorf("fileTypeSpecFor(%q) = {Glyph:%q IsTest:%v}, want {Glyph:%q IsTest:%v}",
				tc.name, spec.Glyph, spec.IsTest, tc.wantText, tc.wantIsTst)
		}
	}
}

func TestFindDiffFileIndex(t *testing.T) {
	files := []*DiffFile{
		{Name: "rate_limit.go", Path: "internal/middleware/rate_limit.go"},
		{Name: "routes.go", Path: "internal/api/routes.go"},
		{Name: "index.ts", Path: "src/a/index.ts"},
		{Name: "index.ts", Path: "src/b/index.ts"},
	}
	if got := findDiffFileIndex(files, "internal/api/routes.go"); got != 1 {
		t.Fatalf("exact match = %d, want 1", got)
	}
	if got := findDiffFileIndex(files, "./internal/middleware/rate_limit.go"); got != 0 {
		t.Fatalf("cleaned exact match = %d, want 0", got)
	}
	if got := findDiffFileIndex(files, "routes.go"); got != 1 {
		t.Fatalf("unique basename fallback = %d, want 1", got)
	}
	if got := findDiffFileIndex(files, "index.ts"); got != -1 {
		t.Fatalf("ambiguous basename should return -1, got %d", got)
	}
	if got := findDiffFileIndex(files, "src/b/index.ts"); got != 3 {
		t.Fatalf("disambiguated path = %d, want 3", got)
	}
}
