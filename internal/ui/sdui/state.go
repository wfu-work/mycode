// Package sdui renders MyCode's frozen Arc SDUI node trees onto MyGo 1.0
// retained signals with scoped key isolation, panic boundaries, incremental
// NodeDelta updates, and ProtectedSurfaceIDs guardrails.
package sdui

import (
	"fmt"
	"strings"
	"sync"
	"time"

	contractsdui "mycode/internal/contract/sdui"

	"github.com/egoist/mygo/ui"
)

// ImageSlot holds a single retained live image signal and pointer gesture state
// for one NodeImage instance. Replacing Src drops the previous bitmap reference
// immediately so live frame streams (e.g. device mirroring) never leak memory.
type ImageSlot struct {
	Src *ui.Signal[ui.ImageSource]
	Err *ui.Signal[string]

	mu          sync.Mutex
	activeKey   string
	loading     bool
	pendingKey  string
	pendingSrc  string
	natW        float32
	natH        float32
	pressed     bool
	pressX      float32
	pressY      float32
	pressTime   time.Time
}

func newImageSlot() *ImageSlot {
	return &ImageSlot{
		Src: ui.NewSignal[ui.ImageSource](nil),
		Err: ui.NewSignal(""),
	}
}

// NaturalSize returns the decoded source image's pixel dimensions (0,0 before load).
func (slot *ImageSlot) NaturalSize() (float32, float32) {
	slot.mu.Lock()
	defer slot.mu.Unlock()
	return slot.natW, slot.natH
}

// ViewState holds retained MyGo 1.0 signals for one mounted plugin SDUI surface
// so interactive form inputs, switches, segmented controls, images, and collapsibles
// keep focus and state across asynchronous refreshes and incremental deltas.
type ViewState struct {
	ScopeKey string
	PluginID string
	ViewID   string

	Root    *ui.Signal[*contractsdui.UINode]
	Loading *ui.Signal[bool]
	LastErr *ui.Signal[string]

	mu         sync.Mutex
	strFields  map[string]*ui.Signal[string]
	boolFields map[string]*ui.Signal[bool]
	intFields  map[string]*ui.Signal[int]
	openFields map[string]*ui.Signal[bool]
	imgSlots   map[string]*ImageSlot
}

// NewViewState initializes a retained ViewState bound to a unique ScopeKey.
func NewViewState(scopeKey, pluginID, viewID string) *ViewState {
	return &ViewState{
		ScopeKey:   scopeKey,
		PluginID:   pluginID,
		ViewID:     viewID,
		Root:       ui.NewSignal[*contractsdui.UINode](nil),
		Loading:    ui.NewSignal(false),
		LastErr:    ui.NewSignal(""),
		strFields:  make(map[string]*ui.Signal[string]),
		boolFields: make(map[string]*ui.Signal[bool]),
		intFields:  make(map[string]*ui.Signal[int]),
		openFields: make(map[string]*ui.Signal[bool]),
		imgSlots:   make(map[string]*ImageSlot),
	}
}

func (s *ViewState) ensureMapsLocked() {
	if s.strFields == nil {
		s.strFields = make(map[string]*ui.Signal[string])
	}
	if s.boolFields == nil {
		s.boolFields = make(map[string]*ui.Signal[bool])
	}
	if s.intFields == nil {
		s.intFields = make(map[string]*ui.Signal[int])
	}
	if s.openFields == nil {
		s.openFields = make(map[string]*ui.Signal[bool])
	}
	if s.imgSlots == nil {
		s.imgSlots = make(map[string]*ImageSlot)
	}
}

// ImageSlot returns or creates the retained ImageSlot for nodeKey.
func (s *ViewState) ImageSlot(nodeKey string) *ImageSlot {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ensureMapsLocked()
	if slot, ok := s.imgSlots[nodeKey]; ok {
		return slot
	}
	slot := newImageSlot()
	s.imgSlots[nodeKey] = slot
	return slot
}

// StringSignal returns or creates the retained string signal for bindKey.
func (s *ViewState) StringSignal(bindKey, initial string) *ui.Signal[string] {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ensureMapsLocked()
	if sig, ok := s.strFields[bindKey]; ok {
		return sig
	}
	sig := ui.NewSignal(initial)
	s.strFields[bindKey] = sig
	return sig
}

// BoolSignal returns or creates the retained bool signal for bindKey.
func (s *ViewState) BoolSignal(bindKey string, initial bool) *ui.Signal[bool] {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ensureMapsLocked()
	if sig, ok := s.boolFields[bindKey]; ok {
		return sig
	}
	sig := ui.NewSignal(initial)
	s.boolFields[bindKey] = sig
	return sig
}

// IntSignal returns or creates the retained int signal for bindKey.
func (s *ViewState) IntSignal(bindKey string, initial int) *ui.Signal[int] {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ensureMapsLocked()
	if sig, ok := s.intFields[bindKey]; ok {
		return sig
	}
	sig := ui.NewSignal(initial)
	s.intFields[bindKey] = sig
	return sig
}

// OpenSignal returns or creates the retained expanded-state signal for a collapsible node.
func (s *ViewState) OpenSignal(nodeKey string, initial bool) *ui.Signal[bool] {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ensureMapsLocked()
	if sig, ok := s.openFields[nodeKey]; ok {
		return sig
	}
	sig := ui.NewSignal(initial)
	s.openFields[nodeKey] = sig
	return sig
}

// SnapshotFormValues collects current bound control values to attach to UIEvent.FormValues.
func (s *ViewState) SnapshotFormValues() map[string]any {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make(map[string]any, len(s.strFields)+len(s.boolFields)+len(s.intFields))
	for k, sig := range s.strFields {
		out[k] = sig.Peek()
	}
	for k, sig := range s.boolFields {
		out[k] = sig.Peek()
	}
	for k, sig := range s.intFields {
		out[k] = sig.Peek()
	}
	return out
}

// ApplyResponse applies a full Root replacement and/or incremental NodeDeltas
// from a plugin UIResponse onto the retained Root signal.
func (s *ViewState) ApplyResponse(resp *contractsdui.UIResponse) error {
	if s == nil || resp == nil {
		return nil
	}
	if resp.Root != nil {
		if err := contractsdui.ValidateTree(resp.Root); err != nil {
			s.LastErr.Set(err.Error())
			return err
		}
		cp := cloneNode(*resp.Root)
		s.Root.Set(&cp)
		s.LastErr.Set("")
	}
	if len(resp.Deltas) > 0 {
		cur := s.Root.Peek()
		for _, delta := range resp.Deltas {
			next, err := ApplyDelta(cur, delta)
			if err != nil {
				s.LastErr.Set(err.Error())
				return err
			}
			cur = next
		}
		if cur != nil {
			if err := contractsdui.ValidateTree(cur); err != nil {
				s.LastErr.Set(err.Error())
				return err
			}
		}
		s.Root.Set(cur)
		s.LastErr.Set("")
	}
	return nil
}

// ApplyDelta applies a single unsolicited incremental NodeDelta (e.g. from a
// sidecar ui_delta push) onto the retained Root signal.
func (s *ViewState) ApplyDelta(delta contractsdui.NodeDelta) error {
	if s == nil {
		return nil
	}
	cur := s.Root.Peek()
	if cur == nil {
		return nil
	}
	next, err := ApplyDelta(cur, delta)
	if err != nil {
		return err
	}
	if next != nil {
		if err := contractsdui.ValidateTree(next); err != nil {
			return err
		}
	}
	s.Root.Set(next)
	s.LastErr.Set("")
	return nil
}

// ApplyDelta immutably applies a single incremental NodeDelta to root while
// enforcing ProtectedSurfaceIDs and tree bounds.
func ApplyDelta(root *contractsdui.UINode, delta contractsdui.NodeDelta) (*contractsdui.UINode, error) {
	targetID := strings.TrimSpace(delta.TargetNodeID)
	if targetID == "" {
		return root, fmt.Errorf("sdui: delta target_node_id is required")
	}
	if contractsdui.IsProtectedSurface(targetID) {
		return root, fmt.Errorf("sdui: delta cannot target protected security surface %q", targetID)
	}
	if delta.Node != nil {
		if err := contractsdui.ValidateTree(delta.Node); err != nil {
			return root, err
		}
	}
	if root == nil {
		return nil, fmt.Errorf("sdui: cannot apply delta to empty root")
	}
	cp := cloneNode(*root)
	switch strings.ToLower(strings.TrimSpace(delta.Op)) {
	case "replace":
		if delta.Node == nil {
			return root, fmt.Errorf("sdui: replace delta requires node")
		}
		if cp.ID == targetID {
			rep := cloneNode(*delta.Node)
			return &rep, nil
		}
		if !replaceInTree(&cp, targetID, *delta.Node) {
			return root, fmt.Errorf("sdui: delta target node %q not found", targetID)
		}
		return &cp, nil

	case "remove":
		if cp.ID == targetID {
			return nil, nil
		}
		if !removeFromTree(&cp, targetID) {
			return root, fmt.Errorf("sdui: delta target node %q not found", targetID)
		}
		return &cp, nil

	case "append_child":
		if delta.Node == nil {
			return root, fmt.Errorf("sdui: append_child delta requires node")
		}
		if !appendChildInTree(&cp, targetID, *delta.Node) {
			return root, fmt.Errorf("sdui: delta target node %q not found", targetID)
		}
		return &cp, nil

	default:
		return root, fmt.Errorf("sdui: unsupported delta op %q", delta.Op)
	}
}

func replaceInTree(cur *contractsdui.UINode, targetID string, replacement contractsdui.UINode) bool {
	for i := range cur.Children {
		if cur.Children[i].ID == targetID {
			cur.Children[i] = cloneNode(replacement)
			return true
		}
		if replaceInTree(&cur.Children[i], targetID, replacement) {
			return true
		}
	}
	return false
}

func removeFromTree(cur *contractsdui.UINode, targetID string) bool {
	for i := range cur.Children {
		if cur.Children[i].ID == targetID {
			cur.Children = append(cur.Children[:i], cur.Children[i+1:]...)
			return true
		}
		if removeFromTree(&cur.Children[i], targetID) {
			return true
		}
	}
	return false
}

func appendChildInTree(cur *contractsdui.UINode, targetID string, child contractsdui.UINode) bool {
	if cur.ID == targetID {
		cur.Children = append(cur.Children, cloneNode(child))
		return true
	}
	for i := range cur.Children {
		if appendChildInTree(&cur.Children[i], targetID, child) {
			return true
		}
	}
	return false
}

func cloneNode(n contractsdui.UINode) contractsdui.UINode {
	cp := n
	if len(n.Props) > 0 {
		cp.Props = make(map[string]any, len(n.Props))
		for k, v := range n.Props {
			cp.Props[k] = v
		}
	}
	if len(n.Children) > 0 {
		cp.Children = make([]contractsdui.UINode, len(n.Children))
		for i, ch := range n.Children {
			cp.Children[i] = cloneNode(ch)
		}
	}
	return cp
}
