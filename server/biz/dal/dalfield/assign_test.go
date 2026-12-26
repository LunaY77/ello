package dalfield_test

import (
	"testing"

	"gorm.io/gen/field"

	"github.com/LunaY77/ello/server/biz/dal/dalfield"
)

func TestNullableStringAndBoolToInt64(t *testing.T) {
	t.Parallel()

	col := field.NewString("bots", "folder_id")
	if expr := dalfield.NullableString(col, nil); expr == nil {
		t.Fatal("NullableString(nil) returned nil AssignExpr")
	}
	val := "fld_1"
	if expr := dalfield.NullableString(col, &val); expr == nil {
		t.Fatal("NullableString(&val) returned nil AssignExpr")
	}

	if got := dalfield.BoolToInt64(true); got != 1 {
		t.Fatalf("BoolToInt64(true) = %d, want 1", got)
	}
	if got := dalfield.BoolToInt64(false); got != 0 {
		t.Fatalf("BoolToInt64(false) = %d, want 0", got)
	}
}
