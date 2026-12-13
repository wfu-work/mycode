// Package archcheck enforces MyCode's Zero-CGO and unidirectional module
// architecture boundaries via Go AST import scanning.
package archcheck_test

import (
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

	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			switch d.Name() {
			case ".git", "build", "bin", "dist", "vendor", "mobile", "sdk", "plugins":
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

		file, err := parser.ParseFile(fset, path, nil, parser.ImportsOnly)
		if err != nil {
			t.Errorf("parse %s: %v", rel, err)
			return nil
		}
		scanned++

		for _, imp := range file.Imports {
			pkg, err := strconv.Unquote(imp.Path.Value)
			if err != nil {
				continue
			}

			// Rule 1: Zero CGO across the entire repository.
			if pkg == "C" {
				t.Errorf("%s: forbidden cgo import \"C\"", rel)
			}

			// Rule 2: internal/contract/** must only import Go stdlib or sibling internal/contract/*.
			if strings.HasPrefix(rel, "internal/contract/") && !isTest {
				if !isStdlib(pkg) && !strings.HasPrefix(pkg, modulePrefix+"internal/contract/") {
					t.Errorf("%s: internal/contract must stay stdlib-only (forbidden import %q)", rel, pkg)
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
				} {
					if matchesPkg(pkg, forbidden) {
						t.Errorf("%s: internal/components must stay domain-agnostic (forbidden import %q)", rel, pkg)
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
						t.Errorf("%s: internal/pluginhost must stay UI-agnostic (forbidden import %q)", rel, pkg)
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
						t.Errorf("%s: internal/agent must stay UI-agnostic (forbidden import %q)", rel, pkg)
					}
				}
			}

			// Rule 6: internal/core/** must stay UI-agnostic so headless mycode serve has zero GUI dependencies.
			// The pure headless markdown AST parser (mygo/ui/markdown/parser) is explicitly permitted.
			if strings.HasPrefix(rel, "internal/core/") && !isTest {
				if pkg == "github.com/egoist/mygo/ui/markdown/parser" {
					continue
				}
				for _, forbidden := range []string{
					"github.com/egoist/mygo",
					modulePrefix + "internal/ui",
					modulePrefix + "internal/components",
				} {
					if matchesPkg(pkg, forbidden) {
						t.Errorf("%s: internal/core must stay UI-agnostic (forbidden import %q)", rel, pkg)
					}
				}
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk repo: %v", err)
	}
	if scanned == 0 {
		t.Fatal("archcheck scanned 0 Go files")
	}
	if !t.Failed() {
		t.Logf("archcheck verified %d Go files with zero boundary violations", scanned)
	}
}

func matchesPkg(pkg, prefix string) bool {
	return pkg == prefix || strings.HasPrefix(pkg, prefix+"/")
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
