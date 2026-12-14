package core

import (
	"context"
	"fmt"
	"strings"
	"time"
	"unicode"

	"mycode/internal/agent"
	"mycode/internal/contract/plugin"
)

// ParseActiveMentionToken inspects the trailing whitespace-delimited token of
// input for an active @mention expression (e.g. "@", "@issue", "@issue:", "@issue:auth").
func ParseActiveMentionToken(input string) (prefix, query string, startIdx int, ok bool) {
	if input == "" {
		return "", "", 0, false
	}
	runes := []rune(input)
	if unicode.IsSpace(runes[len(runes)-1]) {
		return "", "", 0, false
	}
	idx := strings.LastIndexFunc(input, unicode.IsSpace)
	tokenStart := idx + 1
	tok := input[tokenStart:]
	if !strings.HasPrefix(tok, "@") {
		return "", "", 0, false
	}
	body := tok[1:]
	if body == "" {
		return "", "", tokenStart, true
	}
	if colon := strings.IndexByte(body, ':'); colon >= 0 {
		return strings.ToLower(strings.TrimSpace(body[:colon])), strings.TrimSpace(body[colon+1:]), tokenStart, true
	}
	return "", strings.ToLower(strings.TrimSpace(body)), tokenStart, true
}

// ExtractInlineMentionTokens scans text for embedded @prefix:id tokens matching
// any of knownPrefixes (deduplicated in first-seen order).
func ExtractInlineMentionTokens(text string, knownPrefixes []string) []MentionRef {
	if strings.TrimSpace(text) == "" || len(knownPrefixes) == 0 {
		return nil
	}
	allowed := make(map[string]struct{}, len(knownPrefixes))
	for _, p := range knownPrefixes {
		clean := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(p), "@"))
		if clean != "" {
			allowed[clean] = struct{}{}
		}
	}
	if len(allowed) == 0 {
		return nil
	}

	var out []MentionRef
	seen := make(map[string]struct{})
	for _, field := range strings.Fields(text) {
		trimmed := strings.TrimLeft(field, "([{\"'`")
		trimmed = strings.TrimRight(trimmed, ".,;:!?)]}\"'`")
		if !strings.HasPrefix(trimmed, "@") {
			continue
		}
		body := trimmed[1:]
		colon := strings.IndexByte(body, ':')
		if colon <= 0 || colon >= len(body)-1 {
			continue
		}
		prefix := strings.ToLower(strings.TrimSpace(body[:colon]))
		id := strings.TrimSpace(body[colon+1:])
		if id == "" {
			continue
		}
		if _, ok := allowed[prefix]; !ok {
			continue
		}
		tok := prefix + ":" + id
		if _, dup := seen[tok]; dup {
			continue
		}
		seen[tok] = struct{}{}
		out = append(out, MentionRef{
			Prefix: prefix,
			ID:     id,
			Token:  tok,
		})
	}
	return out
}

// FormatMentionTokens joins non-empty mention tokens as "@token1 @token2".
func FormatMentionTokens(refs []MentionRef) string {
	tokens := make([]string, 0, len(refs))
	for _, m := range refs {
		if tok := strings.TrimPrefix(strings.TrimSpace(m.Token), "@"); tok != "" {
			tokens = append(tokens, "@"+tok)
		}
	}
	return strings.Join(tokens, " ")
}

// FormatMentionContextBlocks renders resolved plugin @mentions as structured
// <context ref="@token"> blocks prepended to outgoing agent prompts.
func FormatMentionContextBlocks(refs []MentionRef) string {
	var parts []string
	for _, c := range refs {
		md := strings.TrimSpace(c.ContextMarkdown)
		if md == "" {
			continue
		}
		tok := strings.TrimPrefix(strings.TrimSpace(c.Token), "@")
		if tok == "" && c.Prefix != "" && c.ID != "" {
			tok = c.Prefix + ":" + c.ID
		}
		if tok == "" {
			continue
		}
		parts = append(parts, fmt.Sprintf("<context ref=\"@%s\">\n%s\n</context>", tok, md))
	}
	if len(parts) == 0 {
		return ""
	}
	return strings.Join(parts, "\n\n") + "\n\n"
}

// ResolveMentions merges explicit MentionRef entries with inline @prefix:id
// tokens in text, resolving missing ContextMarkdown via attached plugin mention
// providers. SafeMode or missing PluginHost returns only explicit refs that
// already carry ContextMarkdown.
func (e *Engine) ResolveMentions(ctx context.Context, threadID, worktreePath, text string, explicit []MentionRef) []MentionRef {
	pm := e.Plugins()
	if pm == nil || pm.SafeMode() {
		var keep []MentionRef
		for _, r := range explicit {
			if strings.TrimSpace(r.ContextMarkdown) != "" {
				keep = append(keep, r)
			}
		}
		return keep
	}

	providers := pm.MentionProviders()
	prefixToPlugin := make(map[string]string, len(providers))
	knownPrefixes := make([]string, 0, len(providers))
	for _, p := range providers {
		pf := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(p.Spec.Prefix), "@"))
		if pf == "" {
			continue
		}
		if _, exists := prefixToPlugin[pf]; !exists {
			prefixToPlugin[pf] = p.PluginID
			knownPrefixes = append(knownPrefixes, pf)
		}
	}

	combined := make([]MentionRef, 0, len(explicit)+4)
	seen := make(map[string]struct{}, len(explicit)+4)
	addRef := func(r MentionRef) {
		r.Token = strings.TrimPrefix(strings.TrimSpace(r.Token), "@")
		r.Prefix = strings.ToLower(strings.TrimPrefix(strings.TrimSpace(r.Prefix), "@"))
		r.ID = strings.TrimSpace(r.ID)
		if r.Token == "" && r.Prefix != "" && r.ID != "" {
			r.Token = r.Prefix + ":" + r.ID
		}
		if r.Prefix == "" && strings.Contains(r.Token, ":") {
			if p, id, ok := strings.Cut(r.Token, ":"); ok {
				r.Prefix = strings.ToLower(strings.TrimSpace(p))
				if r.ID == "" {
					r.ID = strings.TrimSpace(id)
				}
			}
		}
		if r.Token == "" {
			return
		}
		if _, dup := seen[r.Token]; dup {
			return
		}
		seen[r.Token] = struct{}{}
		combined = append(combined, r)
	}

	for _, r := range explicit {
		addRef(r)
	}
	for _, r := range ExtractInlineMentionTokens(text, knownPrefixes) {
		addRef(r)
	}
	if len(combined) == 0 {
		return nil
	}

	if ctx == nil {
		ctx = context.Background()
	}
	out := make([]MentionRef, 0, len(combined))
	for _, r := range combined {
		if strings.TrimSpace(r.ContextMarkdown) == "" {
			pluginID := strings.TrimSpace(r.PluginID)
			if pluginID == "" {
				pluginID = prefixToPlugin[r.Prefix]
			}
			if pluginID != "" {
				rctx, cancel := context.WithTimeout(ctx, 3*time.Second)
				res, err := pm.ResolveMention(rctx, pluginID, plugin.MentionResolveRequest{
					Prefix:       r.Prefix,
					ID:           r.ID,
					Token:        r.Token,
					WorktreePath: worktreePath,
				})
				cancel()
				if err == nil && res != nil && strings.TrimSpace(res.ContextMarkdown) != "" {
					r.PluginID = pluginID
					r.ContextMarkdown = strings.TrimSpace(res.ContextMarkdown)
				}
			}
		}
		if strings.TrimSpace(r.ContextMarkdown) != "" {
			out = append(out, r)
		}
	}
	return out
}

// ApplyPluginComposerCommand evaluates plugin-contributed `/command` composer
// actions for headless/remote sends, returning the rewritten prompt if the
// plugin expanded the command into an agent prompt.
func (e *Engine) ApplyPluginComposerCommand(ctx context.Context, threadID, worktreePath, text string) (rewritten string, handledOnly bool, err error) {
	pm := e.Plugins()
	if pm == nil || pm.SafeMode() {
		return text, false, nil
	}
	name, args := agent.SplitSlashCommand(text)
	if name == "" {
		return text, false, nil
	}
	var targetPlugin string
	for _, cmd := range pm.ComposerCommands() {
		if strings.EqualFold(strings.TrimPrefix(cmd.Spec.Name, "/"), name) {
			targetPlugin = cmd.PluginID
			break
		}
	}
	if targetPlugin == "" {
		return text, false, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	cctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	resp, invErr := pm.InvokeComposerCommand(cctx, targetPlugin, plugin.ComposerCommandInvokeRequest{
		Name:         name,
		Args:         args,
		ThreadID:     threadID,
		WorktreePath: worktreePath,
	})
	if invErr != nil {
		return text, false, invErr
	}
	if resp == nil || !resp.Handled {
		return text, false, nil
	}
	if prompt := strings.TrimSpace(resp.Prompt); prompt != "" {
		return prompt, false, nil
	}
	return text, true, nil
}
