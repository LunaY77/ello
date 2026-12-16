package output

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func TestPrinterWriteErrorJSON(t *testing.T) {
	var out, errBuf bytes.Buffer
	p := NewPrinter(&out, &errBuf, true, false)

	if err := p.WriteError("INVALID_BASE_URL", "bad url", "Use http://127.0.0.1:18421"); err != nil {
		t.Fatalf("WriteError failed: %v", err)
	}

	var got ErrorEnvelope
	if err := json.Unmarshal(errBuf.Bytes(), &got); err != nil {
		t.Fatalf("unmarshal error envelope: %v", err)
	}
	if got.OK {
		t.Fatal("expected ok=false")
	}
	if got.ErrorCode != "INVALID_BASE_URL" || got.Message != "bad url" || got.UsageHint != "Use http://127.0.0.1:18421" {
		t.Fatalf("unexpected envelope: %+v", got)
	}
}

func TestPrinterWriteTableNonTTY(t *testing.T) {
	var out, errBuf bytes.Buffer
	p := NewPrinter(&out, &errBuf, false, false)

	err := p.WriteTable(
		[]string{"ID", "NAME"},
		[][]string{{"bot_01", "developer"}},
	)
	if err != nil {
		t.Fatalf("WriteTable failed: %v", err)
	}
	text := out.String()
	if !strings.Contains(text, "bot_01") || !strings.Contains(text, "developer") {
		t.Fatalf("unexpected table output: %q", text)
	}
	if strings.Contains(text, "---") {
		t.Fatalf("non-TTY table should omit separator decoration: %q", text)
	}
}

func TestPrinterWriteKVAndTextErrorAndTTYDetection(t *testing.T) {
	var out, errBuf bytes.Buffer
	if DetectTTY(&out) {
		t.Fatal("expected bytes.Buffer not to be detected as TTY")
	}

	p := NewPrinter(&out, &errBuf, false, false)
	if err := p.WriteKV([][2]string{{"ID", "witem_1"}, {"STATUS", "done"}}); err != nil {
		t.Fatalf("WriteKV: %v", err)
	}
	if !strings.Contains(out.String(), "witem_1") || !strings.Contains(out.String(), "done") {
		t.Fatalf("unexpected WriteKV output: %q", out.String())
	}

	if err := p.WriteErrorWithDetails("STALE_DISPATCH", "stale", "ello swarm complete --help", map[string]any{"attempt": 2}); err != nil {
		t.Fatalf("WriteErrorWithDetails: %v", err)
	}
	if !strings.Contains(errBuf.String(), "STALE_DISPATCH") || !strings.Contains(errBuf.String(), "hint:") {
		t.Fatalf("unexpected text error output: %q", errBuf.String())
	}
}
