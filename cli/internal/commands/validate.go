package commands

import (
	"fmt"
	"strings"
)

const maxIdempotencyKeyBytes = 256

// validateResourceID treats caller-provided identifiers (IDs, topics, bot refs
// inserted into URL paths) as untrusted Agent input, rejecting empty values,
// dot traversal segments, ASCII control characters (< 0x20 or 0x7f), path
// separators, query/fragment delimiters, and percent-encoding sequences.
func validateResourceID(value, fieldName string) error {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return fmt.Errorf("%s must not be empty", fieldName)
	}
	return validateOptionalResourceID(trimmed, fieldName)
}

// validateOptionalResourceID validates non-empty identifier values with the
// same untrusted-input guards as validateResourceID.
func validateOptionalResourceID(value, fieldName string) error {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return nil
	}
	if trimmed == "." || trimmed == ".." || strings.Contains(trimmed, "..") {
		return fmt.Errorf("%s must not contain path traversal segments ('..')", fieldName)
	}
	for i := range len(trimmed) {
		b := trimmed[i]
		if b < 0x20 || b == 0x7f {
			return fmt.Errorf("%s must not contain ASCII control characters", fieldName)
		}
		if b == '?' || b == '#' || b == '%' || b == '/' || b == '\\' {
			return fmt.Errorf("%s contains forbidden character %q", fieldName, string(b))
		}
	}
	return nil
}

// validateNoControlChars rejects any ASCII control character (< 0x20 or 0x7f)
// in single-line arguments (URLs, branches, hosts, filters, cursors).
func validateNoControlChars(value, fieldName string) error {
	for i := range len(value) {
		b := value[i]
		if b < 0x20 || b == 0x7f {
			return fmt.Errorf("%s must not contain ASCII control characters", fieldName)
		}
	}
	return nil
}

// validateTextInput validates multiline user/Agent prose fields, allowing
// normal tab/newline whitespace while blocking all other ASCII control bytes.
func validateTextInput(value, fieldName string) error {
	for i := range len(value) {
		b := value[i]
		if b == '\n' || b == '\r' || b == '\t' {
			continue
		}
		if b < 0x20 || b == 0x7f {
			return fmt.Errorf("%s must not contain ASCII control characters", fieldName)
		}
	}
	return nil
}

// validateRelativeSubPath checks workspace-relative paths such as --cwd or
// artifact paths against traversal, control bytes, and query/fragment smuggling.
func validateRelativeSubPath(value, fieldName string) error {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return nil
	}
	if err := validateNoControlChars(trimmed, fieldName); err != nil {
		return err
	}
	if strings.ContainsAny(trimmed, "?#%") {
		return fmt.Errorf("%s must not contain '?', '#', or '%%'", fieldName)
	}
	for _, seg := range strings.FieldsFunc(trimmed, func(r rune) bool { return r == '/' || r == '\\' }) {
		if seg == ".." {
			return fmt.Errorf("%s must not contain path traversal segments ('..')", fieldName)
		}
	}
	return nil
}

// validateIdempotencyKey validates an explicit --idempotency-key header value.
func validateIdempotencyKey(key string) error {
	trimmed := strings.TrimSpace(key)
	if trimmed == "" {
		return nil
	}
	if len(trimmed) > maxIdempotencyKeyBytes {
		return fmt.Errorf("--idempotency-key must be <= %d bytes", maxIdempotencyKeyBytes)
	}
	return validateNoControlChars(trimmed, "--idempotency-key")
}

// validateDryRunPath applies defense-in-depth validation to planned HTTP paths
// emitted by --dry-run, rejecting control characters, traversal segments,
// query/fragment delimiters, backslashes, and percent-encoding smuggling.
func validateDryRunPath(reqPath string) error {
	if strings.TrimSpace(reqPath) == "" || !strings.HasPrefix(reqPath, "/") {
		return fmt.Errorf("planned path %q must start with '/'", reqPath)
	}
	if err := validateNoControlChars(reqPath, "path"); err != nil {
		return err
	}
	if strings.ContainsAny(reqPath, "?#%\\") {
		return fmt.Errorf("planned path %q contains forbidden characters ('?', '#', '%%', or '\\\\')", reqPath)
	}
	for _, seg := range strings.Split(reqPath, "/") {
		if seg == "." || seg == ".." || strings.Contains(seg, "..") {
			return fmt.Errorf("planned path %q must not contain path traversal segments ('..')", reqPath)
		}
	}
	return nil
}
