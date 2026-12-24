package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"time"
)

// Only descriptors supplied by the trusted host are executable. The model
// receives JSON schemas, never argv, environment variables or bridge tokens.
type mcpClient struct {
	cmd  *exec.Cmd
	in   io.WriteCloser
	out  *bufio.Scanner
	next int
}
type remoteTool struct {
	client *mcpClient
	name   string
}

func (w *workspace) connect(ctx context.Context, i int, s object) {
	bin := text(s["command"])
	if bin == "" {
		return
	}
	var args []string
	for _, v := range array(s["args"]) {
		args = append(args, text(v))
	}
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Env = os.Environ()
	for _, v := range array(s["env"]) {
		p := obj(v)
		cmd.Env = append(cmd.Env, text(p["name"])+"="+text(p["value"]))
	}
	setupCancel(cmd)
	in, err := cmd.StdinPipe()
	if err != nil {
		return
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		in.Close()
		return
	}
	if err := cmd.Start(); err != nil {
		in.Close()
		out.Close()
		return
	}
	c := &mcpClient{cmd: cmd, in: in, out: bufio.NewScanner(out)}
	c.out.Buffer(make([]byte, 64<<10), 4<<20)
	w.clients = append(w.clients, c)
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if _, err = c.call(ctx, "initialize", object{"protocolVersion": "2025-06-18", "capabilities": object{}, "clientInfo": object{"name": "MyCode", "version": "1"}}); err != nil {
		return
	}
	if err = json.NewEncoder(in).Encode(object{"jsonrpc": "2.0", "method": "notifications/initialized"}); err != nil {
		return
	}
	r, err := c.call(ctx, "tools/list", object{})
	if err != nil {
		return
	}
	for _, raw := range array(r["tools"]) {
		item := obj(raw)
		name := text(item["name"])
		schema := obj(item["inputSchema"])
		if !validID(name) || schema == nil {
			continue
		}
		key := clipName(fmt.Sprintf("mcp_%d_%s", i, name))
		if _, exists := w.mcp[key]; exists {
			continue
		}
		w.mcp[key] = remoteTool{client: c, name: name}
		w.defs = append(w.defs, tool{key, text(item["description"]), schema})
	}
}
func clipName(n string) string {
	n = strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_' {
			return r
		}
		return '_'
	}, n)
	if len(n) > 64 {
		return n[:51] + "_" + digest(n)[:12]
	}
	return n
}
func (c *mcpClient) close() { c.in.Close(); _ = c.cmd.Process.Kill(); _ = c.cmd.Wait() }
func (c *mcpClient) call(ctx context.Context, method string, p object) (object, error) {
	c.next++
	stop := context.AfterFunc(ctx, func() { _ = c.cmd.Process.Kill() })
	defer stop()
	if err := json.NewEncoder(c.in).Encode(object{"jsonrpc": "2.0", "id": c.next, "method": method, "params": p}); err != nil {
		return nil, err
	}
	for c.out.Scan() {
		var r object
		if json.Unmarshal(c.out.Bytes(), &r) != nil || num(r["id"]) != c.next {
			continue
		}
		if r["error"] != nil {
			return nil, errors.New("MCP request failed")
		}
		return obj(r["result"]), nil
	}
	return nil, errors.New("MCP server disconnected")
}
func (t remoteTool) invoke(ctx context.Context, args object) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	r, err := t.client.call(ctx, "tools/call", object{"name": t.name, "arguments": args})
	if err != nil {
		return "", err
	}
	var result []string
	for _, v := range array(r["content"]) {
		if txt := text(obj(v)["text"]); txt != "" {
			result = append(result, txt)
		}
	}
	if r["isError"] == true {
		err = errors.New("MCP tool returned an error")
	}
	return strings.Join(result, "\n"), err
}
