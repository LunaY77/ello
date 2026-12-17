package safefs

import (
	"errors"
	"fmt"
	"runtime"
	"strings"
)

// ErrUnsafePath indicates a path violated sandbox confinement or syntax rules.
var ErrUnsafePath = errors.New("unsafe or disallowed path")

var windowsReservedNames = map[string]struct{}{
	"CON": {}, "PRN": {}, "AUX": {}, "NUL": {},
	"COM1": {}, "COM2": {}, "COM3": {}, "COM4": {}, "COM5": {},
	"COM6": {}, "COM7": {}, "COM8": {}, "COM9": {},
	"LPT1": {}, "LPT2": {}, "LPT3": {}, "LPT4": {}, "LPT5": {},
	"LPT6": {}, "LPT7": {}, "LPT8": {}, "LPT9": {},
}

// IsASCIIAlpha reports whether b is an ASCII letter ('A'-'Z' or 'a'-'z').
func IsASCIIAlpha(b byte) bool {
	return (b >= 'A' && b <= 'Z') || (b >= 'a' && b <= 'z')
}

// HasExtendedOrNTPrefix reports whether raw starts with a Windows extended or
// NT object device prefix (\\?\, \\.\, \??\, or any forward/mixed-slash
// variant such as //?/, //./, /??/, \??/, or /??\).
func HasExtendedOrNTPrefix(raw string) bool {
	if len(raw) < 4 {
		return false
	}
	p := strings.ReplaceAll(raw[:4], "/", `\`)
	return p == `\\?\` || p == `\\.\` || p == `\??\`
}

// StripExtendedPrefix removes Windows extended and NT object prefixes
// (\\?\UNC\, \??\UNC\, \\?\, \\.\, \??\, and forward/mixed-slash equivalents)
// for canonical path normalization.
func StripExtendedPrefix(raw string) string {
	if len(raw) >= 8 {
		p := strings.ReplaceAll(raw[:4], "/", `\`)
		if p == `\\?\` || p == `\??\` {
			upper := strings.ToUpper(raw[4:8])
			if upper == `UNC\` || upper == `UNC/` {
				return `\\` + raw[8:]
			}
		}
	}
	if HasExtendedOrNTPrefix(raw) {
		return raw[4:]
	}
	return raw
}

// IsUNCPath reports whether raw starts with \\ or // (including mixed-slash
// variants such as /\ or \/ used to smuggle Windows SMB/UNC paths).
func IsUNCPath(raw string) bool {
	if len(raw) < 2 {
		return false
	}
	return (raw[0] == '\\' || raw[0] == '/') && (raw[1] == '\\' || raw[1] == '/')
}

// IsWindowsDriveRelative reports paths like "C:foo" or "C:" without a slash
// immediately following the drive colon.
func IsWindowsDriveRelative(raw string) bool {
	stripped := StripExtendedPrefix(raw)
	return len(stripped) >= 2 && IsASCIIAlpha(stripped[0]) && stripped[1] == ':' &&
		(len(stripped) == 2 || (stripped[2] != '\\' && stripped[2] != '/'))
}

// HasNTFSADS reports whether raw contains an NTFS Alternate Data Stream colon
// outside a leading Windows drive letter designator ("C:\..." or "C:/...").
func HasNTFSADS(raw string) bool {
	stripped := StripExtendedPrefix(raw)
	if len(stripped) >= 3 && IsASCIIAlpha(stripped[0]) && stripped[1] == ':' && (stripped[2] == '\\' || stripped[2] == '/') {
		return strings.ContainsRune(stripped[2:], ':')
	}
	return strings.ContainsRune(stripped, ':')
}

// HasTrailingDotOrSpace reports whether a single path segment ends with a dot
// or space (excluding "." and ".."), which Windows silently strips during open.
func HasTrailingDotOrSpace(seg string) bool {
	if seg == "" || seg == "." || seg == ".." {
		return false
	}
	return strings.HasSuffix(seg, ".") || strings.HasSuffix(seg, " ")
}

// IsWindowsReservedDeviceName reports whether seg resolves to a Windows
// reserved DOS device name (CON, PRN, AUX, NUL, COM1-COM9, LPT1-LPT9),
// including extension and space-padded variants such as "CON .txt" or "NUL.".
func IsWindowsReservedDeviceName(seg string) bool {
	if seg == "" || seg == "." || seg == ".." {
		return false
	}
	base, _, _ := strings.Cut(seg, ":")
	if dot := strings.IndexByte(base, '.'); dot >= 0 {
		base = base[:dot]
	}
	base = strings.TrimRight(base, " ")
	_, reserved := windowsReservedNames[strings.ToUpper(base)]
	return reserved
}

// RejectForbiddenRawSyntax rejects empty strings, NUL bytes, Windows extended
// or NT object prefixes (\\?\, \\.\, \??\), UNC paths, drive-relative paths
// (C:foo), and NTFS Alternate Data Streams (foo:stream / ::$DATA).
func RejectForbiddenRawSyntax(raw string) error {
	if strings.TrimSpace(raw) == "" {
		return fmt.Errorf("%w: empty path", ErrUnsafePath)
	}
	if strings.ContainsRune(raw, '\x00') {
		return fmt.Errorf("%w: NUL byte in path", ErrUnsafePath)
	}
	if HasExtendedOrNTPrefix(raw) {
		return fmt.Errorf("%w: Windows extended or NT device prefix is forbidden", ErrUnsafePath)
	}
	if IsUNCPath(raw) {
		return fmt.Errorf("%w: UNC network path is forbidden", ErrUnsafePath)
	}
	if IsWindowsDriveRelative(raw) {
		return fmt.Errorf("%w: Windows drive-relative path is forbidden", ErrUnsafePath)
	}
	if HasNTFSADS(raw) {
		return fmt.Errorf("%w: NTFS alternate data stream syntax is forbidden", ErrUnsafePath)
	}
	return nil
}

// HasUnsafeSegment reports whether any slash-delimited segment contains "..",
// trailing dot/space, or a Windows reserved device name (including "CON .txt").
func HasUnsafeSegment(relSlash string) bool {
	for _, seg := range strings.Split(relSlash, "/") {
		if seg == "" || seg == "." {
			continue
		}
		if seg == ".." {
			return true
		}
		if HasTrailingDotOrSpace(seg) || IsWindowsReservedDeviceName(seg) {
			return true
		}
	}
	return false
}

func isWindowsRootRelative(raw string) bool {
	if runtime.GOOS != "windows" {
		return false
	}
	return strings.HasPrefix(raw, `\`) || strings.HasPrefix(raw, `/`)
}

func validateRawSegments(raw string) error {
	normalized := strings.ReplaceAll(raw, `\`, "/")
	rest := normalized
	if len(rest) >= 3 && IsASCIIAlpha(rest[0]) && rest[1] == ':' && rest[2] == '/' {
		rest = rest[3:]
	}
	for _, seg := range strings.Split(rest, "/") {
		if seg == "" || seg == "." {
			continue
		}
		if HasUnsafeSegment(seg) {
			return fmt.Errorf("%w: forbidden path segment %q", ErrUnsafePath, seg)
		}
	}
	return nil
}
