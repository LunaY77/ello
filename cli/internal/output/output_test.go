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
