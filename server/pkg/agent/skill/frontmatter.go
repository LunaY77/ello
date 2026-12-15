// Package skill handles YAML frontmatter parsing, os.OpenRoot-confined
// multi-directory SKILL.md discovery (hardened against symlinks and Windows
// NTFS Junctions), allowlist filtering, and on-demand skill loading.
package skill

import (
	"fmt"
	"strings"

	"gopkg.in/yaml.v3"
)

// SplitFrontmatter separates a `---`-delimited YAML frontmatter header from the
// trimmed Markdown body.
func SplitFrontmatter(raw string) (map[string]any, string, error) {
	normalized := strings.ReplaceAll(raw, "\r\n", "\n")
	if !strings.HasPrefix(normalized, "---\n") && normalized != "---" {
		return nil, "", fmt.Errorf("missing YAML frontmatter")
	}
	rest := strings.TrimPrefix(normalized, "---\n")
	endIdx := findClosingDelimiter(rest)
	if endIdx < 0 {
		return nil, "", fmt.Errorf("unterminated YAML frontmatter")
	}
	fmRaw := rest[:endIdx]
	bodyStart := endIdx + len("\n---")
	if endIdx == 0 {
		bodyStart = len("---")
	}
	body := ""
	if bodyStart < len(rest) {
		body = strings.TrimSpace(rest[bodyStart:])
	}

	var decoded any
	if err := yaml.Unmarshal([]byte(fmRaw), &decoded); err != nil {
		firstLine := strings.SplitN(err.Error(), "\n", 2)[0]
		return nil, "", fmt.Errorf("invalid YAML frontmatter: %s", firstLine)
	}
	if decoded == nil {
		return map[string]any{}, body, nil
	}
	fields, ok := decoded.(map[string]any)
	if !ok {
		return nil, "", fmt.Errorf("frontmatter must be a mapping")
	}
	return fields, body, nil
}

func findClosingDelimiter(rest string) int {
	if strings.HasPrefix(rest, "---\n") || rest == "---" {
		return 0
	}
	offset := 0
	for {
		idx := strings.Index(rest[offset:], "\n---")
		if idx < 0 {
			return -1
		}
		abs := offset + idx
		after := abs + len("\n---")
		if after == len(rest) || rest[after] == '\n' {
			return abs
		}
		offset = after
	}
}
