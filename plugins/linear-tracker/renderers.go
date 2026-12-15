package main

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"

	"github.com/wfu/mycode/sdk/plugin-go/sdui"
	"github.com/wfu/mycode/sdk/plugin-go/sidecar"
)

// ---------------------------------------------------------------------------
// Structured chat.tool_output.renderer: Test Reports & SQL/JSON Tables
// ---------------------------------------------------------------------------

var (
	goTestCaseRe = regexp.MustCompile(`^\s*---\s+(PASS|FAIL|SKIP):\s+(\S+)\s+\(([^)]+)\)`)
	pytestCaseRe = regexp.MustCompile(`^(\S+::\S+)\s+(PASSED|FAILED|SKIPPED)\b`)
)

func (tp *trackerPlugin) renderToolOutput(_ context.Context, req sidecar.ToolOutputRenderRequest) (*sidecar.ToolOutputRenderResponse, error) {
	tp.mu.RLock()
	feat := tp.features
	tp.mu.RUnlock()

	if feat.RenderTestReports {
		if resp := tryRenderGoTestReport(req.Output); resp != nil {
			return resp, nil
		}
		if resp := tryRenderPytestReport(req.Output); resp != nil {
			return resp, nil
		}
	}
	if feat.RenderJSONTables {
		if resp := tryRenderJSONTable(req.Output); resp != nil {
			return resp, nil
		}
	}
	if feat.RenderSQLTables {
		if resp := tryRenderPipeTable(req.Output); resp != nil {
			return resp, nil
		}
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
	return buildTestReportCard(passed, failed, skipped, rows)
}

func tryRenderPytestReport(output string) *sidecar.ToolOutputRenderResponse {
	var (
		passed, failed, skipped int
		rows                    [][]string
	)
	for _, line := range strings.Split(output, "\n") {
		m := pytestCaseRe.FindStringSubmatch(strings.TrimSpace(line))
		if len(m) != 3 {
			continue
		}
		name, status := m[1], m[2]
		switch status {
		case "PASSED":
			passed++
		case "FAILED":
			failed++
		case "SKIPPED":
			skipped++
		}
		if len(rows) < 25 {
			rows = append(rows, []string{name, status, "-"})
		}
	}
	return buildTestReportCard(passed, failed, skipped, rows)
}

func buildTestReportCard(passed, failed, skipped int, rows [][]string) *sidecar.ToolOutputRenderResponse {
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
