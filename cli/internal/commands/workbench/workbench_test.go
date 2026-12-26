package workbench

import (
	"encoding/json"
	"testing"
	"time"
)

func TestParsePathAndLineWindowsDriveSafety(t *testing.T) {
	p, ln, err := parsePathAndLine(`C:\repo\main.go:42`, 0, false)
	if err != nil || p != `C:\repo\main.go` || ln != 42 {
		t.Fatalf("parsePathAndLine Windows :42 = (%q, %d, %v)", p, ln, err)
	}
	p, ln, err = parsePathAndLine(`C:\repo\main.go`, 0, false)
	if err != nil || p != `C:\repo\main.go` || ln != 0 {
		t.Fatalf("parsePathAndLine Windows no line = (%q, %d, %v)", p, ln, err)
	}
	if _, _, err := parsePathAndLine("foo.go:10", 20, true); err == nil {
		t.Fatal("expected error for conflicting :10 and --line 20")
	}
}

func TestBrowserBatchTimeoutEstimation(t *testing.T) {
	if browserApprovalWaitTimeout < 5*time.Minute {
		t.Fatalf("browserApprovalWaitTimeout = %s, want >= 5m", browserApprovalWaitTimeout)
	}
	if got := estimateBatchExecutionTimeout(json.RawMessage(`[{"action":"fill","timeout_ms":20000},{"action":"click"}]`)); got != 35*time.Second {
		t.Fatalf("estimateBatchExecutionTimeout = %s, want 35s", got)
	}
	if got := estimateBatchExecutionTimeout(json.RawMessage(`[{"action":"wait","timeout_ms":900000}]`)); got != browserBatchMaxActionWait {
		t.Fatalf("estimateBatchExecutionTimeout clamp = %s, want %s", got, browserBatchMaxActionWait)
	}
}
