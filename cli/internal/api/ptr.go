package api

import "strings"

// Ptr returns a heap-allocated pointer to v for populating optional generated DTO fields.
func Ptr[T any](v T) *T {
	return &v
}

// NonEmptyPtr returns a pointer to the trimmed string when non-empty, or nil when blank.
func NonEmptyPtr(s string) *string {
	trimmed := strings.TrimSpace(s)
	if trimmed == "" {
		return nil
	}
	return &trimmed
}

// PositiveInt32Ptr returns a pointer to n when n > 0, or nil otherwise.
func PositiveInt32Ptr(n int32) *int32 {
	if n <= 0 {
		return nil
	}
	return &n
}

// DerefStr returns *p when non-nil, or the empty string otherwise.
func DerefStr(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}
