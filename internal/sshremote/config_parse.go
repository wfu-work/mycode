package sshremote

import (
	"bufio"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// DefaultSSHConfigPath returns ~/.ssh/config if the user's home directory is resolvable.
func DefaultSSHConfigPath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".ssh", "config"), nil
}

// ParseSSHConfig parses an OpenSSH client config file (e.g. ~/.ssh/config) and
// returns concrete, validated Server entries suitable for 1-click import.
// Wildcard Host patterns (`*`, `?`, `!`) and Match blocks are ignored.
func ParseSSHConfig(path string) ([]Server, error) {
	f, err := os.Open(expandLocalHome(path))
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return ParseSSHConfigReader(f)
}

// ParseSSHConfigReader parses OpenSSH config directives from r.
func ParseSSHConfigReader(r io.Reader) ([]Server, error) {
	type block struct {
		aliases      []string
		hostName     string
		user         string
		port         int
		identityFile string
	}

	var blocks []*block
	var cur *block

	scanner := bufio.NewScanner(r)
	for scanner.Scan() {
		line := strings.TrimSpace(stripSSHComment(scanner.Text()))
		if line == "" {
			continue
		}
		key, val, ok := splitSSHDirective(line)
		if !ok {
			continue
		}
		switch strings.ToLower(key) {
		case "match":
			cur = nil
		case "host":
			var aliases []string
			for _, tok := range splitSSHFields(val) {
				if tok == "" || strings.ContainsAny(tok, "*?!") {
					continue
				}
				aliases = append(aliases, tok)
			}
			if len(aliases) == 0 {
				cur = nil
				continue
			}
			cur = &block{aliases: aliases}
			blocks = append(blocks, cur)
		case "hostname":
			if cur != nil && cur.hostName == "" {
				cur.hostName = unquoteSSHValue(val)
			}
		case "user":
			if cur != nil && cur.user == "" {
				cur.user = unquoteSSHValue(val)
			}
		case "port":
			if cur != nil && cur.port == 0 {
				if p, err := strconv.Atoi(unquoteSSHValue(val)); err == nil && p > 0 && p <= 65535 {
					cur.port = p
				}
			}
		case "identityfile":
			if cur != nil && cur.identityFile == "" {
				cur.identityFile = unquoteSSHValue(val)
			}
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}

	seen := make(map[string]bool)
	var out []Server
	for _, b := range blocks {
		for _, alias := range b.aliases {
			key := strings.ToLower(alias)
			if seen[key] {
				continue
			}
			host := b.hostName
			if host == "" {
				host = alias
			}
			srv := Server{
				ID:           "ssh-" + sanitizeServerID(alias),
				Name:         alias,
				Host:         host,
				User:         b.user,
				Port:         b.port,
				IdentityFile: b.identityFile,
			}.Normalized()
			if err := srv.Validate(); err != nil {
				continue
			}
			seen[key] = true
			out = append(out, srv)
		}
	}
	return out, nil
}

func stripSSHComment(line string) string {
	inQuote := false
	for i := 0; i < len(line); i++ {
		switch line[i] {
		case '"':
			inQuote = !inQuote
		case '#':
			if !inQuote {
				return line[:i]
			}
		}
	}
	return line
}

func splitSSHDirective(line string) (string, string, bool) {
	// OpenSSH accepts either whitespace or '=' between keyword and argument.
	for i := 0; i < len(line); i++ {
		if line[i] == ' ' || line[i] == '\t' || line[i] == '=' {
			key := strings.TrimSpace(line[:i])
			val := strings.TrimSpace(strings.TrimLeft(line[i:], " \t="))
			return key, val, key != "" && val != ""
		}
	}
	return "", "", false
}

func splitSSHFields(val string) []string {
	var fields []string
	var cur strings.Builder
	inQuote := false
	for i := 0; i < len(val); i++ {
		ch := val[i]
		switch ch {
		case '"':
			inQuote = !inQuote
		case ' ', '\t':
			if inQuote {
				cur.WriteByte(ch)
			} else if cur.Len() > 0 {
				fields = append(fields, cur.String())
				cur.Reset()
			}
		default:
			cur.WriteByte(ch)
		}
	}
	if cur.Len() > 0 {
		fields = append(fields, cur.String())
	}
	return fields
}

func unquoteSSHValue(v string) string {
	v = strings.TrimSpace(v)
	if len(v) >= 2 && v[0] == '"' && v[len(v)-1] == '"' {
		return v[1 : len(v)-1]
	}
	return v
}

func sanitizeServerID(name string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(strings.TrimSpace(name)) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			b.WriteRune(r)
		} else {
			b.WriteByte('-')
		}
	}
	res := strings.Trim(b.String(), "-")
	if res == "" {
		return "host"
	}
	return res
}
