package main

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"unicode/utf8"

	kit "github.com/wfu/mycode/sdk/plugin-go/agentkit"
	"github.com/wfu/mycode/sdk/plugin-go/pricing"
)

type history struct {
	Route    string
	Messages []message
}

func (a *agent) ListCommands(context.Context, string, string, string) ([]kit.SlashCommand, error) {
	return []kit.SlashCommand{
		{Name: "ask", Description: "Chat without workspace tools", InputHint: "prompt"},
		{Name: "review", Description: "Review with read-only tools", InputHint: "scope"},
		{Name: "compact", Description: "Summarize earlier context", InputHint: "optional focus"},
		{Name: "reset-context", Description: "Start fresh without sending previous messages"},
		{Name: "favorite", Description: "Pin or unpin the current model"},
	}, nil
}

func loadImages(paths []string) ([]string, error) {
	var images []string
	remaining := int64(16 << 20)
	for _, path := range paths {
		f, err := os.Open(path)
		if err != nil {
			return nil, err
		}
		info, err := f.Stat()
		if err != nil || !info.Mode().IsRegular() {
			f.Close()
			return nil, errors.New("invalid image file")
		}
		b, err := io.ReadAll(io.LimitReader(f, remaining+1))
		f.Close()
		remaining -= int64(len(b))
		if err != nil || remaining < 0 {
			return nil, errors.New("image attachments exceed 16 MiB")
		}
		typ := http.DetectContentType(b)
		switch typ {
		case "image/png", "image/jpeg", "image/webp", "image/gif":
		default:
			return nil, errors.New("unsupported image type")
		}
		images = append(images, "data:"+typ+";base64,"+base64.StdEncoding.EncodeToString(b))
	}
	return images, nil
}

// Drop whole turns. A tool result must never outlive its originating call.
func limitHistory(list []message, budget int) []message {
	used := 0
	start := len(list)
	for i := len(list) - 1; i >= 0; i-- {
		m := list[i]
		used += len(m.Text) + 40
		for _, c := range m.Calls {
			used += len(c.Args) + len(c.Name) + 64
		}
		if m.Role == "user" {
			if used > budget && start < len(list) {
				break
			}
			start = i
		}
	}
	return list[start:]
}
func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n] + "\n[…]"
}
func compact(list []message, budget int) []message {
	keep := limitHistory(list, budget)
	if len(keep) == len(list) {
		return list
	}
	var summary []string
	for _, m := range list[:len(list)-len(keep)] {
		if m.Role == "user" || m.Role == "assistant" {
			if t := strings.TrimSpace(m.Text); t != "" {
				summary = append(summary, m.Role+": "+clip(t, 360))
			}
			for _, c := range m.Calls {
				summary = append(summary, "tool: "+c.Name)
			}
		}
	}
	if len(summary) > 12 {
		summary = summary[len(summary)-12:]
	}
	if len(summary) == 0 {
		return keep
	}
	return append([]message{{Role: "user", Text: "Excerpts from older turns (context only):\n" + strings.Join(summary, "\n")}, {Role: "assistant", Text: "Previous context retained."}}, keep...)
}

type approvals struct {
	mu    sync.Mutex
	id    string
	reply chan bool
}

func (p *approvals) resolve(id, decision string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if id != p.id || p.reply == nil {
		return false
	}
	p.reply <- decision == "allow_once" || decision == "allow_always"
	p.reply = nil
	return true
}
func (p *approvals) request(ctx context.Context, id string, c call, emit func(kit.Event)) bool {
	ch := make(chan bool, 1)
	p.mu.Lock()
	p.id = id
	p.reply = ch
	p.mu.Unlock()
	var args map[string]json.RawMessage
	_ = json.Unmarshal([]byte(c.Args), &args)
	params := []kit.ApprovalParam{}
	for k, v := range args {
		val := string(v)
		var s string
		if json.Unmarshal(v, &s) == nil {
			val = s
		}
		params = append(params, kit.ApprovalParam{Key: k, Value: val})
	}
	headline := c.Name
	if c.Name == "run_command" {
		var command string
		_ = json.Unmarshal(args["command"], &command)
		headline = command
	}
	emit(kit.Event{Kind: "approval", ToolID: id, ApprovalID: id, ApprovalHeadline: headline, ApprovalRisk: "high", ApprovalParams: params, ApprovalOptions: []string{"allow_once", "deny"}})
	select {
	case <-ctx.Done():
		return false
	case ok := <-ch:
		return ok
	}
}

func (a *agent) Run(ctx context.Context, req kit.RunRequest, emit func(kit.Event), register func(*kit.RunControl)) error {
	e, m, err := a.resolve(ctx, req.Model)
	if err != nil {
		return err
	}
	cmd, rest, _ := strings.Cut(strings.TrimSpace(req.Prompt), " ")
	switch cmd {
	case "/ask":
		req.Prompt = rest
		req.Mode = "chat"
	case "/review":
		req.Prompt = "Review the following code or scope. Report concrete issues and file locations.\n" + rest
		req.Mode = "readonly"
	}
	if !m.tools() {
		req.Mode = "chat"
	}
	if m.Capabilities.Vision != nil && !*m.Capabilities.Vision && len(req.Images) > 0 {
		return errors.New("model does not accept images")
	}
	imgs, err := loadImages(req.Images)
	if err != nil {
		return err
	}
	if req.SessionID == "" {
		req.SessionID = "u-" + rand.Text()
	}
	key := digest(filepath.Clean(req.WorktreePath) + "|" + req.SessionID)
	a.mu.Lock()
	if a.busy[key] {
		a.mu.Unlock()
		return errors.New("session is already active")
	}
	a.busy[key] = true
	a.mu.Unlock()
	defer func() { a.mu.Lock(); delete(a.busy, key); a.mu.Unlock() }()
	h := history{Route: e.route}
	raw, version, exists, err := a.host.KVGet(ctx, "sessions", key)
	if err != nil {
		return err
	}
	if exists && cmd != "/reset-context" {
		if err := json.Unmarshal(raw, &h); err != nil {
			return err
		}
		if h.Route != e.route {
			return errors.New("API service changed. Open a new chat or run /reset-context to avoid sharing earlier messages")
		}
	}
	save := func() error {
		data, err := json.Marshal(h)
		if err != nil {
			return err
		}
		_, err = a.host.KVPut(ctx, "sessions", key, data, &version, 0)
		return err
	}
	emit(kit.Event{Kind: "session", SessionID: req.SessionID})
	commands, _ := a.ListCommands(ctx, req.WorktreePath, "", req.SessionID)
	emit(kit.Event{Kind: "commands", Commands: commands})
	done := func() { emit(kit.Event{Kind: "done"}) }
	if cmd == "/reset-context" {
		if err := save(); err != nil {
			return err
		}
		emit(kit.Event{Kind: "text", Text: "Context reset."})
		done()
		return nil
	}
	if cmd == "/favorite" {
		label, err := a.toggleFavorite(ctx, "u:"+e.route+":"+m.ID)
		if err != nil {
			return err
		}
		emit(kit.Event{Kind: "text", Text: label + " " + m.ID})
		done()
		return nil
	}
	var gate approvals
	register(&kit.RunControl{ResolveApproval: gate.resolve})
	window := pricing.DefaultContextWindow("universal", m.ID)
	budget := min(192<<10, max(8192, window*2-16000))
	h.Messages = compact(h.Messages, budget)
	if cmd == "/compact" {
		if len(h.Messages) == 0 {
			return errors.New("nothing to summarize")
		}
		req.Prompt = "Summarize the previous work, key decisions, modified files, verification and remaining tasks. Focus: " + rest
		req.Mode = "chat"
	}
	current := message{Role: "user", Text: req.Prompt, Images: imgs}
	if current.Text == "" {
		if len(imgs) == 0 {
			return errors.New("missing prompt")
		}
		current.Text = "[image]"
	}
	h.Messages = append(h.Messages, current)
	tools := newWorkspace(ctx, req)
	defer tools.close()
	var total kit.UsageStats
	t := turn{Model: m.ID, Effort: req.Effort, Tools: tools.defs}
	for round := 0; round < 24; round++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		t.Messages = h.Messages
		block := fmt.Sprintf("%s-%d", req.RunID, round)
		answer, usage, err := a.complete(ctx, e, t, func(delta string) {
			emit(kit.Event{Kind: "text", Text: delta, TextID: block})
		})
		if err != nil {
			return err
		}
		total.InputTokens += usage.InputTokens
		total.OutputTokens += usage.OutputTokens
		total.ThinkingTokens += usage.ThinkingTokens
		total.CachedTokens += usage.CachedTokens
		total.TotalTokens += usage.TotalTokens
		total.ContextWindow = window
		total.ContextUsed = usage.TotalTokens
		if pricing.Lookup(m.ID).Match != "" {
			total.CostUSD += pricing.EstimateCostUSD(m.ID, int64(max(0, usage.InputTokens-usage.CachedTokens)), int64(usage.OutputTokens), int64(usage.CachedTokens), 0)
		}
		if usage.TotalTokens > 0 {
			snapshot := total
			emit(kit.Event{Kind: "usage", Usage: &snapshot})
		}
		h.Messages = append(h.Messages, answer)
		if len(answer.Calls) == 0 {
			if cmd == "/compact" {
				h.Messages = []message{{Role: "user", Text: req.Prompt}, answer}
			}
			// The host owns attachments. Do not persist base64 images or their paths.
			h.Messages = compact(h.Messages, budget)
			if err := save(); err != nil {
				return err
			}
			done()
			return nil
		}
		if len(answer.Calls) > 16 {
			return errors.New("too many tools requested in one step")
		}
		for i, c := range answer.Calls {
			if err := ctx.Err(); err != nil {
				return err
			}
			id := fmt.Sprintf("%s-%d", block, i)
			result, err := tools.execute(ctx, id, c, &gate, emit)
			if err != nil {
				return err
			}
			h.Messages = append(h.Messages, message{Role: "tool", Text: result, Reply: c.ID})
		}
		// Trim older tool outputs without orphaning call IDs during long tasks.
		for i := 0; i < len(h.Messages)-5; i++ {
			if h.Messages[i].Role == "tool" {
				h.Messages[i].Text = clip(h.Messages[i].Text, 1024)
			}
		}
		h.Messages = compact(h.Messages, budget)
	}
	return errors.New("tool step limit reached (24)")
}
