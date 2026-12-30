package schemadata

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestEmbeddedOpenAPIValidDeterministicAndSyncedWithDocs(t *testing.T) {
	compressed := CompressedBytes()
	if len(compressed) == 0 {
		t.Fatal("embedded openapi.json.gz is empty")
	}

	// Verify gzip header determinism (zero timestamp and OS=255).
	gr, err := gzip.NewReader(bytes.NewReader(compressed))
	if err != nil {
		t.Fatalf("open gzip reader: %v", err)
	}
	if !gr.ModTime.IsZero() {
		t.Fatalf("expected zero gzip ModTime for deterministic builds, got %v", gr.ModTime)
	}
	if gr.OS != 255 {
		t.Fatalf("expected gzip OS=255 for deterministic builds, got %d", gr.OS)
	}
	_ = gr.Close()

	raw, err := RawJSON()
	if err != nil {
		t.Fatalf("RawJSON failed: %v", err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("embedded OpenAPI JSON is invalid: %v", err)
	}
	ver, _ := doc["openapi"].(string)
	if !strings.HasPrefix(ver, "3.") {
		t.Fatalf("unexpected openapi version %q", ver)
	}
	paths, ok := doc["paths"].(map[string]any)
	if !ok || len(paths) == 0 {
		t.Fatal("embedded OpenAPI has no paths")
	}
	for p := range paths {
		if strings.Contains(p, "/internal/") {
			t.Fatalf("internal route leaked into embedded openapi.json.gz: %s", p)
		}
	}

	// Verify exact sync with repository docs/openapi.json.
	docsPath := filepath.Join("..", "..", "..", "docs", "openapi.json")
	diskRaw, err := os.ReadFile(docsPath)
	if err != nil {
		t.Fatalf("read %s: %v", docsPath, err)
	}
	var compactDisk bytes.Buffer
	if err := json.Compact(&compactDisk, diskRaw); err != nil {
		t.Fatalf("compact docs/openapi.json: %v", err)
	}
	if !bytes.Equal(raw, compactDisk.Bytes()) {
		t.Fatal("embedded cli/internal/schemadata/openapi.json.gz is out of sync with docs/openapi.json; run bash server/script/gen_idl.sh")
	}
}

func TestIndexRecursiveRefResolutionAndQueries(t *testing.T) {
	idx, err := LoadIndex()
	if err != nil {
		t.Fatalf("LoadIndex failed: %v", err)
	}

	// Overview list with pagination.
	list1, err := idx.List("", "", 10)
	if err != nil {
		t.Fatalf("List failed: %v", err)
	}
	if !list1.OK || len(list1.Items) != 10 || !list1.HasMore || list1.NextCursor != "10" {
		t.Fatalf("unexpected page 1: count=%d has_more=%v next=%q total=%d", len(list1.Items), list1.HasMore, list1.NextCursor, list1.TotalOperations)
	}

	// Exact method + path query.
	botsRes, _, err := idx.Query("GET /v1/bots", "", "", 10)
	if err != nil {
		t.Fatalf("Query GET /v1/bots failed: %v", err)
	}
	if len(botsRes.Items) != 1 || botsRes.Items[0].Method != "GET" || botsRes.Items[0].Path != "/v1/bots" {
		t.Fatalf("unexpected GET /v1/bots match: %+v", botsRes.Items)
	}
	if !strings.Contains(botsRes.Items[0].Example, "ello api GET /v1/bots") {
		t.Fatalf("expected executable example, got %q", botsRes.Items[0].Example)
	}

	// Recursive schema (TreeNodeView) resolves safely without stack overflow.
	treeRes, _, err := idx.Query("TreeNodeView", "", "", 10)
	if err != nil {
		t.Fatalf("Query TreeNodeView failed: %v", err)
	}
	if len(treeRes.Schemas) == 0 {
		t.Fatalf("expected TreeNodeView schema match, got %+v", treeRes)
	}
	encoded, err := json.Marshal(treeRes)
	if err != nil {
		t.Fatalf("marshal TreeNodeView result: %v", err)
	}
	if !strings.Contains(string(encoded), `"$cycle":true`) {
		t.Fatalf("expected $cycle marker in recursive TreeNodeView expansion: %s", string(encoded))
	}

	// FocusWorkbench route is indexed with summary and example.
	focusRes, _, err := idx.Query("POST /v1/workbench/focus", "", "", 10)
	if err != nil || len(focusRes.Items) != 1 {
		t.Fatalf("expected POST /v1/workbench/focus match, got res=%+v err=%v", focusRes, err)
	}
	if focusRes.Items[0].RequestBody == nil || focusRes.Items[0].Response == nil {
		t.Fatalf("expected request_body and response on FocusWorkbench: %+v", focusRes.Items[0])
	}

	// Unmatched query returns ErrSchemaNotFound with deterministic Top-5 suggestions.
	_, suggestions, err := idx.Query("nonexistent_route_xyz_999", "", "", 10)
	if !errors.Is(err, ErrSchemaNotFound) || len(suggestions) != 5 {
		t.Fatalf("expected ErrSchemaNotFound with 5 suggestions, got err=%v suggestions=%v", err, suggestions)
	}

	// Schema name typo (CreateBotInput) returns Top-5 edit-distance candidates including CreateBotRequest.
	_, botCandidates, err := idx.Query("CreateBotInput", "", "", 10)
	if !errors.Is(err, ErrSchemaNotFound) || len(botCandidates) != 5 {
		t.Fatalf("CreateBotInput: expected ErrSchemaNotFound with 5 candidates, got err=%v candidates=%v", err, botCandidates)
	}
	foundCreateBot := false
	for _, c := range botCandidates {
		if c == "CreateBotRequest" {
			foundCreateBot = true
			break
		}
	}
	if !foundCreateBot {
		t.Fatalf("CreateBotInput candidates = %v, want CreateBotRequest in Top-5", botCandidates)
	}

	// Route path typo (/v1/botz) returns Top-5 route candidates including /v1/bots.
	_, routeCandidates, err := idx.Query("/v1/botz", "", "", 10)
	if !errors.Is(err, ErrSchemaNotFound) || len(routeCandidates) != 5 {
		t.Fatalf("/v1/botz: expected ErrSchemaNotFound with 5 candidates, got err=%v candidates=%v", err, routeCandidates)
	}
	foundBotsRoute := false
	for _, c := range routeCandidates {
		if strings.Contains(c, "/v1/bots") {
			foundBotsRoute = true
			break
		}
	}
	if !foundBotsRoute {
		t.Fatalf("/v1/botz candidates = %v, want a /v1/bots route in Top-5", routeCandidates)
	}
}

func TestParseIndexMutualRecursionCycleGuard(t *testing.T) {
	spec := `{
		"openapi": "3.0.3",
		"paths": {
			"/v1/nodes": {
				"get": {
					"operationId": "GetNodes",
					"summary": "Get recursive graph",
					"responses": {
						"200": {
							"description": "OK",
							"content": {
								"application/json": {
									"schema": {"$ref": "#/components/schemas/NodeA"}
								}
							}
						}
					}
				}
			}
		},
		"components": {
			"schemas": {
				"NodeA": {
					"type": "object",
					"properties": {
						"b": {"$ref": "#/components/schemas/NodeB"}
					}
				},
				"NodeB": {
					"type": "object",
					"properties": {
						"a": {"$ref": "#/components/schemas/NodeA"}
					}
				}
			}
		}
	}`
	idx, err := ParseIndex([]byte(spec))
	if err != nil {
		t.Fatalf("ParseIndex: %v", err)
	}
	res, _, err := idx.Query("GET /v1/nodes", "", "", 5)
	if err != nil {
		t.Fatalf("Query: %v", err)
	}
	raw, err := json.Marshal(res)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	if !strings.Contains(string(raw), `"$cycle":true`) {
		t.Fatalf("expected mutual-recursion $cycle marker, got %s", string(raw))
	}
}
