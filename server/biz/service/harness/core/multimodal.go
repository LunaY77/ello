package core

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/LunaY77/ello/server/biz/service/session/scheduler"
	"github.com/LunaY77/ello/server/pkg/safefs"
)

const (
	// MaxInputImageBytes caps a single decoded multimodal image attachment at 16 MiB.
	MaxInputImageBytes = 16 * 1024 * 1024
	// MaxInputImagesPerRun bounds the number of multimodal images forwarded per turn.
	MaxInputImagesPerRun = 20
)

// ResolvedImageInput holds a validated, decoded multimodal image attachment
// extracted from a RunInputItem or persisted Records v4 part, along with an
// optional sandbox-confined local file path materialized for external CLIs.
type ResolvedImageInput struct {
	MediaType string
	Base64    string
	Data      []byte
	DataURL   string
	Filename  string
	LocalPath string
}

type rawInputPartEnvelope struct {
	Type      string `json:"type"`
	ImageURL  string `json:"image_url"`
	URL       string `json:"url"`
	Data      string `json:"data"`
	MediaType string `json:"media_type"`
	MimeType  string `json:"mime_type"`
	Filename  string `json:"filename"`
}

// ExtractRunInputImages scans structured RunInputItem.Parts across inputs,
// decodes and validates `input_image` (or `image`) attachments via magic-byte
// MIME sniffing, and when scratchDir is non-empty materializes each image into
// `<scratchDir>/images/` inside an os.OpenRoot sandbox so external CLIs can
// inspect the file without polluting the workspace worktree.
func ExtractRunInputImages(inputs []scheduler.RunInputItem, scratchDir string) []ResolvedImageInput {
	var out []ResolvedImageInput
	for _, item := range inputs {
		for _, rawPart := range item.Parts {
			if len(out) >= MaxInputImagesPerRun {
				return out
			}
			img, ok := ParseRawImagePart(rawPart, scratchDir)
			if !ok {
				continue
			}
			out = append(out, img)
		}
	}
	return out
}

// ParseRawImagePart decodes a single JSON content part if it represents an
// `input_image` or `image` block. Non-image or malformed parts return (_, false).
func ParseRawImagePart(rawPart json.RawMessage, scratchDir string) (ResolvedImageInput, bool) {
	trimmed := bytes.TrimSpace(rawPart)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return ResolvedImageInput{}, false
	}
	var env rawInputPartEnvelope
	if err := json.Unmarshal(trimmed, &env); err != nil {
		return ResolvedImageInput{}, false
	}
	partType := strings.ToLower(strings.TrimSpace(env.Type))
	if partType != "input_image" && partType != "image" {
		return ResolvedImageInput{}, false
	}

	declaredMime := FirstNonEmpty(strings.TrimSpace(env.MediaType), strings.TrimSpace(env.MimeType))
	src := FirstNonEmpty(strings.TrimSpace(env.ImageURL), strings.TrimSpace(env.URL))

	var (
		rawBytes []byte
		mimeType string
		ok       bool
	)
	switch {
	case strings.HasPrefix(strings.ToLower(src), "data:"):
		rawBytes, mimeType, ok = decodeImageDataURL(src)
	case strings.TrimSpace(env.Data) != "":
		rawBytes, ok = decodeBase64ImageBytes(env.Data)
		mimeType = declaredMime
	default:
		return ResolvedImageInput{}, false
	}
	if !ok || len(rawBytes) == 0 || len(rawBytes) > MaxInputImageBytes {
		return ResolvedImageInput{}, false
	}

	normalizedMime, supported := sniffSupportedImageMIME(rawBytes, mimeType)
	if !supported {
		return ResolvedImageInput{}, false
	}
	canonicalB64 := base64.StdEncoding.EncodeToString(rawBytes)
	res := ResolvedImageInput{
		MediaType: normalizedMime,
		Base64:    canonicalB64,
		Data:      rawBytes,
		DataURL:   "data:" + normalizedMime + ";base64," + canonicalB64,
		Filename:  strings.TrimSpace(env.Filename),
	}
	if dir := strings.TrimSpace(scratchDir); dir != "" {
		if localPath, err := materializeScratchImage(dir, rawBytes, normalizedMime); err == nil {
			res.LocalPath = localPath
		}
	}
	return res, true
}

// FormatAttachedImagesBlock formats a concise `<attached_images>` reference block
// listing sandbox-materialized local file paths for external CLI engines.
func FormatAttachedImagesBlock(images []ResolvedImageInput) string {
	paths := make([]string, 0, len(images))
	for _, img := range images {
		if p := strings.TrimSpace(img.LocalPath); p != "" {
			paths = append(paths, p)
		}
	}
	if len(paths) == 0 {
		return ""
	}
	var sb strings.Builder
	sb.WriteString("<attached_images>\n")
	for _, p := range paths {
		sb.WriteString("- ")
		sb.WriteString(p)
		sb.WriteByte('\n')
	}
	sb.WriteString("</attached_images>")
	return sb.String()
}

func decodeImageDataURL(rawURL string) ([]byte, string, bool) {
	rest := rawURL[len("data:"):]
	meta, payload, found := strings.Cut(rest, ",")
	if !found || strings.TrimSpace(payload) == "" {
		return nil, "", false
	}
	metaParts := strings.Split(meta, ";")
	isBase64 := false
	mimeType := ""
	for i, part := range metaParts {
		tok := strings.ToLower(strings.TrimSpace(part))
		if i == 0 && strings.Contains(tok, "/") {
			mimeType = tok
			continue
		}
		if tok == "base64" {
			isBase64 = true
		}
	}
	if !isBase64 {
		return nil, "", false
	}
	decoded, ok := decodeBase64ImageBytes(payload)
	if !ok {
		return nil, "", false
	}
	return decoded, mimeType, true
}

func decodeBase64ImageBytes(encoded string) ([]byte, bool) {
	cleaned := strings.Map(func(r rune) rune {
		switch r {
		case ' ', '\t', '\r', '\n':
			return -1
		default:
			return r
		}
	}, encoded)
	if cleaned == "" {
		return nil, false
	}
	// Reject oversized base64 strings before allocating the decoded buffer.
	if int64(len(cleaned))*3/4 > MaxInputImageBytes+16 {
		return nil, false
	}
	if data, err := base64.StdEncoding.DecodeString(cleaned); err == nil {
		return data, true
	}
	if data, err := base64.RawStdEncoding.DecodeString(cleaned); err == nil {
		return data, true
	}
	return nil, false
}

func sniffSupportedImageMIME(data []byte, declared string) (string, bool) {
	sniffed := strings.ToLower(strings.TrimSpace(http.DetectContentType(data)))
	if media, _, found := strings.Cut(sniffed, ";"); found {
		sniffed = strings.TrimSpace(media)
	}
	switch sniffed {
	case "image/png", "image/jpeg", "image/webp", "image/gif":
		return sniffed, true
	}
	if len(data) >= 12 && string(data[:4]) == "RIFF" && string(data[8:12]) == "WEBP" {
		return "image/webp", true
	}
	switch strings.ToLower(strings.TrimSpace(declared)) {
	case "image/png", "image/jpeg", "image/webp", "image/gif":
		return strings.ToLower(strings.TrimSpace(declared)), true
	case "image/jpg":
		return "image/jpeg", true
	default:
		return "", false
	}
}

func imageExtensionForMIME(mimeType string) string {
	switch mimeType {
	case "image/png":
		return ".png"
	case "image/jpeg":
		return ".jpg"
	case "image/webp":
		return ".webp"
	case "image/gif":
		return ".gif"
	default:
		return ".bin"
	}
}

func materializeScratchImage(scratchDir string, rawBytes []byte, mimeType string) (string, error) {
	cleanedRoot := filepath.Clean(safefs.StripExtendedPrefix(scratchDir))
	if !filepath.IsAbs(cleanedRoot) {
		return "", fmt.Errorf("scratch directory must be absolute")
	}
	if err := os.MkdirAll(cleanedRoot, 0o700); err != nil {
		return "", err
	}
	sb, err := safefs.Open(cleanedRoot)
	if err != nil {
		return "", err
	}
	defer func() { _ = sb.Close() }()

	sum := sha256.Sum256(rawBytes)
	relPath := "images/img_" + hex.EncodeToString(sum[:8]) + imageExtensionForMIME(mimeType)
	if _, err := sb.WriteFile(relPath, rawBytes, 0o600); err != nil {
		return "", err
	}
	_, absPath, err := sb.Resolve(relPath, true)
	if err != nil {
		return filepath.Join(cleanedRoot, filepath.FromSlash(relPath)), nil
	}
	return absPath, nil
}
