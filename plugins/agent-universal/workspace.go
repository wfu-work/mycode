package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
	"unicode/utf8"

	kit "github.com/wfu/mycode/sdk/plugin-go/agentkit"
)

type workspace struct {
	root      *os.Root
	dir, mode string
	defs      []tool
	mcp       map[string]remoteTool
	clients   []*mcpClient
}

func localTool(name, desc string, keys ...string) tool {
	props := object{}
	for _, key := range keys {
		props[key] = object{"type": "string"}
	}
	return tool{name, desc, object{"type": "object", "properties": props, "required": keys, "additionalProperties": false}}
}
func newWorkspace(ctx context.Context, req kit.RunRequest) *workspace {
	w := &workspace{mode: req.Mode, dir: req.WorktreePath, mcp: map[string]remoteTool{}}
	if w.dir == "" || req.Mode == "chat" {
		return w
	}
	var err error
	w.root, err = os.OpenRoot(w.dir)
	if err != nil {
		return w
	}
	w.defs = []tool{
		localTool("read_file", "Read a UTF-8 file inside the workspace.", "path"),
		localTool("list_files", "List one directory. Use . for the workspace.", "path"),
		localTool("search_files", "Find literal text in workspace files.", "query"),
	}
	if w.mode == "readonly" || w.mode == "plan" {
		return w
	}
	w.defs = append(w.defs,
		localTool("write_file", "Create a new UTF-8 file. Does not overwrite.", "path", "content"),
		localTool("edit_file", "Replace exactly one occurrence of old_text in a file.", "path", "old_text", "new_text"),
		localTool("run_command", "Run a shell command from the workspace root. Shell commands are not sandboxed.", "command"))
	for i, s := range req.MCPServers {
		w.connect(ctx, i, s)
	}
	return w
}
func (w *workspace) close() {
	if w.root != nil {
		w.root.Close()
	}
	for _, c := range w.clients {
		c.close()
	}
}
func safePath(path string) bool {
	if !filepath.IsLocal(path) || strings.ContainsAny(path, "\x00\r\n") {
		return false
	}
	for _, part := range strings.Split(filepath.ToSlash(filepath.Clean(path)), "/") {
		p := strings.ToLower(part)
		if p == ".git" || p == ".ssh" || p == ".env" || strings.HasPrefix(p, ".env.") || strings.HasSuffix(p, ".pem") || strings.HasSuffix(p, ".key") {
			return false
		}
	}
	return true
}
func (w *workspace) check(path string) error {
	if w.root == nil || !safePath(path) {
		return errors.New("path not allowed")
	}
	p := filepath.Clean(path)
	for p != "." {
		st, err := w.root.Lstat(p)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		if st != nil && st.Mode()&fs.ModeSymlink != 0 {
			return errors.New("symbolic links are not supported")
		}
		p = filepath.Dir(p)
	}
	return nil
}
func (w *workspace) read(path string) (string, fs.FileMode, error) {
	if err := w.check(path); err != nil {
		return "", 0, err
	}
	st, err := w.root.Stat(path)
	if err != nil {
		return "", 0, err
	}
	if !st.Mode().IsRegular() || st.Size() > 2<<20 {
		return "", 0, errors.New("expected a regular file of at most 2 MiB")
	}
	f, err := w.root.Open(path)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, (2<<20)+1))
	if err != nil {
		return "", 0, err
	}
	if len(b) > 2<<20 || bytes.IndexByte(b, 0) >= 0 || !utf8.Valid(b) {
		return "", 0, errors.New("large or binary file")
	}
	return string(b), st.Mode().Perm(), nil
}
func (w *workspace) write(path, content string, mode fs.FileMode, replace bool) error {
	if err := w.check(path); err != nil {
		return err
	}
	name := path
	if replace {
		name = filepath.Join(filepath.Dir(path), ".mycode-"+rand.Text())
	}
	f, err := w.root.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
	if err != nil {
		return err
	}
	if _, err = f.WriteString(content); err == nil && replace {
		err = f.Chmod(mode)
	}
	if e := f.Close(); err == nil {
		err = e
	}
	if err == nil && replace {
		err = w.root.Rename(name, path)
	}
	if err != nil {
		_ = w.root.Remove(name)
	}
	return err
}
func (w *workspace) search(ctx context.Context, q string) (string, error) {
	if q == "" {
		return "", errors.New("query is required")
	}
	var out strings.Builder
	files := 0
	err := fs.WalkDir(w.root.FS(), ".", func(path string, d fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if !safePath(path) || d.Name() == "node_modules" || d.Name() == "vendor" {
				return fs.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() || !safePath(path) {
			return nil
		}
		files++
		if files > 10000 {
			out.WriteString("[file limit]")
			return fs.SkipAll
		}
		data, _, err := w.read(path)
		if err != nil {
			return nil
		}
		if strings.Contains(data, q) {
			for i, line := range strings.Split(data, "\n") {
				if strings.Contains(line, q) {
					fmt.Fprintf(&out, "%s:%d: %s\n", path, i+1, clip(line, 400))
				}
				if out.Len() > 24<<10 {
					return fs.SkipAll
				}
			}
		}
		return nil
	})
	return out.String(), err
}

type bounded struct{ bytes.Buffer }

func (b *bounded) Write(p []byte) (int, error) {
	n := len(p)
	b.Buffer.Write(p[:min(n, (64<<10)-b.Len())])
	return n, nil
}
func (b *bounded) ReadFrom(r io.Reader) (int64, error) { return io.Copy(struct{ io.Writer }{b}, r) }
func (w *workspace) command(ctx context.Context, line string) (string, int, error) {
	if strings.TrimSpace(line) == "" {
		return "", -1, errors.New("empty command")
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	var cmd *exec.Cmd
	if runtime.GOOS == "windows" {
		cmd = exec.CommandContext(ctx, "cmd.exe", "/d", "/s", "/c", line)
	} else {
		cmd = exec.CommandContext(ctx, "/bin/sh", "-c", line)
	}
	cmd.Dir = w.dir
	cmd.WaitDelay = 2 * time.Second
	setupCancel(cmd)
	buf := &bounded{}
	cmd.Stdout = buf
	cmd.Stderr = buf
	err := cmd.Run()
	if ctx.Err() != nil {
		err = ctx.Err()
	}
	code := -1
	if cmd.ProcessState != nil {
		code = cmd.ProcessState.ExitCode()
	}
	return buf.String(), code, err
}

func (w *workspace) execute(ctx context.Context, id string, c call, gate *approvals, emit func(kit.Event)) (string, error) {
	var args object
	if err := json.Unmarshal([]byte(c.Args), &args); err != nil {
		return "", err
	}
	var def *tool
	for i := range w.defs {
		if w.defs[i].Name == c.Name {
			def = &w.defs[i]
			break
		}
	}
	if def == nil {
		return "", errors.New("model requested an unavailable tool")
	}
	if _, remote := w.mcp[c.Name]; !remote {
		for name := range obj(def.Schema["properties"]) {
			if _, ok := args[name].(string); !ok {
				return "Missing string argument: " + name, nil
			}
		}
	}
	path := text(args["path"])
	event := kit.Event{Kind: "tool_start", ToolID: id, ToolLabel: c.Name, ToolTarget: path, ToolDetail: c.Args}
	sensitive := false
	switch c.Name {
	case "read_file":
		event.ToolAction = "read"
		event.ToolKind = "file"
	case "list_files":
		event.ToolAction = "find"
		event.ToolKind = "find"
	case "search_files":
		event.ToolAction = "search"
		event.ToolKind = "search"
		event.ToolTarget = text(args["query"])
	case "write_file", "edit_file":
		event.ToolAction = strings.TrimSuffix(c.Name, "_file")
		event.ToolKind = "edit"
		sensitive = true
	case "run_command":
		event.ToolAction = "command"
		event.ToolKind = "command"
		event.ToolCommand = text(args["command"])
		event.ToolTarget = event.ToolCommand
		sensitive = true
	default:
		event.ToolAction = "mcp"
		event.ToolKind = "mcp"
		event.ToolTarget = c.Name
		sensitive = true
	}
	emit(event)
	var result string
	var err error
	if sensitive && w.mode != "universal-full" && !gate.request(ctx, id, c, emit) {
		err = errors.New("permission denied; do not repeat this request")
	} else if ctx.Err() != nil {
		err = ctx.Err()
	} else {
		switch c.Name {
		case "read_file":
			result, _, err = w.read(path)
		case "list_files":
			err = w.check(path)
			if err == nil {
				var list []fs.DirEntry
				list, err = fs.ReadDir(w.root.FS(), filepath.ToSlash(filepath.Clean(path)))
				var b strings.Builder
				for _, d := range list {
					if !safePath(d.Name()) {
						continue
					}
					b.WriteString(d.Name())
					if d.IsDir() {
						b.WriteString("/")
					}
					b.WriteString("\n")
					if b.Len() > 24<<10 {
						break
					}
				}
				result = b.String()
			}
		case "search_files":
			result, err = w.search(ctx, text(args["query"]))
		case "write_file":
			err = w.write(path, text(args["content"]), 0644, false)
			result = "Created " + path
		case "edit_file":
			var orig string
			var mode fs.FileMode
			orig, mode, err = w.read(path)
			old := text(args["old_text"])
			if err == nil {
				if old == "" || strings.Count(orig, old) != 1 {
					err = errors.New("old_text must match exactly once")
				} else {
					err = w.write(path, strings.Replace(orig, old, text(args["new_text"]), 1), mode, true)
				}
			}
			result = "Updated " + path
		case "run_command":
			var code int
			result, code, err = w.command(ctx, event.ToolCommand)
			event.ToolExitCode = &code
		default:
			result, err = w.mcp[c.Name].invoke(ctx, args)
		}
	}
	if err != nil {
		if event.ToolKind == "edit" {
			result = ""
		}
		result = "Error: " + err.Error() + "\n" + result
		event.ToolError = true
	}
	if result == "" {
		result = "(empty)"
	}
	event.Kind = "tool_end"
	event.ToolFullOutput = clip(result, 64<<10)
	emit(event)
	return clip(result, 24<<10), ctx.Err()
}
