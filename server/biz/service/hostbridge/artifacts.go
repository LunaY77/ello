package hostbridge

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/google/uuid"

	"github.com/LunaY77/ello/server/pkg/errno"
)

var safeMimePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9!#$&^_.+-]{0,63}/[A-Za-z0-9][A-Za-z0-9!#$&^_.+-]{0,63}$`)

// StoredArtifact holds metadata for an uploaded remote execution artifact.
type StoredArtifact struct {
	ArtifactID string
	HostID     string
	SHA256     string
	SizeBytes  int64
	MimeType   string
	Path       string
}

// NormalizeArtifactMimeType extracts the media type from Content-Type and falls
// back to application/octet-stream when empty or malformed.
func NormalizeArtifactMimeType(raw string) string {
	if strings.TrimSpace(raw) == "" {
		return "application/octet-stream"
	}
	base, _, _ := strings.Cut(raw, ";")
	base = strings.ToLower(strings.TrimSpace(base))
	if !safeMimePattern.MatchString(base) {
		return "application/octet-stream"
	}
	return base
}

// ShouldInlineArtifact reports whether an artifact of sizeBytes fits within the
// inline JSON-RPC ceiling.
func ShouldInlineArtifact(sizeBytes, maxInlineBytes int) (bool, error) {
	if sizeBytes < 0 {
		return false, errors.New("size_bytes must be non-negative")
	}
	if maxInlineBytes < 0 {
		return false, errors.New("max_inline_bytes must be non-negative")
	}
	return sizeBytes <= maxInlineBytes, nil
}

// BuildInlineArtifactRef encodes a small artifact (<= maxInlineBytes) into a
// SHA-256-verified ExecArtifactRef.
func BuildInlineArtifactRef(name string, data []byte, mimeType string, maxInlineBytes int) (ExecArtifactRef, error) {
	if maxInlineBytes > DefaultMaxInlineArtifactBytes {
		maxInlineBytes = DefaultMaxInlineArtifactBytes
	}
	ok, err := ShouldInlineArtifact(len(data), maxInlineBytes)
	if err != nil {
		return ExecArtifactRef{}, err
	}
	if !ok {
		return ExecArtifactRef{}, fmt.Errorf(
			"artifact %q (%d bytes) exceeds inline limit (%d bytes); upload via HTTP instead",
			name,
			len(data),
			maxInlineBytes,
		)
	}
	sum := sha256.Sum256(data)
	return ExecArtifactRef{
		Name:         name,
		MimeType:     NormalizeArtifactMimeType(mimeType),
		SizeBytes:    int64(len(data)),
		InlineBase64: base64.StdEncoding.EncodeToString(data),
		SHA256:       hex.EncodeToString(sum[:]),
	}, nil
}

// ArtifactStore safely streams remote execution artifacts to disk under
// remoteRoot/<host_id>/hart_<hex>.bin without buffering entire payloads in memory.
type ArtifactStore struct {
	remoteRoot string
	maxBytes   int64
}

// NewArtifactStore constructs an ArtifactStore rooted at remoteRoot with a
// per-artifact byte ceiling (defaulting to 50 MiB).
func NewArtifactStore(remoteRoot string, maxBytes int64) (*ArtifactStore, error) {
	if err := ValidatePathSyntax(remoteRoot); err != nil {
		return nil, err
	}
	if maxBytes <= 0 {
		maxBytes = DefaultMaxUploadArtifactBytes
	}
	return &ArtifactStore{
		remoteRoot: filepath.Clean(remoteRoot),
		maxBytes:   maxBytes,
	}, nil
}

// RemoteRoot returns the configured artifact storage root path.
func (s *ArtifactStore) RemoteRoot() string {
	return s.remoteRoot
}

// MaxBytes returns the maximum allowed upload size in bytes.
func (s *ArtifactStore) MaxBytes() int64 {
	return s.maxBytes
}

// SaveStream streams bytes from reader into a temporary file inside
// remoteRoot/<host_id>, computes SHA-256 incrementally, aborts and deletes the
// temp file immediately if maxBytes is exceeded, and atomically publishes the
// final server-generated hart_<hex>.bin file.
func (s *ArtifactStore) SaveStream(
	ctx context.Context,
	hostID string,
	reader io.Reader,
	mimeType string,
	maxBytes int64,
) (*StoredArtifact, error) {
	safeHostID, err := ValidateSafeHostID(hostID)
	if err != nil {
		return nil, err
	}
	effectiveMax := s.maxBytes
	if maxBytes > 0 {
		effectiveMax = maxBytes
	}
	normalizedMime := NormalizeArtifactMimeType(mimeType)
	hostDir, err := ensureSafeArtifactDir(s.remoteRoot, safeHostID)
	if err != nil {
		return nil, err
	}

	artifactID := "hart_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	targetPath := filepath.Join(hostDir, artifactID+".bin")
	if err := AssertNoReparseChain(targetPath, hostDir); err != nil {
		return nil, err
	}

	tmpPath, totalBytes, digest, err := streamToTempFile(ctx, hostDir, artifactID, safeHostID, reader, effectiveMax)
	if err != nil {
		return nil, err
	}
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	if err := AssertNoReparseChain(targetPath, hostDir); err != nil {
		return nil, err
	}
	if err := replaceFileAtomic(tmpPath, targetPath); err != nil {
		return nil, fmt.Errorf("publish host artifact: %w", err)
	}
	cleanup = false

	return &StoredArtifact{
		ArtifactID: artifactID,
		HostID:     safeHostID,
		SHA256:     digest,
		SizeBytes:  totalBytes,
		MimeType:   normalizedMime,
		Path:       targetPath,
	}, nil
}

func ensureSafeArtifactDir(remoteRoot, safeHostID string) (string, error) {
	if err := ValidatePathSyntax(remoteRoot); err != nil {
		return "", err
	}
	absRoot, err := filepath.Abs(remoteRoot)
	if err != nil {
		return "", errno.InvalidPath.WithCause(err)
	}
	cleanRoot := filepath.Clean(absRoot)
	if err := AssertNoReparseChain(cleanRoot, ""); err != nil {
		return "", err
	}
	if err := os.MkdirAll(cleanRoot, 0o700); err != nil {
		return "", fmt.Errorf("create remote artifacts root: %w", err)
	}
	if err := AssertNoReparseChain(cleanRoot, ""); err != nil {
		return "", err
	}

	hostDir := filepath.Join(cleanRoot, safeHostID)
	if !isWithinRoot(cleanRoot, hostDir) {
		return "", errno.InvalidRequest.WithMessage("Artifact storage path escaped remote artifacts root.")
	}
	if err := AssertNoReparseChain(hostDir, cleanRoot); err != nil {
		return "", err
	}
	if err := os.MkdirAll(hostDir, 0o700); err != nil {
		return "", fmt.Errorf("create host artifact directory: %w", err)
	}
	if err := AssertNoReparseChain(hostDir, cleanRoot); err != nil {
		return "", err
	}
	return hostDir, nil
}

func streamToTempFile(
	ctx context.Context,
	hostDir string,
	artifactID string,
	safeHostID string,
	reader io.Reader,
	effectiveMax int64,
) (string, int64, string, error) {
	tmpFile, err := os.CreateTemp(hostDir, "."+artifactID+".*.part")
	if err != nil {
		return "", 0, "", fmt.Errorf("create temp artifact file: %w", err)
	}
	tmpPath := tmpFile.Name()
	success := false
	defer func() {
		if !success {
			_ = tmpFile.Close()
			_ = os.Remove(tmpPath)
		}
	}()

	hasher := sha256.New()
	buf := make([]byte, 32*1024)
	var totalBytes int64

	for {
		if err := ctx.Err(); err != nil {
			return "", 0, "", err
		}
		n, readErr := reader.Read(buf)
		if n > 0 {
			totalBytes += int64(n)
			if totalBytes > effectiveMax {
				return "", 0, "", errno.PayloadTooLarge.
					WithMessage(fmt.Sprintf("Host artifact exceeds maximum allowed size (%d bytes).", effectiveMax)).
					WithDetails(map[string]string{
						"max_bytes": strconv.FormatInt(effectiveMax, 10),
						"host_id":   safeHostID,
					})
			}
			chunk := buf[:n]
			_, _ = hasher.Write(chunk)
			if _, writeErr := tmpFile.Write(chunk); writeErr != nil {
				return "", 0, "", fmt.Errorf("write temp artifact file: %w", writeErr)
			}
		}
		if errors.Is(readErr, io.EOF) {
			break
		}
		if readErr != nil {
			return "", 0, "", fmt.Errorf("read artifact stream: %w", readErr)
		}
	}

	if err := tmpFile.Sync(); err != nil {
		return "", 0, "", fmt.Errorf("sync temp artifact file: %w", err)
	}
	if err := tmpFile.Close(); err != nil {
		return "", 0, "", fmt.Errorf("close temp artifact file: %w", err)
	}
	success = true
	return tmpPath, totalBytes, hex.EncodeToString(hasher.Sum(nil)), nil
}
