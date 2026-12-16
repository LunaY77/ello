package bot

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/pkg/constants"
	"github.com/LunaY77/ello/server/pkg/errno"
)

var safeSegmentRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)

var windowsReservedDeviceNames = map[string]struct{}{
	"CON": {}, "PRN": {}, "AUX": {}, "NUL": {},
	"COM1": {}, "COM2": {}, "COM3": {}, "COM4": {}, "COM5": {},
	"COM6": {}, "COM7": {}, "COM8": {}, "COM9": {},
	"LPT1": {}, "LPT2": {}, "LPT3": {}, "LPT4": {}, "LPT5": {},
	"LPT6": {}, "LPT7": {}, "LPT8": {}, "LPT9": {},
}

// ValidateSafeSegment verifies that value is a single safe path identifier
// (e.g. bot_id, project_id, tidy_run_id) without traversal, NUL, or reserved names.
func ValidateSafeSegment(value, label string) (string, error) {
	if value == "" || value == "." || value == ".." || !safeSegmentRe.MatchString(value) {
		return "", errno.InvalidPathSegment.WithMessage(fmt.Sprintf("Invalid %s: %q", label, value)).WithDetails(map[string]string{
			"label": label,
			"value": value,
		})
	}
	if err := checkWindowsSegmentRules(value); err != nil {
		return "", err
	}
	return value, nil
}

// validateRelativeSandboxPath validates a forward-slash relative path inside an
// os.Root sandbox, rejecting traversal, Windows extended prefixes, drive-relative
// paths, NTFS ADS, trailing dot/space, and Windows reserved device names.
func validateRelativeSandboxPath(rawRel string) (string, error) {
	if strings.TrimSpace(rawRel) == "" || strings.ContainsRune(rawRel, '\x00') {
		return "", errno.InvalidPathSegment.WithMessage("Path must not be empty or contain NUL bytes.")
	}
	if hasWindowsExtendedPrefix(rawRel) {
		return "", errno.InvalidPathSegment.WithMessage("Windows extended device prefix is forbidden.")
	}
	if isWindowsDriveRelative(rawRel) {
		return "", errno.InvalidPathSegment.WithMessage("Windows drive-relative path is forbidden.")
	}
	if strings.ContainsRune(rawRel, ':') {
		return "", errno.InvalidPathSegment.WithMessage("Colon or NTFS alternate data stream syntax is forbidden.")
	}
	if strings.HasPrefix(rawRel, "/") || strings.HasPrefix(rawRel, `\`) {
		return "", errno.InvalidPathSegment.WithMessage("Absolute path is forbidden inside sandbox.")
	}

	slash := strings.ReplaceAll(rawRel, `\`, "/")
	rawSegs := strings.Split(slash, "/")
	cleaned := make([]string, 0, len(rawSegs))
	for _, seg := range rawSegs {
		if seg == "" || seg == "." || seg == ".." {
			return "", errno.InvalidPathSegment.WithMessage(fmt.Sprintf("Invalid path segment %q.", seg))
		}
		if err := checkWindowsSegmentRules(seg); err != nil {
			return "", err
		}
		cleaned = append(cleaned, seg)
	}
	if len(cleaned) == 0 {
		return "", errno.InvalidPathSegment.WithMessage("Path must contain at least one segment.")
	}
	return strings.Join(cleaned, "/"), nil
}

func checkWindowsSegmentRules(seg string) error {
	if strings.ContainsAny(seg, "\x00:") {
		return errno.InvalidPathSegment.WithMessage(fmt.Sprintf("Forbidden character in path segment %q.", seg))
	}
	if strings.HasSuffix(seg, ".") || strings.HasSuffix(seg, " ") {
		return errno.InvalidPathSegment.WithMessage(fmt.Sprintf("Trailing dot or space in path segment %q is forbidden.", seg))
	}
	stem, _, _ := strings.Cut(seg, ".")
	if _, reserved := windowsReservedDeviceNames[strings.ToUpper(stem)]; reserved {
		return errno.InvalidPathSegment.WithMessage(fmt.Sprintf("Windows reserved device name %q is forbidden.", seg))
	}
	return nil
}

func hasWindowsExtendedPrefix(raw string) bool {
	if len(raw) < 4 {
		return false
	}
	p := raw[:4]
	return p == `\\?\` || p == `\\.\` || p == `//?/` || p == `//./`
}

func isWindowsDriveRelative(raw string) bool {
	return len(raw) >= 2 && isASCIIAlpha(raw[0]) && raw[1] == ':'
}

func isASCIIAlpha(b byte) bool {
	return (b >= 'A' && b <= 'Z') || (b >= 'a' && b <= 'z')
}

// rootSandbox wraps a base directory with Go 1.25 os.OpenRoot containment and
// cross-platform symlink + Windows NTFS Directory Junction rejection.
type rootSandbox struct {
	baseDir string
}

func newRootSandbox(baseDir string) (*rootSandbox, error) {
	cleaned := filepath.Clean(baseDir)
	if cleaned == "" || strings.ContainsRune(cleaned, '\x00') {
		return nil, errno.InvalidPathSegment.WithMessage("Sandbox root path is invalid.")
	}
	return &rootSandbox{baseDir: cleaned}, nil
}

// ensureBaseDir creates baseDir if needed after confirming it is not a symlink
// or NTFS Junction.
func (s *rootSandbox) ensureBaseDir() error {
	if isLink, err := isSymlinkOrReparsePoint(s.baseDir); err == nil && isLink {
		return errno.SymlinkNotAllowed.WithMessage(fmt.Sprintf("Base directory must not be a symlink or junction: %s", s.baseDir))
	}
	if err := os.MkdirAll(s.baseDir, 0o700); err != nil {
		return fmt.Errorf("create sandbox base dir: %w", err)
	}
	if isLink, err := isSymlinkOrReparsePoint(s.baseDir); err == nil && isLink {
		return errno.SymlinkNotAllowed.WithMessage(fmt.Sprintf("Base directory must not be a symlink or junction: %s", s.baseDir))
	}
	return nil
}

func (s *rootSandbox) openRoot() (*os.Root, error) {
	if isLink, err := isSymlinkOrReparsePoint(s.baseDir); err == nil && isLink {
		return nil, errno.SymlinkNotAllowed.WithMessage(fmt.Sprintf("Base directory must not be a symlink or junction: %s", s.baseDir))
	}
	root, err := os.OpenRoot(s.baseDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, os.ErrNotExist
		}
		return nil, fmt.Errorf("open os.Root %q: %w", s.baseDir, err)
	}
	return root, nil
}

// assertNoLinksAlong checks every existing component from baseDir down to
// relSlash using os.Lstat + Windows FILE_ATTRIBUTE_REPARSE_POINT.
func (s *rootSandbox) assertNoLinksAlong(relSlash string) error {
	if isLink, err := isSymlinkOrReparsePoint(s.baseDir); err == nil && isLink {
		return errno.SymlinkNotAllowed.WithMessage(fmt.Sprintf("Symlink or junction is not allowed at %s", s.baseDir))
	}
	cursor := s.baseDir
	for _, seg := range strings.Split(relSlash, "/") {
		cursor = filepath.Join(cursor, seg)
		isLink, err := isSymlinkOrReparsePoint(cursor)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return nil
			}
			return fmt.Errorf("lstat %q: %w", cursor, err)
		}
		if isLink {
			return errno.SymlinkNotAllowed.WithMessage(fmt.Sprintf("Symbolic link or NTFS junction is not allowed at %s", relSlash))
		}
	}
	return nil
}

// ensureDir creates every directory component in relSlash strictly inside os.Root.
func (s *rootSandbox) ensureDir(relPath string) error {
	rel, err := validateRelativeSandboxPath(relPath)
	if err != nil {
		return err
	}
	if err := s.ensureBaseDir(); err != nil {
		return err
	}
	if err := s.assertNoLinksAlong(rel); err != nil {
		return err
	}
	root, err := s.openRoot()
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()

	parts := strings.Split(rel, "/")
	cur := ""
	for _, seg := range parts {
		if cur == "" {
			cur = seg
		} else {
			cur = cur + "/" + seg
		}
		if err := s.assertNoLinksAlong(cur); err != nil {
			return err
		}
		if mkErr := root.Mkdir(cur, 0o700); mkErr != nil && !errors.Is(mkErr, os.ErrExist) {
			return mapRootError(mkErr, cur)
		}
		fi, lErr := root.Lstat(cur)
		if lErr != nil {
			return mapRootError(lErr, cur)
		}
		if fi.Mode()&os.ModeSymlink != 0 || !fi.IsDir() {
			return errno.SymlinkNotAllowed.WithMessage(fmt.Sprintf("Directory component %q is a symlink or non-directory.", cur))
		}
	}
	return nil
}

// readRegularFile opens relPath strictly through os.Root after symlink/junction
// verification. Returns (nil, "", false, nil) when the file does not exist.
func (s *rootSandbox) readRegularFile(relPath string) (data []byte, updatedAt string, exists bool, err error) {
	rel, err := validateRelativeSandboxPath(relPath)
	if err != nil {
		return nil, "", false, err
	}
	if err := s.assertNoLinksAlong(rel); err != nil {
		return nil, "", false, err
	}
	root, err := s.openRoot()
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, "", false, nil
		}
		return nil, "", false, err
	}
	defer func() { _ = root.Close() }()

	lfi, err := root.Lstat(rel)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, "", false, nil
		}
		return nil, "", false, mapRootError(err, rel)
	}
	if lfi.Mode()&os.ModeSymlink != 0 || !lfi.Mode().IsRegular() {
		return nil, "", false, errno.SymlinkNotAllowed.WithMessage(fmt.Sprintf("Target path %q is not a regular file.", rel))
	}

	f, err := root.Open(rel)
	if err != nil {
		return nil, "", false, mapRootError(err, rel)
	}
	defer func() { _ = f.Close() }()

	fi, err := f.Stat()
	if err != nil {
		return nil, "", false, fmt.Errorf("stat opened file %q: %w", rel, err)
	}
	if !fi.Mode().IsRegular() {
		return nil, "", false, errno.SymlinkNotAllowed.WithMessage(fmt.Sprintf("Target path %q is not a regular file.", rel))
	}
	buf, err := io.ReadAll(f)
	if err != nil {
		return nil, "", false, fmt.Errorf("read file %q: %w", rel, err)
	}
	return buf, dal.FormatISO(fi.ModTime().UTC()), true, nil
}

// writeFileAtomic writes data to a temporary sibling file inside os.Root,
// fsyncs it, and atomically replaces relPath via root.Rename.
func (s *rootSandbox) writeFileAtomic(relPath string, data []byte) (string, error) {
	rel, err := validateRelativeSandboxPath(relPath)
	if err != nil {
		return "", err
	}
	parentRel := ""
	if idx := strings.LastIndexByte(rel, '/'); idx > 0 {
		parentRel = rel[:idx]
		if err := s.ensureDir(parentRel); err != nil {
			return "", err
		}
	} else if err := s.ensureBaseDir(); err != nil {
		return "", err
	}
	if err := s.assertNoLinksAlong(rel); err != nil {
		return "", err
	}

	root, err := s.openRoot()
	if err != nil {
		return "", err
	}
	defer func() { _ = root.Close() }()

	tmpName := ".tmp-" + constants.MustNewPrefixedID("tmp_")
	tmpRel := tmpName
	if parentRel != "" {
		tmpRel = parentRel + "/" + tmpName
	}

	if err := writeTempInRoot(root, tmpRel, data); err != nil {
		return "", err
	}
	if err := root.Rename(tmpRel, rel); err != nil {
		_ = root.Remove(tmpRel)
		return "", mapRootError(err, rel)
	}
	fi, err := root.Stat(rel)
	if err != nil {
		return dal.FormatISO(time.Now().UTC()), nil
	}
	return dal.FormatISO(fi.ModTime().UTC()), nil
}

func writeTempInRoot(root *os.Root, tmpRel string, data []byte) error {
	f, err := root.OpenFile(tmpRel, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return mapRootError(err, tmpRel)
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		_ = root.Remove(tmpRel)
		return fmt.Errorf("write temp file %q: %w", tmpRel, err)
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		_ = root.Remove(tmpRel)
		return fmt.Errorf("sync temp file %q: %w", tmpRel, err)
	}
	if err := f.Close(); err != nil {
		_ = root.Remove(tmpRel)
		return fmt.Errorf("close temp file %q: %w", tmpRel, err)
	}
	return nil
}

// removeRegularFile removes a regular file inside os.Root after checking that
// neither it nor any ancestor is a symlink or NTFS Junction.
func (s *rootSandbox) removeRegularFile(relPath string) error {
	rel, err := validateRelativeSandboxPath(relPath)
	if err != nil {
		return err
	}
	if err := s.assertNoLinksAlong(rel); err != nil {
		return err
	}
	root, err := s.openRoot()
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return os.ErrNotExist
		}
		return err
	}
	defer func() { _ = root.Close() }()

	fi, err := root.Lstat(rel)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return os.ErrNotExist
		}
		return mapRootError(err, rel)
	}
	if fi.Mode()&os.ModeSymlink != 0 || !fi.Mode().IsRegular() {
		return errno.SymlinkNotAllowed.WithMessage(fmt.Sprintf("Refusing to remove non-regular or symlink path %q.", rel))
	}
	if err := root.Remove(rel); err != nil {
		return mapRootError(err, rel)
	}
	return nil
}

// listDirEntries returns directory entries of relDir strictly inside os.Root.
// Returns nil without error when the directory does not exist.
func (s *rootSandbox) listDirEntries(relDir string) ([]os.DirEntry, error) {
	rel, err := validateRelativeSandboxPath(relDir)
	if err != nil {
		return nil, err
	}
	if err := s.assertNoLinksAlong(rel); err != nil {
		return nil, err
	}
	root, err := s.openRoot()
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	defer func() { _ = root.Close() }()

	f, err := root.Open(rel)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, mapRootError(err, rel)
	}
	defer func() { _ = f.Close() }()

	entries, err := f.ReadDir(-1)
	if err != nil {
		return nil, fmt.Errorf("read dir %q: %w", rel, err)
	}
	return entries, nil
}

// removeSubtree safely removes a subdirectory inside os.Root after verifying
// no symlink/junction components exist.
func (s *rootSandbox) removeSubtree(relDir string) error {
	rel, err := validateRelativeSandboxPath(relDir)
	if err != nil {
		return err
	}
	if err := s.assertNoLinksAlong(rel); err != nil {
		return err
	}
	root, err := s.openRoot()
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	defer func() { _ = root.Close() }()
	if err := root.RemoveAll(rel); err != nil && !errors.Is(err, os.ErrNotExist) {
		return mapRootError(err, rel)
	}
	return nil
}

// openRegularFileForRange opens relPath strictly through os.Root and returns
// the opened *os.File alongside its owning *os.Root (caller closes both via
// the returned cleanup handle).
func (s *rootSandbox) openRegularFileForRange(relPath string) (*os.Root, *os.File, os.FileInfo, error) {
	rel, err := validateRelativeSandboxPath(relPath)
	if err != nil {
		return nil, nil, nil, err
	}
	if err := s.assertNoLinksAlong(rel); err != nil {
		return nil, nil, nil, err
	}
	root, err := s.openRoot()
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil, nil, errno.ResourceNotFound.WithMessage(fmt.Sprintf("Attachment %q was not found.", rel))
		}
		return nil, nil, nil, err
	}
	lfi, err := root.Lstat(rel)
	if err != nil {
		_ = root.Close()
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil, nil, errno.ResourceNotFound.WithMessage(fmt.Sprintf("Attachment %q was not found.", rel))
		}
		return nil, nil, nil, mapRootError(err, rel)
	}
	if lfi.Mode()&os.ModeSymlink != 0 || !lfi.Mode().IsRegular() {
		_ = root.Close()
		return nil, nil, nil, errno.SymlinkNotAllowed.WithMessage(fmt.Sprintf("Attachment %q is not a regular file.", rel))
	}
	f, err := root.Open(rel)
	if err != nil {
		_ = root.Close()
		return nil, nil, nil, mapRootError(err, rel)
	}
	fi, err := f.Stat()
	if err != nil || !fi.Mode().IsRegular() {
		_ = f.Close()
		_ = root.Close()
		return nil, nil, nil, errno.SymlinkNotAllowed.WithMessage(fmt.Sprintf("Attachment %q is not a regular file.", rel))
	}
	return root, f, fi, nil
}

func mapRootError(err error, rel string) error {
	msg := strings.ToLower(err.Error())
	if strings.Contains(msg, "escapes from parent") || strings.Contains(msg, "symlink") || strings.Contains(msg, "too many levels") {
		return errno.SymlinkNotAllowed.WithMessage(fmt.Sprintf("Path %q escapes sandbox or traverses a symlink/junction.", rel)).WithCause(err)
	}
	return fmt.Errorf("sandbox operation on %q: %w", rel, err)
}
