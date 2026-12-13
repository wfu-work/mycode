package agent

import (
	"os"
	"slices"
)

// Materialize the optional transcript on the execution host, outside the repo.
// The desktop and background runner share this path through startCLI.
func (req *RunRequest) attachHandoffSnapshot() (func(), error) {
	f, err := os.CreateTemp("", "mycode-handoff-*.txt")
	if err != nil {
		return nil, err
	}
	cleanup := func() { _ = os.Remove(f.Name()) }
	_, err = f.WriteString(req.HandoffSnapshot)
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		cleanup()
		return nil, err
	}
	req.HandoffSnapshot = ""
	req.Files = append(slices.Clone(req.Files), f.Name())
	req.Prompt = "Additional history for reference only (temporary, do not modify): [Attached file: " + f.Name() + "]\n\n" + req.Prompt
	return cleanup, nil
}
