package remote

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"mycode/internal/contract/sdui"
	"mycode/internal/contract/task"
	"mycode/internal/core"
	"mycode/internal/core/workflow"
)

func readV1Contract(t *testing.T, name string, dest any) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("../../contracts/v1", name))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, dest); err != nil {
		t.Fatal(err)
	}
}

// Reject renamed fields and lossy decoding even when the producer and a client
// would both silently ignore unknown JSON fields.
func TestWorkspaceContractV1(t *testing.T) {
	var examples map[string]json.RawMessage
	readV1Contract(t, "workspace-v1.json", &examples)
	var slots struct {
		Slots     []sdui.SlotContribution `json:"slots"`
		SafeMode  bool                    `json:"safe_mode"`
		ContextID string                  `json:"context_id"`
	}
	for key, wire := range map[string]any{
		"snapshot": &core.Snapshot{}, "create": &core.CreateThreadInput{},
		"send": &core.SendMessageInput{}, "thread": &core.Thread{},
		"diff": &struct {
			Files []core.DiffFile `json:"files"`
		}{},
		"page": &core.DiffFile{}, "slots": &slots, "event": &core.Event{},
		"workflow_spec": &workflow.Spec{}, "workflow_list": &workflowList{},
		"workflow_finished": &core.Event{Payload: &core.WorkflowFinished{}},
		"quotas":            &core.AccountQuotasSnapshot{}, "task": &task.Task{},
	} {
		t.Run(key, func(t *testing.T) {
			if err := json.Unmarshal(examples[key], wire); err != nil {
				t.Fatal(err)
			}
			encoded, err := json.Marshal(wire)
			if err != nil {
				t.Fatal(err)
			}
			var want, got any
			if err := json.Unmarshal(examples[key], &want); err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal(encoded, &got); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(want, got) {
				t.Errorf("want %s\n got %s", examples[key], encoded)
			}
		})
	}
	if len(slots.Slots) == 0 {
		t.Fatal("expected a slot")
	}
	for i := range slots.Slots {
		if err := sdui.ValidateTree(&slots.Slots[i].Root); err != nil {
			t.Fatal(err)
		}
	}
}

func TestOpenAPIRoutesV1(t *testing.T) {
	var spec struct {
		Paths map[string]map[string]json.RawMessage
	}
	readV1Contract(t, "openapi.json", &spec)
	auth, err := NewAuthStore(filepath.Join(t.TempDir(), "devices.json"))
	if err != nil {
		t.Fatal(err)
	}
	server := NewServer(nil, auth)
	for path, methods := range spec.Paths {
		for method := range methods {
			route := strings.NewReplacer("{id}", "t1", "{message}", "m1", "{action}", "send").Replace(path)
			req := httptest.NewRequest(strings.ToUpper(method), route, nil)
			rec := httptest.NewRecorder()
			server.ServeHTTP(rec, req)
			want := http.StatusUnauthorized
			if path == "/api/v1/pair" {
				want = http.StatusBadRequest
			}
			if rec.Code != want {
				t.Errorf("%s %s returned %d, want %d", method, path, rec.Code, want)
			}
			var envelope struct {
				Error string `json:"error"`
			}
			if json.Unmarshal(rec.Body.Bytes(), &envelope) != nil || envelope.Error == "" {
				t.Errorf("%s %s missing error message: %s", method, path, rec.Body)
			}
		}
	}
}

func TestSDUIContractV1Kinds(t *testing.T) {
	var schema struct {
		Defs map[string]struct {
			Properties map[string]struct{ Enum []sdui.NodeKind }
		} `json:"$defs"`
	}
	readV1Contract(t, "sdui.schema.json", &schema)
	kinds := schema.Defs["Node"].Properties["kind"].Enum
	if len(kinds) == 0 {
		t.Fatal("v1 SDUI node kinds missing")
	}
	for _, kind := range kinds {
		if !sdui.ValidNodeKind(kind) {
			t.Errorf("unsupported SDUI kind %q", kind)
		}
	}
}
