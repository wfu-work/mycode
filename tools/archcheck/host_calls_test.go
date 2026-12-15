package archcheck_test

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"strings"
	"testing"
)

func checkHostCalls(rel string) bool {
	return !strings.HasSuffix(rel, "_test.go") && hasAnyPrefix(rel, "internal/core/", "internal/ui/", "internal/remote/")
}

// Match direct field and accessor calls without loading platform-specific host
// packages. This intentionally does not follow aliases or infer Go types.
func receiverName(expr ast.Expr) string {
	switch x := ast.Unparen(expr).(type) {
	case *ast.Ident:
		return x.Name
	case *ast.SelectorExpr:
		return x.Sel.Name
	case *ast.CallExpr:
		return receiverName(x.Fun)
	case *ast.StarExpr:
		return receiverName(x.X)
	}
	return ""
}

func validateHostCalls(fset *token.FileSet, rel string, file *ast.File) []string {
	if !checkHostCalls(rel) {
		return nil
	}
	var violations []string
	ast.Inspect(file, func(n ast.Node) bool {
		// Only the dispatcher itself can publish directly on the bus.
		if fn, ok := n.(*ast.FuncDecl); ok && fn.Name.Name == "Publish" &&
			fn.Recv.NumFields() == 1 && receiverName(fn.Recv.List[0].Type) == "WorkspaceEvents" &&
			strings.HasPrefix(rel, "internal/core/") {
			return false
		}
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		sel, ok := ast.Unparen(call.Fun).(*ast.SelectorExpr)
		if !ok {
			return true
		}
		switch sel.Sel.Name {
		case "Publish":
			switch receiverName(sel.X) {
			case "bus", "Bus", "ensureRemoteBus", "NewEventBus":
				violations = append(violations, fmt.Sprintf("%s:%d: publish via core.WorkspaceEvents", rel, fset.Position(sel.Sel.Pos()).Line))
			}
		case "Start":
			if strings.HasPrefix(rel, "internal/ui/") {
				switch receiverName(sel.X) {
				case "runner", "Runner", "agents", "Agents", "agentService", "AgentService":
					violations = append(violations, fmt.Sprintf("%s:%d: start agent turns via core.TaskService", rel, fset.Position(sel.Sel.Pos()).Line))
				}
			}
		}
		return true
	})
	return violations
}

func TestValidateHostCalls(t *testing.T) {
	cases := []struct {
		rel, decl string
		wantError bool
	}{
		{"internal/core/events.go", "func (w WorkspaceEvents) Publish() { w.bus.Publish() }", false},
		{"internal/core/events.go", "func (e Engine) Publish() { e.bus.Publish() }", true},
		{"internal/core/run.go", "func run() { (engine.Bus()).Publish() }", true},
		{"internal/remote/plugins.go", "func changed() { s.engine.Bus().Publish() }", true},
		{"internal/remote/plugins.go", "func changed() { s.engine.Events().Publish() }", false},
		{"internal/ui/bridge.go", "func emit() { bus.Publish() }", true},
		{"internal/ui/bridge.go", "func emit() { a.ensureRemoteBus().Publish() }", true},
		{"internal/ui/run.go", "func run() { a.runner().Start() }", true},
		{"internal/ui/run.go", "func run() { go a.Runner.Start() }", true},
		{"internal/ui/run.go", "func run() { runner.Start() }", true},
		{"internal/ui/run.go", "func run() { a.agentService().Start() }", true},
		{"internal/ui/run.go", "func run() { agents.Tasks().Start(); a.events().Publish() }", false},
		{"internal/ui/background.go", "func run() { a.background.client.Start(); pluginMgr.Start() }", false},
		{"internal/remote/desktop_runs.go", "func run() { s.runner.Start() }", false},
		{"internal/ui/run_test.go", "func run() { runner.Start(); bus.Publish() }", false},
		{"plugins/foo/main.go", "func run() { runner.Start(); bus.Publish() }", false},
	}
	for _, tc := range cases {
		fset := token.NewFileSet()
		file, err := parser.ParseFile(fset, tc.rel, "package fixture\n"+tc.decl, parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		got := validateHostCalls(fset, tc.rel, file)
		if (len(got) > 0) != tc.wantError {
			t.Errorf("validateHostCalls(%q, %q) = %v, want violation=%v", tc.rel, tc.decl, got, tc.wantError)
		}
	}
}
