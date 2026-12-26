package page_test

import (
	"errors"
	"testing"

	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/page"
)

func TestClampLimit(t *testing.T) {
	t.Parallel()
	cases := []struct {
		raw, def, maxVal, want int
	}{
		{0, 50, 200, 50},
		{-5, 50, 200, 50},
		{1, 50, 200, 1},
		{100, 50, 200, 100},
		{500, 50, 200, 200},
	}
	for _, tc := range cases {
		if got := page.ClampLimit(tc.raw, tc.def, tc.maxVal); got != tc.want {
			t.Fatalf("ClampLimit(%d, %d, %d) = %d, want %d", tc.raw, tc.def, tc.maxVal, got, tc.want)
		}
	}
}

func TestPairCursorRoundTripAndErrors(t *testing.T) {
	t.Parallel()

	first, second, present, err := page.DecodePairCursor("")
	if err != nil || present || first != "" || second != "" {
		t.Fatalf("empty cursor = (%q, %q, %v, %v), want empty/false/nil", first, second, present, err)
	}

	enc := page.EncodePairCursor("2026-12-27T00:00:00.000Z", "bot_123")
	first, second, present, err = page.DecodePairCursor(enc)
	if err != nil || !present || first != "2026-12-27T00:00:00.000Z" || second != "bot_123" {
		t.Fatalf("round-trip = (%q, %q, %v, %v)", first, second, present, err)
	}

	for _, bad := range []string{"!!!not-base64!!!", page.EncodeCursor("only-one"), page.EncodeCursor("", "id"), page.EncodeCursor("a", "b", "c")} {
		if _, _, _, err := page.DecodePairCursor(bad); !errors.Is(err, errno.InvalidRequest) {
			t.Fatalf("DecodePairCursor(%q) err = %v, want errno.InvalidRequest", bad, err)
		}
	}
}

func TestParseOffsetCursor(t *testing.T) {
	t.Parallel()

	if off, err := page.ParseOffsetCursor("  "); err != nil || off != 0 {
		t.Fatalf("blank offset = (%d, %v), want (0, nil)", off, err)
	}
	if off, err := page.ParseOffsetCursor("42"); err != nil || off != 42 {
		t.Fatalf("offset 42 = (%d, %v), want (42, nil)", off, err)
	}
	for _, bad := range []string{"-1", "abc"} {
		if _, err := page.ParseOffsetCursor(bad); !errors.Is(err, errno.InvalidRequest) {
			t.Fatalf("ParseOffsetCursor(%q) err = %v, want errno.InvalidRequest", bad, err)
		}
	}
}
