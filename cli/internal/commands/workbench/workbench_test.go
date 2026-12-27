package workbench

import (
	"testing"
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

func TestValidateOpenURLTargetSafety(t *testing.T) {
	for _, valid := range []string{
		"http://127.0.0.1:5173",
		"https://example.com/report",
		"file:///tmp/report.html",
		"artifacts/preview.htm",
	} {
		if err := validateOpenURLTarget(valid); err != nil {
			t.Fatalf("expected validateOpenURLTarget(%q) to pass, got %v", valid, err)
		}
	}
	for _, invalid := range []string{
		"",
		"javascript:alert(1)",
		"data:text/html,<h1>x</h1>",
		"file:///tmp/../secret.html",
		"file:///tmp/api.token",
		"notes.txt",
	} {
		if err := validateOpenURLTarget(invalid); err == nil {
			t.Fatalf("expected validateOpenURLTarget(%q) to fail", invalid)
		}
	}
}
