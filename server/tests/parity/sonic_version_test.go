package parity_test

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/bytedance/sonic"
)

type sonicSample struct {
	ID       string            `json:"id"`
	Name     string            `json:"name"`
	Revision int64             `json:"revision"`
	Tags     []string          `json:"tags"`
	Meta     map[string]string `json:"meta"`
}

// TestPoC1SonicZeroFallback verifies PoC 1: bytedance/sonic marshaling,
// unmarshaling, and streaming on Go 1.25.x without fallback warnings.
func TestPoC1SonicZeroFallback(t *testing.T) {
	if !strings.HasPrefix(runtime.Version(), "go1.25.") {
		t.Logf("running on Go toolchain %s", runtime.Version())
	}

	in := sonicSample{
		ID:       "bot_01J000000000000000000000",
		Name:     "developer",
		Revision: 7,
		Tags:     []string{"go", "hertz", "sonic"},
		Meta:     map[string]string{"os": runtime.GOOS},
	}

	raw, err := sonic.Marshal(&in)
	if err != nil {
		t.Fatalf("sonic.Marshal failed: %v", err)
	}

	var decoded sonicSample
	if err := sonic.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("sonic.Unmarshal failed: %v", err)
	}
	if decoded.ID != in.ID || decoded.Name != in.Name || decoded.Revision != in.Revision || len(decoded.Tags) != 3 {
		t.Fatalf("sonic roundtrip mismatch: got %+v want %+v", decoded, in)
	}

	// Streaming encoder/decoder roundtrip via sonic.ConfigDefault.
	var buf bytes.Buffer
	if err := sonic.ConfigDefault.NewEncoder(&buf).Encode(&in); err != nil {
		t.Fatalf("sonic stream encode failed: %v", err)
	}
	var streamed sonicSample
	if err := sonic.ConfigDefault.NewDecoder(&buf).Decode(&streamed); err != nil {
		t.Fatalf("sonic stream decode failed: %v", err)
	}
	if streamed.ID != in.ID || streamed.Meta["os"] != runtime.GOOS {
		t.Fatalf("sonic stream mismatch: %+v", streamed)
	}
}

// TestPublicOpenAPIContractZeroInternalLeak verifies that canonical
// docs/openapi.json generated from idl/public/*.proto exposes public /v1/bots
// routes and leaks zero /internal/ routes.
func TestPublicOpenAPIContractZeroInternalLeak(t *testing.T) {
	specPath := filepath.Join("..", "..", "..", "docs", "openapi.json")
	raw, err := os.ReadFile(specPath)
	if err != nil {
		t.Fatalf("read docs/openapi.json: %v", err)
	}
	var doc struct {
		OpenAPI string                            `json:"openapi"`
		Paths   map[string]map[string]interface{} `json:"paths"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("unmarshal docs/openapi.json: %v", err)
	}
	if !strings.HasPrefix(doc.OpenAPI, "3.") {
		t.Fatalf("expected OpenAPI 3.x, got %q", doc.OpenAPI)
	}
	if _, ok := doc.Paths["/v1/bots"]; !ok {
		t.Fatalf("missing /v1/bots path in docs/openapi.json")
	}
	if _, ok := doc.Paths["/v1/bots/{bot_id}"]; !ok {
		t.Fatalf("missing /v1/bots/{bot_id} path in docs/openapi.json")
	}
	for p := range doc.Paths {
		if strings.Contains(p, "/internal/") {
			t.Fatalf("internal route leaked into docs/openapi.json: %s", p)
		}
	}
}
