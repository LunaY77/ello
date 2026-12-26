// Package dalfield provides reusable GORM Gen column assignment and SQLite
// scalar conversion helpers shared across domain services.
package dalfield

import "gorm.io/gen/field"

// NullableString builds a GORM Gen assignment that writes SQL NULL when val is
// nil and col.Value(*val) otherwise.
func NullableString(col field.String, val *string) field.AssignExpr {
	if val == nil {
		return col.Null()
	}
	return col.Value(*val)
}

// BoolToInt64 encodes a Go boolean into SQLite's 0/1 integer convention.
func BoolToInt64(b bool) int64 {
	if b {
		return 1
	}
	return 0
}
