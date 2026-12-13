package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/wfu/mycode/sdk/plugin-go/sdui"
	"github.com/wfu/mycode/sdk/plugin-go/sidecar"
)

type providerProbeSpec struct {
	ID      string
	Name    string
	Binary  string
	EnvKeys []string
	Files   []string
}

var trackedProviders = []providerProbeSpec{
	{ID: "claude", Name: "Claude Code", Binary: "claude", EnvKeys: []string{"ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN"}, Files: []string{"~/.claude/.credentials.json", "~/.claude.json"}},
	{ID: "codex", Name: "Codex CLI", Binary: "codex", EnvKeys: []string{"OPENAI_API_KEY"}, Files: []string{"~/.codex/auth.json"}},
	{ID: "antigravity", Name: "Antigravity", Binary: "agy", EnvKeys: []string{"GEMINI_API_KEY", "GOOGLE_API_KEY"}, Files: []string{"~/.gemini/antigravity-cli/auth.json", "~/.gemini/oauth_creds.json"}},
	{ID: "kimi", Name: "Kimi Code", Binary: "kimi", EnvKeys: []string{"KIMI_API_KEY", "MOONSHOT_API_KEY"}, Files: []string{"~/.kimi-code/credentials.json", "~/.kimi-code/config.toml"}},
	{ID: "dsh", Name: "DeepSeek Harness", Binary: "dsh", EnvKeys: []string{"DEEPSEEK_API_KEY"}, Files: []string{"~/.dsh/.credentials.yaml"}},
	{ID: "droid", Name: "Factory Droid", Binary: "droid", EnvKeys: []string{"FACTORY_API_KEY"}, Files: []string{"~/.factory/auth.v2.file", "~/.factory/auth.json"}},
	{ID: "zcode", Name: "ZCode", Binary: "zcode", EnvKeys: []string{"ZHIPU_API_KEY", "BIGMODEL_API_KEY"}, Files: []string{"~/.zcode/v2/auth.json"}},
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

func buildServer(in io.Reader, out io.Writer, env probeEnv) *sidecar.Server {
	srv := sidecar.NewServer(in, out)
	scanner := newUsageScanner(env.home)
	srv.Handle("task.cron", func(_ context.Context, _ json.RawMessage) (any, error) {
		snap := scanner.Scan()
		return map[string]any{
			"ok":           true,
			"total_tokens": snap.TotalTokens,
			"files_parsed": snap.FilesParsed,
			"cache_hits":   snap.CacheHits,
		}, nil
	})
	srv.Handle("usage.summary", func(_ context.Context, _ json.RawMessage) (any, error) {
		return scanner.Scan(), nil
	})
	srv.HandleUI(
		func(_ context.Context, req sdui.ViewRequest) (*sdui.UIResponse, error) {
			return renderQuotaView(req, env.scan(), scanner.Scan()), nil
		},
		func(_ context.Context, ev sdui.UIEvent) (*sdui.UIResponse, error) {
			if ev.ActionID == "refresh_quota" {
				statuses := env.scan()
				_ = scanner.Scan()
				table := buildStatusTable(statuses)
				return &sdui.UIResponse{
					Deltas: []sdui.NodeDelta{
						{TargetNodeID: "quota-table", Op: "replace", Node: &table},
					},
					Toast: &sdui.ToastMessage{
						Text: fmt.Sprintf("Quota & usage refreshed at %s", time.Now().Format("15:04:05")),
						Tone: sdui.ToneSuccess,
					},
				}, nil
			}
			return &sdui.UIResponse{}, nil
		},
	)
	return srv
}

func buildStatusTable(statuses []providerStatus) sdui.UINode {
	rows := make([][]string, 0, len(statuses))
	for _, st := range statuses {
		cliText := "Not installed"
		if st.CLIInstalled {
			cliText = "Installed"
		}
		authText := "Unconfigured"
		if st.AuthReady {
			authText = "Ready (" + st.AuthSource + ")"
		}
		rows = append(rows, []string{st.Spec.Name, cliText, authText})
	}
	return sdui.DataTable("quota-table", []string{"Agent", "Local CLI", "Credentials"}, rows)
}

func buildModelUsageTable(rowsIn []ModelUsageRow) sdui.UINode {
	rows := make([][]string, 0, len(rowsIn))
	for _, r := range rowsIn {
		rows = append(rows, []string{
			r.Provider,
			r.Model,
			formatCompactTokens(r.Input),
			formatCompactTokens(r.Output),
			formatCompactTokens(r.Cached),
			formatUSD(r.CostUSD),
		})
	}
	if len(rows) == 0 {
		rows = append(rows, []string{"-", "No local session logs scanned yet", "0", "0", "0", "$0.00"})
	}
	return sdui.DataTable("usage-model-table", []string{"Provider", "Model", "Input", "Output", "Cached", "Est. Cost"}, rows)
}

func buildDailyUsageTable(daily []DailyUsageRow) sdui.UINode {
	rows := make([][]string, 0, len(daily))
	for _, d := range daily {
		rows = append(rows, []string{d.Date, fmt.Sprintf("%d", d.Turns), formatCompactTokens(d.TotalTokens), formatUSD(d.CostUSD)})
	}
	if len(rows) == 0 {
		rows = append(rows, []string{time.Now().Format("2006-01-02"), "0", "0", "$0.00"})
	}
	return sdui.DataTable("usage-daily-table", []string{"Date", "Turns", "Total Tokens", "Est. Cost"}, rows)
}

func renderQuotaView(req sdui.ViewRequest, statuses []providerStatus, usage UsageSnapshot) *sdui.UIResponse {
	installedCount, authCount := 0, 0
	for _, st := range statuses {
		if st.CLIInstalled {
			installedCount++
		}
		if st.AuthReady {
			authCount++
		}
	}

	if req.Kind == "slot" || req.SlotID == sdui.SlotSidebarFooterWidgets {
		tone := sdui.ToneNeutral
		if authCount > 0 {
			tone = sdui.ToneSuccess
		}
		label := fmt.Sprintf("Quota %d/%d", authCount, len(statuses))
		if usage.TodayCost > 0 {
			label = fmt.Sprintf("Quota %d/%d · %s", authCount, len(statuses), formatUSD(usage.TodayCost))
		}
		root := sdui.StatusPill("quota-footer-pill", label, tone)
		return &sdui.UIResponse{Root: &root}
	}

	if req.Kind == "inspector" {
		kvNodes := make([]sdui.UINode, 0, len(statuses)+2)
		kvNodes = append(kvNodes,
			sdui.KeyValueRow("q-kv-today-cost", "Today Spend", fmt.Sprintf("%s (%s tok)", formatUSD(usage.TodayCost), formatCompactTokens(usage.TodayTokens)), true, sdui.ToneAccent),
			sdui.KeyValueRow("q-kv-week-cost", "7-Day Spend", fmt.Sprintf("%s (%s tok)", formatUSD(usage.WeekCost), formatCompactTokens(usage.WeekTokens)), true, sdui.ToneNeutral),
		)
		for _, st := range statuses {
			val := "Offline"
			tone := sdui.ToneNeutral
			if st.CLIInstalled && st.AuthReady {
				val = "Ready"
				tone = sdui.ToneSuccess
			} else if st.CLIInstalled {
				val = "Sign-in needed"
				tone = sdui.ToneWarning
			}
			kvNodes = append(kvNodes, sdui.KeyValueRow("q-kv-"+st.Spec.ID, st.Spec.Name, val, true, tone))
		}
		root := sdui.Column("quota-inspector-root", 10,
			sdui.KpiMetric("q-insp-kpi", "Authenticated Agents", fmt.Sprintf("%d / %d", authCount, len(statuses)), "Offline credential & log scan", sdui.ToneAccent),
			sdui.Card("q-insp-card", "Agent Readiness & Spend", "Local CLI + incremental usage scanner", kvNodes...),
		)
		return &sdui.UIResponse{Root: &root}
	}

	pct := float64(0)
	if len(statuses) > 0 {
		pct = float64(authCount) * 100 / float64(len(statuses))
	}
	cacheNote := fmt.Sprintf("Incremental cache: %d cached · %d parsed", usage.CacheHits, usage.FilesParsed)
	root := sdui.Column("quota-page-root", 14,
		sdui.Row("quota-hdr", 8, "between", "center",
			sdui.Text("quota-title", "Agent Quota & Token Cost Analytics", 15, false),
			sdui.Button("quota-refresh-btn", "Refresh", "secondary", "refresh_quota"),
		),
		sdui.Grid("quota-kpis", 3, 10,
			sdui.KpiMetric("q-kpi-today", "Today Cost", formatUSD(usage.TodayCost), formatCompactTokens(usage.TodayTokens)+" tokens", sdui.ToneAccent),
			sdui.KpiMetric("q-kpi-week", "7-Day Usage", formatCompactTokens(usage.WeekTokens), "Est. "+formatUSD(usage.WeekCost), sdui.ToneNeutral),
			sdui.KpiMetric("q-kpi-auth", "Credentials Ready", fmt.Sprintf("%d / %d", authCount, len(statuses)), fmt.Sprintf("%d CLIs on PATH", installedCount), sdui.ToneSuccess),
		),
		sdui.Card("quota-usage-models", "Token Usage & Cost by Model", cacheNote,
			buildModelUsageTable(usage.ByModel),
		),
		sdui.Card("quota-usage-daily", "7-Day Activity Trend", fmt.Sprintf("30-Day Total: %s tokens (%s)", formatCompactTokens(usage.MonthTokens), formatUSD(usage.MonthCost)),
			buildDailyUsageTable(usage.Daily),
		),
		sdui.Card("quota-readiness-card", "Workspace Coverage", "Zero-network local credential check",
			sdui.Progress("quota-cov-prog", "Authenticated Providers", pct, sdui.ToneSuccess),
			buildStatusTable(statuses),
		),
	)
	return &sdui.UIResponse{Root: &root}
}

func main() {
	srv := buildServer(os.Stdin, os.Stdout, defaultProbeEnv())
	_ = srv.Serve(context.Background())
}
