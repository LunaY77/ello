package builtin

import (
	"fmt"
	"strings"
	"testing"
)

func TestComputeDiffHunks(t *testing.T) {
	t.Parallel()

	t.Run("identical returns nil", func(t *testing.T) {
		if h := ComputeDiffHunks("a\nb\n", "a\r\nb"); h != nil {
			t.Fatalf("expected nil hunks for equivalent text, got %+v", h)
		}
	})

	t.Run("empty to non-empty", func(t *testing.T) {
		hunks := ComputeDiffHunks("", "line1\nline2\n")
		if len(hunks) != 1 {
			t.Fatalf("expected 1 hunk, got %d", len(hunks))
		}
		if hunks[0].OldStart != 0 || hunks[0].OldLines != 0 || hunks[0].NewStart != 1 || hunks[0].NewLines != 2 {
			t.Fatalf("unexpected hunk header: %+v", hunks[0])
		}
		added, removed := ChangedLineCounts(hunks)
		if added != 2 || removed != 0 {
			t.Fatalf("expected +2 -0, got +%d -%d", added, removed)
		}
		out := FormatUnifiedDiff("hello.txt", hunks)
		if !strings.Contains(out, "@@ -0,0 +1,2 @@\n+line1\n+line2\n") {
			t.Fatalf("unexpected formatted diff:\n%s", out)
		}
	})

	t.Run("non-empty to empty", func(t *testing.T) {
		hunks := ComputeDiffHunks("old1\nold2\n", "")
		if len(hunks) != 1 {
			t.Fatalf("expected 1 hunk, got %d", len(hunks))
		}
		if hunks[0].OldStart != 1 || hunks[0].OldLines != 2 || hunks[0].NewStart != 0 || hunks[0].NewLines != 0 {
			t.Fatalf("unexpected hunk header: %+v", hunks[0])
		}
		added, removed := ChangedLineCounts(hunks)
		if added != 0 || removed != 2 {
			t.Fatalf("expected +0 -2, got +%d -%d", added, removed)
		}
	})

	t.Run("multiple separated hunks", func(t *testing.T) {
		oldLines := make([]string, 20)
		newLines := make([]string, 20)
		for i := range 20 {
			oldLines[i] = fmt.Sprintf("line-%02d", i+1)
			newLines[i] = oldLines[i]
		}
		newLines[1] = "line-02-edited"
		newLines[17] = "line-18-edited"

		hunks := ComputeDiffHunks(strings.Join(oldLines, "\n"), strings.Join(newLines, "\n"))
		if len(hunks) != 2 {
			t.Fatalf("expected 2 separate hunks, got %d: %+v", len(hunks), hunks)
		}
		added, removed := ChangedLineCounts(hunks)
		if added != 2 || removed != 2 {
			t.Fatalf("expected +2 -2, got +%d -%d", added, removed)
		}
	})

	t.Run("large file stays fast without quadratic DP", func(t *testing.T) {
		var oldB, newB strings.Builder
		for i := range 1000 {
			fmt.Fprintf(&oldB, "row %d\n", i)
			if i == 500 {
				fmt.Fprintf(&newB, "row %d modified\n", i)
			} else {
				fmt.Fprintf(&newB, "row %d\n", i)
			}
		}
		hunks := ComputeDiffHunks(oldB.String(), newB.String())
		if len(hunks) != 1 {
			t.Fatalf("expected 1 hunk, got %d", len(hunks))
		}
		added, removed := ChangedLineCounts(hunks)
		if added != 1 || removed != 1 {
			t.Fatalf("expected +1 -1, got +%d -%d", added, removed)
		}
	})
}
