package session

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/netguard"
)

var winReservedDeviceNames = map[string]struct{}{
	"CON": {}, "PRN": {}, "AUX": {}, "NUL": {},
	"COM1": {}, "COM2": {}, "COM3": {}, "COM4": {}, "COM5": {},
	"COM6": {}, "COM7": {}, "COM8": {}, "COM9": {},
	"LPT1": {}, "LPT2": {}, "LPT3": {}, "LPT4": {}, "LPT5": {},
	"LPT6": {}, "LPT7": {}, "LPT8": {}, "LPT9": {},
}

func resolveImageRootAndParts(rawRef string, allowedRoots []string) (string, []string, error) {
	cleaned := strings.TrimSpace(rawRef)
	if cleaned == "" || strings.ContainsRune(cleaned, '\x00') {
		return "", nil, errno.VisualInvalidRequest.WithMessage("Image path must not be empty.")
	}
	if strings.HasPrefix(strings.ToLower(cleaned), "file://") {
		decoded, err := netguard.ValidateFileURI(cleaned)
		if err != nil {
			return "", nil, errno.WorkbenchPathForbidden.WithMessage(fmt.Sprintf("Unsafe or forbidden file:// URL: %q", rawRef)).WithCause(err)
		}
		cleaned = decoded
	}
	if err := assertSafeLocalRefSyntax(cleaned, rawRef); err != nil {
		return "", nil, err
	}

	realRoots := collectExistingRealRoots(allowedRoots)
	if len(realRoots) == 0 {
		return "", nil, errno.ResourceNotFound.WithMessage(fmt.Sprintf("Visual image %q not found.", rawRef))
	}

	stripped := stripWindowsExtendedPrefix(cleaned)
	if isAbsoluteLocalPath(stripped) {
		return matchAbsolutePathUnderRoots(stripped, realRoots, rawRef)
	}
	relParts, err := splitAndValidateRelativeParts(stripped, rawRef)
	if err != nil {
		return "", nil, err
	}
	for _, rootDir := range realRoots {
		if relativeProbeExistsOrReparse(rootDir, relParts) {
			return rootDir, relParts, nil
		}
	}
	return realRoots[0], relParts, nil
}

func assertSafeLocalRefSyntax(cleaned, rawRef string) error {
	if hasWindowsExtendedPrefix(cleaned) {
		return errno.WorkbenchPathForbidden.WithMessage(fmt.Sprintf("Windows extended prefix is forbidden: %q", rawRef))
	}
	if isUNCPath(cleaned) {
		return errno.WorkbenchPathForbidden.WithMessage(fmt.Sprintf("UNC network path is forbidden: %q", rawRef))
	}
	if isWindowsDriveRelative(cleaned) || isWindowsRootRelative(cleaned) || hasNTFSADSSyntax(cleaned) {
		return errno.WorkbenchPathForbidden.WithMessage(
			fmt.Sprintf("Path uses forbidden drive-relative, root-relative, or NTFS ADS syntax: %q", rawRef),
		)
	}
	return nil
}

func matchAbsolutePathUnderRoots(stripped string, realRoots []string, rawRef string) (string, []string, error) {
	if hasParentTraversalSeg(stripped) {
		return "", nil, errno.WorkbenchPathForbidden.WithMessage("Absolute image path must not contain parent traversal segments.")
	}
	normAbs := filepath.Clean(stripped)
	if rootDir, parts, ok := findDirectRootMatch(normAbs, realRoots); ok {
		if err := validateRelativeSegmentSlice(parts); err != nil {
			return "", nil, err
		}
		return rootDir, parts, nil
	}
	if rootDir, parts, ok := findParentRealRootMatch(normAbs, realRoots); ok {
		return rootDir, parts, nil
	}
	return "", nil, errno.WorkbenchPathForbidden.WithMessage(
		fmt.Sprintf("Image path %q escapes authorized session scratch and workspace boundaries.", rawRef),
	)
}

func hasParentTraversalSeg(p string) bool {
	for _, seg := range strings.Split(strings.ReplaceAll(p, `\`, "/"), "/") {
		if seg == ".." {
			return true
		}
	}
	return false
}

func findDirectRootMatch(normAbs string, realRoots []string) (string, []string, bool) {
	for _, rootDir := range realRoots {
		if parts, ok := relativePartsUnderRoot(normAbs, rootDir); ok && len(parts) > 0 {
			return rootDir, parts, true
		}
	}
	return "", nil, false
}

func findParentRealRootMatch(normAbs string, realRoots []string) (string, []string, bool) {
	parentReal, err := filepath.EvalSymlinks(filepath.Dir(normAbs))
	if err != nil {
		return "", nil, false
	}
	for _, rootDir := range realRoots {
		if pParts, ok := relativePartsUnderRoot(parentReal, rootDir); ok {
			parts := append(pParts, filepath.Base(normAbs))
			if len(parts) > 0 && validateRelativeSegmentSlice(parts) == nil {
				return rootDir, parts, true
			}
		}
	}
	return "", nil, false
}

func relativeProbeExistsOrReparse(rootDir string, relParts []string) bool {
	cursor := rootDir
	lastIdx := len(relParts) - 1
	for idx, seg := range relParts {
		cursor = filepath.Join(cursor, seg)
		isLink, err := isSymlinkOrReparsePoint(cursor)
		if isLink {
			return true
		}
		if err != nil {
			return false
		}
		if idx == lastIdx {
			return true
		}
	}
	return false
}

func collectExistingRealRoots(allowedRoots []string) []string {
	out := make([]string, 0, len(allowedRoots))
	seen := make(map[string]struct{}, len(allowedRoots))
	for _, r := range allowedRoots {
		if strings.TrimSpace(r) == "" {
			continue
		}
		realPath, err := filepath.EvalSymlinks(r)
		if err != nil {
			continue
		}
		fi, sErr := os.Stat(realPath)
		if sErr != nil || !fi.IsDir() {
			continue
		}
		clean := filepath.Clean(stripWindowsExtendedPrefix(realPath))
		key := clean
		if runtime.GOOS == "windows" {
			key = strings.ToLower(clean)
		}
		if _, dup := seen[key]; !dup {
			seen[key] = struct{}{}
			out = append(out, clean)
		}
	}
	return out
}

func splitAndValidateRelativeParts(raw, origRef string) ([]string, error) {
	slash := strings.ReplaceAll(raw, `\`, "/")
	rawSegs := strings.Split(slash, "/")
	parts := make([]string, 0, len(rawSegs))
	for _, seg := range rawSegs {
		if seg == "" || seg == "." {
			continue
		}
		if seg == ".." {
			return nil, errno.WorkbenchPathForbidden.WithMessage(fmt.Sprintf("Relative image path %q escapes root.", origRef))
		}
		parts = append(parts, seg)
	}
	if err := validateRelativeSegmentSlice(parts); err != nil {
		return nil, err
	}
	return parts, nil
}

func validateRelativeSegmentSlice(parts []string) error {
	if len(parts) == 0 {
		return errno.VisualInvalidRequest.WithMessage("Relative path must not be empty.")
	}
	for _, seg := range parts {
		if seg == "" || seg == "." || seg == ".." || strings.ContainsAny(seg, "/\\:\x00") {
			return errno.WorkbenchPathForbidden.WithMessage(fmt.Sprintf("Unsafe path segment rejected: %q", seg))
		}
		if strings.HasSuffix(seg, ".") || strings.HasSuffix(seg, " ") {
			return errno.WorkbenchPathForbidden.WithMessage(fmt.Sprintf("Trailing dot or space rejected in %q.", seg))
		}
		if isWindowsReservedName(seg) {
			return errno.WorkbenchPathForbidden.WithMessage(fmt.Sprintf("Windows reserved device name rejected: %q", seg))
		}
	}
	return nil
}

func relativePartsUnderRoot(candidate, rootDir string) ([]string, bool) {
	candNorm := filepath.Clean(stripWindowsExtendedPrefix(candidate))
	rootNorm := filepath.Clean(stripWindowsExtendedPrefix(rootDir))
	candCmp := candNorm
	rootCmp := rootNorm
	if runtime.GOOS == "windows" {
		candCmp = strings.ToLower(candNorm)
		rootCmp = strings.ToLower(rootNorm)
	}
	if candCmp == rootCmp {
		return []string{}, true
	}
	prefix := strings.TrimRight(rootCmp, string(filepath.Separator)) + string(filepath.Separator)
	if !strings.HasPrefix(candCmp, prefix) {
		return nil, false
	}
	rel := candNorm[len(strings.TrimRight(rootNorm, string(filepath.Separator)))+1:]
	slash := strings.ReplaceAll(rel, `\`, "/")
	rawParts := strings.Split(slash, "/")
	out := make([]string, 0, len(rawParts))
	for _, p := range rawParts {
		if p == "" || p == "." {
			continue
		}
		if p == ".." {
			return nil, false
		}
		out = append(out, p)
	}
	return out, true
}

func hasWindowsExtendedPrefix(p string) bool {
	if len(p) < 4 {
		return false
	}
	norm := strings.ReplaceAll(p[:4], `\`, "/")
	return norm == "//?/" || norm == "//./" || norm == "/??/"
}

func isUNCPath(p string) bool {
	if len(p) < 2 {
		return false
	}
	norm := strings.ReplaceAll(p[:2], `\`, "/")
	return norm == "//"
}

func stripWindowsExtendedPrefix(p string) string {
	if len(p) >= 8 {
		norm4 := strings.ReplaceAll(p[:4], `\`, "/")
		if norm4 == "//?/" {
			upper := strings.ToUpper(strings.ReplaceAll(p[4:8], `\`, "/"))
			if upper == "UNC/" {
				return `\\` + p[8:]
			}
		}
	}
	if hasWindowsExtendedPrefix(p) {
		return p[4:]
	}
	return p
}

func isASCIIAlpha(b byte) bool {
	return (b >= 'A' && b <= 'Z') || (b >= 'a' && b <= 'z')
}

func isWindowsDriveRelative(p string) bool {
	return len(p) >= 2 && isASCIIAlpha(p[0]) && p[1] == ':' && (len(p) == 2 || (p[2] != '/' && p[2] != '\\'))
}

func isWindowsRootRelative(p string) bool {
	if runtime.GOOS != "windows" {
		return false
	}
	return (strings.HasPrefix(p, "/") || strings.HasPrefix(p, `\`)) && !strings.HasPrefix(p, "//") && !strings.HasPrefix(p, `\\`)
}

func hasNTFSADSSyntax(p string) bool {
	if len(p) >= 3 && isASCIIAlpha(p[0]) && p[1] == ':' && (p[2] == '/' || p[2] == '\\') {
		return strings.ContainsRune(p[2:], ':')
	}
	return strings.ContainsRune(p, ':')
}

func isAbsoluteLocalPath(p string) bool {
	if filepath.IsAbs(p) {
		return true
	}
	return len(p) >= 3 && isASCIIAlpha(p[0]) && p[1] == ':' && (p[2] == '/' || p[2] == '\\')
}

func isWindowsReservedName(seg string) bool {
	trimmed := strings.TrimRight(seg, " .")
	stem, _, _ := strings.Cut(trimmed, ".")
	stem = strings.TrimRight(stem, " ")
	_, reserved := winReservedDeviceNames[strings.ToUpper(stem)]
	return reserved
}
