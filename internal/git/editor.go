package git

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"mycode/internal/process"
)

// OpenInEditor opens path in VS Code (0), Cursor (1), or Zed (2).
func OpenInEditor(editorIdx int, path string) error {
	return OpenFileInEditorWithCommand(editorIdx, "", path, 0, 0)
}

// OpenInEditorWithCommand opens path in VS Code (0), Cursor (1), Zed (2), or
// customCmd when editorIdx == 3.
func OpenInEditorWithCommand(editorIdx int, customCmd, path string) error {
	return OpenFileInEditorWithCommand(editorIdx, customCmd, path, 0, 0)
}

// OpenFileInEditor opens path in VS Code (0), Cursor (1), or Zed (2), jumping
// directly to line/col when line > 0.
func OpenFileInEditor(editorIdx int, path string, line, col int) error {
	return OpenFileInEditorWithCommand(editorIdx, "", path, line, col)
}

// OpenFileInEditorWithCommand opens path in the configured editor preset or
// custom command template, substituting {path}, {file}, {line}, and {col}.
func OpenFileInEditorWithCommand(editorIdx int, customCmd, path string, line, col int) error {
	target := expandHome(path)
	if editorIdx == 3 {
		return openWithCustomEditorCommand(customCmd, target, line, col)
	}
	var cli, appName string
	switch editorIdx {
	case 1:
		cli, appName = "cursor", "Cursor"
	case 2:
		cli, appName = "zed", "Zed"
	default:
		cli, appName = "code", "Visual Studio Code"
	}
	var args []string
	if line > 0 {
		loc := fmt.Sprintf("%s:%d", target, line)
		if col > 0 {
			loc = fmt.Sprintf("%s:%d:%d", target, line, col)
		}
		if editorIdx == 2 {
			args = []string{loc}
		} else {
			args = []string{"--goto", loc}
		}
	} else {
		args = []string{target}
	}
	if bin, err := exec.LookPath(cli); err == nil {
		cmd := exec.Command(bin, args...)
		process.HideConsoleWindow(cmd)
		return cmd.Start()
	}
	if runtime.GOOS == "windows" {
		for _, ext := range []string{".cmd", ".exe"} {
			if bin, err := exec.LookPath(cli + ext); err == nil {
				cmd := exec.Command(bin, args...)
				process.HideConsoleWindow(cmd)
				return cmd.Start()
			}
		}
	}
	if runtime.GOOS == "darwin" {
		return exec.Command("open", "-a", appName, target).Start()
	}
	return fmt.Errorf("editor CLI %q not found in PATH", cli)
}

func openWithCustomEditorCommand(customCmd, target string, line, col int) error {
	tokens := splitCommandLine(customCmd)
	if len(tokens) == 0 {
		return fmt.Errorf("custom editor command is empty")
	}
	lineStr := "1"
	if line > 0 {
		lineStr = strconv.Itoa(line)
	}
	colStr := "1"
	if col > 0 {
		colStr = strconv.Itoa(col)
	}
	replacer := strings.NewReplacer(
		"{path}", target,
		"{file}", target,
		"{line}", lineStr,
		"{col}", colStr,
	)
	hasPathPlaceholder := false
	args := make([]string, 0, len(tokens))
	for i, tok := range tokens {
		if i > 0 && (strings.Contains(tok, "{path}") || strings.Contains(tok, "{file}")) {
			hasPathPlaceholder = true
		}
		args = append(args, replacer.Replace(tok))
	}
	if !hasPathPlaceholder {
		args = append(args, target)
	}
	bin := expandHome(args[0])
	if resolved, err := exec.LookPath(bin); err == nil {
		bin = resolved
	}
	cmd := exec.Command(bin, args[1:]...)
	process.HideConsoleWindow(cmd)
	return cmd.Start()
}

// splitCommandLine splits a command template into argv tokens respecting single
// and double quotes without invoking a shell.
func splitCommandLine(s string) []string {
	var out []string
	var cur strings.Builder
	var quote byte
	inTok := false
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if quote != 0 {
			if ch == quote {
				quote = 0
				continue
			}
			if quote == '"' && ch == '\\' && i+1 < len(s) && (s[i+1] == '"' || s[i+1] == '\\') {
				i++
				cur.WriteByte(s[i])
				continue
			}
			cur.WriteByte(ch)
			continue
		}
		switch ch {
		case '\'', '"':
			quote = ch
			inTok = true
		case ' ', '\t', '\n', '\r':
			if inTok {
				out = append(out, cur.String())
				cur.Reset()
				inTok = false
			}
		default:
			cur.WriteByte(ch)
			inTok = true
		}
	}
	if inTok {
		out = append(out, cur.String())
	}
	return out
}

// ResolveTerminalShellCommand turns a user shell setting ("", "zsh", "bash",
// "fish", or a custom path/command) into the Command slice for terminal.Options.
// Empty returns nil so the terminal falls back to the OS default login shell.
func ResolveTerminalShellCommand(shellSetting string) []string {
	s := strings.TrimSpace(shellSetting)
	if s == "" || strings.EqualFold(s, "system") {
		return nil
	}
	tokens := splitCommandLine(s)
	if len(tokens) == 0 {
		return nil
	}
	bin := expandHome(tokens[0])
	if len(tokens) > 1 {
		if resolved, err := exec.LookPath(bin); err == nil {
			bin = resolved
		}
		return append([]string{bin}, tokens[1:]...)
	}
	resolved := resolveShellBinary(bin)
	if runtime.GOOS == "windows" {
		return []string{resolved}
	}
	return []string{resolved, "-l"}
}

func resolveShellBinary(name string) string {
	if filepath.IsAbs(name) {
		return name
	}
	if p, err := exec.LookPath(name); err == nil {
		return p
	}
	if runtime.GOOS != "windows" {
		for _, dir := range []string{"/opt/homebrew/bin", "/usr/local/bin", "/bin", "/usr/bin"} {
			cand := filepath.Join(dir, name)
			if st, err := os.Stat(cand); err == nil && !st.IsDir() {
				return cand
			}
		}
	}
	return name
}

// OpenInExternalTerminal opens dir inside the chosen external terminal app.
// termID may be "", "terminal", "iterm2", "ghostty", or "warp".
func OpenInExternalTerminal(termID, dir string) error {
	target := expandHome(strings.TrimSpace(dir))
	if target == "" {
		var err error
		target, err = os.UserHomeDir()
		if err != nil {
			return err
		}
	}
	id := strings.ToLower(strings.TrimSpace(termID))
	switch runtime.GOOS {
	case "darwin":
		appName := "Terminal"
		switch id {
		case "iterm2", "iterm":
			appName = "iTerm"
		case "ghostty":
			appName = "Ghostty"
		case "warp":
			appName = "Warp"
		}
		return exec.Command("open", "-a", appName, target).Start()
	case "windows":
		if bin, err := exec.LookPath("wt.exe"); err == nil {
			cmd := exec.Command(bin, "-d", target)
			process.HideConsoleWindow(cmd)
			return cmd.Start()
		}
		cmd := exec.Command("cmd.exe", "/c", "start", "cmd.exe", "/K", "cd", "/d", target)
		process.HideConsoleWindow(cmd)
		return cmd.Start()
	default:
		candidates := linuxTerminalCandidates(id, target)
		for _, c := range candidates {
			if bin, err := exec.LookPath(c[0]); err == nil {
				return exec.Command(bin, c[1:]...).Start()
			}
		}
		return fmt.Errorf("no supported external terminal found in PATH")
	}
}

func linuxTerminalCandidates(id, dir string) [][]string {
	preferred := map[string][]string{
		"ghostty":  {"ghostty", "--working-directory=" + dir},
		"warp":     {"warp-terminal", dir},
		"terminal": {"gnome-terminal", "--working-directory=" + dir},
	}
	var out [][]string
	if p, ok := preferred[id]; ok {
		out = append(out, p)
	}
	out = append(out,
		[]string{"ghostty", "--working-directory=" + dir},
		[]string{"kitty", "--directory", dir},
		[]string{"alacritty", "--working-directory", dir},
		[]string{"gnome-terminal", "--working-directory=" + dir},
		[]string{"konsole", "--workdir", dir},
		[]string{"x-terminal-emulator"},
	)
	return out
}
