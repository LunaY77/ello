package hostbridge

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

type localFSStatResult struct {
	Path      string `json:"path"`
	IsFile    bool   `json:"is_file"`
	IsDir     bool   `json:"is_dir"`
	SizeBytes int64  `json:"size_bytes"`
}

type localFSListResult struct {
	Path    string   `json:"path"`
	Entries []string `json:"entries"`
}

type localFSReadResult struct {
	Path      string `json:"path"`
	SizeBytes int64  `json:"size_bytes"`
}

// ArtifactUploader uploads large artifacts (> 256 KiB) to the control plane
// over HTTP and returns the resulting ExecArtifactRef.
type ArtifactUploader func(ctx context.Context, data []byte, name, mimeType string) (ExecArtifactRef, error)

// NewHTTPArtifactUploader constructs an ArtifactUploader that streams bytes to
// POST /v1/hosts/{host_id}/artifacts using Authorization: Bearer authentication.
func NewHTTPArtifactUploader(endpoint, hostID, deviceToken string, client *http.Client) ArtifactUploader {
	baseURL := strings.TrimRight(strings.TrimSpace(endpoint), "/")
	targetURL := fmt.Sprintf("%s/v1/hosts/%s/artifacts", baseURL, hostID)
	httpClient := client
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 120 * time.Second}
	}
	return func(ctx context.Context, data []byte, name, mimeType string) (ExecArtifactRef, error) {
		normMime := NormalizeArtifactMimeType(mimeType)
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, targetURL, bytes.NewReader(data))
		if err != nil {
			return ExecArtifactRef{}, fmt.Errorf("build artifact upload request: %w", err)
		}
		req.Header.Set("Authorization", "Bearer "+deviceToken)
		req.Header.Set("Content-Type", normMime)

		resp, err := httpClient.Do(req)
		if err != nil {
			return ExecArtifactRef{}, fmt.Errorf("upload artifact: %w", err)
		}
		defer func() {
			_ = resp.Body.Close()
		}()
		raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		if err != nil {
			return ExecArtifactRef{}, fmt.Errorf("read artifact upload response: %w", err)
		}
		if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated {
			snippet := string(raw)
			if len(snippet) > 200 {
				snippet = snippet[:200]
			}
			return ExecArtifactRef{}, fmt.Errorf("artifact upload failed (HTTP %d): %s", resp.StatusCode, snippet)
		}
		var uploaded ArtifactUploadResponse
		if err := json.Unmarshal(raw, &uploaded); err != nil {
			return ExecArtifactRef{}, fmt.Errorf("decode artifact upload response: %w", err)
		}
		refMime := uploaded.MimeType
		if refMime == "" {
			refMime = normMime
		}
		return ExecArtifactRef{
			Name:       name,
			MimeType:   refMime,
			SizeBytes:  uploaded.SizeBytes,
			ArtifactID: uploaded.ArtifactID,
			SHA256:     uploaded.SHA256,
		}, nil
	}
}

func (e *NodeExecutor) executeLocalFSAction(ctx context.Context, params ExecStartParams) (json.RawMessage, []ExecArtifactRef, error) {
	target, err := ValidateFSPath(params.Args.Path, e.workspaceRoot)
	if err != nil {
		return nil, nil, err
	}
	switch params.Action {
	case "stat":
		fi, statErr := os.Lstat(target)
		if statErr != nil {
			return nil, nil, statErr
		}
		raw, mErr := json.Marshal(localFSStatResult{
			Path:      target,
			IsFile:    fi.Mode().IsRegular(),
			IsDir:     fi.IsDir(),
			SizeBytes: fi.Size(),
		})
		return raw, nil, mErr
	case "list":
		entries, listErr := readSafeDirEntries(target)
		if listErr != nil {
			return nil, nil, listErr
		}
		raw, mErr := json.Marshal(localFSListResult{
			Path:    target,
			Entries: entries,
		})
		return raw, nil, mErr
	case "read":
		return e.executeLocalFSRead(ctx, target, params)
	default:
		return nil, nil, fmt.Errorf("unsupported local_fs action %q", params.Action)
	}
}

func readSafeDirEntries(target string) ([]string, error) {
	fi, err := os.Lstat(target)
	if err != nil {
		return nil, err
	}
	if !fi.IsDir() {
		return nil, errors.New("local_fs.list target is not a directory")
	}
	dirEntries, err := os.ReadDir(target)
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(dirEntries))
	for _, entry := range dirEntries {
		names = append(names, entry.Name())
	}
	sort.Strings(names)
	return names, nil
}

func (e *NodeExecutor) executeLocalFSRead(
	ctx context.Context,
	target string,
	params ExecStartParams,
) (json.RawMessage, []ExecArtifactRef, error) {
	fi, err := os.Lstat(target)
	if err != nil {
		return nil, nil, err
	}
	isLink, linkErr := isSymlinkOrReparsePoint(target)
	if linkErr != nil {
		return nil, nil, linkErr
	}
	if isLink {
		return nil, nil, errors.New("symlink or NTFS junction is forbidden in local_fs.read")
	}
	if !fi.Mode().IsRegular() {
		return nil, nil, errors.New("local_fs.read requires a regular file")
	}
	if fi.Size() > LocalFSReadMaxBytes {
		return nil, nil, fmt.Errorf("file size (%d bytes) exceeds maximum local_fs.read limit (%d bytes)", fi.Size(), LocalFSReadMaxBytes)
	}

	root, err := os.OpenRoot(filepath.Dir(target))
	if err != nil {
		return nil, nil, err
	}
	defer func() {
		_ = root.Close()
	}()
	f, err := root.Open(filepath.Base(target))
	if err != nil {
		return nil, nil, err
	}
	defer func() {
		_ = f.Close()
	}()

	data, err := io.ReadAll(io.LimitReader(f, LocalFSReadMaxBytes+1))
	if err != nil {
		return nil, nil, err
	}
	if int64(len(data)) > LocalFSReadMaxBytes {
		return nil, nil, fmt.Errorf("file exceeds maximum local_fs.read limit (%d bytes)", LocalFSReadMaxBytes)
	}

	mimeType := params.Args.MimeType
	if mimeType == "" {
		mimeType = "application/octet-stream"
	}
	artifactRef, err := e.packageArtifact(ctx, filepath.Base(target), data, mimeType, params.EffectiveMaxInlineBytes())
	if err != nil {
		return nil, nil, err
	}
	raw, err := json.Marshal(localFSReadResult{
		Path:      target,
		SizeBytes: int64(len(data)),
	})
	return raw, []ExecArtifactRef{artifactRef}, err
}

func (e *NodeExecutor) packageArtifact(
	ctx context.Context,
	name string,
	data []byte,
	mimeType string,
	maxInlineBytes int,
) (ExecArtifactRef, error) {
	if maxInlineBytes > DefaultMaxInlineArtifactBytes {
		maxInlineBytes = DefaultMaxInlineArtifactBytes
	}
	ok, err := ShouldInlineArtifact(len(data), maxInlineBytes)
	if err != nil {
		return ExecArtifactRef{}, err
	}
	if ok {
		return BuildInlineArtifactRef(name, data, mimeType, maxInlineBytes)
	}
	if e.uploader == nil {
		return ExecArtifactRef{}, fmt.Errorf(
			"artifact %q (%d bytes) exceeds inline cap (%d bytes) and no HTTP uploader is configured",
			name,
			len(data),
			maxInlineBytes,
		)
	}
	return e.uploader(ctx, data, name, mimeType)
}
