package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

type providerProbeSpec struct {
	ID       string
	Name     string
	LogKey   string // matches UsageScanner provider key ("claude", "codex", "gemini")
	Binary   string
	EnvKeys  []string
	Files    []string
	LoginCmd string
}

var trackedProviders = []providerProbeSpec{
	{
		ID: "claude", Name: "Claude Code", LogKey: "claude", Binary: "claude",
		EnvKeys:  []string{"ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN"},
		Files:    []string{"~/.claude/.credentials.json", "~/.claude.json"},
		LoginCmd: "claude login",
	},
	{
		ID: "codex", Name: "Codex CLI", LogKey: "codex", Binary: "codex",
		EnvKeys:  []string{"OPENAI_API_KEY"},
		Files:    []string{"~/.codex/auth.json"},
		LoginCmd: "codex login",
	},
	{
		ID: "antigravity", Name: "Antigravity / Gemini", LogKey: "gemini", Binary: "agy",
		EnvKeys:  []string{"GEMINI_API_KEY", "GOOGLE_API_KEY"},
		Files:    []string{"~/.gemini/antigravity-cli/auth.json", "~/.gemini/oauth_creds.json"},
		LoginCmd: "agy login",
	},
	{
		ID: "kimi", Name: "Kimi Code", Binary: "kimi",
		EnvKeys:  []string{"KIMI_API_KEY", "MOONSHOT_API_KEY"},
		Files:    []string{"~/.kimi-code/credentials.json", "~/.kimi-code/config.toml"},
		LoginCmd: "kimi login",
	},
	{
		ID: "dsh", Name: "DeepSeek Harness", Binary: "dsh",
		EnvKeys:  []string{"DEEPSEEK_API_KEY"},
		Files:    []string{"~/.dsh/.credentials.yaml"},
		LoginCmd: "dsh auth",
	},
	{
		ID: "droid", Name: "Factory Droid", Binary: "droid",
		EnvKeys:  []string{"FACTORY_API_KEY"},
		Files:    []string{"~/.factory/auth.v2.file", "~/.factory/auth.json"},
		LoginCmd: "droid login",
	},
	{
		ID: "zcode", Name: "ZCode", Binary: "zcode",
		EnvKeys:  []string{"ZHIPU_API_KEY", "BIGMODEL_API_KEY"},
		Files:    []string{"~/.zcode/v2/auth.json"},
		LoginCmd: "zcode login",
	},
}

type providerStatus struct {
	Spec         providerProbeSpec
	CLIInstalled bool
	AuthReady    bool
	AuthSource   string
}

type probeEnv struct {
	home     string
	getenv   func(string) string
	lookPath func(string) (string, error)
}

func defaultProbeEnv() probeEnv {
	home, _ := os.UserHomeDir()
	return probeEnv{home: home, getenv: os.Getenv, lookPath: exec.LookPath}
}

func (e probeEnv) scan() []providerStatus {
	out := make([]providerStatus, 0, len(trackedProviders))
	for _, sp := range trackedProviders {
		st := providerStatus{Spec: sp}
		if e.lookPath != nil {
			if p, err := e.lookPath(sp.Binary); err == nil && p != "" {
				st.CLIInstalled = true
			}
		}
		if e.getenv != nil {
			for _, k := range sp.EnvKeys {
				if strings.TrimSpace(e.getenv(k)) != "" {
					st.AuthReady = true
					st.AuthSource = k
					break
				}
			}
		}
		if !st.AuthReady {
			for _, f := range sp.Files {
				p := f
				if strings.HasPrefix(p, "~/") && e.home != "" {
					p = filepath.Join(e.home, p[2:])
				}
				if info, err := os.Stat(p); err == nil && !info.IsDir() && info.Size() > 2 {
					st.AuthReady = true
					st.AuthSource = filepath.Base(p)
					break
				}
			}
		}
		out = append(out, st)
	}
	return out
}
