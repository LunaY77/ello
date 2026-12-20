package core

import (
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestParseRawImagePartStrictMagicBytes(t *testing.T) {
	scratch := t.TempDir()

	validPNG := []byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A, 0x00, 0x00, 0x00, 0x0D}
	validJPEG := []byte{0xFF, 0xD8, 0xFF, 0xE0, 0x00, 0x10}
	validGIF := []byte("GIF89a\x01\x00\x01\x00")
	validWebP := []byte("RIFF\x10\x00\x00\x00WEBPVP8 ")

	cases := []struct {
		name     string
		part     map[string]any
		wantOK   bool
		wantMIME string
	}{
		{
			name: "valid PNG data URL",
			part: map[string]any{
				"type":      "input_image",
				"image_url": "data:image/png;base64," + base64.StdEncoding.EncodeToString(validPNG),
			},
			wantOK:   true,
			wantMIME: "image/png",
		},
		{
			name: "valid JPEG raw base64",
			part: map[string]any{
				"type":       "image",
				"media_type": "image/jpeg",
				"data":       base64.StdEncoding.EncodeToString(validJPEG),
			},
			wantOK:   true,
			wantMIME: "image/jpeg",
		},
		{
			name: "valid GIF89a data URL",
			part: map[string]any{
				"type":      "input_image",
				"image_url": "data:image/gif;base64," + base64.StdEncoding.EncodeToString(validGIF),
			},
			wantOK:   true,
			wantMIME: "image/gif",
		},
		{
			name: "valid WebP data URL",
			part: map[string]any{
				"type":      "input_image",
				"image_url": "data:image/webp;base64," + base64.StdEncoding.EncodeToString(validWebP),
			},
			wantOK:   true,
			wantMIME: "image/webp",
		},
		{
			name: "forged HTML declared as PNG data URL rejected",
			part: map[string]any{
				"type":      "input_image",
				"image_url": "data:image/png;base64," + base64.StdEncoding.EncodeToString([]byte("<!DOCTYPE html><html><script>alert(1)</script></html>")),
			},
			wantOK: false,
		},
		{
			name: "forged plain text declared as JPEG raw data rejected",
			part: map[string]any{
				"type":       "input_image",
				"media_type": "image/jpeg",
				"data":       base64.StdEncoding.EncodeToString([]byte("plain text not an image")),
			},
			wantOK: false,
		},
		{
			name: "forged SVG declared as PNG rejected",
			part: map[string]any{
				"type":      "input_image",
				"image_url": "data:image/png;base64," + base64.StdEncoding.EncodeToString([]byte(`<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`)),
			},
			wantOK: false,
		},
		{
			name: "arbitrary octet stream declared as WebP rejected",
			part: map[string]any{
				"type":      "input_image",
				"image_url": "data:image/webp;base64," + base64.StdEncoding.EncodeToString([]byte{0x00, 0x01, 0x02, 0x03, 0x04, 0x05, 0x06, 0x07, 0x08, 0x09, 0x0A, 0x0B}),
			},
			wantOK: false,
		},
		{
			name: "truncated PNG magic header rejected",
			part: map[string]any{
				"type":      "input_image",
				"image_url": "data:image/png;base64," + base64.StdEncoding.EncodeToString([]byte{0x89, 0x50, 0x4E, 0x47}),
			},
			wantOK: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			caseScratch := filepath.Join(scratch, tc.name)
			raw, err := json.Marshal(tc.part)
			if err != nil {
				t.Fatalf("marshal part: %v", err)
			}
			got, ok := ParseRawImagePart(raw, caseScratch)
			if ok != tc.wantOK {
				t.Fatalf("ParseRawImagePart() ok = %v, want %v (got=%+v)", ok, tc.wantOK, got)
			}
			if !tc.wantOK {
				if _, statErr := os.Stat(filepath.Join(caseScratch, "images")); !os.IsNotExist(statErr) {
					t.Fatalf("rejected forged image must not materialize files under %s/images", caseScratch)
				}
				return
			}
			if got.MediaType != tc.wantMIME {
				t.Fatalf("MediaType = %q, want %q", got.MediaType, tc.wantMIME)
			}
			if got.LocalPath == "" {
				t.Fatalf("expected materialized LocalPath for valid %s", tc.wantMIME)
			}
		})
	}
}
