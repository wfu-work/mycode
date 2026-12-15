package task

//go:generate go run ../sdkgen

import (
	"encoding/json"
	"testing"

	sdk "github.com/wfu/mycode/sdk/plugin-go/task"
)

func TestSDKTaskContract(t *testing.T) {
	data, err := json.Marshal(Task{
		ID: "thread", Status: Waiting,
		Runs: []Run{
			{ID: "r1", Status: Waiting, Steps: []Step{{ID: "s1", Status: Waiting}}},
			{ID: "r2", Status: Queued, DependsOn: "r1", QueuePaused: true, NeedsContext: true},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	var got sdk.Task
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}
	if got.ID != "thread" || got.Status != sdk.Waiting || len(got.Runs) != 2 {
		t.Fatalf("SDK lost task state: %+v", got)
	}
	if steps := got.Runs[0].Steps; len(steps) != 1 || steps[0].Status != sdk.Waiting {
		t.Fatalf("SDK lost step state: %+v", steps)
	}
	if queue := got.Runs[1]; queue.DependsOn != "r1" || !queue.QueuePaused || !queue.NeedsContext {
		t.Fatalf("SDK lost queue state: %+v", queue)
	}
}
