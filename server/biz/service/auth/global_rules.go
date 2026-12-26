package auth

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	authmodel "github.com/LunaY77/ello/server/biz/model/public/auth"
	"github.com/LunaY77/ello/server/pkg/constants"
	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/safefs"
)

// GlobalRulesFilename is the host-level Markdown rules file stored directly
// under $ELLO_HOME and injected into every Bot Host System Prompt when non-empty.
const GlobalRulesFilename = "RULES.md"

// MaxGlobalRulesBytes enforces the 256 KiB upper bound on $ELLO_HOME/RULES.md
// so oversized documents cannot bloat prompt assembly or memory usage.
const MaxGlobalRulesBytes = 256 * 1024

// ComputeDocumentETag returns the canonical 16-hex SHA-256 strong ETag used for
// optimistic-locked Markdown document updates (`RULES.md`, `SOUL.md`, `MEMORY.md`).
func ComputeDocumentETag(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])[:16]
}

// GetGlobalRules reads $ELLO_HOME/RULES.md strictly through pkg/safefs and Go 1.25
// os.OpenRoot, returning an empty document with deterministic empty-file ETag
// when the file has not been created yet.
func (s *SettingsService) GetGlobalRules(ctx context.Context) (*authmodel.GlobalRulesDocument, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}
	homeDir, err := s.requireElloHome()
	if err != nil {
		return nil, err
	}

	s.rulesMu.Lock()
	defer s.rulesMu.Unlock()

	if isLink, lErr := safefs.IsSymlinkOrReparsePoint(homeDir); lErr == nil && isLink {
		return nil, errno.WorkspaceInvalidPath.WithMessage("Ello home directory must not be a symlink or junction.")
	}
	if _, statErr := os.Stat(homeDir); statErr != nil {
		if errors.Is(statErr, os.ErrNotExist) {
			return &authmodel.GlobalRulesDocument{
				Content:   "",
				Etag:      ComputeDocumentETag(nil),
				Exists:    false,
				UpdatedAt: "",
			}, nil
		}
		return nil, fmt.Errorf("stat ello home: %w", statErr)
	}

	sb, err := openGlobalRulesSandbox(homeDir)
	if err != nil {
		return nil, err
	}
	defer func() { _ = sb.Close() }()

	data, updatedAt, exists, err := readConfinedGlobalRules(sb)
	if err != nil {
		return nil, err
	}
	if !exists {
		return &authmodel.GlobalRulesDocument{
			Content:   "",
			Etag:      ComputeDocumentETag(nil),
			Exists:    false,
			UpdatedAt: "",
		}, nil
	}
	return &authmodel.GlobalRulesDocument{
		Content:   string(data),
		Etag:      ComputeDocumentETag(data),
		Exists:    true,
		UpdatedAt: updatedAt,
	}, nil
}

// PutGlobalRules atomically creates or updates $ELLO_HOME/RULES.md under strong
// ETag optimistic locking (returning HTTP 409 ETAG_CONFLICT on mismatch) and an
// in-process mutex guarding concurrent writers.
func (s *SettingsService) PutGlobalRules(
	ctx context.Context,
	content string,
	expectedETag string,
) (*authmodel.GlobalRulesDocument, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}
	if len(content) > MaxGlobalRulesBytes {
		return nil, errno.PayloadTooLarge.WithMessage(
			fmt.Sprintf("RULES.md exceeds maximum size of %d bytes.", MaxGlobalRulesBytes),
		)
	}
	if strings.TrimSpace(expectedETag) == "" {
		return nil, errno.ValidationError.WithMessage("expected_etag is required.")
	}
	homeDir, err := s.requireElloHome()
	if err != nil {
		return nil, err
	}

	s.rulesMu.Lock()
	defer s.rulesMu.Unlock()

	if err := ensureSafeElloHomeDir(homeDir); err != nil {
		return nil, err
	}
	sb, err := openGlobalRulesSandbox(homeDir)
	if err != nil {
		return nil, err
	}
	defer func() { _ = sb.Close() }()

	currentBytes, _, _, err := readConfinedGlobalRules(sb)
	if err != nil {
		return nil, err
	}
	currentETag := ComputeDocumentETag(currentBytes)
	if currentETag != expectedETag {
		return nil, errno.RevisionConflict.WithMessage(
			fmt.Sprintf("RULES.md ETag mismatch: expected %q, current %q.", expectedETag, currentETag),
		).WithDetails(map[string]string{
			"expected_etag": expectedETag,
			"current_etag":  currentETag,
		})
	}

	newBytes := []byte(content)
	updatedAt, err := writeConfinedGlobalRulesAtomic(sb, newBytes, s.nowFunc)
	if err != nil {
		return nil, err
	}
	return &authmodel.GlobalRulesDocument{
		Content:   content,
		Etag:      ComputeDocumentETag(newBytes),
		Exists:    true,
		UpdatedAt: updatedAt,
	}, nil
}

func (s *SettingsService) requireElloHome() (string, error) {
	homeDir := strings.TrimSpace(s.elloHome)
	if homeDir == "" {
		return "", errno.ServiceUnavailable.WithMessage("Ello home directory is not configured.")
	}
	return filepath.Clean(homeDir), nil
}

func ensureSafeElloHomeDir(homeDir string) error {
	if isLink, err := safefs.IsSymlinkOrReparsePoint(homeDir); err == nil && isLink {
		return errno.WorkspaceInvalidPath.WithMessage("Ello home directory must not be a symlink or junction.")
	}
	if err := os.MkdirAll(homeDir, 0o700); err != nil {
		return fmt.Errorf("create ello home dir: %w", err)
	}
	if isLink, err := safefs.IsSymlinkOrReparsePoint(homeDir); err == nil && isLink {
		return errno.WorkspaceInvalidPath.WithMessage("Ello home directory must not be a symlink or junction.")
	}
	return nil
}

func openGlobalRulesSandbox(homeDir string) (*safefs.Sandbox, error) {
	sb, err := safefs.Open(homeDir)
	if err != nil {
		if errors.Is(err, safefs.ErrUnsafePath) {
			return nil, errno.WorkspaceInvalidPath.WithMessage("Ello home directory failed sandbox validation.")
		}
		return nil, fmt.Errorf("open ello home sandbox: %w", err)
	}
	return sb, nil
}

func readConfinedGlobalRules(sb *safefs.Sandbox) (data []byte, updatedAt string, exists bool, err error) {
	if _, _, resolveErr := sb.Resolve(GlobalRulesFilename, false); resolveErr != nil {
		return nil, "", false, errno.WorkspaceInvalidPath.WithMessage("RULES.md must be a regular file inside $ELLO_HOME without symlinks or junctions.")
	}
	root := sb.OSRoot()
	lfi, err := root.Lstat(GlobalRulesFilename)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, "", false, nil
		}
		return nil, "", false, fmt.Errorf("lstat RULES.md: %w", err)
	}
	if lfi.Mode()&os.ModeSymlink != 0 || !lfi.Mode().IsRegular() {
		return nil, "", false, errno.WorkspaceInvalidPath.WithMessage("RULES.md must be a regular file.")
	}

	f, err := root.Open(GlobalRulesFilename)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, "", false, nil
		}
		return nil, "", false, fmt.Errorf("open RULES.md: %w", err)
	}
	defer func() { _ = f.Close() }()

	fi, err := f.Stat()
	if err != nil {
		return nil, "", false, fmt.Errorf("stat RULES.md: %w", err)
	}
	if !fi.Mode().IsRegular() {
		return nil, "", false, errno.WorkspaceInvalidPath.WithMessage("RULES.md must be a regular file.")
	}

	buf, err := io.ReadAll(io.LimitReader(f, MaxGlobalRulesBytes+1))
	if err != nil {
		return nil, "", false, fmt.Errorf("read RULES.md: %w", err)
	}
	if len(buf) > MaxGlobalRulesBytes {
		return nil, "", false, errno.PayloadTooLarge.WithMessage(
			fmt.Sprintf("RULES.md exceeds maximum size of %d bytes.", MaxGlobalRulesBytes),
		)
	}
	return buf, FormatUTCISO(fi.ModTime().UTC()), true, nil
}

func writeConfinedGlobalRulesAtomic(sb *safefs.Sandbox, data []byte, nowFunc func() time.Time) (string, error) {
	if _, _, resolveErr := sb.Resolve(GlobalRulesFilename, false); resolveErr != nil {
		return "", errno.WorkspaceInvalidPath.WithMessage("RULES.md must be a regular file inside $ELLO_HOME without symlinks or junctions.")
	}
	root := sb.OSRoot()
	tmpName := ".tmp-" + constants.MustNewPrefixedID("rules_")
	f, err := root.OpenFile(tmpName, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return "", fmt.Errorf("create temp RULES.md: %w", err)
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		_ = root.Remove(tmpName)
		return "", fmt.Errorf("write temp RULES.md: %w", err)
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		_ = root.Remove(tmpName)
		return "", fmt.Errorf("sync temp RULES.md: %w", err)
	}
	if err := f.Close(); err != nil {
		_ = root.Remove(tmpName)
		return "", fmt.Errorf("close temp RULES.md: %w", err)
	}
	if err := root.Rename(tmpName, GlobalRulesFilename); err != nil {
		_ = root.Remove(tmpName)
		return "", fmt.Errorf("rename temp RULES.md: %w", err)
	}
	fi, err := root.Stat(GlobalRulesFilename)
	if err != nil {
		return FormatUTCISO(nowFunc()), nil
	}
	return FormatUTCISO(fi.ModTime().UTC()), nil
}
