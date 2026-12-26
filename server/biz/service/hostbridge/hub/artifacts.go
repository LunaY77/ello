package hub

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/google/uuid"

	"github.com/LunaY77/ello/server/biz/service/hostbridge/protocol"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// StoredArtifact holds metadata for an uploaded remote execution artifact.
type StoredArtifact struct {
	ArtifactID string
	HostID     string
	SHA256     string
	SizeBytes  int64
	MimeType   string
	Path       string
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
	if err := protocol.ValidatePathSyntax(remoteRoot); err != nil {
		return nil, err
	}
	if maxBytes <= 0 {
		maxBytes = protocol.DefaultMaxUploadArtifactBytes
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
	safeHostID, err := protocol.ValidateSafeHostID(hostID)
	if err != nil {
		return nil, err
	}
	effectiveMax := s.maxBytes
	if maxBytes > 0 {
		effectiveMax = maxBytes
	}
	normalizedMime := protocol.NormalizeArtifactMimeType(mimeType)
	hostDir, err := ensureSafeArtifactDir(s.remoteRoot, safeHostID)
	if err != nil {
		return nil, err
	}

	artifactID := "hart_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	targetPath := filepath.Join(hostDir, artifactID+".bin")
	if err := protocol.AssertNoReparseChain(targetPath, hostDir); err != nil {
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

	if err := protocol.AssertNoReparseChain(targetPath, hostDir); err != nil {
		return nil, err
	}
	// artifactID is a fresh server-generated UUID, so targetPath is unique and
	// os.Rename publishes it atomically on both POSIX and Windows.
	if err := os.Rename(tmpPath, targetPath); err != nil {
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
	if err := protocol.ValidatePathSyntax(remoteRoot); err != nil {
		return "", err
	}
	absRoot, err := filepath.Abs(remoteRoot)
	if err != nil {
		return "", errno.WorkspaceInvalidPath.WithCause(err)
	}
	cleanRoot := filepath.Clean(absRoot)
	if err := protocol.AssertNoReparseChain(cleanRoot, ""); err != nil {
		return "", err
	}
	if err := os.MkdirAll(cleanRoot, 0o700); err != nil {
		return "", fmt.Errorf("create remote artifacts root: %w", err)
	}
	if err := protocol.AssertNoReparseChain(cleanRoot, ""); err != nil {
		return "", err
	}

	hostDir := filepath.Join(cleanRoot, safeHostID)
	if !protocol.IsWithinRoot(cleanRoot, hostDir) {
		return "", errno.InvalidRequest.WithMessage("Artifact storage path escaped remote artifacts root.")
	}
	if err := protocol.AssertNoReparseChain(hostDir, cleanRoot); err != nil {
		return "", err
	}
	if err := os.MkdirAll(hostDir, 0o700); err != nil {
		return "", fmt.Errorf("create host artifact directory: %w", err)
	}
	if err := protocol.AssertNoReparseChain(hostDir, cleanRoot); err != nil {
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
