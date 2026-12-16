package workspace

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/LunaY77/ello/server/pkg/errno"
)

var (
	symlinkModeRe = regexp.MustCompile(
		`^(?:old|new|deleted file|new file)\s+mode\s+120000\b` +
			`|^mode\s+120000\b` +
			`|^index\s+[0-9a-fA-F]+\.\.[0-9a-fA-F]+\s+120000\b`,
	)
	diffGitHeaderRe = regexp.MustCompile(`^diff --git a/(.+) b/(.+)$`)
	hunkLineMatchRe = regexp.MustCompile(`^@@ -(\d+)(?:,(\d+))? \+(\d+)(?:,(\d+))? @@`)
)

type patchScanState struct {
	paths   []string
	hasOld  bool
	hasNew  bool
	hasHunk bool
	oldRem  int
	newRem  int
}

// ValidateAndNormalizePatch parses and validates a unified diff hunk patch,
// enforcing strict a/ (old) and b/ (new) prefixes aligned with `git apply -p1`,
// exact hunk line-count accounting, and blocking NUL bytes, oversized patches,
// symlink mode 120000, binary patches, C-quoted paths, VCS metadata paths,
// traversal, and symlinks/NTFS junctions.
func ValidateAndNormalizePatch(repoDir, patch string) ([]byte, error) {
	if strings.ContainsRune(patch, '\x00') {
		return nil, errno.HardBlockedL3.WithMessage("Patch must not contain NUL bytes.")
	}
	rawBytes := []byte(patch)
	if len(strings.TrimSpace(patch)) == 0 {
		return nil, errno.InvalidRequest.WithMessage("Patch must not be empty.")
	}
	if len(rawBytes) > MaxHunkPatchBytes {
		return nil, errno.InvalidRequest.WithMessage(
			fmt.Sprintf("Patch exceeds maximum allowed size (%d bytes).", MaxHunkPatchBytes),
		).WithDetails(map[string]string{"size_bytes": strconv.Itoa(len(rawBytes)), "max_bytes": strconv.Itoa(MaxHunkPatchBytes)})
	}

	normalizedLines := strings.TrimSuffix(strings.ReplaceAll(patch, "\r\n", "\n"), "\n")
	var st patchScanState
	for _, line := range strings.Split(normalizedLines, "\n") {
		if err := inspectPatchLine(line, &st); err != nil {
			return nil, err
		}
	}
	if st.oldRem != 0 || st.newRem != 0 {
		return nil, errno.InvalidRequest.WithMessage(
			"Malformed hunk patch: hunk body ended before declared line counts were satisfied.",
		)
	}
	if !st.hasOld || !st.hasNew || !st.hasHunk {
		return nil, errno.InvalidRequest.WithMessage(
			"Patch must be a valid unified diff containing ---/+++ headers and @@ hunk headers.",
		)
	}
	if len(st.paths) == 0 {
		return nil, errno.InvalidRequest.WithMessage("Patch does not reference any valid repository path.")
	}

	seen := make(map[string]struct{}, len(st.paths))
	for _, rel := range st.paths {
		if _, dup := seen[rel]; dup {
			continue
		}
		seen[rel] = struct{}{}
		if err := validatePatchPath(repoDir, rel); err != nil {
			return nil, err
		}
	}

	normalized := patch
	if !strings.HasSuffix(normalized, "\n") {
		normalized += "\n"
	}
	return []byte(normalized), nil
}

func rejectQuotedHeaderPath(raw string) error {
	if strings.ContainsRune(raw, '"') {
		return errno.HardBlockedL3.WithMessage("Quoted paths (Git C-quoting) are forbidden in hunk patches.").
			WithDetails(map[string]string{"header": raw})
	}
	return nil
}

// extractPatchSidePath validates a `--- ` or `+++ ` header path aligned with
// `git apply -p1`: only `/dev/null` or `<expectedPrefix><rel>` (`a/` for old,
// `b/` for new) is accepted; any other prefix or bare path is rejected.
func extractPatchSidePath(rawHeader, expectedPrefix string) (string, bool, error) {
	if err := rejectQuotedHeaderPath(rawHeader); err != nil {
		return "", false, err
	}
	cleaned := rawHeader
	if tab := strings.IndexByte(cleaned, '\t'); tab >= 0 {
		cleaned = cleaned[:tab]
	}
	if strings.ContainsRune(cleaned, '\r') {
		return "", false, errno.PathAccessDenied.WithMessage("Patch header path must not contain CR bytes.")
	}
	if cleaned == "/dev/null" {
		return "", false, nil
	}
	if !strings.HasPrefix(cleaned, expectedPrefix) {
		return "", false, errno.PathAccessDenied.WithMessage(
			fmt.Sprintf("Patch header path must start with %q or equal /dev/null.", expectedPrefix),
		).WithDetails(map[string]string{"header": cleaned, "expected_prefix": expectedPrefix})
	}
	rel := cleaned[len(expectedPrefix):]
	if rel == "" {
		return "", false, errno.PathAccessDenied.WithMessage(
			"Patch header path must not be empty after prefix.",
		).WithDetails(map[string]string{"header": cleaned, "expected_prefix": expectedPrefix})
	}
	return rel, true, nil
}

func inspectPatchLine(line string, st *patchScanState) error {
	// While inside an active hunk body (remaining old/new line counts > 0), only
	// diff body lines ('+', '-', ' ', empty context, or '\ No newline...') are
	// permitted. Code lines starting with "-- " or "++ " are never misclassified
	// as file headers, and non-diff header smuggling inside fake counts is rejected.
	if st.oldRem > 0 || st.newRem > 0 {
		return consumePatchHunkBodyLine(line, st)
	}
	if symlinkModeRe.MatchString(line) {
		return errno.HardBlockedL3.WithMessage("Symlink mode (120000) is forbidden in hunk patches.").
			WithDetails(map[string]string{"line": line})
	}
	if strings.HasPrefix(line, "GIT binary patch") || strings.HasPrefix(line, "Binary files ") {
		return errno.InvalidWorkspacePath.WithMessage("Binary patches are not supported for hunk operations.")
	}
	if line == "diff --git" || strings.HasPrefix(line, "diff --git ") || strings.HasPrefix(line, "diff --git\t") {
		return inspectDiffGitHeader(line, st)
	}
	if strings.HasPrefix(line, "---\t") || strings.HasPrefix(line, "+++\t") {
		return errno.PathAccessDenied.WithMessage("Malformed patch file header: space required after ---/+++.")
	}
	if strings.HasPrefix(line, "--- ") || strings.HasPrefix(line, "+++ ") {
		return inspectOldNewHeader(line, st)
	}
	if isRenameOrCopyHeader(line) {
		return inspectRenameCopyHeader(line, st)
	}
	if strings.HasPrefix(line, "@@ ") {
		return inspectHunkHeader(line, st)
	}
	return nil
}

func inspectHunkHeader(line string, st *patchScanState) error {
	m := hunkLineMatchRe.FindStringSubmatch(line)
	if m == nil {
		return errno.InvalidRequest.WithMessage("Malformed hunk patch: invalid @@ hunk header.").
			WithDetails(map[string]string{"line": line})
	}
	if _, err := parseNonNegInt(m[1]); err != nil {
		return err
	}
	if _, err := parseNonNegInt(m[3]); err != nil {
		return err
	}
	oldCount := 1
	if m[2] != "" {
		v, err := parseNonNegInt(m[2])
		if err != nil {
			return err
		}
		oldCount = v
	}
	newCount := 1
	if m[4] != "" {
		v, err := parseNonNegInt(m[4])
		if err != nil {
			return err
		}
		newCount = v
	}
	st.hasHunk = true
	st.oldRem = oldCount
	st.newRem = newCount
	return nil
}

func parseNonNegInt(raw string) (int, error) {
	v, err := strconv.Atoi(raw)
	if err != nil || v < 0 {
		return 0, errno.InvalidRequest.WithMessage(
			"Malformed hunk patch: invalid or overflowing hunk line number/count.",
		).WithDetails(map[string]string{"value": raw})
	}
	return v, nil
}

func consumePatchHunkBodyLine(line string, st *patchScanState) error {
	if strings.HasPrefix(line, `\ No newline at end of file`) {
		return nil
	}
	switch {
	case strings.HasPrefix(line, "+"):
		if st.newRem <= 0 {
			return errno.InvalidRequest.WithMessage("Malformed hunk patch: unexpected added line beyond hunk count.")
		}
		st.newRem--
		return nil
	case strings.HasPrefix(line, "-"):
		if st.oldRem <= 0 {
			return errno.InvalidRequest.WithMessage("Malformed hunk patch: unexpected deleted line beyond hunk count.")
		}
		st.oldRem--
		return nil
	case strings.HasPrefix(line, " "), line == "":
		if st.oldRem <= 0 || st.newRem <= 0 {
			return errno.InvalidRequest.WithMessage("Malformed hunk patch: unexpected context line beyond hunk count.")
		}
		st.oldRem--
		st.newRem--
		return nil
	default:
		return errno.InvalidRequest.WithMessage("Malformed hunk patch: unexpected non-diff line inside hunk body.")
	}
}

func inspectDiffGitHeader(line string, st *patchScanState) error {
	if err := rejectQuotedHeaderPath(line); err != nil {
		return err
	}
	if strings.ContainsRune(line, '\r') {
		return errno.PathAccessDenied.WithMessage("Malformed diff --git header: CR bytes are forbidden.")
	}
	m := diffGitHeaderRe.FindStringSubmatch(line)
	if len(m) != 3 {
		return errno.PathAccessDenied.WithMessage(
			"Malformed diff --git header: must match 'diff --git a/<old> b/<new>'.",
		).WithDetails(map[string]string{"header": line})
	}
	st.paths = append(st.paths, m[1], m[2])
	return nil
}

func inspectOldNewHeader(line string, st *patchScanState) error {
	expectedPrefix := "b/"
	if strings.HasPrefix(line, "--- ") {
		st.hasOld = true
		expectedPrefix = "a/"
	} else {
		st.hasNew = true
	}
	extracted, ok, err := extractPatchSidePath(line[4:], expectedPrefix)
	if err != nil {
		return err
	}
	if ok {
		st.paths = append(st.paths, extracted)
	}
	return nil
}

func isRenameOrCopyHeader(line string) bool {
	return strings.HasPrefix(line, "rename from ") || strings.HasPrefix(line, "rename to ") ||
		strings.HasPrefix(line, "copy from ") || strings.HasPrefix(line, "copy to ")
}

func inspectRenameCopyHeader(line string, st *patchScanState) error {
	parts := strings.SplitN(line, " ", 3)
	if len(parts) < 3 {
		return errno.PathAccessDenied.WithMessage("Malformed rename/copy header in hunk patch.").
			WithDetails(map[string]string{"header": line})
	}
	extracted := parts[2]
	if err := rejectQuotedHeaderPath(extracted); err != nil {
		return err
	}
	if extracted == "" || strings.ContainsRune(extracted, '\r') {
		return errno.PathAccessDenied.WithMessage("Invalid rename/copy path in hunk patch.").
			WithDetails(map[string]string{"header": line})
	}
	st.paths = append(st.paths, extracted)
	return nil
}

func validatePatchPath(repoDir, relPath string) error {
	if err := rejectQuotedHeaderPath(relPath); err != nil {
		return err
	}
	if strings.ContainsRune(relPath, '\r') {
		return errno.PathAccessDenied.WithMessage("Patch path must not contain CR bytes.")
	}
	if _, err := ResolveContainedPathStrict(repoDir, relPath); err != nil {
		return err
	}
	_, err := ValidateGitPathspec(relPath, "patch_path")
	return err
}
