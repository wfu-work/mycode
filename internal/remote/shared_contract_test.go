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
		"models": &[]core.ModelOption{}, "snapshot": &core.Snapshot{}, "create": &core.CreateThreadInput{},
		"upload": &core.SendMessageInput{}, "handoff_request": &core.HandoffPreviewInput{},
		"handoff_preview": &core.HandoffPreview{}, "handoff": &core.HandoffInput{},
		"submission": &core.Submission{}, "asset_message": &core.Message{},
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
			// Mobile Sync owns the preview routes and their HTTP auth.
			// The headless workspace must not expose a second entry point.
			if strings.HasPrefix(path, "/api/v1/remote-view/") {
				if rec.Code != http.StatusNotFound {
					t.Errorf("%s %s exposed on workspace", method, path)
				}
				continue
			}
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

// Check the other direction too. A deleted schema or submission route must
// fail even if the remaining OpenAPI operations still match the HTTP router.
func TestSubmissionContractCoverage(t *testing.T) {
	var spec struct {
		Paths      map[string]map[string]json.RawMessage
		Components struct {
			Schemas map[string]struct{ Properties map[string]json.RawMessage }
		}
	}
	readV1Contract(t, "openapi.json", &spec)
	for _, route := range []string{"/api/v1/threads/{id}/messages/{message}/images/{image}", "/api/v1/threads/{id}/messages/{message}/visualizations/{visualization}", "/api/v1/threads/{id}/messages/{message}/files/{file}", "/api/v1/submissions/{action}/{request}"} {
		if spec.Paths[route]["get"] == nil {
			t.Errorf("missing GET %s", route)
		}
	}
	for endpoint, model := range map[string]string{
		"": "CreateThread", "/{id}/messages": "SendMessage",
		"/{id}/messages/attachments": "SendAttachmentMessage",
		"/{id}/handoff/preview":      "HandoffPreviewInput", "/{id}/handoff": "HandoffInput",
	} {
		op := spec.Paths["/api/v1/threads"+endpoint]["post"]
		var body struct {
			RequestBody struct {
				Content map[string]struct {
					Schema struct {
						Ref string `json:"$ref"`
					}
				}
			}
		}
		if json.Unmarshal(op, &body) != nil || body.RequestBody.Content["application/json"].Schema.Ref != "#/components/schemas/"+model {
			t.Errorf("missing POST threads%s body %s", endpoint, model)
		}
		if model != "HandoffPreviewInput" && spec.Components.Schemas[model].Properties["request_id"] == nil {
			t.Errorf("%s lacks request_id", model)
		}
	}
	for name, wire := range map[string]any{
		"HandoffPreviewInput": core.HandoffPreviewInput{}, "HandoffInput": core.HandoffInput{},
		"HandoffPreview": core.HandoffPreview{}, "HandoffAgentOption": core.HandoffAgentOption{},
		"MessageImage": core.MessageImage{}, "MessageFile": core.MessageFile{}, "MessageAsset": core.MessageAsset{}, "Submission": core.Submission{}, "AttachmentUpload": core.AttachmentUpload{},
	} {
		typ := reflect.TypeOf(wire)
		for f := range typ.NumField() {
			key, _, _ := strings.Cut(typ.Field(f).Tag.Get("json"), ",")
			if key != "-" && spec.Components.Schemas[name].Properties[key] == nil {
				t.Errorf("v1 lacks %s.%s", name, key)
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
