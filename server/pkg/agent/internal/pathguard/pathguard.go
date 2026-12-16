// Package pathguard provides Go 1.25 os.OpenRoot path confinement hardened
// against Windows extended prefixes, NT object paths (\??\), UNC paths,
// drive-relative/root-relative paths, NTFS Alternate Data Streams, trailing
// dots/spaces, reserved Windows device names (including "CON .txt"), and
// ancestor symlinks or NTFS Directory Junctions (including dangling junctions).
package pathguard

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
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

// Sandbox confines filesystem operations to an existing canonical root directory
// backed by Go 1.25 os.Root plus explicit ancestor symlink/reparse-point checks.
type Sandbox struct {
	rootReal string
	osRoot   *os.Root
}

// Open validates rawRoot, resolves its canonical directory path, and opens an
// OS-enforced os.Root handle. Callers must call Close when finished.
func Open(rawRoot string) (*Sandbox, error) {
	realRoot, err := ValidateRootDir(rawRoot)
	if err != nil {
		return nil, err
	}
	osRoot, err := os.OpenRoot(realRoot)
	if err != nil {
		return nil, fmt.Errorf("%w: open root: %w", ErrUnsafePath, err)
	}
	return &Sandbox{
		rootReal: realRoot,
		osRoot:   osRoot,
	}, nil
}

// RootDir returns the canonical absolute root directory path.
func (s *Sandbox) RootDir() string {
	return s.rootReal
}

// OSRoot returns the underlying Go 1.25 *os.Root handle.
func (s *Sandbox) OSRoot() *os.Root {
	return s.osRoot
}

// Close releases the underlying *os.Root descriptor.
func (s *Sandbox) Close() error {
	if s == nil || s.osRoot == nil {
		return nil
	}
	return s.osRoot.Close()
}

// ValidateRootDir verifies rawRoot is a safe, existing local directory without
// forbidden prefixes or syntax and returns its canonical real path.
func ValidateRootDir(rawRoot string) (string, error) {
	trimmed := strings.TrimSpace(rawRoot)
	if err := RejectForbiddenRawSyntax(trimmed); err != nil {
		return "", err
	}
	abs, err := filepath.Abs(trimmed)
	if err != nil {
		return "", fmt.Errorf("%w: %w", ErrUnsafePath, err)
	}
	realPath, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return "", fmt.Errorf("%w: resolve root: %w", ErrUnsafePath, err)
	}
	realPath = stripExtendedPrefix(filepath.Clean(realPath))
	fi, err := os.Stat(realPath)
	if err != nil || !fi.IsDir() {
		return "", fmt.Errorf("%w: root is not an existing directory", ErrUnsafePath)
	}
	return realPath, nil
}

// Resolve validates rawPath relative to s.RootDir() (or as an absolute path
// lying strictly inside s.RootDir()) and returns:
//   - relSlash: clean forward-slash relative path for os.Root calls ("." for root)
//   - absPath: canonical absolute path inside s.RootDir()
//
// Any symlink or Windows NTFS Directory Junction (including dangling junctions)
// along existing ancestors or the target itself fails closed with ErrUnsafePath.
func (s *Sandbox) Resolve(rawPath string, allowRoot bool) (relSlash string, absPath string, err error) {
	if s == nil || s.osRoot == nil {
		return "", "", fmt.Errorf("%w: sandbox is closed", ErrUnsafePath)
	}
	if err := RejectForbiddenRawSyntax(rawPath); err != nil {
		return "", "", err
	}
	if isWindowsRootRelative(rawPath) {
		return "", "", fmt.Errorf("%w: Windows root-relative path is forbidden", ErrUnsafePath)
	}
	if err := validateRawSegments(rawPath); err != nil {
		return "", "", err
	}

	candidate := rawPath
	if !filepath.IsAbs(candidate) {
		candidate = filepath.Join(s.rootReal, candidate)
	}
	candidate = filepath.Clean(stripExtendedPrefix(candidate))

	existing, tail, ok := splitExistingPrefix(candidate)
	if !ok {
		return "", "", fmt.Errorf("%w: cannot inspect path ancestors", ErrUnsafePath)
	}
	for _, seg := range tail {
		if HasUnsafeSegment(seg) {
			return "", "", fmt.Errorf("%w: forbidden path segment %q", ErrUnsafePath, seg)
		}
	}
	if !verifyAncestorsNoLink(s.rootReal, existing) {
		return "", "", fmt.Errorf("%w: symlink, junction, or root escape detected", ErrUnsafePath)
	}

	resolvedExisting, err := filepath.EvalSymlinks(existing)
	if err != nil {
		return "", "", fmt.Errorf("%w: fail-closed symlink evaluation: %w", ErrUnsafePath, err)
	}
	resolvedClean := filepath.Clean(stripExtendedPrefix(resolvedExisting))
	if !isWithinRoot(s.rootReal, resolvedClean) {
		return "", "", fmt.Errorf("%w: resolved path escapes root", ErrUnsafePath)
	}

	canonical := resolvedClean
	for _, seg := range tail {
		canonical = filepath.Join(canonical, seg)
	}
	rel, within := relWithinRoot(s.rootReal, canonical)
	if !within {
		return "", "", fmt.Errorf("%w: path escapes sandbox root", ErrUnsafePath)
	}
	relSlash = filepath.ToSlash(rel)
	if relSlash == "" || relSlash == "." {
		if !allowRoot {
			return "", "", fmt.Errorf("%w: target path points to root directory", ErrUnsafePath)
		}
		return ".", s.rootReal, nil
	}
	if HasUnsafeSegment(relSlash) {
		return "", "", fmt.Errorf("%w: unsafe segment in %q", ErrUnsafePath, relSlash)
	}
	return relSlash, canonical, nil
}

// ReadFile reads a regular file strictly inside the sandbox via os.Root.
func (s *Sandbox) ReadFile(relSlash string) ([]byte, fs.FileInfo, error) {
	if _, _, err := s.Resolve(relSlash, false); err != nil {
		return nil, nil, err
	}
	f, err := s.osRoot.Open(relSlash)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return nil, nil, err
	}
	if info.IsDir() {
		return nil, info, fmt.Errorf("%w: %s is a directory", ErrUnsafePath, relSlash)
	}
	data, err := s.osRoot.ReadFile(relSlash)
	if err != nil {
		return nil, info, err
	}
	return data, info, nil
}

// WriteFile creates parent directories inside os.Root and writes data safely.
func (s *Sandbox) WriteFile(relSlash string, data []byte, perm fs.FileMode) (fs.FileInfo, error) {
	if _, _, err := s.Resolve(relSlash, false); err != nil {
		return nil, err
	}
	dir := filepath.ToSlash(filepath.Dir(relSlash))
	if dir != "" && dir != "." {
		if err := s.mkdirAll(dir); err != nil {
			return nil, err
		}
	}
	f, err := s.osRoot.OpenFile(relSlash, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, perm)
	if err != nil {
		return nil, err
	}
	_, writeErr := f.Write(data)
	closeErr := f.Close()
	if writeErr != nil {
		return nil, writeErr
	}
	if closeErr != nil {
		return nil, closeErr
	}
	return s.osRoot.Stat(relSlash)
}

func (s *Sandbox) mkdirAll(relDir string) error {
	parts := strings.Split(relDir, "/")
	cur := ""
	for _, p := range parts {
		if p == "" || p == "." {
			continue
		}
		if cur == "" {
			cur = p
		} else {
			cur += "/" + p
		}
		if err := s.osRoot.Mkdir(cur, 0o755); err != nil && !errors.Is(err, os.ErrExist) {
			return err
		}
	}
	return nil
}

// RejectForbiddenRawSyntax rejects empty strings, NUL/control characters,
// Windows extended/NT prefixes (\\?\, \\.\, \??\), UNC paths, drive-relative
// paths (C:foo), and NTFS Alternate Data Streams (foo:stream / ::$DATA).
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

// HasExtendedOrNTPrefix reports whether raw starts with \\?\, \\.\, //?/, //./, \??\, or /??/.
func HasExtendedOrNTPrefix(raw string) bool {
	if len(raw) < 4 {
		return false
	}
	p := raw[:4]
	return p == `\\?\` || p == `\\.\` || p == `//?/` || p == `//./` || p == `\??\` || p == `/??/`
}

// IsUNCPath reports whether raw starts with \\ or // (Windows SMB/UNC path).
func IsUNCPath(raw string) bool {
	return strings.HasPrefix(raw, `\\`) || strings.HasPrefix(raw, `//`)
}

// IsWindowsDriveRelative reports paths like "C:foo" or "C:" without a slash after ':'.
func IsWindowsDriveRelative(raw string) bool {
	return len(raw) >= 2 && isASCIIAlpha(raw[0]) && raw[1] == ':' &&
		(len(raw) == 2 || (raw[2] != '\\' && raw[2] != '/'))
}

// HasNTFSADS reports whether raw contains an NTFS Alternate Data Stream colon.
func HasNTFSADS(raw string) bool {
	if len(raw) >= 3 && isASCIIAlpha(raw[0]) && raw[1] == ':' && (raw[2] == '\\' || raw[2] == '/') {
		return strings.ContainsRune(raw[2:], ':')
	}
	return strings.ContainsRune(raw, ':')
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
	if len(rest) >= 3 && isASCIIAlpha(rest[0]) && rest[1] == ':' && rest[2] == '/' {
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
		if strings.HasSuffix(seg, ".") || strings.HasSuffix(seg, " ") {
			return true
		}
		base := seg
		if dot := strings.IndexByte(base, '.'); dot >= 0 {
			base = base[:dot]
		}
		base = strings.TrimRight(base, " ")
		if _, reserved := windowsReservedNames[strings.ToUpper(base)]; reserved {
			return true
		}
	}
	return false
}

// IsLinkOrReparse exposes platform-specific symlink + Windows NTFS reparse-point checks.
func IsLinkOrReparse(path string) (bool, error) {
	return isSymlinkOrReparsePoint(path)
}

func stripExtendedPrefix(raw string) string {
	if len(raw) >= 8 && (raw[:4] == `\\?\` || raw[:4] == `//?/`) {
		upper := strings.ToUpper(raw[4:8])
		if upper == `UNC\` || upper == `UNC/` {
			return `\\` + raw[8:]
		}
	}
	if HasExtendedOrNTPrefix(raw) {
		return raw[4:]
	}
	return raw
}

func splitExistingPrefix(candidate string) (string, []string, bool) {
	cur := candidate
	var revTail []string
	for {
		_, err := os.Lstat(cur)
		if err == nil {
			slices.Reverse(revTail)
			return cur, revTail, true
		}
		if !errors.Is(err, os.ErrNotExist) {
			// On Windows, a dangling NTFS Junction may report ERROR_FILE_NOT_FOUND
			// on Stat, while Lstat succeeds or GetFileAttributes reports REPARSE_POINT.
			// Fail closed on any non-ENOENT error (or reparse check).
			return "", nil, false
		}
		if isLink, rErr := isSymlinkOrReparsePoint(cur); rErr == nil && isLink {
			return "", nil, false
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return "", nil, false
		}
		revTail = append(revTail, filepath.Base(cur))
		cur = parent
	}
}

func verifyAncestorsNoLink(rootReal, existing string) bool {
	cur := existing
	for {
		if pathsEqual(cur, rootReal) {
			return true
		}
		isLink, err := isSymlinkOrReparsePoint(cur)
		if err != nil || isLink {
			return false
		}
		reachedRoot, ok := checkAliasContainment(rootReal, cur)
		if !ok {
			return false
		}
		if reachedRoot {
			return true
		}
		if HasUnsafeSegment(filepath.Base(cur)) {
			return false
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return false
		}
		cur = parent
	}
}

func checkAliasContainment(rootReal, cur string) (reachedRoot bool, ok bool) {
	if isWithinRoot(rootReal, cur) {
		return false, true
	}
	resolved, err := filepath.EvalSymlinks(cur)
	if err != nil {
		return false, false
	}
	resolvedClean := filepath.Clean(stripExtendedPrefix(resolved))
	if pathsEqual(resolvedClean, rootReal) {
		return true, true
	}
	return false, isWithinRoot(rootReal, resolvedClean)
}

func pathsEqual(a, b string) bool {
	if runtime.GOOS == "windows" {
		return strings.EqualFold(a, b)
	}
	return a == b
}

func isWithinRoot(rootReal, target string) bool {
	_, ok := relWithinRoot(rootReal, target)
	return ok
}

func relWithinRoot(rootReal, target string) (string, bool) {
	rNorm := rootReal
	tNorm := target
	if runtime.GOOS == "windows" {
		rNorm = strings.ToLower(rNorm)
		tNorm = strings.ToLower(tNorm)
	}
	rel, err := filepath.Rel(rNorm, tNorm)
	if err != nil {
		return "", false
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", false
	}
	if runtime.GOOS == "windows" {
		if exactRel, rErr := filepath.Rel(rootReal, target); rErr == nil {
			return exactRel, true
		}
	}
	return rel, true
}

func isASCIIAlpha(b byte) bool {
	return (b >= 'A' && b <= 'Z') || (b >= 'a' && b <= 'z')
}
