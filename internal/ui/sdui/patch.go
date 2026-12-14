package sdui

import (
	"strings"

	"mycode/internal/components"
	contractsdui "mycode/internal/contract/sdui"

	s "github.com/egoist/mygo/style"
)

// PatchEngine indexes validated declarative UIPatches from a UIManifestBundle
// while hard-blocking any patch targeting ProtectedSurfaceIDs or when SafeMode is active.
type PatchEngine struct {
	safeMode       bool
	hidden         map[string]bool
	renames        map[string]contractsdui.LocalizedText
	appendedFields map[string][]contractsdui.FormFieldSpec
	slotOverrides  map[contractsdui.SlotID]slotOverrideEntry
	theme          *contractsdui.ThemeOverride
}

type slotOverrideEntry struct {
	pluginID string
	node     contractsdui.UINode
}

// NewPatchEngine builds an indexed PatchEngine from bundle. When safeMode is true,
// all declarative UI patches and theme overrides are bypassed completely.
func NewPatchEngine(bundle *contractsdui.UIManifestBundle, safeMode bool) *PatchEngine {
	pe := &PatchEngine{
		safeMode:       safeMode,
		hidden:         make(map[string]bool),
		renames:        make(map[string]contractsdui.LocalizedText),
		appendedFields: make(map[string][]contractsdui.FormFieldSpec),
		slotOverrides:  make(map[contractsdui.SlotID]slotOverrideEntry),
	}
	if safeMode || bundle == nil {
		return pe
	}

	for _, p := range bundle.Patches {
		if !p.Enabled {
			continue
		}
		if err := contractsdui.ValidatePatch(p); err != nil {
			continue
		}
		target := normalizePatchTarget(p.Target)
		item := strings.TrimSpace(p.ItemID)
		if contractsdui.IsProtectedSurface(target) || contractsdui.IsProtectedSurface(item) {
			continue
		}

		switch p.Op {
		case contractsdui.PatchHideItem:
			if item != "" {
				pe.hidden[target+"|"+item] = true
			}
		case contractsdui.PatchRenameItem:
			if item != "" && len(p.Label) > 0 {
				pe.renames[target+"|"+item] = p.Label
			}
		case contractsdui.PatchAppendSection:
			if len(p.Fields) > 0 {
				pe.appendedFields[target] = append(pe.appendedFields[target], p.Fields...)
			}
		case contractsdui.PatchOverrideSlot:
			if p.Replacement != nil && contractsdui.ValidateTree(p.Replacement) == nil {
				sid := contractsdui.SlotID(strings.TrimPrefix(target, "slot:"))
				if !contractsdui.IsProtectedSurface(string(sid)) {
					pe.slotOverrides[sid] = slotOverrideEntry{
						pluginID: p.PluginID,
						node:     cloneNode(*p.Replacement),
					}
				}
			}
		}
	}

	if bundle.Theme != nil {
		cp := *bundle.Theme
		pe.theme = &cp
	}
	return pe
}

func normalizePatchTarget(raw string) string {
	t := strings.TrimSpace(raw)
	return strings.TrimPrefix(t, "v1:")
}

// IsHidden reports whether a declarative ui_patch hid itemID within target.
// Protected security surfaces are never hidden.
func (pe *PatchEngine) IsHidden(target, itemID string) bool {
	if pe == nil || pe.safeMode {
		return false
	}
	norm := normalizePatchTarget(target)
	if contractsdui.IsProtectedSurface(norm) || contractsdui.IsProtectedSurface(itemID) {
		return false
	}
	return pe.hidden[norm+"|"+strings.TrimSpace(itemID)]
}

// Rename returns a patched localized label for itemID within target, or fallback.
func (pe *PatchEngine) Rename(target, itemID, locale, fallback string) string {
	if pe == nil || pe.safeMode {
		return fallback
	}
	norm := normalizePatchTarget(target)
	if contractsdui.IsProtectedSurface(norm) || contractsdui.IsProtectedSurface(itemID) {
		return fallback
	}
	if lbl, ok := pe.renames[norm+"|"+strings.TrimSpace(itemID)]; ok {
		if resolved := lbl.Resolve(locale, ""); resolved != "" {
			return resolved
		}
	}
	return fallback
}

// AppendedFields returns form fields contributed via PatchAppendSection for target.
func (pe *PatchEngine) AppendedFields(target string) []contractsdui.FormFieldSpec {
	if pe == nil || pe.safeMode {
		return nil
	}
	norm := normalizePatchTarget(target)
	if contractsdui.IsProtectedSurface(norm) {
		return nil
	}
	return append([]contractsdui.FormFieldSpec(nil), pe.appendedFields[norm]...)
}

// SlotOverride returns a replacement UINode if a ui_patch overrode slotID.
func (pe *PatchEngine) SlotOverride(slotID contractsdui.SlotID) (*contractsdui.UINode, string, bool) {
	if pe == nil || pe.safeMode || contractsdui.IsProtectedSurface(string(slotID)) {
		return nil, "", false
	}
	entry, ok := pe.slotOverrides[slotID]
	if !ok {
		return nil, "", false
	}
	cp := cloneNode(entry.node)
	return &cp, entry.pluginID, true
}

// ThemeOverride returns the merged ThemeOverride when active (nil in SafeMode).
func (pe *PatchEngine) ThemeOverride() *contractsdui.ThemeOverride {
	if pe == nil || pe.safeMode || pe.theme == nil {
		return nil
	}
	cp := *pe.theme
	return &cp
}

// ApplyPalette applies constrained ThemeOverride link/accent hex overrides while
// preserving MyCode's OKLCH monochrome base surfaces and readability contrast.
func (pe *PatchEngine) ApplyPalette(base components.Palette, dark bool) components.Palette {
	th := pe.ThemeOverride()
	if th == nil {
		components.SetAccentOverride("", "")
		return base
	}
	lHex := strings.TrimSpace(th.AccentLight)
	dHex := strings.TrimSpace(th.AccentDark)
	if !isValidHexColor(lHex) {
		lHex = ""
	}
	if !isValidHexColor(dHex) {
		dHex = ""
	}
	components.SetAccentOverride(lHex, dHex)
	hexVal := lHex
	if dark && dHex != "" {
		hexVal = dHex
	} else if hexVal == "" {
		hexVal = dHex
	}
	if isValidHexColor(hexVal) {
		col := s.Hex(hexVal)
		base.Link = col
		base.Unread = col
	}
	return base
}

func isValidHexColor(v string) bool {
	if len(v) != 7 || v[0] != '#' {
		return false
	}
	for i := 1; i < 7; i++ {
		c := v[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return false
		}
	}
	return true
}
