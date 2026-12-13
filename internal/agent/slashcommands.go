package agent

import (
	"strings"
	"time"
	"unicode"
)

const slashCommandListTimeout = 2 * time.Second

func slashCommandName(raw string) string {
	name := strings.TrimPrefix(strings.TrimSpace(raw), "/")
	if strings.ContainsRune(name, '/') || strings.IndexFunc(name, unicode.IsSpace) >= 0 {
		return ""
	}
	return name
}

// SplitSlashCommand returns the leading command token and its argument text.
func SplitSlashCommand(prompt string) (name, args string) {
	prompt = strings.TrimSpace(prompt)
	if !strings.HasPrefix(prompt, "/") {
		return "", ""
	}
	if end := strings.IndexFunc(prompt, unicode.IsSpace); end >= 0 {
		return slashCommandName(prompt[:end]), strings.TrimSpace(prompt[end:])
	}
	return slashCommandName(prompt), ""
}
