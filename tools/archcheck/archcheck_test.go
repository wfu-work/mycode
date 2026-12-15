// Package archcheck enforces MyCode's Zero-CGO and unidirectional module
// architecture boundaries via Go AST scanning.
package archcheck_test

import (
	"fmt"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

const modulePrefix = "mycode/"

func repoRoot(t *testing.T) string {
	t.Helper()
	abs, err := filepath.Abs("../..")
	if err != nil {
		t.Fatalf("resolve repo root: %v", err)
	}
	return abs
}

func TestArchitecturalImportBoundaries(t *testing.T) {
	root := repoRoot(t)
	fset := token.NewFileSet()
	scanned := 0
	scannedSDK := 0
	scannedPlugins := 0

	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			switch d.Name() {
			case ".git", "build", "bin", "dist", "vendor", "mobile":
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		isTest := strings.HasSuffix(rel, "_test.go")

		mode := parser.ImportsOnly
		if checkHostCalls(rel) {
			mode = parser.SkipObjectResolution
		}
		file, err := parser.ParseFile(fset, path, nil, mode)
		if err != nil {
			t.Errorf("parse %s: %v", rel, err)
			return nil
		}
		scanned++
		if strings.HasPrefix(rel, "sdk/") {
			scannedSDK++
		}
		if strings.HasPrefix(rel, "plugins/") {
			scannedPlugins++
		}

		for _, imp := range file.Imports {
			pkg, err := strconv.Unquote(imp.Path.Value)
			if err != nil {
				continue
			}
			for _, violation := range validateImportBoundary(rel, isTest, pkg) {
				t.Errorf("%s", violation)
			}
		}
		for _, violation := range validateHostCalls(fset, rel, file) {
			t.Errorf("%s", violation)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk repo: %v", err)
	}
	if scanned == 0 {
		t.Fatal("archcheck scanned 0 Go files")
	}
	if scannedSDK == 0 || scannedPlugins == 0 {
		t.Fatalf("archcheck must scan sdk (%d) and plugins (%d)", scannedSDK, scannedPlugins)
	}
	if !t.Failed() {
		t.Logf("archcheck verified %d Go files (sdk=%d, plugins=%d) with zero boundary violations", scanned, scannedSDK, scannedPlugins)
	}
}

func validateImportBoundary(rel string, isTest bool, pkg string) []string {
	var violations []string

	// Rule 1: Zero CGO across the entire repository (including sdk/ and plugins/).
	if pkg == "C" {
		violations = append(violations, fmt.Sprintf("%s: forbidden cgo import \"C\"", rel))
	}

	// Rule 2: internal/contract/** must only import Go stdlib or sibling internal/contract/*.
	if strings.HasPrefix(rel, "internal/contract/") && !isTest {
		if !isStdlib(pkg) && !strings.HasPrefix(pkg, modulePrefix+"internal/contract/") {
			violations = append(violations, fmt.Sprintf("%s: internal/contract must stay stdlib-only (forbidden import %q)", rel, pkg))
		}
	}

	// Rule 3: internal/components/** must stay domain-agnostic (AGENTS.md strict boundary).
	if strings.HasPrefix(rel, "internal/components/") && !isTest {
		for _, forbidden := range []string{
			modulePrefix + "internal/ui",
			modulePrefix + "internal/agent",
			modulePrefix + "internal/core",
			modulePrefix + "internal/git",
			modulePrefix + "internal/config",
			modulePrefix + "internal/remote",
			modulePrefix + "internal/updater",
			modulePrefix + "internal/pluginhost",
			modulePrefix + "internal/contract/plugin",
			modulePrefix + "internal/mcp",
			modulePrefix + "internal/voice",
			modulePrefix + "internal/process",
			modulePrefix + "internal/diagram",
			modulePrefix + "internal/sshremote",
		} {
			if matchesPkg(pkg, forbidden) {
				violations = append(violations, fmt.Sprintf("%s: internal/components must stay domain-agnostic (forbidden import %q)", rel, pkg))
			}
		}
	}

	// Rule 4: internal/pluginhost/** must remain 100% UI-agnostic (shared by Desktop & mycode serve).
	if strings.HasPrefix(rel, "internal/pluginhost/") && !isTest {
		for _, forbidden := range []string{
			"github.com/egoist/mygo",
			modulePrefix + "internal/ui",
			modulePrefix + "internal/components",
		} {
			if matchesPkg(pkg, forbidden) {
				violations = append(violations, fmt.Sprintf("%s: internal/pluginhost must stay UI-agnostic (forbidden import %q)", rel, pkg))
			}
		}
	}

	// Rule 5: internal/agent/** must stay UI-agnostic and independent of core/remote.
	if strings.HasPrefix(rel, "internal/agent/") && !isTest {
		for _, forbidden := range []string{
			"github.com/egoist/mygo",
			modulePrefix + "internal/ui",
			modulePrefix + "internal/components",
			modulePrefix + "internal/core",
			modulePrefix + "internal/remote",
		} {
			if matchesPkg(pkg, forbidden) {
				violations = append(violations, fmt.Sprintf("%s: internal/agent must stay UI-agnostic (forbidden import %q)", rel, pkg))
			}
		}
	}

	// Rule 6: internal/core/** must stay UI-agnostic so headless mycode serve has zero GUI dependencies.
	// The pure headless markdown AST parser (mygo/ui/markdown/parser) is explicitly permitted.
	if strings.HasPrefix(rel, "internal/core/") && !isTest {
		if pkg != "github.com/egoist/mygo/ui/markdown/parser" {
			for _, forbidden := range []string{
				"github.com/egoist/mygo",
				modulePrefix + "internal/ui",
				modulePrefix + "internal/components",
			} {
				if matchesPkg(pkg, forbidden) {
					violations = append(violations, fmt.Sprintf("%s: internal/core must stay UI-agnostic (forbidden import %q)", rel, pkg))
				}
			}
		}
	}

	// Rule 7: internal/remote/** & cmd/mycode-serve/** must stay UI-agnostic.
	// internal/remote may use the pure headless markdown AST parser (mygo/ui/markdown/parser).
	if (strings.HasPrefix(rel, "internal/remote/") || strings.HasPrefix(rel, "cmd/mycode-serve/")) && !isTest {
		if !(strings.HasPrefix(rel, "internal/remote/") && pkg == "github.com/egoist/mygo/ui/markdown/parser") {
			for _, forbidden := range []string{
				"github.com/egoist/mygo",
				modulePrefix + "internal/ui",
				modulePrefix + "internal/components",
			} {
				if matchesPkg(pkg, forbidden) {
					violations = append(violations, fmt.Sprintf("%s: remote/serve must stay UI-agnostic (forbidden import %q)", rel, pkg))
				}
			}
		}
	}

	// Rule 8: pure stdlib leaf packages must not import mycode/* or third-party modules.
	if !isTest && hasAnyPrefix(rel,
		"internal/mcp/",
		"internal/voice/",
		"internal/process/",
		"internal/config/",
		"internal/updater/",
	) {
		if !isStdlib(pkg) {
			violations = append(violations, fmt.Sprintf("%s: leaf package must stay stdlib-only (forbidden import %q)", rel, pkg))
		}
	}

	// Rule 9: internal/diagram/** is a pure headless renderer (no mygo or mycode/internal/*).
	if strings.HasPrefix(rel, "internal/diagram/") && !isTest {
		for _, forbidden := range []string{
			"github.com/egoist/mygo",
			modulePrefix + "internal",
		} {
			if matchesPkg(pkg, forbidden) {
				violations = append(violations, fmt.Sprintf("%s: internal/diagram must stay a pure headless renderer (forbidden import %q)", rel, pkg))
			}
		}
	}

	// Rule 10: internal/git/** must stay UI-agnostic and independent of core/remote/pluginhost.
	if strings.HasPrefix(rel, "internal/git/") && !isTest {
		for _, forbidden := range []string{
			"github.com/egoist/mygo",
			modulePrefix + "internal/ui",
			modulePrefix + "internal/components",
			modulePrefix + "internal/core",
			modulePrefix + "internal/remote",
			modulePrefix + "internal/pluginhost",
		} {
			if matchesPkg(pkg, forbidden) {
				violations = append(violations, fmt.Sprintf("%s: internal/git violates boundary (forbidden import %q)", rel, pkg))
			}
		}
	}

	// Rule 11: sdk/** must remain decoupled from host internals and mygo GUI framework.
	if strings.HasPrefix(rel, "sdk/") && !isTest {
		for _, forbidden := range []string{
			"mycode",
			"github.com/egoist/mygo",
		} {
			if matchesPkg(pkg, forbidden) {
				violations = append(violations, fmt.Sprintf("%s: sdk must stay independent of host/mygo (forbidden import %q)", rel, pkg))
			}
		}
	}

	// Rule 12: plugins/** must never import host internals (mycode/*) or mygo GUI framework.
	if strings.HasPrefix(rel, "plugins/") && !isTest {
		for _, forbidden := range []string{
			"mycode",
			"github.com/egoist/mygo",
		} {
			if matchesPkg(pkg, forbidden) {
				violations = append(violations, fmt.Sprintf("%s: plugins must not import host internals or mygo (forbidden import %q)", rel, pkg))
			}
		}
	}

	// Rule 13: storage knows the persisted config types, never the callers.
	if !isTest && strings.HasPrefix(rel, "internal/storage/") &&
		strings.HasPrefix(pkg, modulePrefix+"internal/") && pkg != modulePrefix+"internal/config" {
		violations = append(violations, fmt.Sprintf("%s: internal/storage may only depend on internal/config within internal/ (forbidden import %q)", rel, pkg))
	}

	// Rule 14: feature packages must be usable without the desktop application.
	if !isTest && pkg == modulePrefix+"internal/ui" && hasAnyPrefix(rel,
		"internal/ui/plugins/", "internal/ui/chat/", "internal/ui/diff/", "internal/ui/usage/",
	) {
		violations = append(violations, fmt.Sprintf("%s: UI features cannot import their application owner %q", rel, pkg))
	}

	// Rule 15: shared lifecycle decisions must stay independent of both hosts.
	if !isTest && strings.HasPrefix(rel, "internal/core/lifecycle/") &&
		!isStdlib(pkg) && pkg != modulePrefix+"internal/agent" {
		violations = append(violations, fmt.Sprintf("%s: lifecycle may only import stdlib and internal/agent (forbidden import %q)", rel, pkg))
	}

	// Scheduling is independent of host state, storage, UI and provider APIs.
	if !isTest && strings.HasPrefix(rel, "internal/core/workflow/") && !isStdlib(pkg) && pkg != modulePrefix+"internal/contract/task" {
		violations = append(violations, fmt.Sprintf("%s: workflow may only import stdlib and internal/contract/task (forbidden import %q)", rel, pkg))
	}

	return violations
}

func TestValidateImportBoundaryRules(t *testing.T) {
	cases := []struct {
		rel       string
		isTest    bool
		pkg       string
		wantError bool
	}{
		{"plugins/foo/main.go", false, "C", true},
		{"sdk/plugin-go/sidecar/server.go", false, "C", true},
		{"sdk/plugin-go/sidecar/server.go", false, "mycode/internal/ui", true},
		{"sdk/plugin-go/sidecar/server.go", false, "github.com/egoist/mygo/ui", true},
		{"plugins/foo/main.go", false, "mycode/internal/pluginhost", true},
		{"plugins/foo/main.go", false, "github.com/egoist/mygo/style", true},
		{"plugins/foo/main.go", false, "github.com/wfu/mycode/sdk/plugin-go/sidecar", false},
		{"internal/components/button.go", false, "mycode/internal/mcp", true},
		{"internal/components/button.go", false, "mycode/internal/voice", true},
		{"internal/components/button.go", false, "mycode/internal/process", true},
		{"internal/components/button.go", false, "mycode/internal/diagram", true},
		{"internal/components/button.go", false, "mycode/internal/sshremote", true},
		{"internal/remote/server.go", false, "github.com/egoist/mygo/ui/markdown/parser", false},
		{"internal/remote/server.go", false, "github.com/egoist/mygo/ui", true},
		{"cmd/mycode-serve/main.go", false, "github.com/egoist/mygo/ui/markdown/parser", true},
		{"cmd/mycode-serve/main.go", false, "mycode/internal/ui", true},
		{"internal/config/prefs.go", false, "github.com/some/dep", true},
		{"internal/mcp/server.go", false, "mycode/internal/process", true},
		{"internal/voice/voice.go", false, "encoding/json", false},
		{"internal/diagram/mermaid.go", false, "mycode/internal/config", true},
		{"internal/diagram/mermaid.go", false, "golang.org/x/text/width", false},
		{"internal/git/repo.go", false, "mycode/internal/core", true},
		{"internal/git/repo.go", false, "mycode/internal/process", false},
		{"internal/storage/store.go", false, "mycode/internal/config", false},
		{"internal/storage/store.go", false, "database/sql", false},
		{"internal/storage/store.go", false, "github.com/ncruces/go-sqlite3/driver", false},
		{"internal/storage/store.go", false, "mycode/internal/core", true},
		{"internal/storage/sql/store.go", false, "mycode/internal/configuration", true},
		{"internal/storage/store_test.go", true, "mycode/internal/core", false},
		{"internal/ui/plugins/views.go", false, "mycode/internal/ui", true},
		{"internal/ui/chat/format.go", false, "mycode/internal/ui", true},
		{"internal/ui/diff/page.go", false, "mycode/internal/ui", true},
		{"internal/ui/usage/report.go", false, "mycode/internal/ui", true},
		{"internal/ui/usage/report_test.go", true, "mycode/internal/ui", false},
		{"internal/ui/usage_modal_data.go", false, "mycode/internal/ui/usage", false},
		{"internal/core/workflow/scheduler.go", false, "context", false},
		{"internal/core/workflow/scheduler.go", false, "mycode/internal/contract/task", false},
		{"internal/core/workflow/scheduler.go", false, "mycode/internal/agent", true},
		{"internal/core/workflow/scheduler.go", false, "mycode/internal/storage", true},
		{"internal/core/lifecycle/state.go", false, "time", false},
		{"internal/core/lifecycle/state.go", false, "mycode/internal/agent", false},
		{"internal/core/lifecycle/state.go", false, "mycode/internal/agent/extra", true},
		{"internal/core/lifecycle/state.go", false, "mycode/internal/core", true},
		{"internal/core/lifecycle/state.go", false, "github.com/some/dep", true},
		{"internal/core/lifecycle/state_test.go", true, "mycode/internal/core", false},
	}
	for _, tc := range cases {
		got := validateImportBoundary(tc.rel, tc.isTest, tc.pkg)
		if tc.wantError && len(got) == 0 {
			t.Errorf("validateImportBoundary(%q, %v, %q) = no error, want violation", tc.rel, tc.isTest, tc.pkg)
		}
		if !tc.wantError && len(got) > 0 {
			t.Errorf("validateImportBoundary(%q, %v, %q) = %v, want no violation", tc.rel, tc.isTest, tc.pkg, got)
		}
	}
}

func matchesPkg(pkg, prefix string) bool {
	return pkg == prefix || strings.HasPrefix(pkg, prefix+"/")
}

func hasAnyPrefix(s string, prefixes ...string) bool {
	for _, p := range prefixes {
		if strings.HasPrefix(s, p) {
			return true
		}
	}
	return false
}

// isStdlib returns true when an import path has no domain segment (no dot in first path element).
func isStdlib(pkg string) bool {
	if pkg == "" {
		return false
	}
	first := pkg
	if i := strings.IndexByte(pkg, '/'); i >= 0 {
		first = pkg[:i]
	}
	return !strings.Contains(first, ".") && first != "mycode"
}
