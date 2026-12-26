package pack

import (
	"encoding/json"
	"testing"
)

func TestPatchHelpers(t *testing.T) {
	t.Parallel()

	t.Run("omitted", func(t *testing.T) {
		var p Patch[string]
		if p.Set || p.Null || p.Ptr() != nil {
			t.Fatalf("expected zero omitted Patch, got %+v", p)
		}
	})

	t.Run("set and ptr", func(t *testing.T) {
		p := PatchSet("hello")
		if !p.Set || p.Null || p.Value != "hello" {
			t.Fatalf("unexpected PatchSet: %+v", p)
		}
		ptr := p.Ptr()
		if ptr == nil || *ptr != "hello" {
			t.Fatalf("unexpected Ptr(): %v", ptr)
		}
		*ptr = "mutated"
		if p.Value != "hello" {
			t.Fatalf("Ptr() must return an independent copy")
		}
	})

	t.Run("null", func(t *testing.T) {
		p := PatchNull[string]()
		if !p.Set || !p.Null || p.Ptr() != nil {
			t.Fatalf("unexpected PatchNull: %+v", p)
		}
	})

	t.Run("from ptr", func(t *testing.T) {
		if p := PatchFromPtr[string](nil); !p.Set || !p.Null || p.Ptr() != nil {
			t.Fatalf("expected PatchNull for nil ptr, got %+v", p)
		}
		v := "abc"
		if p := PatchFromPtr(&v); !p.Set || p.Null || p.Value != "abc" {
			t.Fatalf("expected PatchSet for non-nil ptr, got %+v", p)
		}
	})

	t.Run("patch ptr with field set", func(t *testing.T) {
		fields := FieldSet{
			"explicit_val":  json.RawMessage(`"x"`),
			"explicit_null": json.RawMessage(`null`),
		}
		val := "x"
		if p := PatchPtr(fields, "missing", &val); p.Set || p.Null {
			t.Fatalf("missing key should be omitted, got %+v", p)
		}
		if p := PatchPtr(fields, "explicit_null", &val); !p.Set || !p.Null || p.Ptr() != nil {
			t.Fatalf("explicit null key should be PatchNull, got %+v", p)
		}
		if p := PatchPtr(fields, "explicit_val", &val); !p.Set || p.Null || p.Value != "x" {
			t.Fatalf("explicit value key should be PatchSet, got %+v", p)
		}
		if p := PatchPtr[string](fields, "explicit_val", nil); !p.Set || !p.Null {
			t.Fatalf("nil pointer with present key should normalize to PatchNull, got %+v", p)
		}
	})

	t.Run("patch slice with field set", func(t *testing.T) {
		fields := FieldSet{
			"empty":    json.RawMessage(`[]`),
			"nonempty": json.RawMessage(`["a","b"]`),
			"cleared":  json.RawMessage(`null`),
		}
		if p := PatchSlice[string](fields, "missing", []string{"a"}); p.Set {
			t.Fatalf("missing slice key should be omitted, got %+v", p)
		}
		if p := PatchSlice[string](fields, "cleared", []string{"a"}); !p.Set || !p.Null {
			t.Fatalf("null slice key should be PatchNull, got %+v", p)
		}
		if p := PatchSlice[string](fields, "empty", nil); !p.Set || p.Null || p.Value == nil || len(p.Value) != 0 {
			t.Fatalf("non-null empty slice should normalize to non-nil empty slice, got %+v", p)
		}
		if p := PatchSlice(fields, "nonempty", []string{"a", "b"}); !p.Set || p.Null || len(p.Value) != 2 || p.Value[1] != "b" {
			t.Fatalf("unexpected non-empty slice Patch: %+v", p)
		}
	})
}
