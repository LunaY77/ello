package clictx

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

const maxIdempotencyKeyBytes = 256

// Rule represents one composable input validation check executed by Check.
type Rule func() error

// Check evaluates rules sequentially, returning the first validation failure
// wrapped as a semantic ValidationErr (exit code 2) unless the rule already
// returned a *CLIError.
func Check(rules ...Rule) error {
	for _, rule := range rules {
		if rule == nil {
			continue
		}
		if err := rule(); err != nil {
			var cliErr *CLIError
			if errors.As(err, &cliErr) {
				return err
			}
			return ValidationErr(err.Error())
		}
	}
	return nil
}

// When runs rule only when cond is true.
func When(cond bool, rule Rule) Rule {
	if !cond {
		return nil
	}
	return rule
}

// Required rejects empty or whitespace-only values.
func Required(field, val string) Rule {
	return func() error {
		if strings.TrimSpace(val) == "" {
			return fmt.Errorf("%s is required", field)
		}
		return nil
	}
}

// ResourceID validates a required path-safe identifier against traversal,
// control characters, slashes, query/fragment delimiters, and percent encoding.
func ResourceID(field, val string) Rule {
	return func() error {
		return ValidateResourceID(val, field)
	}
}

// OptionalResourceID validates an optional path-safe identifier when non-empty.
func OptionalResourceID(field, val string) Rule {
	return func() error {
		return ValidateOptionalResourceID(val, field)
	}
}

// NoControl rejects ASCII control characters (< 0x20 or 0x7f) in single-line inputs.
func NoControl(field, val string) Rule {
	return func() error {
		return ValidateNoControlChars(val, field)
	}
}

// TextInput validates multiline prose allowing \n, \r, and \t while blocking
// all other ASCII control characters.
func TextInput(field, val string) Rule {
	return func() error {
		return ValidateTextInput(val, field)
	}
}

// RelativeSubPath validates a workspace-relative path such as --cwd or --path.
func RelativeSubPath(field, val string) Rule {
	return func() error {
		return ValidateRelativeSubPath(val, field)
	}
}

// IdempotencyKey validates an optional --idempotency-key header value.
func IdempotencyKey(val string) Rule {
	return func() error {
		return ValidateIdempotencyKey(val)
	}
}

// OneOf checks that a non-empty value belongs to allowed.
func OneOf(field, val string, allowed []string) Rule {
	return func() error {
		v := strings.TrimSpace(val)
		if v == "" {
			return nil
		}
		if !slices.Contains(allowed, v) {
			return fmt.Errorf("invalid %s %q (allowed: %s)", field, val, strings.Join(allowed, "|"))
		}
		return nil
	}
}

// RequiredOneOf checks that a required value belongs to allowed.
func RequiredOneOf(field, val string, allowed []string) Rule {
	return func() error {
		v := strings.TrimSpace(val)
		if !slices.Contains(allowed, v) {
			return fmt.Errorf("invalid %s %q (allowed: %s)", field, val, strings.Join(allowed, "|"))
		}
		return nil
	}
}

// IntRange checks that val lies within [minVal, maxVal].
func IntRange(field string, val, minVal, maxVal int) Rule {
	return func() error {
		if val < minVal || val > maxVal {
			return fmt.Errorf("%s must be between %d and %d", field, minVal, maxVal)
		}
		return nil
	}
}

// FloatRange checks that val lies within [minVal, maxVal], with optional unit label.
func FloatRange(field string, val, minVal, maxVal float64, unit string) Rule {
	return func() error {
		if val < minVal || val > maxVal {
			if unit != "" {
				return fmt.Errorf("%s must be between %g and %g %s", field, minVal, maxVal, unit)
			}
			return fmt.Errorf("%s must be between %g and %g", field, minVal, maxVal)
		}
		return nil
	}
}

// FloatPositiveRange checks that val is strictly > 0 and <= maxVal.
func FloatPositiveRange(field string, val, maxVal float64, unit string) Rule {
	return func() error {
		if val <= 0 || val > maxVal {
			if unit != "" {
				return fmt.Errorf("%s must be between 1 and %g %s", field, maxVal, unit)
			}
			return fmt.Errorf("%s must be > 0 and <= %g", field, maxVal)
		}
		return nil
	}
}

// SafePath validates an optional local file path when non-empty.
func SafePath(field, val string) Rule {
	return func() error {
		if strings.TrimSpace(val) == "" {
			return nil
		}
		if err := ValidateLocalFilePath(val); err != nil {
			return fmt.Errorf("invalid %s path: %w", field, err)
		}
		return nil
	}
}

// JSONObject validates that a non-empty raw string decodes to a JSON object.
func JSONObject(field, raw string) Rule {
	return func() error {
		_, err := ParseJSONObject(raw, field)
		return err
	}
}

// MaxRunes verifies that val contains at most maxRunes UTF-8 runes.
func MaxRunes(field, val string, maxRunes int) Rule {
	return func() error {
		if got := utf8.RuneCountInString(val); got > maxRunes {
			return fmt.Errorf("%s exceeds maximum length of %d characters (got %d)", field, maxRunes, got)
		}
		return nil
	}
}

// Reject fails with msg when cond is true (useful for mutual-exclusion guards).
func Reject(cond bool, msg string) Rule {
	return func() error {
		if cond {
			return errors.New(msg)
		}
		return nil
	}
}

// ValidateResourceID treats caller-provided identifiers (IDs, topics, bot refs
// inserted into URL paths) as untrusted input, rejecting empty values, dot
// traversal segments, ASCII control characters (< 0x20 or 0x7f), path
// separators, query/fragment delimiters, and percent-encoding sequences.
func ValidateResourceID(value, fieldName string) error {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return fmt.Errorf("%s must not be empty", fieldName)
	}
	return ValidateOptionalResourceID(trimmed, fieldName)
}

// ValidateOptionalResourceID validates non-empty identifier values with the
// same untrusted-input guards as ValidateResourceID.
func ValidateOptionalResourceID(value, fieldName string) error {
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

// ValidateNoControlChars rejects any ASCII control character (< 0x20 or 0x7f)
// in single-line arguments (URLs, branches, hosts, filters, cursors).
func ValidateNoControlChars(value, fieldName string) error {
	for i := range len(value) {
		b := value[i]
		if b < 0x20 || b == 0x7f {
			return fmt.Errorf("%s must not contain ASCII control characters", fieldName)
		}
	}
	return nil
}

// ValidateTextInput validates multiline prose fields, allowing normal
// tab/newline whitespace while blocking all other ASCII control bytes.
func ValidateTextInput(value, fieldName string) error {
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

// ValidateRelativeSubPath checks workspace-relative paths such as --cwd or
// artifact paths against traversal, control bytes, and query/fragment smuggling.
func ValidateRelativeSubPath(value, fieldName string) error {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return nil
	}
	if err := ValidateNoControlChars(trimmed, fieldName); err != nil {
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

// ValidateIdempotencyKey validates an explicit --idempotency-key header value.
func ValidateIdempotencyKey(key string) error {
	trimmed := strings.TrimSpace(key)
	if trimmed == "" {
		return nil
	}
	if len(trimmed) > maxIdempotencyKeyBytes {
		return fmt.Errorf("--idempotency-key must be <= %d bytes", maxIdempotencyKeyBytes)
	}
	return ValidateNoControlChars(trimmed, "--idempotency-key")
}

// ValidateDryRunPath applies defense-in-depth validation to planned HTTP paths
// emitted by --dry-run, rejecting control characters, traversal segments,
// query/fragment delimiters, backslashes, and percent-encoding smuggling.
func ValidateDryRunPath(reqPath string) error {
	if strings.TrimSpace(reqPath) == "" || !strings.HasPrefix(reqPath, "/") {
		return fmt.Errorf("planned path %q must start with '/'", reqPath)
	}
	if err := ValidateNoControlChars(reqPath, "path"); err != nil {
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

// ValidateOptionalSeqCursor parses a non-negative integer SSE sequence cursor.
func ValidateOptionalSeqCursor(raw, flagName string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil
	}
	if err := ValidateNoControlChars(trimmed, flagName); err != nil {
		return "", err
	}
	n, err := strconv.ParseInt(trimmed, 10, 64)
	if err != nil || n < 0 {
		return "", fmt.Errorf("%s must be a non-negative integer sequence cursor", flagName)
	}
	return strconv.FormatInt(n, 10), nil
}
