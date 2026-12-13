package diagram

import (
	stdhtml "html"
	"regexp"
	"strings"
)

// HTMLDetails represents a parsed <details><summary>...</summary>...</details> block.
type HTMLDetails struct {
	Summary     string
	Body        string
	DefaultOpen bool
}

// HTMLTable represents a parsed <table>...</table> block.
type HTMLTable struct {
	Headers []string
	Rows    [][]string
}

var (
	reDetailsTag = regexp.MustCompile(`(?is)^\s*<details(\b[^>]*)>(.*)</details\s*>\s*$`)
	reSummaryTag = regexp.MustCompile(`(?is)<summary\b[^>]*>(.*?)</summary\s*>`)
	reTableTag   = regexp.MustCompile(`(?is)^\s*<table\b[^>]*>(.*)</table\s*>\s*$`)
	reTRTag      = regexp.MustCompile(`(?is)<tr\b[^>]*>(.*?)</tr\s*>`)
	reCellTag    = regexp.MustCompile(`(?is)<(th|td)\b[^>]*>(.*?)</(?:th|td)\s*>`)
	reBRTag      = regexp.MustCompile(`(?i)<br\s*/?>`)
	reAnyTag     = regexp.MustCompile(`(?s)<[^>]+>`)
)

// ParseHTMLDetails extracts a top-level <details> block if present.
func ParseHTMLDetails(raw string) (HTMLDetails, bool) {
	m := reDetailsTag.FindStringSubmatch(raw)
	if m == nil {
		return HTMLDetails{}, false
	}
	attrs := strings.ToLower(m[1])
	inner := m[2]
	defaultOpen := strings.Contains(attrs, "open")

	summary := "Details"
	body := inner
	if sm := reSummaryTag.FindStringSubmatchIndex(inner); sm != nil {
		summary = cleanHTMLText(inner[sm[2]:sm[3]])
		if summary == "" {
			summary = "Details"
		}
		body = inner[:sm[0]] + inner[sm[1]:]
	}
	return HTMLDetails{
		Summary:     summary,
		Body:        strings.TrimSpace(body),
		DefaultOpen: defaultOpen,
	}, true
}

// ParseHTMLTable extracts headers and body rows from a top-level <table> block.
func ParseHTMLTable(raw string) (HTMLTable, bool) {
	m := reTableTag.FindStringSubmatch(raw)
	if m == nil {
		return HTMLTable{}, false
	}
	inner := m[1]
	trMatches := reTRTag.FindAllStringSubmatch(inner, -1)
	if len(trMatches) == 0 {
		return HTMLTable{}, false
	}

	var tbl HTMLTable
	for rowIdx, tr := range trMatches {
		cellMatches := reCellTag.FindAllStringSubmatch(tr[1], -1)
		if len(cellMatches) == 0 {
			continue
		}
		allTH := true
		row := make([]string, 0, len(cellMatches))
		for _, cm := range cellMatches {
			if !strings.EqualFold(cm[1], "th") {
				allTH = false
			}
			row = append(row, cleanHTMLText(cm[2]))
		}
		if rowIdx == 0 && allTH {
			tbl.Headers = row
		} else {
			tbl.Rows = append(tbl.Rows, row)
		}
	}
	if len(tbl.Headers) == 0 && len(tbl.Rows) == 0 {
		return HTMLTable{}, false
	}
	return tbl, true
}

func cleanHTMLText(s string) string {
	s = reBRTag.ReplaceAllString(s, "\n")
	s = reAnyTag.ReplaceAllString(s, "")
	s = stdhtml.UnescapeString(s)
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		lines[i] = strings.Join(strings.Fields(l), " ")
	}
	return strings.TrimSpace(strings.Join(lines, "\n"))
}
