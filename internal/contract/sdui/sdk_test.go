package sdui

import (
	"encoding/json"
	"testing"

	sdk "github.com/wfu/mycode/sdk/plugin-go/sdui"
)

func TestSDKPatchAndLocalizedLabels(t *testing.T) {
	patch := sdk.FormPatch{
		UIPatch: sdk.UIPatch{ID: "p1", Target: "v1:form:new_worktree", Op: sdk.PatchAppendSection, Enabled: true},
		Fields: []sdk.FormFieldSpec{{
			Key: "name", Label: sdk.LocalizedText{"en": "Name", "zh-Hant": "名稱"}, InputKind: "text",
		}},
	}
	raw, err := json.Marshal(patch)
	if err != nil {
		t.Fatal(err)
	}
	var got UIPatch
	if err := json.Unmarshal(raw, &got); err != nil || len(got.Fields) != 1 {
		t.Fatalf("form fields: %+v, %v", got, err)
	}
	if err := ValidatePatch(got); err != nil {
		t.Fatal(err)
	}
	if sdkLabel, hostLabel := patch.Fields[0].Label.Resolve("zh_TW", ""), got.Fields[0].Label.Resolve("zh_TW", ""); sdkLabel != "名稱" || hostLabel != sdkLabel {
		t.Fatalf("locale mismatch: SDK %q, host %q", sdkLabel, hostLabel)
	}
	data, err := json.Marshal(UIManifestBundle{Patches: []UIPatch{got}})
	if err != nil {
		t.Fatal(err)
	}
	var manifest sdk.UIManifestBundle
	if err := json.Unmarshal(data, &manifest); err != nil || len(manifest.Patches) != 1 || len(manifest.Patches[0].Fields) != 1 || manifest.Patches[0].Fields[0].Key != "name" {
		t.Fatalf("lost form patch in manifest: %+v, %v", manifest.Patches, err)
	}
	patch.Fields = nil
	raw, err = json.Marshal(patch)
	if err != nil || string(raw) != `{"id":"p1","target":"v1:form:new_worktree","op":"append_section","enabled":true}` {
		t.Fatalf("field-free patch changed: %s, %v", raw, err)
	}
}
