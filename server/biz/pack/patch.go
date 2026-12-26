package pack

// Patch represents a tri-state JSON PATCH field so service inputs distinguish:
//   - omitted: Set == false
//   - explicit JSON null: Set == true && Null == true
//   - explicit non-null value: Set == true && Null == false (Value holds v)
//
// Using Patch[T] eliminates parallel `SetXxx bool` + `*T` field pairs and
// double-pointer `*[]T` slice idioms across PATCH service inputs.
type Patch[T any] struct {
	Set   bool
	Null  bool
	Value T
}

// PatchSet constructs a Patch carrying an explicit non-null value v.
func PatchSet[T any](v T) Patch[T] {
	return Patch[T]{Set: true, Value: v}
}

// PatchNull constructs a Patch explicitly clearing a nullable field to null.
func PatchNull[T any]() Patch[T] {
	return Patch[T]{Set: true, Null: true}
}

// PatchFromPtr constructs an explicitly set Patch from ptr: nil maps to
// PatchNull[T]() and non-nil maps to PatchSet(*ptr).
func PatchFromPtr[T any](ptr *T) Patch[T] {
	if ptr == nil {
		return PatchNull[T]()
	}
	return PatchSet(*ptr)
}

// PatchPtr builds a Patch[T] from a BindPatch FieldSet key and its decoded
// optional pointer field.
func PatchPtr[T any](fields FieldSet, key string, ptr *T) Patch[T] {
	if !fields.Has(key) {
		return Patch[T]{}
	}
	if fields.IsNull(key) || ptr == nil {
		return PatchNull[T]()
	}
	return PatchSet(*ptr)
}

// PatchSlice builds a Patch[[]T] from a BindPatch FieldSet key and its decoded
// slice field. Non-null empty arrays are normalized to a non-nil empty slice.
func PatchSlice[T any](fields FieldSet, key string, items []T) Patch[[]T] {
	if !fields.Has(key) {
		return Patch[[]T]{}
	}
	if fields.IsNull(key) {
		return PatchNull[[]T]()
	}
	if items == nil {
		items = []T{}
	}
	return PatchSet(items)
}

// Ptr returns nil when p is omitted or explicitly null, and a pointer to a
// copy of p.Value when p holds a concrete value.
func (p Patch[T]) Ptr() *T {
	if !p.Set || p.Null {
		return nil
	}
	v := p.Value
	return &v
}
