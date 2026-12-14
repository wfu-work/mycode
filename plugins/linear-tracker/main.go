package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"regexp"
	"sort"
	"strings"
	"sync"

	"github.com/wfu/mycode/sdk/plugin-go/sdui"
	"github.com/wfu/mycode/sdk/plugin-go/sidecar"
)

type trackerRecord struct {
	Kind        string // "issue" | "pr"
	ID          string // e.g. "ENG-142" or "!88"
	Title       string
	Status      string
	Priority    string
	Assignee    string
	Description string
}

type trackerPlugin struct {
	mu      sync.RWMutex
	records []trackerRecord
	teamKey string
}

func newTrackerPlugin() *trackerPlugin {
	return &trackerPlugin{
		teamKey: "ENG",
		records: []trackerRecord{
			{
				Kind:        "issue",
				ID:          "ENG-142",
				Title:       "Fix concurrent JWT refresh race condition",
				Status:      "In Progress",
				Priority:    "High",
				Assignee:    "alice",
				Description: "Coalesce simultaneous refresh token exchanges behind a single-flight mutex and preserve 401 retry idempotency.",
			},
			{
				Kind:        "issue",
				ID:          "ENG-156",
				Title:       "Add rate limiting headers to public webhook API",
				Status:      "Todo",
				Priority:    "Medium",
				Assignee:    "bob",
				Description: "Emit X-RateLimit-Remaining and Retry-After headers with sliding window counters per API key.",
			},
			{
				Kind:        "pr",
				ID:          "88",
				Title:       "feat(auth): singleflight token refresh guard",
				Status:      "Open",
				Priority:    "Review",
				Assignee:    "alice",
				Description: "Adds per-account singleflight guard and unit tests under internal/auth/refresh_test.go.",
			},
		},
	}
}

func (tp *trackerPlugin) recordToMention(rec trackerRecord) sidecar.MentionItem {
	tok := rec.Kind + ":" + rec.ID
	md := fmt.Sprintf("### [%s] %s\n- Status: %s | Priority: %s | Assignee: %s\n\n%s",
		rec.ID, rec.Title, rec.Status, rec.Priority, rec.Assignee, rec.Description)
	return sidecar.MentionItem{
		ID:              rec.ID,
		Prefix:          rec.Kind,
		Token:           tok,
		Label:           rec.Title,
		Subtitle:        fmt.Sprintf("%s · %s", rec.Priority, rec.Assignee),
		Badge:           rec.Status,
		ContextMarkdown: md,
	}
}

func (tp *trackerPlugin) searchMentions(_ context.Context, req sidecar.MentionSearchRequest) ([]sidecar.MentionItem, error) {
	tp.mu.RLock()
	recs := append([]trackerRecord(nil), tp.records...)
	tp.mu.RUnlock()

	pref := strings.ToLower(strings.TrimSpace(req.Prefix))
	q := strings.ToLower(strings.TrimSpace(req.Query))
	limit := req.Limit
	if limit <= 0 {
		limit = 8
	}

	var out []sidecar.MentionItem
	for _, rec := range recs {
		if pref != "" && rec.Kind != pref {
			continue
		}
		if q != "" {
			hay := strings.ToLower(rec.ID + " " + rec.Title + " " + rec.Description + " " + rec.Status)
			if !strings.Contains(hay, q) {
				continue
			}
		}
		out = append(out, tp.recordToMention(rec))
		if len(out) >= limit {
			break
		}
	}
	return out, nil
}

func (tp *trackerPlugin) resolveMention(_ context.Context, req sidecar.MentionResolveRequest) (*sidecar.MentionResolveResponse, error) {
	tp.mu.RLock()
	defer tp.mu.RUnlock()
	for _, rec := range tp.records {
		if strings.EqualFold(rec.ID, req.ID) || strings.EqualFold(rec.Kind+":"+rec.ID, req.Token) {
			it := tp.recordToMention(rec)
			return &sidecar.MentionResolveResponse{
				Item:            it,
				ContextMarkdown: it.ContextMarkdown,
			}, nil
		}
	}
	return &sidecar.MentionResolveResponse{}, nil
}

func (tp *trackerPlugin) renderInspector() *sdui.UIResponse {
	tp.mu.RLock()
	recs := append([]trackerRecord(nil), tp.records...)
	tp.mu.RUnlock()

	inProgress := 0
	var items []sdui.UINode
	for _, rec := range recs {
		if rec.Status == "In Progress" || rec.Status == "Open" {
			inProgress++
		}
		items = append(items, sdui.ListItemL(
			"issue-row-"+rec.ID,
			rec.ID+" · "+rec.Title,
			rec.Status+" · "+rec.Priority+" · @"+rec.Assignee,
			sdui.Bi("插入 →", "Insert →"),
			sdui.ToneAccent,
			"insert_issue:"+rec.ID,
			nil,
		))
	}

	root := sdui.Column("linear-inspector-root", 12,
		sdui.Grid("linear-kpis", 2, 10,
			sdui.KpiL("lin-kpi-total", sdui.Bi("已追踪条目", "Tracked"), fmt.Sprintf("%d", len(recs)), sdui.Bi("Issue 与合并请求", "Issues & MRs"), sdui.ToneAccent),
			sdui.KpiL("lin-kpi-active", sdui.Bi("进行中", "Active"), fmt.Sprintf("%d", inProgress), sdui.Bi("点击条目快速引用", "Click item to quote"), sdui.ToneSuccess),
		),
		sdui.CardL("linear-list-card", sdui.Bi("工作区议题与合并请求", "Workspace Issues & MRs"), sdui.Bi("点击任意条目将其上下文插入当前对话输入框", "Click any item to insert into the active composer"), fmt.Sprintf("%d", len(recs)), sdui.ToneNeutral, items...),
	)
	return &sdui.UIResponse{Root: &root}
}

func (tp *trackerPlugin) handleUIEvent(_ context.Context, ev sdui.UIEvent) (*sdui.UIResponse, error) {
	if id, ok := strings.CutPrefix(ev.ActionID, "insert_issue:"); ok {
		tp.mu.RLock()
		defer tp.mu.RUnlock()
		for _, rec := range tp.records {
			if rec.ID == id {
				return &sdui.UIResponse{
					InsertPrompt: fmt.Sprintf("Work on @%s:%s (%s): %s", rec.Kind, rec.ID, rec.Title, rec.Description),
					Toast:        sdui.ToastBi(fmt.Sprintf("已将 %s 插入输入框", rec.ID), fmt.Sprintf("Inserted %s into composer", rec.ID), sdui.ToneSuccess),
				}, nil
			}
		}
	}
	return &sdui.UIResponse{}, nil
}

// ---------------------------------------------------------------------------
// Structured chat.tool_output.renderer: Test Reports & SQL/JSON Tables
// ---------------------------------------------------------------------------

var (
	goTestCaseRe = regexp.MustCompile(`^\s*---\s+(PASS|FAIL|SKIP):\s+(\S+)\s+\(([^)]+)\)`)
)

func renderToolOutput(_ context.Context, req sidecar.ToolOutputRenderRequest) (*sidecar.ToolOutputRenderResponse, error) {
	if resp := tryRenderGoTestReport(req.Output); resp != nil {
		return resp, nil
	}
	if resp := tryRenderJSONTable(req.Output); resp != nil {
		return resp, nil
	}
	if resp := tryRenderPipeTable(req.Output); resp != nil {
		return resp, nil
	}
	return &sidecar.ToolOutputRenderResponse{Handled: false}, nil
}

func tryRenderGoTestReport(output string) *sidecar.ToolOutputRenderResponse {
	var (
		passed, failed, skipped int
		rows                    [][]string
	)
	for _, line := range strings.Split(output, "\n") {
		m := goTestCaseRe.FindStringSubmatch(line)
		if len(m) != 4 {
			continue
		}
		status, name, dur := m[1], m[2], m[3]
		switch status {
		case "PASS":
			passed++
		case "FAIL":
			failed++
		case "SKIP":
			skipped++
		}
		if len(rows) < 25 {
			rows = append(rows, []string{name, status, dur})
		}
	}
	total := passed + failed + skipped
	if total == 0 {
		return nil
	}
	pct := float64(passed) * 100 / float64(total)
	barTone := sdui.ToneSuccess
	if failed > 0 {
		barTone = sdui.ToneDanger
	}
	root := sdui.Column("test-report-root", 10,
		sdui.Grid("test-report-kpis", 3, 10,
			sdui.KpiL("tr-pass", sdui.Bi("通过", "Passed"), fmt.Sprintf("%d", passed), nil, sdui.ToneSuccess),
			sdui.KpiL("tr-fail", sdui.Bi("失败", "Failed"), fmt.Sprintf("%d", failed), nil, toneIfNonZero(failed, sdui.ToneDanger)),
			sdui.KpiL("tr-skip", sdui.Bi("跳过", "Skipped"), fmt.Sprintf("%d", skipped), nil, sdui.ToneNeutral),
		),
		sdui.ProgressL("tr-rate", sdui.Bi(fmt.Sprintf("测试通过率 (%d/%d)", passed, total), fmt.Sprintf("Pass Rate (%d/%d)", passed, total)), fmt.Sprintf("%.0f%%", pct), pct, barTone),
		sdui.DataTable("tr-table", []string{"Test", "Status", "Duration"}, rows),
	)
	return &sidecar.ToolOutputRenderResponse{
		Handled: true,
		Title:   "Test Report",
		Root:    &root,
	}
}

func toneIfNonZero(v int, active sdui.Tone) sdui.Tone {
	if v > 0 {
		return active
	}
	return sdui.ToneNeutral
}

func tryRenderJSONTable(output string) *sidecar.ToolOutputRenderResponse {
	trimmed := strings.TrimSpace(output)
	if !strings.HasPrefix(trimmed, "[") {
		return nil
	}
	var records []map[string]any
	if err := json.Unmarshal([]byte(trimmed), &records); err != nil || len(records) == 0 {
		return nil
	}
	colSet := map[string]bool{}
	for _, r := range records {
		for k := range r {
			colSet[k] = true
		}
	}
	cols := make([]string, 0, len(colSet))
	for k := range colSet {
		cols = append(cols, k)
	}
	sort.Strings(cols)
	if len(cols) == 0 || len(cols) > 8 {
		return nil
	}
	rows := make([][]string, 0, min(len(records), 30))
	for i := 0; i < len(records) && i < 30; i++ {
		row := make([]string, len(cols))
		for ci, c := range cols {
			if v, ok := records[i][c]; ok && v != nil {
				row[ci] = fmt.Sprint(v)
			}
		}
		rows = append(rows, row)
	}
	root := sdui.Column("json-table-root", 6,
		sdui.Text("json-table-meta", fmt.Sprintf("%d row(s) × %d column(s)", len(records), len(cols)), 11, true),
		sdui.DataTable("json-table-grid", cols, rows),
	)
	return &sidecar.ToolOutputRenderResponse{
		Handled: true,
		Title:   "Query Result Table",
		Root:    &root,
	}
}

func tryRenderPipeTable(output string) *sidecar.ToolOutputRenderResponse {
	lines := strings.Split(strings.TrimSpace(output), "\n")
	if len(lines) < 3 {
		return nil
	}
	// Detect psql/sqlite pipe header + separator row (`---+---` or `|---|`).
	if !strings.Contains(lines[0], "|") || !strings.Contains(lines[1], "---") {
		return nil
	}
	parseRow := func(l string) []string {
		l = strings.Trim(strings.TrimSpace(l), "|")
		parts := strings.Split(l, "|")
		for i := range parts {
			parts[i] = strings.TrimSpace(parts[i])
		}
		return parts
	}
	cols := parseRow(lines[0])
	if len(cols) < 2 {
		return nil
	}
	var rows [][]string
	for _, l := range lines[2:] {
		t := strings.TrimSpace(l)
		if t == "" || !strings.Contains(t, "|") || strings.HasPrefix(t, "(") {
			continue
		}
		r := parseRow(t)
		if len(r) == len(cols) {
			rows = append(rows, r)
		}
	}
	if len(rows) == 0 {
		return nil
	}
	root := sdui.Column("sql-table-root", 6,
		sdui.Text("sql-table-meta", fmt.Sprintf("%d row(s)", len(rows)), 11, true),
		sdui.DataTable("sql-table-grid", cols, rows),
	)
	return &sidecar.ToolOutputRenderResponse{
		Handled: true,
		Title:   "SQL Result Table",
		Root:    &root,
	}
}

func buildServer(in io.Reader, out io.Writer, tp *trackerPlugin) *sidecar.Server {
	if tp == nil {
		tp = newTrackerPlugin()
	}
	srv := sidecar.NewServer(in, out)
	srv.HandleMentions(tp.searchMentions, tp.resolveMention)
	srv.HandleToolOutputRenderer(renderToolOutput)
	srv.HandleUI(
		func(_ context.Context, _ sdui.ViewRequest) (*sdui.UIResponse, error) {
			return tp.renderInspector(), nil
		},
		tp.handleUIEvent,
	)
	return srv
}

func main() {
	srv := buildServer(os.Stdin, os.Stdout, newTrackerPlugin())
	_ = srv.Serve(context.Background())
}
