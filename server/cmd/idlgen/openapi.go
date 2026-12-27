package main

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"google.golang.org/protobuf/types/descriptorpb"
	"gopkg.in/yaml.v3"
)

func generatePublicOpenAPI(repoRoot, idlDir, thirdPartyDir string, publicProtos []string) error {
	tmpDir, err := os.MkdirTemp("", "ello-openapi-*")
	if err != nil {
		return err
	}
	defer func() {
		_ = os.RemoveAll(tmpDir)
	}()

	args := []string{
		"-I", idlDir,
		"-I", thirdPartyDir,
		"--openapi_out=naming=proto,default_response=false:" + tmpDir,
	}
	for _, p := range publicProtos {
		rel, err := filepath.Rel(idlDir, p)
		if err != nil {
			return err
		}
		args = append(args, filepath.ToSlash(rel))
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "protoc", args...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("protoc --openapi_out failed: %w\n%s", err, string(out))
	}

	rawYAML, err := os.ReadFile(filepath.Join(tmpDir, "openapi.yaml"))
	if err != nil {
		return fmt.Errorf("read generated openapi.yaml: %w", err)
	}

	var doc map[string]any
	if err := yaml.Unmarshal(rawYAML, &doc); err != nil {
		return fmt.Errorf("parse generated openapi.yaml: %w", err)
	}
	publicFDS, err := loadFileDescriptorSet(idlDir, thirdPartyDir, publicProtos)
	if err != nil {
		return err
	}
	stripNonBodyFieldsFromOpenAPISchemas(doc, publicFDS)
	postProcessPublicOpenAPI(doc, publicFDS)
	if err := validatePublicOpenAPIDoc(doc); err != nil {
		return err
	}

	// Ensure deterministic OpenAPI metadata for the canonical control-plane spec.
	doc["info"] = map[string]any{
		"title":   "Ello Control-Plane API",
		"version": "1.0.0",
	}

	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(doc); err != nil {
		return err
	}

	outPath := filepath.Join(repoRoot, "docs", "openapi.json")
	if err := os.MkdirAll(filepath.Dir(outPath), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(outPath, buf.Bytes(), 0o644); err != nil {
		return err
	}
	return writeCompressedCLIOpenAPI(repoRoot, buf.Bytes())
}

// writeCompressedCLIOpenAPI compacts rawJSON and writes a deterministic gzip
// archive to cli/internal/schemadata/openapi.json.gz with zeroed header
// timestamps and OS=255 so repeated idlgen runs produce zero diff across OSes.
func writeCompressedCLIOpenAPI(repoRoot string, rawJSON []byte) error {
	var compact bytes.Buffer
	if err := json.Compact(&compact, rawJSON); err != nil {
		return fmt.Errorf("compact openapi json for cli embed: %w", err)
	}
	var gzBuf bytes.Buffer
	gzw, err := gzip.NewWriterLevel(&gzBuf, gzip.BestCompression)
	if err != nil {
		return fmt.Errorf("create gzip writer for cli openapi: %w", err)
	}
	gzw.Header = gzip.Header{
		ModTime: time.Time{},
		OS:      255,
	}
	if _, err := gzw.Write(compact.Bytes()); err != nil {
		_ = gzw.Close()
		return fmt.Errorf("compress cli openapi json: %w", err)
	}
	if err := gzw.Close(); err != nil {
		return fmt.Errorf("close gzip writer for cli openapi: %w", err)
	}
	gzPath := filepath.Join(repoRoot, "cli", "internal", "schemadata", "openapi.json.gz")
	if err := os.MkdirAll(filepath.Dir(gzPath), 0o755); err != nil {
		return err
	}
	return os.WriteFile(gzPath, gzBuf.Bytes(), 0o644)
}

func validatePublicOpenAPIDoc(doc map[string]any) error {
	paths, ok := doc["paths"].(map[string]any)
	if !ok || len(paths) == 0 {
		return errors.New("generated docs/openapi.json contains no paths")
	}
	httpMethods := map[string]bool{
		"get": true, "post": true, "put": true, "patch": true, "delete": true,
	}
	for p, rawOps := range paths {
		if strings.Contains(p, "/internal/") {
			return fmt.Errorf("internal route leaked into docs/openapi.json: %s", p)
		}
		ops, ok := rawOps.(map[string]any)
		if !ok {
			continue
		}
		for m, rawOp := range ops {
			if !httpMethods[strings.ToLower(m)] {
				continue
			}
			op, ok := rawOp.(map[string]any)
			if !ok {
				continue
			}
			summary, _ := op["summary"].(string)
			if strings.TrimSpace(summary) == "" {
				return fmt.Errorf("generated OpenAPI operation %s %s is missing a summary comment in idl/public/*.proto", strings.ToUpper(m), p)
			}
		}
	}
	return nil
}

func collectNonBodyFieldsByMessage(fds *descriptorpb.FileDescriptorSet) map[string]map[string]struct{} {
	result := make(map[string]map[string]struct{})
	for _, f := range fds.GetFile() {
		if !strings.HasPrefix(f.GetPackage(), "ello.") || isOptionOnlyProto(f) {
			continue
		}
		for _, m := range f.GetMessageType() {
			for _, fld := range m.GetField() {
				if !isNonBodyField(fld.GetOptions()) {
					continue
				}
				if result[m.GetName()] == nil {
					result[m.GetName()] = make(map[string]struct{})
				}
				result[m.GetName()][fld.GetName()] = struct{}{}
			}
		}
	}
	return result
}

func stripNonBodyFieldsFromOpenAPISchemas(doc map[string]any, fds *descriptorpb.FileDescriptorSet) {
	components, ok := doc["components"].(map[string]any)
	if !ok {
		return
	}
	schemas, ok := components["schemas"].(map[string]any)
	if !ok {
		return
	}
	for msgName, nonBody := range collectNonBodyFieldsByMessage(fds) {
		schema, ok := schemas[msgName].(map[string]any)
		if !ok {
			continue
		}
		stripFieldsFromSchema(schema, nonBody)
	}
}

func stripFieldsFromSchema(schema map[string]any, nonBody map[string]struct{}) {
	if props, ok := schema["properties"].(map[string]any); ok {
		for fieldName := range nonBody {
			delete(props, fieldName)
		}
	}
	reqList, ok := schema["required"].([]any)
	if !ok {
		return
	}
	filtered := make([]any, 0, len(reqList))
	for _, item := range reqList {
		if name, isStr := item.(string); isStr {
			if _, drop := nonBody[name]; drop {
				continue
			}
		}
		filtered = append(filtered, item)
	}
	if len(filtered) == 0 {
		delete(schema, "required")
	} else {
		schema["required"] = filtered
	}
}
