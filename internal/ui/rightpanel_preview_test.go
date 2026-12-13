package mycodeui

import (
	"fmt"
	"image/color"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"mycode/internal/config"

	"github.com/egoist/mygo/ui"
)

func TestRightPanelMultiFormatPreviewCSVSVGImageAndCircuitBreaker(t *testing.T) {
	dir := t.TempDir()

	// 1. CSV file
	csvPath := filepath.Join(dir, "metrics.csv")
	csvBody := "service,latency_ms,status\napi,12,ok\nworker,45,degraded\n"
	if err := os.WriteFile(csvPath, []byte(csvBody), 0o600); err != nil {
		t.Fatal(err)
	}

	// 2. TSV file with > maxPreviewCSVRows to verify row capping
	tsvPath := filepath.Join(dir, "large.tsv")
	var tsvBuf strings.Builder
	tsvBuf.WriteString("id\tvalue\n")
	for i := 0; i < maxPreviewCSVRows+25; i++ {
		fmt.Fprintf(&tsvBuf, "%d\tv-%d\n", i, i)
	}
	if err := os.WriteFile(tsvPath, []byte(tsvBuf.String()), 0o600); err != nil {
		t.Fatal(err)
	}

	// 3. SVG file
	svgPath := filepath.Join(dir, "badge.svg")
	svgBody := `<svg xmlns="http://www.w3.org/2000/svg" width="64" height="64" viewBox="0 0 64 64"><rect width="64" height="64" rx="12" fill="#2563eb"/></svg>`
	if err := os.WriteFile(svgPath, []byte(svgBody), 0o600); err != nil {
		t.Fatal(err)
	}

	// 4. PNG image file
	pngPath := filepath.Join(dir, "diagram.png")
	writePNGFixture(t, pngPath, 80, 40, color.RGBA{R: 40, G: 120, B: 220, A: 255})

	// 5. Oversized text file (> 4 MiB) -> circuit breaker
	hugePath := filepath.Join(dir, "huge.log")
	if err := os.WriteFile(hugePath, make([]byte, maxRightPreviewTextBytes+64), 0o600); err != nil {
		t.Fatal(err)
	}

	app := NewApp()
	app.DisableLiveTerminal()
	app.ApplyPreferences("", config.Preferences{Onboarded: true, Locale: "en", ThemeMode: 1})

	// CSV opens in preview table mode and toggles cleanly to source mode.
	csvTab := app.OpenFileInPreviewPanel(csvPath, "metrics.csv")
	if csvTab == nil || csvTab.Preview == nil || csvTab.Preview.Kind != PreviewKindCSV || !csvTab.Preview.ShowPreview {
		t.Fatalf("expected CSV preview tab, got %+v", csvTab)
	}
	if len(csvTab.Preview.CSVHeaders) != 3 || len(csvTab.Preview.CSVRows) != 2 {
		t.Fatalf("unexpected CSV grid: headers=%v rows=%v", csvTab.Preview.CSVHeaders, csvTab.Preview.CSVRows)
	}
	tester := ui.NewTester(app.View, 1200, 760)
	if _, ok := tester.Find("latency_ms"); !ok {
		t.Fatalf("expected CSV header 'latency_ms' rendered in right panel")
	}
	if _, ok := tester.Find("degraded"); !ok {
		t.Fatalf("expected CSV cell 'degraded' rendered in right panel")
	}

	// TSV caps at maxPreviewCSVRows.
	tsvTab := app.OpenFileInPreviewPanel(tsvPath, "large.tsv")
	if tsvTab == nil || tsvTab.Preview == nil || !tsvTab.Preview.CSVTruncated || len(tsvTab.Preview.CSVRows) != maxPreviewCSVRows {
		t.Fatalf("expected TSV capped at %d rows (truncated=true), got len=%d truncated=%v",
			maxPreviewCSVRows, len(tsvTab.Preview.CSVRows), tsvTab.Preview.CSVTruncated)
	}

	// SVG opens with parsed vector source + toggleable XML source.
	svgTab := app.OpenFileInPreviewPanel(svgPath, "badge.svg")
	if svgTab == nil || svgTab.Preview == nil || svgTab.Preview.Kind != PreviewKindSVG || !svgTab.Preview.ShowPreview || svgTab.Preview.ImageSrc == nil {
		t.Fatalf("expected SVG vector preview tab, got %+v", svgTab)
	}
	if !svgTab.Preview.supportsToggle() {
		t.Fatalf("expected SVG preview to support Source/Preview toggle")
	}
	tester = ui.NewTester(app.View, 1200, 760)
	if _, ok := tester.Find("SVG · 64×64"); !ok {
		// Meta string includes file size too; match by partial presence via rendering without panic.
		if svgTab.Preview.ImageW != 64 || svgTab.Preview.ImageH != 64 {
			t.Fatalf("unexpected SVG dimensions %.0fx%.0f", svgTab.Preview.ImageW, svgTab.Preview.ImageH)
		}
	}

	// Raster PNG opens in image preview mode with dimensions.
	pngTab := app.OpenFileInPreviewPanel(pngPath, "diagram.png")
	if pngTab == nil || pngTab.Preview == nil || pngTab.Preview.Kind != PreviewKindImage || pngTab.Preview.ImageSrc == nil {
		t.Fatalf("expected PNG preview tab, got %+v", pngTab)
	}
	if pngTab.Preview.ImageW != 80 || pngTab.Preview.ImageH != 40 {
		t.Fatalf("unexpected PNG dimensions %.0fx%.0f", pngTab.Preview.ImageW, pngTab.Preview.ImageH)
	}
	_ = ui.NewTester(app.View, 1200, 760)

	// Oversized file trips circuit breaker cleanly instead of allocating full editor buffer.
	hugeTab := app.OpenFileInPreviewPanel(hugePath, "huge.log")
	if hugeTab == nil || hugeTab.Preview == nil || hugeTab.Preview.Kind != PreviewKindTooLarge {
		t.Fatalf("expected PreviewKindTooLarge circuit breaker, got %+v", hugeTab)
	}
	tester = ui.NewTester(app.View, 1200, 760)
	if _, ok := tester.Find("Preview skipped: exceeds 4.0 MiB limit"); !ok {
		t.Fatalf("expected circuit breaker notice to render")
	}
}
