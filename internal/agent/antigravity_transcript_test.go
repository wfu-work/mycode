package agent

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestAgyTranscriptIncrementalCacheHandlesAppendsAndRewrites(t *testing.T) {
	tmp := t.TempDir()
	prevRoots := agyBrainRootsOverride
	agyBrainRootsOverride = []string{tmp}
	t.Cleanup(func() { agyBrainRootsOverride = prevRoots })

	convID := "conv-inc-test"
	logDir := filepath.Join(tmp, convID, ".system_generated", "logs")
	if err := os.MkdirAll(logDir, 0o755); err != nil {
		t.Fatal(err)
	}
	compactPath := filepath.Join(logDir, "transcript.jsonl")
	fullPath := filepath.Join(logDir, "transcript_full.jsonl")

	// Include a nested "step_index": 999 inside string text to ensure the
	// top-level scanner never misreads embedded JSON fragments.
	initialCompact := "" +
		`{"step_index":1,"thinking":"step 1 thought with \"step_index\": 999 inside"}` + "\n" +
		`{"step_index":2,"thinking":"truncated...","truncated_fields":["thinking"]}` + "\n"
	initialFull := "" +
		`{"step_index":2,"thinking":"full thinking body for step 2"}` + "\n"

	if err := os.WriteFile(compactPath, []byte(initialCompact), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fullPath, []byte(initialFull), 0o600); err != nil {
		t.Fatal(err)
	}

	if got := maxAgyTranscriptStep(convID); got != 2 {
		t.Fatalf("initial maxAgyTranscriptStep = %d, want 2", got)
	}
	if got := readAgyStepThinking(convID, 2); got != "full thinking body for step 2" {
		t.Fatalf("readAgyStepThinking(2) = %q, want full thinking body", got)
	}

	// Append steps 3 and 4 and verify incremental pickup without rescanning from 0.
	f, err := os.OpenFile(compactPath, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(`{"step_index":3,"thinking":"appended step 3"}` + "\n" + `{"step_index":4,"thinking":"appended step 4"}` + "\n"); err != nil {
		f.Close()
		t.Fatal(err)
	}
	f.Close()

	if got := maxAgyTranscriptStep(convID); got != 4 {
		t.Fatalf("after append maxAgyTranscriptStep = %d, want 4", got)
	}
	if got := readAgyThinkingSince(convID, 2); !reflect.DeepEqual(got, []string{"appended step 3", "appended step 4"}) {
		t.Fatalf("readAgyThinkingSince(2) = %v, want [appended step 3 appended step 4]", got)
	}

	// Rewrite compact transcript in-place (shorter file) to verify self-healing cache reset.
	rewritten := `{"step_index":1,"thinking":"rewritten step 1"}` + "\n"
	if err := os.WriteFile(compactPath, []byte(rewritten), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := readAgyStepThinking(convID, 1); got != "rewritten step 1" {
		t.Fatalf("after rewrite readAgyStepThinking(1) = %q, want %q", got, "rewritten step 1")
	}
}
