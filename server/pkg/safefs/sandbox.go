package safefs

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
)

// DefaultMaxReadFileBytes caps Sandbox.ReadFile at 32 MiB (above the 20 MiB
// agent read/edit limit) to prevent unbounded memory growth on huge files.
const DefaultMaxReadFileBytes int64 = 32 * 1024 * 1024

// ErrFileTooLarge indicates a file exceeded the maximum allowed read size.
var ErrFileTooLarge = errors.New("file exceeds maximum allowed size")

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
	realPath = StripExtendedPrefix(filepath.Clean(realPath))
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
	return NormalizePathUnderRoot(s.rootReal, rawPath, allowRoot)
}

// NormalizePathUnderRoot validates rawPath relative to a canonical rootReal
// directory (or as an absolute path inside rootReal) without opening os.Root.
// Any forbidden syntax, symlink/NTFS junction (including dangling junctions),
// EvalSymlinks failure, or root escape fails closed with ErrUnsafePath.
func NormalizePathUnderRoot(rootReal, rawPath string, allowRoot bool) (relSlash string, absPath string, err error) {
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
		candidate = filepath.Join(rootReal, candidate)
	}
	candidate = filepath.Clean(StripExtendedPrefix(candidate))

	existing, tail, ok := splitExistingPrefix(candidate)
	if !ok {
		return "", "", fmt.Errorf("%w: cannot inspect path ancestors", ErrUnsafePath)
	}
	for _, seg := range tail {
		if HasUnsafeSegment(seg) {
			return "", "", fmt.Errorf("%w: forbidden path segment %q", ErrUnsafePath, seg)
		}
	}
	if !verifyAncestorsNoLink(rootReal, existing) {
		return "", "", fmt.Errorf("%w: symlink, junction, or root escape detected", ErrUnsafePath)
	}

	resolvedExisting, err := filepath.EvalSymlinks(existing)
	if err != nil {
		return "", "", fmt.Errorf("%w: fail-closed symlink evaluation: %w", ErrUnsafePath, err)
	}
	resolvedClean := filepath.Clean(StripExtendedPrefix(resolvedExisting))
	if !isWithinRoot(rootReal, resolvedClean) {
		return "", "", fmt.Errorf("%w: resolved path escapes root", ErrUnsafePath)
	}

	canonical := resolvedClean
	for _, seg := range tail {
		canonical = filepath.Join(canonical, seg)
	}
	rel, within := relWithinRoot(rootReal, canonical)
	if !within {
		return "", "", fmt.Errorf("%w: path escapes sandbox root", ErrUnsafePath)
	}
	relSlash = filepath.ToSlash(rel)
	if relSlash == "" || relSlash == "." {
		if !allowRoot {
			return "", "", fmt.Errorf("%w: target path points to root directory", ErrUnsafePath)
		}
		return ".", rootReal, nil
	}
	if HasUnsafeSegment(relSlash) {
		return "", "", fmt.Errorf("%w: unsafe segment in %q", ErrUnsafePath, relSlash)
	}
	return relSlash, canonical, nil
}

// ReadFile reads a regular file strictly inside the sandbox via os.Root from
// a single opened descriptor (avoiding a second openat TOCTOU window),
// rejecting directories, FIFOs/devices/special files, and files exceeding
// DefaultMaxReadFileBytes.
func (s *Sandbox) ReadFile(relSlash string) ([]byte, fs.FileInfo, error) {
	return s.ReadFileLimit(relSlash, DefaultMaxReadFileBytes)
}

// ReadFileLimit reads a regular file strictly inside the sandbox via os.Root up
// to maxBytes (defaulting to DefaultMaxReadFileBytes when maxBytes <= 0).
// It pre-checks Lstat and opens with O_NONBLOCK on Unix so FIFOs and device
// nodes are rejected immediately without blocking, verifies info.Mode().IsRegular()
// and info.Size() on the opened descriptor, and bounds reading with
// io.LimitReader to defend against concurrent file growth.
func (s *Sandbox) ReadFileLimit(relSlash string, maxBytes int64) ([]byte, fs.FileInfo, error) {
	if maxBytes <= 0 {
		maxBytes = DefaultMaxReadFileBytes
	}
	if _, _, err := s.Resolve(relSlash, false); err != nil {
		return nil, nil, err
	}
	preInfo, err := s.osRoot.Lstat(relSlash)
	if err != nil {
		return nil, nil, err
	}
	if preInfo.IsDir() {
		return nil, preInfo, fmt.Errorf("%w: %s is a directory", ErrUnsafePath, relSlash)
	}
	if !preInfo.Mode().IsRegular() {
		return nil, preInfo, fmt.Errorf("%w: %s is not a regular file", ErrUnsafePath, relSlash)
	}
	f, err := s.osRoot.OpenFile(relSlash, openReadNoBlockFlag, 0)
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
	if !info.Mode().IsRegular() {
		return nil, info, fmt.Errorf("%w: %s is not a regular file", ErrUnsafePath, relSlash)
	}
	if info.Size() > maxBytes {
		return nil, info, fmt.Errorf("%w: %s is %d bytes (limit %d)", ErrFileTooLarge, relSlash, info.Size(), maxBytes)
	}
	data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return nil, info, err
	}
	if int64(len(data)) > maxBytes {
		return nil, info, fmt.Errorf("%w: %s exceeded limit of %d bytes while reading", ErrFileTooLarge, relSlash, maxBytes)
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

// splitExistingPrefix walks upward via os.Lstat and Windows reparse checks to
// locate the deepest existing path prefix. Dangling NTFS junctions or any
// non-ENOENT stat error fail closed immediately.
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
			return "", nil, false
		}
		if isLink, rErr := IsSymlinkOrReparsePoint(cur); rErr == nil && isLink {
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
		isLink, err := IsSymlinkOrReparsePoint(cur)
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
	resolvedClean := filepath.Clean(StripExtendedPrefix(resolved))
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
