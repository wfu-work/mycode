package plugintest

import (
	"testing"

	"github.com/wfu/mycode/sdk/plugin-go/sidecar"
)

func TestManifestUsesHostPolicy(t *testing.T) {
	m := ManifestDoc{
		ID: "fixture", Version: "1.0.0", Runtime: string(sidecar.RuntimeSidecar), Entrypoint: "plugin",
		Permissions: []string{string(sidecar.PermWorkspaceHook)}, Hooks: []string{sidecar.HookPrePrompt},
	}
	if err := ValidateManifest(m, ""); err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		name   string
		modify func(*ManifestDoc)
	}{
		{"unknown hook", func(d *ManifestDoc) { d.Hooks = []string{"unsupported"} }},
		{"unknown permission", func(d *ManifestDoc) { d.Permissions = []string{"unsupported"} }},
		{"unknown runtime", func(d *ManifestDoc) { d.Runtime = "unsupported" }},
	} {
		t.Run(tt.name, func(t *testing.T) {
			bad := m
			tt.modify(&bad)
			if err := ValidateManifest(bad, ""); err == nil {
				t.Fatalf("accepted %s", tt.name)
			}
		})
	}
}
