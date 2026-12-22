package mycodeui

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	"mycode/internal/config"
)

// New persisted fields must either enter the compact stamp or select the
// JSON fallback. Exercise every field, including zero-valued exit codes.
func TestWorkspaceLoadStampFields(t *testing.T) {
	var d rowDigester
	for _, tc := range []struct {
		name  string
		value func(*config.SavedMessage) any
	}{
		{"message", func(m *config.SavedMessage) any { return m }},
		{"execution", func(m *config.SavedMessage) any { return &m.Execution }},
		{"tool", func(m *config.SavedMessage) any { return &m.Tools[0] }},
		{"browser", func(m *config.SavedMessage) any { return m.Tools[0].Browser }},
	} {
		m := config.SavedMessage{ID: "msg", Tools: []config.SavedToolItem{{ID: "tool"}}}
		if tc.name == "browser" {
			m.Tools[0].Browser = &config.BrowserActivity{}
		}
		base := d.stamp(&m)
		fields := reflect.ValueOf(tc.value(&m)).Elem()
		for i := 0; i < fields.NumField(); i++ {
			name := tc.name + "." + fields.Type().Field(i).Name
			v := fields.Field(i)
			old := reflect.ValueOf(v.Interface())
			switch v.Interface().(type) {
			case time.Time:
				v.Set(reflect.ValueOf(time.Unix(0, 1).UTC()))
			case config.SavedExecution:
				v.Set(reflect.ValueOf(config.SavedExecution{ID: "run"}))
			case json.RawMessage:
				v.SetBytes([]byte("[]"))
			default:
				switch v.Kind() {
				case reflect.String:
					v.SetString("changed")
				case reflect.Bool:
					v.SetBool(true)
				case reflect.Int:
					v.SetInt(-1)
				case reflect.Pointer:
					v.Set(reflect.New(v.Type().Elem()))
				case reflect.Slice:
					v.Set(reflect.MakeSlice(v.Type(), 1, 1))
				default:
					t.Fatalf("add test value for %s", name)
				}
			}
			if changed := d.stamp(&m); changed == base || !d.matches(changed, &m) {
				t.Errorf("stamp missed %s", name)
			}
			v.Set(old)
			if !d.matches(base, &m) {
				t.Fatalf("unstable after restoring %s", name)
			}
		}
	}
}

func TestWorkspaceLoadStampBoundaries(t *testing.T) {
	var d rowDigester
	m := config.SavedMessage{ID: "m", Tools: []config.SavedToolItem{{
		ID: "tool", Images: []string{"a\x00", "b"}, Detail: strings.Repeat("历史输出", 50000),
	}}}
	initial := d.stamp(&m)
	tool := &m.Tools[0]
	tool.Images = []string{"a", "\x00b"}
	if d.matches(initial, &m) {
		t.Fatal("ambiguous image boundaries")
	}
	tool.Images = []string{"a\x00", "b"}
	tool.Detail = "修改" + tool.Detail[len("历史"):]
	if d.matches(initial, &m) || cap(d.buf) > 64<<10 {
		t.Fatal("missed a change in an early chunk or retained oversized output")
	}
	m.Questions = json.RawMessage("{")
	if broken := d.stamp(&m); d.matches(broken, &m) {
		t.Fatal("trusted a failed projection")
	}
}
