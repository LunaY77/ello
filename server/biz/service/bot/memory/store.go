package memory

import (
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/aymanbagabas/go-udiff"
	"gopkg.in/yaml.v3"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/pkg/constants"
	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/safefs"
)

var safeSegmentRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)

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
// os.Root sandbox, delegating Windows path smuggling checks to pkg/safefs.
func validateRelativeSandboxPath(rawRel string) (string, error) {
	if strings.TrimSpace(rawRel) == "" || strings.ContainsRune(rawRel, '\x00') {
		return "", errno.InvalidPathSegment.WithMessage("Path must not be empty or contain NUL bytes.")
	}
	if safefs.HasExtendedOrNTPrefix(rawRel) {
		return "", errno.InvalidPathSegment.WithMessage("Windows extended device prefix is forbidden.")
	}
	if safefs.IsWindowsDriveRelative(rawRel) || (len(rawRel) >= 2 && safefs.IsASCIIAlpha(rawRel[0]) && rawRel[1] == ':') {
		return "", errno.InvalidPathSegment.WithMessage("Windows drive-relative path is forbidden.")
	}
	if strings.ContainsRune(rawRel, ':') || safefs.HasNTFSADS(rawRel) {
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
	if safefs.HasTrailingDotOrSpace(seg) {
		return errno.InvalidPathSegment.WithMessage(fmt.Sprintf("Trailing dot or space in path segment %q is forbidden.", seg))
	}
	if safefs.IsWindowsReservedDeviceName(seg) {
		return errno.InvalidPathSegment.WithMessage(fmt.Sprintf("Windows reserved device name %q is forbidden.", seg))
	}
	return nil
}

// RootSandbox wraps a base directory with Go 1.25 os.OpenRoot containment and
// cross-platform symlink + Windows NTFS Directory Junction rejection backed by
// pkg/safefs.
type RootSandbox struct {
	baseDir string
}

// NewRootSandbox creates a RootSandbox rooted at baseDir.
func NewRootSandbox(baseDir string) (*RootSandbox, error) {
	cleaned := filepath.Clean(baseDir)
	if cleaned == "" || strings.ContainsRune(cleaned, '\x00') {
		return nil, errno.InvalidPathSegment.WithMessage("Sandbox root path is invalid.")
	}
	return &RootSandbox{baseDir: cleaned}, nil
}

func (s *RootSandbox) ensureBaseDir() error {
	if isLink, err := safefs.IsSymlinkOrReparsePoint(s.baseDir); err == nil && isLink {
		return errno.SymlinkNotAllowed.WithMessage(fmt.Sprintf("Base directory must not be a symlink or junction: %s", s.baseDir))
	}
	if err := os.MkdirAll(s.baseDir, 0o700); err != nil {
		return fmt.Errorf("create sandbox base dir: %w", err)
	}
	if isLink, err := safefs.IsSymlinkOrReparsePoint(s.baseDir); err == nil && isLink {
		return errno.SymlinkNotAllowed.WithMessage(fmt.Sprintf("Base directory must not be a symlink or junction: %s", s.baseDir))
	}
	return nil
}

func (s *RootSandbox) openRoot() (*os.Root, error) {
	if isLink, err := safefs.IsSymlinkOrReparsePoint(s.baseDir); err == nil && isLink {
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
// relSlash using pkg/safefs.IsSymlinkOrReparsePoint (covering POSIX symlinks
// and Windows NTFS Directory Junctions / reparse points).
func (s *RootSandbox) assertNoLinksAlong(relSlash string) error {
	if isLink, err := safefs.IsSymlinkOrReparsePoint(s.baseDir); err == nil && isLink {
		return errno.SymlinkNotAllowed.WithMessage(fmt.Sprintf("Symlink or junction is not allowed at %s", s.baseDir))
	}
	cursor := s.baseDir
	for _, seg := range strings.Split(relSlash, "/") {
		cursor = filepath.Join(cursor, seg)
		isLink, err := safefs.IsSymlinkOrReparsePoint(cursor)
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

// EnsureDir creates every directory component in relPath strictly inside os.Root.
func (s *RootSandbox) EnsureDir(relPath string) error {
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

	cur := ""
	for _, seg := range strings.Split(rel, "/") {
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

// ReadRegularFile opens relPath strictly through os.Root after symlink/junction
// verification. Returns (nil, "", false, nil) when the file does not exist.
func (s *RootSandbox) ReadRegularFile(relPath string) (data []byte, updatedAt string, exists bool, err error) {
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

// WriteFileAtomic writes data to a temporary sibling file inside os.Root,
// fsyncs it, and atomically replaces relPath via root.Rename.
func (s *RootSandbox) WriteFileAtomic(relPath string, data []byte) (string, error) {
	rel, err := validateRelativeSandboxPath(relPath)
	if err != nil {
		return "", err
	}
	parentRel := ""
	if idx := strings.LastIndexByte(rel, '/'); idx > 0 {
		parentRel = rel[:idx]
		if err := s.EnsureDir(parentRel); err != nil {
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

// RemoveRegularFile removes a regular file inside os.Root after checking that
// neither it nor any ancestor is a symlink or NTFS Junction.
func (s *RootSandbox) RemoveRegularFile(relPath string) error {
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

// ListDirEntries returns directory entries of relDir strictly inside os.Root.
// Returns nil without error when the directory does not exist.
func (s *RootSandbox) ListDirEntries(relDir string) ([]os.DirEntry, error) {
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

// RemoveSubtree safely removes a subdirectory inside os.Root after verifying
// no symlink/junction components exist.
func (s *RootSandbox) RemoveSubtree(relDir string) error {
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

// OpenRegularFileForRange opens relPath strictly through os.Root and returns
// the opened *os.File alongside its owning *os.Root.
func (s *RootSandbox) OpenRegularFileForRange(relPath string) (*os.Root, *os.File, os.FileInfo, error) {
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

type topicFrontmatter struct {
	Name        string      `yaml:"name"`
	Description string      `yaml:"description"`
	Type        Type        `yaml:"type"`
	Maintenance Maintenance `yaml:"maintenance,omitempty"`
}

type parsedTopicFile struct {
	Name        string
	Description string
	Type        Type
	Maintenance Maintenance
	Body        string
	Revision    string
	UpdatedAt   string
	RawBytes    []byte
}

func renderTopicMarkdown(draft TopicDraft) ([]byte, error) {
	if err := ValidateTopicName(draft.Name); err != nil {
		return nil, err
	}
	if _, ok := validTypes[draft.Type]; !ok {
		return nil, errno.MemoryInvalid.WithMessage(fmt.Sprintf("Invalid memory type %q.", draft.Type))
	}
	maint := draft.Maintenance
	if maint == "" {
		maint = MaintenanceAuto
	}
	if maint != MaintenanceAuto && maint != MaintenanceManual {
		return nil, errno.MemoryInvalid.WithMessage(fmt.Sprintf("Invalid memory maintenance %q.", maint))
	}
	fm := topicFrontmatter{
		Name:        draft.Name,
		Description: strings.TrimSpace(draft.Description),
		Type:        draft.Type,
	}
	if maint == MaintenanceManual {
		fm.Maintenance = MaintenanceManual
	}
	frontBytes, err := yaml.Marshal(fm)
	if err != nil {
		return nil, fmt.Errorf("marshal topic frontmatter: %w", err)
	}
	body := strings.TrimSpace(draft.Body)
	rendered := fmt.Sprintf("---\n%s---\n\n%s\n", string(frontBytes), body)
	return []byte(rendered), nil
}

func parseTopicMarkdown(expectedName string, raw []byte, updatedAt string) (*parsedTopicFile, error) {
	text := strings.ReplaceAll(string(raw), "\r\n", "\n")
	if !strings.HasPrefix(text, "---\n") {
		return nil, errno.MemoryInvalid.WithMessage("Topic file missing YAML frontmatter delimiter.")
	}
	rest := text[4:]
	endIdx := strings.Index(rest, "\n---\n")
	bodyStart := endIdx + 5
	if endIdx == -1 {
		if strings.HasSuffix(rest, "\n---") {
			endIdx = len(rest) - 4
			bodyStart = len(rest)
		} else {
			return nil, errno.MemoryInvalid.WithMessage("Topic file missing closing YAML frontmatter delimiter.")
		}
	}
	var fm topicFrontmatter
	if err := yaml.Unmarshal([]byte(rest[:endIdx]), &fm); err != nil {
		return nil, errno.MemoryInvalid.WithMessage(fmt.Sprintf("Invalid topic frontmatter YAML: %v", err))
	}
	name := strings.TrimSpace(fm.Name)
	if name == "" {
		name = expectedName
	}
	if err := ValidateTopicName(name); err != nil {
		return nil, err
	}
	if _, ok := validTypes[fm.Type]; !ok {
		return nil, errno.MemoryInvalid.WithMessage(fmt.Sprintf("Invalid memory type %q.", fm.Type))
	}
	maint := fm.Maintenance
	if maint == "" {
		maint = MaintenanceAuto
	}
	if maint != MaintenanceAuto && maint != MaintenanceManual {
		return nil, errno.MemoryInvalid.WithMessage(fmt.Sprintf("Invalid maintenance mode %q.", maint))
	}
	body := ""
	if bodyStart < len(rest) {
		body = strings.TrimSpace(rest[bodyStart:])
	}
	return &parsedTopicFile{
		Name:        name,
		Description: strings.TrimSpace(fm.Description),
		Type:        fm.Type,
		Maintenance: maint,
		Body:        body,
		Revision:    ComputeTopicRevision(raw),
		UpdatedAt:   updatedAt,
		RawBytes:    raw,
	}, nil
}

func renderMemoryIndex(topics []*parsedTopicFile) string {
	var b strings.Builder
	b.WriteString(strings.TrimSuffix(DefaultMemoryIndexContent, "\n"))
	b.WriteString("\n\n")
	for _, t := range topics {
		desc := strings.TrimSpace(t.Description)
		if desc == "" {
			fmt.Fprintf(&b, "- [%s](%s.md)\n", t.Name, t.Name)
		} else {
			fmt.Fprintf(&b, "- [%s](%s.md) — %s\n", t.Name, t.Name, desc)
		}
	}
	return b.String()
}

func listTopicsInSandboxDir(sandbox *RootSandbox, relMemDir string, includeManual bool) ([]*parsedTopicFile, []ProblemItem, error) {
	entries, err := sandbox.ListDirEntries(relMemDir)
	if err != nil {
		return nil, nil, err
	}
	var topics []*parsedTopicFile
	var problems []ProblemItem
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".md") || name == MemoryIndexFilename {
			continue
		}
		topicSlug := strings.TrimSuffix(name, ".md")
		fileRel := relMemDir + "/" + name
		raw, updatedAt, exists, rErr := sandbox.ReadRegularFile(fileRel)
		if rErr != nil {
			if errors.Is(rErr, errno.SymlinkNotAllowed) {
				return nil, nil, rErr
			}
			problems = append(problems, ProblemItem{File: name, Message: rErr.Error()})
			continue
		}
		if !exists {
			continue
		}
		parsed, pErr := parseTopicMarkdown(topicSlug, raw, updatedAt)
		if pErr != nil {
			problems = append(problems, ProblemItem{
				File:     name,
				Message:  pErr.Error(),
				Revision: ComputeTopicRevision(raw),
			})
			continue
		}
		if !includeManual && parsed.Maintenance == MaintenanceManual {
			continue
		}
		topics = append(topics, parsed)
	}
	sort.Slice(topics, func(i, j int) bool {
		return topics[i].Name < topics[j].Name
	})
	sort.Slice(problems, func(i, j int) bool {
		return problems[i].File < problems[j].File
	})
	return topics, problems, nil
}

func readTopicInSandboxDir(sandbox *RootSandbox, relMemDir, topic string) (*parsedTopicFile, error) {
	if err := ValidateTopicName(topic); err != nil {
		return nil, err
	}
	fileRel := relMemDir + "/" + topic + ".md"
	raw, updatedAt, exists, err := sandbox.ReadRegularFile(fileRel)
	if err != nil {
		return nil, err
	}
	if !exists {
		return nil, errno.MemoryNotFound.WithMessage(fmt.Sprintf("Memory topic %q was not found.", topic))
	}
	return parseTopicMarkdown(topic, raw, updatedAt)
}

func writeTopicInSandboxDir(
	sandbox *RootSandbox,
	relMemDir string,
	draft TopicDraft,
	expectedRev *string,
	autoTidy bool,
) (loaded *parsedTopicFile, operation string, err error) {
	if err := ValidateTopicName(draft.Name); err != nil {
		return nil, "", err
	}
	rendered, err := renderTopicMarkdown(draft)
	if err != nil {
		return nil, "", err
	}
	fileRel := relMemDir + "/" + draft.Name + ".md"
	existingRaw, _, exists, err := sandbox.ReadRegularFile(fileRel)
	if err != nil {
		return nil, "", err
	}
	if exists {
		currentRev := ComputeTopicRevision(existingRaw)
		if autoTidy {
			if existingParsed, pErr := parseTopicMarkdown(draft.Name, existingRaw, ""); pErr == nil &&
				existingParsed.Maintenance == MaintenanceManual {
				return nil, "", errno.MemoryConflict.WithMessage(
					fmt.Sprintf("Topic %q has maintenance: manual and cannot be modified by auto tidy.", draft.Name),
				)
			}
		}
		if expectedRev == nil || *expectedRev != currentRev {
			return nil, "", errno.MemoryConflict.WithMessage(
				fmt.Sprintf("Topic %q revision conflict (current=%s).", draft.Name, currentRev),
			)
		}
		operation = "updated"
	} else {
		if expectedRev != nil && *expectedRev != "" {
			return nil, "", errno.MemoryConflict.WithMessage(
				fmt.Sprintf("Topic %q does not exist, expected_revision must be omitted.", draft.Name),
			)
		}
		operation = "created"
	}

	updatedAt, err := sandbox.WriteFileAtomic(fileRel, rendered)
	if err != nil {
		return nil, "", err
	}
	loaded, err = parseTopicMarkdown(draft.Name, rendered, updatedAt)
	if err != nil {
		return nil, "", err
	}
	return loaded, operation, nil
}

func deleteTopicInSandboxDir(
	sandbox *RootSandbox,
	relMemDir, topic, expectedRev string,
	autoTidy bool,
) error {
	if err := ValidateTopicName(topic); err != nil {
		return err
	}
	fileRel := relMemDir + "/" + topic + ".md"
	existingRaw, _, exists, err := sandbox.ReadRegularFile(fileRel)
	if err != nil {
		return err
	}
	if !exists {
		return errno.MemoryNotFound.WithMessage(fmt.Sprintf("Memory topic %q was not found.", topic))
	}
	if autoTidy {
		if existingParsed, pErr := parseTopicMarkdown(topic, existingRaw, ""); pErr == nil &&
			existingParsed.Maintenance == MaintenanceManual {
			return errno.MemoryConflict.WithMessage(
				fmt.Sprintf("Topic %q has maintenance: manual and cannot be deleted by auto tidy.", topic),
			)
		}
	}
	currentRev := ComputeTopicRevision(existingRaw)
	if currentRev != expectedRev {
		return errno.MemoryConflict.WithMessage(
			fmt.Sprintf("Topic %q revision conflict (expected=%s, current=%s).", topic, expectedRev, currentRev),
		)
	}
	if err := sandbox.RemoveRegularFile(fileRel); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return errno.MemoryNotFound.WithMessage(fmt.Sprintf("Memory topic %q was not found.", topic))
		}
		return err
	}
	return nil
}

func rebuildIndexInSandboxDir(sandbox *RootSandbox, relMemDir, relTopIndex string) ([]byte, error) {
	topics, _, err := listTopicsInSandboxDir(sandbox, relMemDir, true)
	if err != nil {
		return nil, err
	}
	rendered := []byte(renderMemoryIndex(topics))
	if _, err := sandbox.WriteFileAtomic(relMemDir+"/"+MemoryIndexFilename, rendered); err != nil {
		return nil, err
	}
	if relTopIndex != "" {
		if _, err := sandbox.WriteFileAtomic(relTopIndex, rendered); err != nil {
			return nil, err
		}
	}
	return rendered, nil
}

func countInferredFilesInSandbox(sandbox *RootSandbox, relInferredDir string) (int, error) {
	entries, err := sandbox.ListDirEntries(relInferredDir)
	if err != nil {
		return 0, err
	}
	count := 0
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".md") {
			count++
		}
	}
	return count, nil
}

func paginateTopicItems(items []TopicItem, cursor string, limit int) (page []TopicItem, nextCursor *string, hasMore bool, err error) {
	clamped := clampLimit(limit, 50, 200)
	startIdx := 0
	if cursor != "" {
		parts, dErr := decodeCursor(cursor, 1)
		if dErr != nil {
			return nil, nil, false, dErr
		}
		startIdx = len(items)
		for idx, it := range items {
			if it.Name == parts[0] {
				startIdx = idx + 1
				break
			}
		}
	}
	if startIdx >= len(items) {
		return []TopicItem{}, nil, false, nil
	}
	remaining := items[startIdx:]
	if len(remaining) > clamped {
		page = append([]TopicItem(nil), remaining[:clamped]...)
		enc := encodeCursor(page[len(page)-1].Name)
		nextCursor = &enc
		return page, nextCursor, true, nil
	}
	return append([]TopicItem(nil), remaining...), nil, false, nil
}

// buildUnifiedDiff computes a true line-ordered unified diff between before and
// after MEMORY.md content using github.com/aymanbagabas/go-udiff.
func buildUnifiedDiff(beforeText, afterText string) string {
	if beforeText == afterText {
		return ""
	}
	return udiff.Unified("MEMORY.md (before)", "MEMORY.md (after)", beforeText, afterText)
}

// BuildUnifiedDiffWithStats computes a standard Unified Diff between beforeText
// and afterText via github.com/aymanbagabas/go-udiff and counts added/removed
// content lines (excluding diff header lines).
func BuildUnifiedDiffWithStats(oldLabel, newLabel, beforeText, afterText string) (diff string, addedLines, removedLines int) {
	if beforeText == afterText {
		return "", 0, 0
	}
	diff = udiff.Unified(oldLabel, newLabel, beforeText, afterText)
	for _, line := range strings.Split(diff, "\n") {
		switch {
		case strings.HasPrefix(line, "+++ ") || strings.HasPrefix(line, "--- "):
			continue
		case strings.HasPrefix(line, "+"):
			addedLines++
		case strings.HasPrefix(line, "-"):
			removedLines++
		}
	}
	return diff, addedLines, removedLines
}

func encodeCursor(parts ...string) string {
	return base64.URLEncoding.EncodeToString([]byte(strings.Join(parts, "|")))
}

func decodeCursor(cursor string, expectedParts int) ([]string, error) {
	if cursor == "" {
		return nil, nil
	}
	raw, err := base64.URLEncoding.DecodeString(cursor)
	if err != nil {
		return nil, errno.InvalidCursor.WithMessage("Invalid pagination cursor.")
	}
	parts := strings.Split(string(raw), "|")
	if len(parts) != expectedParts {
		return nil, errno.InvalidCursor.WithMessage("Invalid pagination cursor.")
	}
	for _, p := range parts {
		if p == "" {
			return nil, errno.InvalidCursor.WithMessage("Invalid pagination cursor.")
		}
	}
	return parts, nil
}

func decodePairCursor(cursor string) (first, second string, present bool, err error) {
	if cursor == "" {
		return "", "", false, nil
	}
	parts, err := decodeCursor(cursor, 2)
	if err != nil {
		return "", "", false, err
	}
	return parts[0], parts[1], true, nil
}

func clampLimit(limit, def, max int) int {
	if limit <= 0 {
		return def
	}
	if limit > max {
		return max
	}
	return limit
}
