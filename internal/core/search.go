package core

import (
	"context"
	"errors"
	"strings"
	"unicode/utf8"
)

// SearchHit is a presentation excerpt. Never return raw saved records or
// host-only paths, tool internals or hidden reasoning as search results.
type SearchHit struct {
	ThreadID  string `json:"thread_id"`
	MessageID string `json:"message_id"`
	Snippet   string `json:"snippet"`
}

const SearchLimit = 40

// Search returns the newest match per session, in the caller's sidebar order.
// Page through the immutable prefix without hydrating it on either host.
func (s SessionService) Search(ctx context.Context, ids []string, query string) ([]SearchHit, error) {
	hits := []SearchHit{}
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" || utf8.RuneCountInString(q) > 128 {
		return hits, nil
	}
	for _, id := range ids {
		before := ""
		for {
			page, err := s.Detail(ctx, id, 96, before, true)
			if errors.Is(err, ErrThreadNotFound) {
				break
			}
			if err != nil {
				return nil, err
			}
			if len(page.Messages) == 0 {
				break
			}
			for i := len(page.Messages) - 1; i >= 0; i-- {
				if err := ctx.Err(); err != nil {
					return nil, err
				}
				m := &page.Messages[i]
				if excerpt := messageExcerpt(m, q); excerpt != "" {
					hits = append(hits, SearchHit{id, m.ID, excerpt})
					if len(hits) >= SearchLimit {
						return hits, nil
					}
					page.HasOlderMessages = false
					break
				}
			}
			next := page.Messages[0].ID
			if !page.HasOlderMessages || next == "" || next == before {
				break
			}
			before = next
		}
	}
	return hits, nil
}

func messageExcerpt(m *Message, q string) string {
	excerpt := func(text string) string {
		if text == "" {
			return ""
		}
		lower := strings.ToLower(text)
		start := strings.Index(lower, q)
		if start < 0 {
			return ""
		}
		// Unicode case mapping can change the number of bytes of a rune.
		pos := utf8.RuneCountInString(lower[:start])
		left, right := max(0, pos-36), pos+utf8.RuneCountInString(q)+72
		n, begin, end := 0, 0, len(text)
		for offset := range text {
			if n == left {
				begin = offset
			}
			if n == right {
				end = offset
				break
			}
			n++
		}
		out := strings.Join(strings.Fields(text[begin:end]), " ")
		if begin > 0 {
			out = "…" + out
		}
		if end < len(text) {
			out += "…"
		}
		return out
	}
	if hit := excerpt(m.Text); hit != "" {
		return hit
	}
	if hit := excerpt(m.AttachedSummary); hit != "" {
		return hit
	}
	for _, f := range m.ChangedFiles {
		if hit := excerpt(f.Path); hit != "" {
			return hit
		}
	}
	for _, tool := range m.Tools {
		if tool.Kind == "reasoning" {
			continue
		}
		for _, part := range []string{tool.Command, tool.Target, tool.Label, tool.Output} {
			if hit := excerpt(part); hit != "" {
				return hit
			}
		}
	}
	return ""
}
