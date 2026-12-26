// Package schemadata embeds the deterministic gzip-compressed public OpenAPI
// specification generated from idl/public/*.proto and provides offline schema
// indexing and cycle-safe $ref resolution for `ello schema`.
package schemadata

import (
	"bytes"
	"compress/gzip"
	_ "embed"
	"fmt"
	"io"
	"sync"
)

//go:embed openapi.json.gz
var compressedOpenAPI []byte

var (
	rawJSONOnce sync.Once
	rawJSONData []byte
	rawJSONErr  error
)

// CompressedBytes returns a defensive copy of the embedded gzip-compressed
// OpenAPI specification bytes.
func CompressedBytes() []byte {
	out := make([]byte, len(compressedOpenAPI))
	copy(out, compressedOpenAPI)
	return out
}

// RawJSON decompresses and returns the canonical public OpenAPI JSON document
// completely offline without contacting ello-server.
func RawJSON() ([]byte, error) {
	rawJSONOnce.Do(func() {
		gr, err := gzip.NewReader(bytes.NewReader(compressedOpenAPI))
		if err != nil {
			rawJSONErr = fmt.Errorf("open embedded openapi gzip reader: %w", err)
			return
		}
		defer func() {
			_ = gr.Close()
		}()
		data, err := io.ReadAll(gr)
		if err != nil {
			rawJSONErr = fmt.Errorf("decompress embedded openapi spec: %w", err)
			return
		}
		rawJSONData = data
	})
	if rawJSONErr != nil {
		return nil, rawJSONErr
	}
	out := make([]byte, len(rawJSONData))
	copy(out, rawJSONData)
	return out, nil
}
