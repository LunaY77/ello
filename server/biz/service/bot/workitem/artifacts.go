package workitem

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/query"
	"github.com/LunaY77/ello/server/biz/service/bot/memory"
	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/keylock"
	"github.com/LunaY77/ello/server/pkg/safefs"
)

const (
	// MaxArtifactSizeBytes caps registered work item artifact payloads at 50 MiB.
	MaxArtifactSizeBytes = 50 << 20

	artifactManifestFilename = ".manifest.json"
	maxArtifactWalkDepth     = 8
	maxArtifactListEntries   = 500
)

// ArtifactStore manages shared non-code deliverables under
// <itemsRoot>/<item_id>/artifacts/ using Go 1.25 os.OpenRoot containment,
// cross-platform symlink/NTFS-junction guards, and per-item keylock
// serialization for .manifest.json read-modify-write updates.
type ArtifactStore struct {
	baseDir string
	sandbox *memory.RootSandbox
	locks   *keylock.Map[string]
}

type artifactManifest struct {
	Entries map[string]artifactManifestEntry `json:"entries"`
}

type artifactManifestEntry struct {
	Label         string  `json:"label,omitempty"`
	Kind          string  `json:"kind,omitempty"`
	ProducerBotID *string `json:"producer_bot_id,omitempty"`
	ContentType   string  `json:"content_type,omitempty"`
	SHA256        string  `json:"sha256,omitempty"`
	UpdatedAt     string  `json:"updated_at,omitempty"`
}

// NewArtifactStore constructs an ArtifactStore rooted at itemsDir
// (typically ~/.ello/items).
func NewArtifactStore(itemsDir string) (*ArtifactStore, error) {
	sandbox, err := memory.NewRootSandbox(itemsDir)
	if err != nil {
		return nil, err
	}
	return &ArtifactStore{
		baseDir: filepath.Clean(itemsDir),
		sandbox: sandbox,
		locks:   keylock.New[string](),
	}, nil
}

func (s *ArtifactStore) lockManifest(safeItemID string) func() {
	if s.locks == nil {
		return func() {}
	}
	return s.locks.Lock(safeItemID)
}

// DirForItem returns the canonical absolute directory path
// <itemsRoot>/<item_id>/artifacts after validating itemID as a safe segment.
func (s *ArtifactStore) DirForItem(itemID string) (string, error) {
	safeItemID, err := memory.ValidateSafeSegment(strings.TrimSpace(itemID), "item_id")
	if err != nil {
		return "", err
	}
	return filepath.Join(s.baseDir, safeItemID, "artifacts"), nil
}

// EnsureDir creates <itemsRoot>/<item_id>/artifacts inside the os.Root sandbox
// and returns its absolute path.
func (s *ArtifactStore) EnsureDir(itemID string) (string, error) {
	safeItemID, err := memory.ValidateSafeSegment(strings.TrimSpace(itemID), "item_id")
	if err != nil {
		return "", err
	}
	if err := s.sandbox.EnsureDir(safeItemID + "/artifacts"); err != nil {
		return "", err
	}
	return filepath.Join(s.baseDir, safeItemID, "artifacts"), nil
}

// normalizeArtifactRelPath validates a forward-slash relative path inside
// items/<item_id>/artifacts/, rejecting traversal, Windows reserved names,
// NTFS ADS, trailing dots/spaces, and internal control filenames.
func normalizeArtifactRelPath(rawPath, rawFilename string) (string, error) {
	candidate := strings.TrimSpace(rawPath)
	if candidate == "" {
		candidate = strings.TrimSpace(rawFilename)
	}
	if candidate == "" {
		return "", errno.ValidationError.WithMessage("Artifact path or filename is required.")
	}
	if strings.ContainsRune(candidate, '\x00') {
		return "", errno.WorkspaceInvalidPath.WithMessage("Artifact path must not contain NUL bytes.")
	}
	if safefs.HasExtendedOrNTPrefix(candidate) {
		return "", errno.WorkspaceInvalidPath.WithMessage("Windows extended device prefix is forbidden.")
	}
	if safefs.IsWindowsDriveRelative(candidate) || (len(candidate) >= 2 && safefs.IsASCIIAlpha(candidate[0]) && candidate[1] == ':') {
		return "", errno.WorkspaceInvalidPath.WithMessage("Windows drive-relative path is forbidden.")
	}
	if strings.ContainsRune(candidate, ':') || safefs.HasNTFSADS(candidate) {
		return "", errno.WorkspaceInvalidPath.WithMessage("Colon or NTFS alternate data stream syntax is forbidden.")
	}
	if strings.HasPrefix(candidate, "/") || strings.HasPrefix(candidate, `\`) {
		return "", errno.WorkspaceInvalidPath.WithMessage("Artifact path must be relative to items/<item_id>/artifacts/.")
	}

	slash := strings.ReplaceAll(candidate, `\`, "/")
	rawSegs := strings.Split(slash, "/")
	if len(rawSegs) > maxArtifactWalkDepth {
		return "", errno.WorkspaceInvalidPath.WithMessage("Artifact relative path exceeds maximum directory depth.")
	}
	cleaned := make([]string, 0, len(rawSegs))
	for _, seg := range rawSegs {
		if seg == "" || seg == "." || seg == ".." {
			return "", errno.WorkspaceInvalidPath.WithMessage(fmt.Sprintf("Invalid artifact path segment %q.", seg))
		}
		if safefs.HasTrailingDotOrSpace(seg) || safefs.IsWindowsReservedDeviceName(seg) {
			return "", errno.WorkspaceInvalidPath.WithMessage(fmt.Sprintf("Forbidden artifact path segment %q.", seg))
		}
		cleaned = append(cleaned, seg)
	}
	base := cleaned[len(cleaned)-1]
	if base == artifactManifestFilename || strings.HasPrefix(base, ".tmp-") {
		return "", errno.WorkspaceInvalidPath.WithMessage(fmt.Sprintf("Artifact filename %q is reserved.", base))
	}
	return strings.Join(cleaned, "/"), nil
}

func (s *ArtifactStore) loadManifest(safeItemID string) artifactManifest {
	m := artifactManifest{Entries: make(map[string]artifactManifestEntry)}
	data, _, exists, err := s.sandbox.ReadRegularFile(safeItemID + "/artifacts/" + artifactManifestFilename)
	if err != nil || !exists || len(data) == 0 {
		return m
	}
	if err := json.Unmarshal(data, &m); err != nil || m.Entries == nil {
		m.Entries = make(map[string]artifactManifestEntry)
	}
	return m
}

func (s *ArtifactStore) saveManifest(safeItemID string, m artifactManifest) error {
	if m.Entries == nil {
		m.Entries = make(map[string]artifactManifestEntry)
	}
	raw, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal artifact manifest: %w", err)
	}
	_, err = s.sandbox.WriteFileAtomic(safeItemID+"/artifacts/"+artifactManifestFilename, raw)
	return err
}

// Register persists optional bytes into <item_id>/artifacts/<relPath> (or
// verifies an already-present regular file in artifacts/ or attachments/) and
// records its metadata in the item artifact manifest.
func (s *ArtifactStore) Register(
	ctx context.Context,
	itemID string,
	in RegisterArtifactInput,
	fallbackAttachments *AttachmentStore,
) (*ArtifactView, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	safeItemID, err := memory.ValidateSafeSegment(strings.TrimSpace(itemID), "item_id")
	if err != nil {
		return nil, err
	}
	relPath, err := normalizeArtifactRelPath(in.Path, in.Filename)
	if err != nil {
		return nil, err
	}

	var (
		data      []byte
		updatedAt string
		source    = ArtifactSourceArtifacts
	)
	if len(in.Data) > 0 {
		if len(in.Data) > MaxArtifactSizeBytes {
			return nil, errno.ValidationError.WithMessage(
				fmt.Sprintf("Artifact exceeds maximum size of %d bytes.", MaxArtifactSizeBytes),
			)
		}
		if err := s.sandbox.EnsureDir(safeItemID + "/artifacts"); err != nil {
			return nil, err
		}
		updatedAt, err = s.sandbox.WriteFileAtomic(safeItemID+"/artifacts/"+relPath, in.Data)
		if err != nil {
			return nil, err
		}
		data = in.Data
	} else {
		var exists bool
		data, updatedAt, exists, err = s.sandbox.ReadRegularFile(safeItemID + "/artifacts/" + relPath)
		if err != nil {
			return nil, err
		}
		if !exists && fallbackAttachments != nil && !strings.Contains(relPath, "/") {
			data, updatedAt, exists, err = fallbackAttachments.sandbox.ReadRegularFile(safeItemID + "/" + relPath)
			if err != nil {
				return nil, err
			}
			if exists {
				source = ArtifactSourceAttachments
			}
		}
		if !exists {
			return nil, errno.NotFound.WithMessage(
				fmt.Sprintf("Artifact %q was not found under items/%s/artifacts/.", relPath, safeItemID),
			)
		}
	}

	sum := sha256.Sum256(data)
	digest := hex.EncodeToString(sum[:])
	effectiveCT := classifySafeUploadMIME(path.Base(relPath), in.ContentType, data)

	unlock := s.lockManifest(safeItemID)
	defer unlock()

	manifest := s.loadManifest(safeItemID)
	entry := manifest.Entries[relPath]
	if lbl := strings.TrimSpace(in.Label); lbl != "" {
		entry.Label = lbl
	}
	if kind := strings.TrimSpace(in.Kind); kind != "" {
		entry.Kind = kind
	}
	if in.ProducerBotID != nil && strings.TrimSpace(*in.ProducerBotID) != "" {
		b := strings.TrimSpace(*in.ProducerBotID)
		entry.ProducerBotID = &b
	}
	entry.ContentType = effectiveCT
	entry.SHA256 = digest
	entry.UpdatedAt = updatedAt
	manifest.Entries[relPath] = entry
	if err := s.saveManifest(safeItemID, manifest); err != nil {
		return nil, err
	}

	return &ArtifactView{
		ItemID:        safeItemID,
		Path:          relPath,
		Filename:      path.Base(relPath),
		URI:           artifactURI(safeItemID, relPath, source),
		ContentType:   effectiveCT,
		SizeBytes:     int64(len(data)),
		SHA256:        digest,
		Label:         entry.Label,
		Kind:          entry.Kind,
		ProducerBotID: entry.ProducerBotID,
		Source:        source,
		UpdatedAt:     updatedAt,
	}, nil
}

// List enumerates all regular files under <item_id>/artifacts/ merged with
// manifest metadata and any readable files in fallback attachments/<item_id>/.
func (s *ArtifactStore) List(
	ctx context.Context,
	itemID string,
	fallbackAttachments *AttachmentStore,
) ([]ArtifactView, string, error) {
	if err := ctx.Err(); err != nil {
		return nil, "", err
	}
	safeItemID, err := memory.ValidateSafeSegment(strings.TrimSpace(itemID), "item_id")
	if err != nil {
		return nil, "", err
	}
	dirPath := filepath.Join(s.baseDir, safeItemID, "artifacts")
	unlock := s.lockManifest(safeItemID)
	manifest := s.loadManifest(safeItemID)
	unlock()
	seen := make(map[string]struct{})
	out := make([]ArtifactView, 0)

	if err := s.walkDir(ctx, safeItemID, "", 0, manifest, seen, &out); err != nil {
		return nil, dirPath, err
	}
	if fallbackAttachments != nil {
		entries, err := fallbackAttachments.sandbox.ListDirEntries(safeItemID)
		if err != nil {
			return nil, dirPath, err
		}
		for _, ent := range entries {
			if len(out) >= maxArtifactListEntries {
				break
			}
			name := ent.Name()
			if ent.IsDir() || ent.Type()&fs.ModeSymlink != 0 || strings.HasPrefix(name, ".") {
				continue
			}
			if _, dup := seen[name]; dup {
				continue
			}
			fi, err := ent.Info()
			if err != nil || !fi.Mode().IsRegular() {
				continue
			}
			meta := manifest.Entries[name]
			ct := meta.ContentType
			if ct == "" {
				ct = detectAttachmentContentType(name)
			}
			seen[name] = struct{}{}
			out = append(out, ArtifactView{
				ItemID:        safeItemID,
				Path:          name,
				Filename:      name,
				URI:           artifactURI(safeItemID, name, ArtifactSourceAttachments),
				ContentType:   ct,
				SizeBytes:     fi.Size(),
				SHA256:        meta.SHA256,
				Label:         meta.Label,
				Kind:          meta.Kind,
				ProducerBotID: meta.ProducerBotID,
				Source:        ArtifactSourceAttachments,
				UpdatedAt:     dal.FormatISO(fi.ModTime().UTC()),
			})
		}
	}

	slices.SortFunc(out, func(a, b ArtifactView) int {
		return cmp.Compare(a.Path, b.Path)
	})
	return out, dirPath, nil
}

func (s *ArtifactStore) walkDir(
	ctx context.Context,
	safeItemID, relSubdir string,
	depth int,
	manifest artifactManifest,
	seen map[string]struct{},
	out *[]ArtifactView,
) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if depth > maxArtifactWalkDepth || len(*out) >= maxArtifactListEntries {
		return nil
	}
	sandboxDir := safeItemID + "/artifacts"
	if relSubdir != "" {
		sandboxDir += "/" + relSubdir
	}
	entries, err := s.sandbox.ListDirEntries(sandboxDir)
	if err != nil {
		return err
	}
	for _, ent := range entries {
		if len(*out) >= maxArtifactListEntries {
			break
		}
		name := ent.Name()
		if name == artifactManifestFilename || strings.HasPrefix(name, ".tmp-") || ent.Type()&fs.ModeSymlink != 0 {
			continue
		}
		relPath := name
		if relSubdir != "" {
			relPath = relSubdir + "/" + name
		}
		if ent.IsDir() {
			if err := s.walkDir(ctx, safeItemID, relPath, depth+1, manifest, seen, out); err != nil {
				return err
			}
			continue
		}
		fi, err := ent.Info()
		if err != nil || !fi.Mode().IsRegular() {
			continue
		}
		meta := manifest.Entries[relPath]
		ct := meta.ContentType
		if ct == "" {
			ct = detectAttachmentContentType(relPath)
		}
		seen[relPath] = struct{}{}
		*out = append(*out, ArtifactView{
			ItemID:        safeItemID,
			Path:          relPath,
			Filename:      name,
			URI:           artifactURI(safeItemID, relPath, ArtifactSourceArtifacts),
			ContentType:   ct,
			SizeBytes:     fi.Size(),
			SHA256:        meta.SHA256,
			Label:         meta.Label,
			Kind:          meta.Kind,
			ProducerBotID: meta.ProducerBotID,
			Source:        ArtifactSourceArtifacts,
			UpdatedAt:     dal.FormatISO(fi.ModTime().UTC()),
		})
	}
	return nil
}

// Metadata returns read-only metadata (including SHA-256 and size) for a single
// artifact under items/<item_id>/artifacts/, falling back to attachments/<item_id>/.
func (s *ArtifactStore) Metadata(
	ctx context.Context,
	itemID, rawPath string,
	fallbackAttachments *AttachmentStore,
) (*ArtifactView, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	safeItemID, err := memory.ValidateSafeSegment(strings.TrimSpace(itemID), "item_id")
	if err != nil {
		return nil, err
	}
	relPath, err := normalizeArtifactRelPath(rawPath, "")
	if err != nil {
		return nil, err
	}
	unlock := s.lockManifest(safeItemID)
	manifest := s.loadManifest(safeItemID)
	unlock()
	meta := manifest.Entries[relPath]

	source := ArtifactSourceArtifacts
	data, updatedAt, exists, err := s.sandbox.ReadRegularFile(safeItemID + "/artifacts/" + relPath)
	if err != nil {
		return nil, err
	}
	if !exists && fallbackAttachments != nil && !strings.Contains(relPath, "/") {
		data, updatedAt, exists, err = fallbackAttachments.sandbox.ReadRegularFile(safeItemID + "/" + relPath)
		if err != nil {
			return nil, err
		}
		if exists {
			source = ArtifactSourceAttachments
		}
	}
	if !exists {
		return nil, errno.NotFound.WithMessage(fmt.Sprintf("Artifact %q was not found.", relPath))
	}
	digest := meta.SHA256
	if digest == "" {
		sum := sha256.Sum256(data)
		digest = hex.EncodeToString(sum[:])
	}
	ct := meta.ContentType
	if ct == "" {
		ct = classifySafeUploadMIME(path.Base(relPath), "", data)
	}
	return &ArtifactView{
		ItemID:        safeItemID,
		Path:          relPath,
		Filename:      path.Base(relPath),
		URI:           artifactURI(safeItemID, relPath, source),
		ContentType:   ct,
		SizeBytes:     int64(len(data)),
		SHA256:        digest,
		Label:         meta.Label,
		Kind:          meta.Kind,
		ProducerBotID: meta.ProducerBotID,
		Source:        source,
		UpdatedAt:     updatedAt,
	}, nil
}

// OpenRange opens an artifact inside <item_id>/artifacts/<relPath> for RFC 9110
// Range streaming.
func (s *ArtifactStore) OpenRange(ctx context.Context, itemID, rawPath, rangeHeader string) (*AttachmentRangeResult, error) {
	safeItemID, err := memory.ValidateSafeSegment(strings.TrimSpace(itemID), "item_id")
	if err != nil {
		return nil, err
	}
	relPath, err := normalizeArtifactRelPath(rawPath, "")
	if err != nil {
		return nil, err
	}
	as := &AttachmentStore{sandbox: s.sandbox}
	return as.OpenRange(ctx, safeItemID+"/artifacts/"+relPath, rangeHeader)
}

func artifactURI(itemID, relPath, source string) string {
	if source == ArtifactSourceAttachments {
		return "/v1/items/" + itemID + "/attachments/" + relPath
	}
	return "/v1/items/" + itemID + "/artifacts/" + relPath
}

// EnsureArtifactsDir creates and returns the shared artifact directory
// <dataDir>/items/<item_id>/artifacts for an existing work item.
func (s *Service) EnsureArtifactsDir(ctx context.Context, itemID string) (string, error) {
	if s.artifacts == nil {
		return "", errno.ServiceUnavailable.WithMessage("Artifact store is not configured.")
	}
	if _, err := s.loadReadRow(ctx, itemID); err != nil {
		return "", err
	}
	return s.artifacts.EnsureDir(itemID)
}

// RegisterArtifact writes optional bytes into items/<item_id>/artifacts/ or
// registers an existing file there, updating the item's updated_at timestamp.
func (s *Service) RegisterArtifact(ctx context.Context, itemID string, in RegisterArtifactInput) (*ArtifactView, error) {
	if s.artifacts == nil {
		return nil, errno.ServiceUnavailable.WithMessage("Artifact store is not configured.")
	}
	if _, err := s.loadReadRow(ctx, itemID); err != nil {
		return nil, err
	}
	view, err := s.artifacts.Register(ctx, itemID, in, s.attachments)
	if err != nil {
		return nil, err
	}
	now := s.db.NowISO()
	if err := s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		row, lErr := loadWorkItemOr404InTx(ctx, tx, itemID)
		if lErr != nil {
			return nil, lErr
		}
		return touchWorkItemUpdatedAtInTx(ctx, tx, row, now)
	}); err != nil {
		return nil, err
	}
	return view, nil
}

// ListArtifacts lists all shared deliverables under items/<item_id>/artifacts/
// together with readable files from attachments/<item_id>/.
func (s *Service) ListArtifacts(ctx context.Context, itemID string) (*ArtifactListResponse, error) {
	if _, err := s.loadReadRow(ctx, itemID); err != nil {
		return nil, err
	}
	return s.listArtifactsUnchecked(ctx, itemID)
}

func (s *Service) listArtifactsUnchecked(ctx context.Context, itemID string) (*ArtifactListResponse, error) {
	if s.artifacts == nil {
		return &ArtifactListResponse{
			ItemID:    itemID,
			Artifacts: []ArtifactView{},
		}, nil
	}
	entries, dirPath, err := s.artifacts.List(ctx, itemID, s.attachments)
	if err != nil {
		return nil, err
	}
	if entries == nil {
		entries = []ArtifactView{}
	}
	return &ArtifactListResponse{
		ItemID:       itemID,
		ArtifactsDir: dirPath,
		Artifacts:    entries,
	}, nil
}

// GetArtifactMetadata returns read-only metadata for a single artifact under
// items/<item_id>/artifacts/ (with fallback to attachments/<item_id>/).
func (s *Service) GetArtifactMetadata(ctx context.Context, itemID, relPath string) (*ArtifactView, error) {
	if s.artifacts == nil {
		return nil, errno.ServiceUnavailable.WithMessage("Artifact store is not configured.")
	}
	if _, err := s.loadReadRow(ctx, itemID); err != nil {
		return nil, err
	}
	return s.artifacts.Metadata(ctx, itemID, relPath, s.attachments)
}

// OpenArtifactRange opens an artifact under items/<item_id>/artifacts/<relPath>
// (falling back to attachments/<item_id>/<relPath>) with RFC 9110 Range support.
func (s *Service) OpenArtifactRange(ctx context.Context, itemID, relPath, rangeHeader string) (*AttachmentRangeResult, error) {
	if _, err := s.loadReadRow(ctx, itemID); err != nil {
		return nil, err
	}
	if s.artifacts != nil {
		res, err := s.artifacts.OpenRange(ctx, itemID, relPath, rangeHeader)
		if err == nil {
			return res, nil
		}
		if !errors.Is(err, os.ErrNotExist) && !errors.Is(err, errno.NotFound) {
			return nil, err
		}
	}
	if s.attachments != nil && !strings.Contains(strings.ReplaceAll(relPath, `\`, "/"), "/") {
		return s.attachments.OpenRange(ctx, itemID+"/"+relPath, rangeHeader)
	}
	return nil, errno.NotFound.WithMessage(fmt.Sprintf("Artifact %q was not found.", relPath))
}
