// Package memory manages per-Bot SOUL.md documents, per-Bot and per-Project
// Markdown topic files, internal agent memory search/read/write endpoints, and
// snapshot-backed Memory Tidy with atomic rollback.
//
// Security and concurrency invariants:
//   - All filesystem access is strictly confined inside a RootSandbox backed by
//     Go 1.25 os.OpenRoot and pkg/safefs symlink/NTFS-junction validation.
//   - Per-Bot and per-Project writes serialize through a reference-counted
//     pkg/keylock.Map so concurrent mutations cannot corrupt MEMORY.md indexes
//     while idle lock entries are automatically reclaimed.
//   - SOUL.md updates use 16-hex SHA-256 strong ETag optimistic locking, and
//     topic updates/deletes use 12-hex SHA-256 revision locking.
package memory

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strings"

	"gorm.io/gorm"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/keylock"
)

// CandidatePublisher surfaces inferred memory candidates discovered by Memory
// Tidy (for example as pending memory_candidate Inbox items) without coupling
// package memory directly to package inbox.
type CandidatePublisher interface {
	PublishMemoryCandidate(ctx context.Context, botID string, sessionID *string, candidate InferredCandidate) error
}

// Option configures optional dependencies on Service.
type Option func(*Service)

// WithCandidatePublisher attaches an inferred memory candidate publisher.
func WithCandidatePublisher(p CandidatePublisher) Option {
	return func(s *Service) {
		s.candidatePublisher = p
	}
}

// Service coordinates Bot SOUL.md, Bot/Project Markdown topic memory,
// internal agent memory bridge operations, and snapshot-backed Memory Tidy.
type Service struct {
	db                 *dal.DBPair
	sandbox            *RootSandbox
	maxSnapshots       int
	logger             *slog.Logger
	locks              *keylock.Map[string]
	candidatePublisher CandidatePublisher
}

// NewService constructs a Service anchored to homeDir via os.OpenRoot.
func NewService(db *dal.DBPair, homeDir string, logger *slog.Logger, opts ...Option) (*Service, error) {
	if db == nil {
		return nil, errno.InternalError.WithMessage("database pair is required")
	}
	sandbox, err := NewRootSandbox(homeDir)
	if err != nil {
		return nil, err
	}
	if logger == nil {
		logger = slog.Default()
	}
	s := &Service{
		db:           db,
		sandbox:      sandbox,
		maxSnapshots: DefaultMaxTidySnapshots,
		logger:       logger,
		locks:        keylock.New[string](),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(s)
		}
	}
	return s, nil
}

// SetMaxSnapshots overrides the number of retained tidy snapshots per Bot (minimum 1).
func (s *Service) SetMaxSnapshots(max int) {
	if max >= 1 {
		s.maxSnapshots = max
	}
}

// SetCandidatePublisher replaces the inferred memory candidate publisher.
func (s *Service) SetCandidatePublisher(p CandidatePublisher) {
	s.candidatePublisher = p
}

// EnsureBotLayout creates $ELLO_HOME/bots/<bot_id>/{memory,memory/inferred,snapshots,workspace}
// and initializes missing SOUL.md / MEMORY.md strictly inside os.OpenRoot, returning the SOUL ETag.
func (s *Service) EnsureBotLayout(ctx context.Context, botID, initialSoul string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	rootRel, err := botRootRel(botID)
	if err != nil {
		return "", err
	}
	for _, dir := range []string{
		rootRel + "/memory/inferred",
		rootRel + "/snapshots",
		rootRel + "/workspace",
	} {
		if err := s.sandbox.EnsureDir(dir); err != nil {
			return "", err
		}
	}

	soulRel := rootRel + "/" + SoulFilename
	existingSoul, _, soulExists, err := s.sandbox.ReadRegularFile(soulRel)
	if err != nil {
		return "", err
	}
	var soulETag string
	if !soulExists {
		soulBytes := []byte(initialSoul)
		if _, err := s.sandbox.WriteFileAtomic(soulRel, soulBytes); err != nil {
			return "", err
		}
		soulETag = ComputeETag(soulBytes)
	} else {
		soulETag = ComputeETag(existingSoul)
	}

	indexRel := rootRel + "/" + MemoryIndexFilename
	_, _, indexExists, err := s.sandbox.ReadRegularFile(indexRel)
	if err != nil {
		return "", err
	}
	if !indexExists {
		if _, err := s.sandbox.WriteFileAtomic(indexRel, []byte(DefaultMemoryIndexContent)); err != nil {
			return "", err
		}
	}
	return soulETag, nil
}

// ReadSoul reads a Bot's SOUL.md document and 16-hex strong ETag through os.OpenRoot.
func (s *Service) ReadSoul(ctx context.Context, botID string) (*SoulDocument, error) {
	botRow, err := s.requireBot(ctx, botID)
	if err != nil {
		return nil, err
	}
	rootRel, err := botRootRel(botID)
	if err != nil {
		return nil, err
	}
	raw, updatedAt, exists, err := s.sandbox.ReadRegularFile(rootRel + "/" + SoulFilename)
	if err != nil {
		return nil, err
	}
	if !exists {
		emptyETag := ComputeETag(nil)
		emptySHA := ComputeSHA256(nil)
		return &SoulDocument{
			BotID:     botID,
			Content:   "",
			ETag:      emptyETag,
			Revision:  emptyETag,
			SHA256:    emptySHA,
			UpdatedAt: botRow.UpdatedAt,
		}, nil
	}
	etag := ComputeETag(raw)
	return &SoulDocument{
		BotID:     botID,
		Content:   string(raw),
		ETag:      etag,
		Revision:  etag,
		SHA256:    ComputeSHA256(raw),
		UpdatedAt: updatedAt,
	}, nil
}

// WriteSoul atomically updates SOUL.md under strong ETag optimistic locking
// (returning errno.EtagConflict 409 on mismatch) and updates bots.soul_revision.
func (s *Service) WriteSoul(ctx context.Context, botID, content, expectedETag string) (*SoulDocument, error) {
	botRow, err := s.requireBot(ctx, botID)
	if err != nil {
		return nil, err
	}
	rootRel, err := botRootRel(botID)
	if err != nil {
		return nil, err
	}

	unlock := s.locks.Lock("bot:" + botID)
	newETag, updatedAt, changed, writeErr := s.writeSoulLocked(rootRel, content, expectedETag)
	unlock()
	if writeErr != nil {
		return nil, writeErr
	}

	if changed || botRow.SoulRevision != newETag {
		if err := s.persistBotSoulRevision(ctx, botID, newETag); err != nil {
			return nil, err
		}
	}

	return &SoulDocument{
		BotID:     botID,
		Content:   content,
		ETag:      newETag,
		Revision:  newETag,
		SHA256:    ComputeSHA256([]byte(content)),
		UpdatedAt: updatedAt,
	}, nil
}

// WriteSoulBySHA256 atomically updates SOUL.md after checking expectedBaseSHA256
// (unless force is true), returning 409 REVISION_CONFLICT when the underlying
// SOUL.md has drifted since the diff proposal was created.
func (s *Service) WriteSoulBySHA256(
	ctx context.Context,
	botID, content, expectedBaseSHA256 string,
	force bool,
) (*SoulDocument, error) {
	botRow, err := s.requireBot(ctx, botID)
	if err != nil {
		return nil, err
	}
	rootRel, err := botRootRel(botID)
	if err != nil {
		return nil, err
	}

	unlock := s.locks.Lock("bot:" + botID)
	newETag, newSHA, updatedAt, changed, writeErr := s.writeSoulBySHA256Locked(rootRel, content, expectedBaseSHA256, force)
	unlock()
	if writeErr != nil {
		return nil, writeErr
	}

	if changed || botRow.SoulRevision != newETag {
		if err := s.persistBotSoulRevision(ctx, botID, newETag); err != nil {
			return nil, err
		}
	}

	return &SoulDocument{
		BotID:     botID,
		Content:   content,
		ETag:      newETag,
		Revision:  newETag,
		SHA256:    newSHA,
		UpdatedAt: updatedAt,
	}, nil
}

// LockBotSoul acquires the per-Bot memory/SOUL mutex and returns its unlock func.
// Satisfies inbox.SoulEditTxApplier for zero-TOCTOU SOUL.md approval commits.
func (s *Service) LockBotSoul(botID string) func() {
	return s.locks.Lock("bot:" + botID)
}

// SnapshotSoulLocked reads the current SOUL.md bytes, existence, SHA-256, and
// strong ETag while the caller holds LockBotSoul(botID).
func (s *Service) SnapshotSoulLocked(botID string) (oldBytes []byte, existed bool, currentSHA, currentETag string, err error) {
	rootRel, err := botRootRel(botID)
	if err != nil {
		return nil, false, "", "", err
	}
	raw, _, exists, err := s.sandbox.ReadRegularFile(rootRel + "/" + SoulFilename)
	if err != nil {
		return nil, false, "", "", err
	}
	return raw, exists, ComputeSHA256(raw), ComputeETag(raw), nil
}

// WriteSoulDiskLocked atomically writes content to SOUL.md while the caller
// holds LockBotSoul(botID) and returns the resulting ETag and SHA-256 digest.
func (s *Service) WriteSoulDiskLocked(botID string, content []byte) (newETag, newSHA string, err error) {
	rootRel, err := botRootRel(botID)
	if err != nil {
		return "", "", err
	}
	if _, err := s.sandbox.WriteFileAtomic(rootRel+"/"+SoulFilename, content); err != nil {
		return "", "", err
	}
	return ComputeETag(content), ComputeSHA256(content), nil
}

// RestoreSoulDiskLocked restores SOUL.md to its pre-transaction disk content
// (or removes it when it did not previously exist) on SQLite commit failure.
func (s *Service) RestoreSoulDiskLocked(botID string, prevBytes []byte, existed bool) error {
	rootRel, err := botRootRel(botID)
	if err != nil {
		return err
	}
	soulRel := rootRel + "/" + SoulFilename
	if !existed {
		if rmErr := s.sandbox.RemoveRegularFile(soulRel); rmErr != nil && !os.IsNotExist(rmErr) {
			return rmErr
		}
		return nil
	}
	_, err = s.sandbox.WriteFileAtomic(soulRel, prevBytes)
	return err
}

func (s *Service) persistBotSoulRevision(ctx context.Context, botID, newETag string) error {
	now := s.db.NowISO()
	return s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		cur, err := tx.Bot.WithContext(ctx).Where(tx.Bot.ID.Eq(botID)).First()
		if err != nil {
			return nil, err
		}
		nextRev := cur.Revision + 1
		if _, err := tx.Bot.WithContext(ctx).
			Where(tx.Bot.ID.Eq(botID)).
			UpdateSimple(
				tx.Bot.SoulRevision.Value(newETag),
				tx.Bot.Revision.Value(nextRev),
				tx.Bot.UpdatedAt.Value(now),
			); err != nil {
			return nil, err
		}
		return []dal.OutboxEvent{{
			Entity:   "bot",
			Action:   dal.ChangeActionUpdated,
			EntityID: botID,
			Scope:    map[string]string{"bot_id": botID},
			Revision: &nextRev,
			Patch:    botSoulPatch{SoulRevision: newETag, ETag: newETag},
		}}, nil
	})
}

func (s *Service) writeSoulBySHA256Locked(
	rootRel, content, expectedBaseSHA256 string,
	force bool,
) (newETag, newSHA, updatedAt string, changed bool, err error) {
	soulRel := rootRel + "/" + SoulFilename
	currentBytes, currentUpdatedAt, exists, err := s.sandbox.ReadRegularFile(soulRel)
	if err != nil {
		return "", "", "", false, err
	}
	currentSHA := ComputeSHA256(currentBytes)
	wantSHA := strings.TrimSpace(expectedBaseSHA256)
	if !force && wantSHA != "" && currentSHA != wantSHA {
		return "", "", "", false, errno.RevisionConflict.WithMessage(
			fmt.Sprintf("SOUL.md changed since proposal (expected base_sha256 %q, current %q).", wantSHA, currentSHA),
		).WithDetails(map[string]string{
			"expected_sha256": wantSHA,
			"current_sha256":  currentSHA,
		})
	}
	newBytes := []byte(content)
	newETag = ComputeETag(newBytes)
	newSHA = ComputeSHA256(newBytes)
	if exists && string(newBytes) == string(currentBytes) {
		return newETag, newSHA, currentUpdatedAt, false, nil
	}
	updatedAt, err = s.sandbox.WriteFileAtomic(soulRel, newBytes)
	if err != nil {
		return "", "", "", false, err
	}
	return newETag, newSHA, updatedAt, true, nil
}

func (s *Service) writeSoulLocked(rootRel, content, expectedETag string) (newETag, updatedAt string, changed bool, err error) {
	soulRel := rootRel + "/" + SoulFilename
	currentBytes, currentUpdatedAt, exists, err := s.sandbox.ReadRegularFile(soulRel)
	if err != nil {
		return "", "", false, err
	}
	currentETag := ComputeETag(currentBytes)
	if currentETag != expectedETag {
		return "", "", false, errno.EtagConflict.WithMessage(
			fmt.Sprintf("SOUL.md ETag mismatch: expected %q, current %q.", expectedETag, currentETag),
		).WithDetails(map[string]string{
			"expected_etag": expectedETag,
			"current_etag":  currentETag,
		})
	}
	newBytes := []byte(content)
	newETag = ComputeETag(newBytes)
	if exists && string(newBytes) == string(currentBytes) {
		return newETag, currentUpdatedAt, false, nil
	}
	updatedAt, err = s.sandbox.WriteFileAtomic(soulRel, newBytes)
	if err != nil {
		return "", "", false, err
	}
	return newETag, updatedAt, true, nil
}

// GetMemoryStats collects lightweight topic, manual, problem, inferred, and
// latest tidy run statistics without loading topic bodies.
func (s *Service) GetMemoryStats(ctx context.Context, botID string) (Stats, error) {
	if _, err := s.requireBot(ctx, botID); err != nil {
		return Stats{}, err
	}
	rootRel, err := botRootRel(botID)
	if err != nil {
		return Stats{}, err
	}
	topics, problems, err := listTopicsInSandboxDir(s.sandbox, rootRel+"/memory", true)
	if err != nil {
		return Stats{}, err
	}
	manualCount := 0
	for _, t := range topics {
		if t.Maintenance == MaintenanceManual {
			manualCount++
		}
	}
	inferredCount, err := countInferredFilesInSandbox(s.sandbox, rootRel+"/memory/inferred")
	if err != nil {
		return Stats{}, err
	}
	latestRun, hasLatest, err := s.latestTidyRun(ctx, botID)
	if err != nil {
		return Stats{}, err
	}
	var latest *TidyRunView
	if hasLatest {
		latest = &latestRun
	}
	return Stats{
		TopicCount:       len(topics),
		ManualTopicCount: manualCount,
		ProblemCount:     len(problems),
		InferredCount:    inferredCount,
		LastTidyRun:      latest,
	}, nil
}

// ListBotMemory returns a cursor-paginated listing of a Bot's memory topics.
func (s *Service) ListBotMemory(
	ctx context.Context,
	botID, cursor string,
	limit int,
	includeManual bool,
) (*ListView, error) {
	if _, err := s.requireBot(ctx, botID); err != nil {
		return nil, err
	}
	rootRel, err := botRootRel(botID)
	if err != nil {
		return nil, err
	}
	topics, problems, err := listTopicsInSandboxDir(s.sandbox, rootRel+"/memory", includeManual)
	if err != nil {
		return nil, err
	}
	allItems := make([]TopicItem, len(topics))
	for i, t := range topics {
		allItems[i] = toTopicItem(t, BotURI(botID, t.Name))
	}
	page, nextCursor, hasMore, err := paginateTopicItems(allItems, cursor, limit)
	if err != nil {
		return nil, err
	}
	inferredCount, err := countInferredFilesInSandbox(s.sandbox, rootRel+"/memory/inferred")
	if err != nil {
		return nil, err
	}
	latestRun, hasLatest, err := s.latestTidyRun(ctx, botID)
	if err != nil {
		return nil, err
	}
	var latest *TidyRunView
	if hasLatest {
		latest = &latestRun
	}
	if problems == nil {
		problems = []ProblemItem{}
	}
	return &ListView{
		BotID:         botID,
		Items:         page,
		NextCursor:    nextCursor,
		HasMore:       hasMore,
		Problems:      problems,
		InferredCount: inferredCount,
		LatestTidyRun: latest,
	}, nil
}

// GetBotTopic reads a single Bot memory topic file via os.OpenRoot.
func (s *Service) GetBotTopic(ctx context.Context, botID, topic string) (*TopicDetail, error) {
	if _, err := s.requireBot(ctx, botID); err != nil {
		return nil, err
	}
	rootRel, err := botRootRel(botID)
	if err != nil {
		return nil, err
	}
	parsed, err := readTopicInSandboxDir(s.sandbox, rootRel+"/memory", topic)
	if err != nil {
		return nil, err
	}
	d := toTopicDetail(parsed, BotURI(botID, parsed.Name))
	return &d, nil
}

// PutBotTopic creates or updates a Bot memory topic under optimistic locking
// and atomically updates the Bot's top-level MEMORY.md index.
func (s *Service) PutBotTopic(ctx context.Context, botID, topic string, in PutTopicInput) (*TopicDetail, error) {
	if _, err := s.requireBot(ctx, botID); err != nil {
		return nil, err
	}
	if err := ValidateTopicName(topic); err != nil {
		return nil, err
	}
	rootRel, err := botRootRel(botID)
	if err != nil {
		return nil, err
	}
	if _, err := s.EnsureBotLayout(ctx, botID, ""); err != nil {
		return nil, err
	}

	unlock := s.locks.Lock("bot:" + botID)
	loaded, _, wErr := writeTopicInSandboxDir(s.sandbox, rootRel+"/memory", TopicDraft{
		Name:        topic,
		Description: in.Description,
		Type:        in.Type,
		Body:        in.Body,
		Maintenance: in.Maintenance,
	}, in.ExpectedRevision, false)
	if wErr == nil {
		if rmErr := s.sandbox.RemoveRegularFile(rootRel + "/memory/inferred/" + topic + ".md"); rmErr != nil && !errors.Is(rmErr, os.ErrNotExist) {
			s.logger.WarnContext(ctx, "memory: failed to clean up promoted inferred topic file",
				"bot_id", botID, "topic", topic, "error", rmErr)
		}
		_, wErr = rebuildIndexInSandboxDir(s.sandbox, rootRel+"/memory", rootRel+"/"+MemoryIndexFilename)
	}
	unlock()
	if wErr != nil {
		return nil, wErr
	}

	d := toTopicDetail(loaded, BotURI(botID, topic))
	s.emitMemoryChange(ctx, BotURI(botID, topic), dal.ChangeActionUpdated, map[string]string{"bot_id": botID}, memoryChangePatch{
		Scope:    "bot",
		Topic:    topic,
		URI:      d.URI,
		Revision: d.Revision,
	})
	return &d, nil
}

// DeleteBotTopic removes a Bot memory topic under optimistic revision locking
// and rebuilds MEMORY.md.
func (s *Service) DeleteBotTopic(ctx context.Context, botID, topic, expectedRevision string) error {
	if _, err := s.requireBot(ctx, botID); err != nil {
		return err
	}
	if err := ValidateTopicName(topic); err != nil {
		return err
	}
	rootRel, err := botRootRel(botID)
	if err != nil {
		return err
	}

	unlock := s.locks.Lock("bot:" + botID)
	err = deleteTopicInSandboxDir(s.sandbox, rootRel+"/memory", topic, expectedRevision, false)
	if err == nil {
		_, err = rebuildIndexInSandboxDir(s.sandbox, rootRel+"/memory", rootRel+"/"+MemoryIndexFilename)
	}
	unlock()
	if err == nil {
		s.emitMemoryChange(ctx, BotURI(botID, topic), dal.ChangeActionDeleted, map[string]string{"bot_id": botID}, memoryChangePatch{
			Scope: "bot",
			Topic: topic,
			URI:   BotURI(botID, topic),
		})
	}
	return err
}

// ListProjectMemory returns a cursor-paginated listing of shared project memory topics.
func (s *Service) ListProjectMemory(
	ctx context.Context,
	projectID, cursor string,
	limit int,
	includeManual bool,
) (*ProjectListView, error) {
	if err := s.requireProject(ctx, projectID); err != nil {
		return nil, err
	}
	memRel, err := projectMemRel(projectID)
	if err != nil {
		return nil, err
	}
	topics, problems, err := listTopicsInSandboxDir(s.sandbox, memRel, includeManual)
	if err != nil {
		return nil, err
	}
	allItems := make([]TopicItem, len(topics))
	for i, t := range topics {
		allItems[i] = toTopicItem(t, ProjectURI(projectID, t.Name))
	}
	page, nextCursor, hasMore, err := paginateTopicItems(allItems, cursor, limit)
	if err != nil {
		return nil, err
	}
	if problems == nil {
		problems = []ProblemItem{}
	}
	return &ProjectListView{
		ProjectID:  projectID,
		Items:      page,
		NextCursor: nextCursor,
		HasMore:    hasMore,
		Problems:   problems,
	}, nil
}

// GetProjectTopic reads a single shared project memory topic via os.OpenRoot.
func (s *Service) GetProjectTopic(ctx context.Context, projectID, topic string) (*TopicDetail, error) {
	if err := s.requireProject(ctx, projectID); err != nil {
		return nil, err
	}
	memRel, err := projectMemRel(projectID)
	if err != nil {
		return nil, err
	}
	parsed, err := readTopicInSandboxDir(s.sandbox, memRel, topic)
	if err != nil {
		return nil, err
	}
	d := toTopicDetail(parsed, ProjectURI(projectID, parsed.Name))
	return &d, nil
}

// PutProjectTopic creates or updates a shared project memory topic via os.OpenRoot.
func (s *Service) PutProjectTopic(ctx context.Context, projectID, topic string, in PutTopicInput) (*TopicDetail, error) {
	if err := s.requireProject(ctx, projectID); err != nil {
		return nil, err
	}
	if err := ValidateTopicName(topic); err != nil {
		return nil, err
	}
	memRel, err := projectMemRel(projectID)
	if err != nil {
		return nil, err
	}

	unlock := s.locks.Lock("project:" + projectID)
	defer unlock()

	if err := s.sandbox.EnsureDir(memRel); err != nil {
		return nil, err
	}
	loaded, _, err := writeTopicInSandboxDir(s.sandbox, memRel, TopicDraft{
		Name:        topic,
		Description: in.Description,
		Type:        in.Type,
		Body:        in.Body,
		Maintenance: in.Maintenance,
	}, in.ExpectedRevision, false)
	if err != nil {
		return nil, err
	}
	if _, err := rebuildIndexInSandboxDir(s.sandbox, memRel, ""); err != nil {
		return nil, err
	}
	d := toTopicDetail(loaded, ProjectURI(projectID, topic))
	s.emitMemoryChange(ctx, ProjectURI(projectID, topic), dal.ChangeActionUpdated, map[string]string{"project_id": projectID}, memoryChangePatch{
		Scope:    "project",
		Topic:    topic,
		URI:      d.URI,
		Revision: d.Revision,
	})
	return &d, nil
}

// DeleteProjectTopic deletes a shared project memory topic under optimistic locking.
func (s *Service) DeleteProjectTopic(ctx context.Context, projectID, topic, expectedRevision string) error {
	if err := s.requireProject(ctx, projectID); err != nil {
		return err
	}
	memRel, err := projectMemRel(projectID)
	if err != nil {
		return err
	}

	unlock := s.locks.Lock("project:" + projectID)
	defer unlock()

	if err := deleteTopicInSandboxDir(s.sandbox, memRel, topic, expectedRevision, false); err != nil {
		return err
	}
	if _, err := rebuildIndexInSandboxDir(s.sandbox, memRel, ""); err != nil {
		return err
	}
	s.emitMemoryChange(ctx, ProjectURI(projectID, topic), dal.ChangeActionDeleted, map[string]string{"project_id": projectID}, memoryChangePatch{
		Scope: "project",
		Topic: topic,
		URI:   ProjectURI(projectID, topic),
	})
	return nil
}

// ResolveInternalScope strictly enforces fail-closed scope resolution:
// "personal" is rejected (never downgraded), "project" requires an active
// projectID in the Run token scope, and "bot" (or empty) targets Bot memory.
func ResolveInternalScope(rawScope string, projectID *string) (scope, resolvedProjectID string, err error) {
	s := strings.ToLower(strings.TrimSpace(rawScope))
	if s == "" {
		s = "bot"
	}
	switch s {
	case "bot":
		return "bot", "", nil
	case "project":
		if projectID == nil || strings.TrimSpace(*projectID) == "" {
			return "", "", errno.InvalidRequest.WithMessage("Memory scope 'project' requires an active project_id in the run context.")
		}
		return "project", strings.TrimSpace(*projectID), nil
	case "personal":
		return "", "", errno.InvalidRequest.WithMessage("Memory scope 'personal' is not supported; use 'bot' or 'project'.")
	default:
		return "", "", errno.InvalidRequest.WithMessage(fmt.Sprintf("Unsupported memory scope: %q", strings.TrimSpace(rawScope)))
	}
}

// PublicSearchInput carries parameters for POST /v1/memory/search. When
// IsAgentCaller is true, searches are confined to CallerBotID and authorized
// projects validated via CheckProjectOK.
type PublicSearchInput struct {
	Query          string
	Limit          int
	Scope          string
	BotID          string
	ProjectID      string
	IsAgentCaller  bool
	CallerBotID    string
	CallerProject  *string
	CheckProjectOK func(ctx context.Context, projectID string) error
}

// PublicSearch resolves caller scope boundaries and defaults for public memory
// search before delegating to InternalSearch.
func (s *Service) PublicSearch(ctx context.Context, in PublicSearchInput) (*InternalSearchResult, error) {
	rawScope := strings.TrimSpace(in.Scope)
	reqBotID := strings.TrimSpace(in.BotID)
	reqProjectID := strings.TrimSpace(in.ProjectID)

	var (
		botID     string
		projectID *string
	)
	if in.IsAgentCaller {
		callerBotID := strings.TrimSpace(in.CallerBotID)
		if callerBotID == "" {
			return nil, errno.Forbidden.WithMessage("Authenticated agent run scope is required.")
		}
		if reqBotID != "" && reqBotID != callerBotID {
			return nil, errno.Forbidden.WithMessage("Agent run callers may not search another Bot's memory.")
		}
		botID = callerBotID
		projectID = in.CallerProject
		if reqProjectID != "" {
			if in.CheckProjectOK == nil {
				return nil, errno.Forbidden.WithMessage("Project is outside the calling Bot's authorized project scope.")
			}
			if err := in.CheckProjectOK(ctx, reqProjectID); err != nil {
				return nil, err
			}
			projectID = &reqProjectID
		}
	} else {
		botID = reqBotID
		if reqProjectID != "" {
			projectID = &reqProjectID
		}
		if rawScope == "" {
			if projectID != nil && botID == "" {
				rawScope = "project"
			} else {
				rawScope = "bot"
			}
		}
		if rawScope == "bot" && botID == "" {
			return nil, errno.ValidationError.WithMessage("bot_id is required when searching bot memory scope.")
		}
	}

	return s.InternalSearch(ctx, botID, projectID, in.Query, in.Limit, rawScope)
}

// InternalSearch searches topics visible to the calling Run in the requested
// scope across topic names, descriptions, types, and Markdown bodies, returning
// both structured topic metadata (Items) and matching excerpt snippets (Hits).
func (s *Service) InternalSearch(
	ctx context.Context,
	botID string,
	projectID *string,
	queryText string,
	limit int,
	rawScope string,
) (*InternalSearchResult, error) {
	scope, pid, err := ResolveInternalScope(rawScope, projectID)
	if err != nil {
		return nil, err
	}
	if limit <= 0 {
		limit = 10
	}
	if limit > 50 {
		limit = 50
	}
	var (
		topics []*parsedTopicFile
		uriFn  func(string) string
	)
	if scope == "project" {
		if rErr := s.requireProject(ctx, pid); rErr != nil {
			return nil, rErr
		}
		memRel, relErr := projectMemRel(pid)
		if relErr != nil {
			return nil, relErr
		}
		topics, _, err = listTopicsInSandboxDir(s.sandbox, memRel, true)
		if err != nil {
			return nil, err
		}
		uriFn = func(name string) string { return ProjectURI(pid, name) }
	} else {
		if _, rErr := s.requireBot(ctx, botID); rErr != nil {
			return nil, rErr
		}
		rootRel, relErr := botRootRel(botID)
		if relErr != nil {
			return nil, relErr
		}
		topics, _, err = listTopicsInSandboxDir(s.sandbox, rootRel+"/memory", true)
		if err != nil {
			return nil, err
		}
		uriFn = func(name string) string { return BotURI(botID, name) }
	}

	needle := strings.ToLower(strings.TrimSpace(queryText))
	matches := make([]InternalSearchItem, 0, min(len(topics), limit))
	hits := make([]InternalSearchHit, 0, min(len(topics), limit))
	for _, t := range topics {
		score, matched := scoreMemoryTopicMatch(t, needle)
		if !matched {
			continue
		}
		uri := uriFn(t.Name)
		matches = append(matches, InternalSearchItem{
			Topic:       t.Name,
			Description: t.Description,
			Type:        string(t.Type),
			Revision:    t.Revision,
			URI:         uri,
			Scope:       scope,
		})
		hits = append(hits, InternalSearchHit{
			Path:    uri,
			Snippet: extractMemorySearchSnippet(t, needle),
			Score:   score,
		})
		if len(matches) >= limit {
			break
		}
	}
	return &InternalSearchResult{OK: true, Scope: scope, Items: matches, Hits: hits}, nil
}

func scoreMemoryTopicMatch(t *parsedTopicFile, needle string) (float64, bool) {
	if needle == "" {
		return 1.0, true
	}
	if strings.Contains(strings.ToLower(t.Name), needle) {
		return 1.0, true
	}
	if strings.Contains(strings.ToLower(t.Description), needle) {
		return 0.9, true
	}
	if strings.Contains(strings.ToLower(string(t.Type)), needle) {
		return 0.8, true
	}
	if strings.Contains(strings.ToLower(t.Body), needle) {
		return 0.7, true
	}
	return 0, false
}

func extractMemorySearchSnippet(t *parsedTopicFile, needle string) string {
	const maxRunes = 180
	if needle != "" {
		for _, line := range strings.Split(t.Body, "\n") {
			trimmed := strings.TrimSpace(line)
			if trimmed != "" && strings.Contains(strings.ToLower(trimmed), needle) {
				return truncateMemorySnippet(trimmed, maxRunes)
			}
		}
	}
	if desc := strings.TrimSpace(t.Description); desc != "" {
		return truncateMemorySnippet(desc, maxRunes)
	}
	return truncateMemorySnippet(extractMemoryDescription(t.Body, t.Name), maxRunes)
}

func truncateMemorySnippet(text string, maxRunes int) string {
	runes := []rune(strings.TrimSpace(text))
	if len(runes) <= maxRunes {
		return string(runes)
	}
	return string(runes[:maxRunes]) + "..."
}

// InternalRead reads a full topic visible to the calling Run in the requested scope.
func (s *Service) InternalRead(
	ctx context.Context,
	botID string,
	projectID *string,
	topic, rawScope string,
) (*InternalReadResult, error) {
	scope, pid, err := ResolveInternalScope(rawScope, projectID)
	if err != nil {
		return nil, err
	}
	var detail *TopicDetail
	if scope == "project" {
		detail, err = s.GetProjectTopic(ctx, pid, topic)
	} else {
		detail, err = s.GetBotTopic(ctx, botID, topic)
	}
	if err != nil {
		return nil, err
	}
	return &InternalReadResult{
		OK:    true,
		Scope: scope,
		Topic: topic,
		Data: InternalReadData{
			Topic:       detail.Name,
			Description: detail.Description,
			Type:        string(detail.Type),
			Body:        detail.Body,
			Revision:    detail.Revision,
			Maintenance: string(detail.Maintenance),
			URI:         detail.URI,
			Scope:       scope,
		},
	}, nil
}

// InternalWrite writes or updates a topic visible to the calling Run in the requested scope.
// When expectedRev is omitted (nil), the service atomically reads the existing
// topic's revision under the per-Bot/per-Project lock so callers do not fail
// with 409 MEMORY_CONFLICT when updating without a prior revision fetch. When
// expectedRev is explicitly provided, strict optimistic locking is enforced.
func (s *Service) InternalWrite(
	ctx context.Context,
	botID string,
	projectID *string,
	topic, content string,
	expectedRev *string,
	rawScope string,
) (*InternalWriteResult, error) {
	scope, pid, err := ResolveInternalScope(rawScope, projectID)
	if err != nil {
		return nil, err
	}
	if err := ValidateTopicName(topic); err != nil {
		return nil, err
	}
	desc := extractMemoryDescription(content, topic)
	var detail *TopicDetail
	if expectedRev != nil {
		if scope == "project" {
			detail, err = s.PutProjectTopic(ctx, pid, topic, PutTopicInput{
				Description:      desc,
				Type:             TypeProject,
				Body:             content,
				ExpectedRevision: expectedRev,
			})
		} else {
			detail, err = s.PutBotTopic(ctx, botID, topic, PutTopicInput{
				Description:      desc,
				Type:             TypeReference,
				Body:             content,
				ExpectedRevision: expectedRev,
			})
		}
	} else {
		detail, err = s.internalWriteAutoRevision(ctx, scope, botID, pid, topic, desc, content)
	}
	if err != nil {
		return nil, err
	}
	return &InternalWriteResult{
		OK:    true,
		Scope: scope,
		Topic: topic,
		Data: InternalWriteData{
			Topic:    detail.Name,
			Revision: detail.Revision,
			URI:      detail.URI,
			Scope:    scope,
		},
	}, nil
}

func (s *Service) internalWriteAutoRevision(
	ctx context.Context,
	scope, botID, projectID, topic, desc, content string,
) (*TopicDetail, error) {
	if scope == "project" {
		if err := s.requireProject(ctx, projectID); err != nil {
			return nil, err
		}
		memRel, err := projectMemRel(projectID)
		if err != nil {
			return nil, err
		}
		unlock := s.locks.Lock("project:" + projectID)
		defer unlock()
		if err := s.sandbox.EnsureDir(memRel); err != nil {
			return nil, err
		}
		curRev, exists, err := s.currentTopicRevisionLocked(memRel, topic)
		if err != nil {
			return nil, err
		}
		var expectedRev *string
		if exists {
			expectedRev = &curRev
		}
		loaded, _, err := writeTopicInSandboxDir(s.sandbox, memRel, TopicDraft{
			Name:        topic,
			Description: desc,
			Type:        TypeProject,
			Body:        content,
		}, expectedRev, false)
		if err != nil {
			return nil, err
		}
		if _, err := rebuildIndexInSandboxDir(s.sandbox, memRel, ""); err != nil {
			return nil, err
		}
		d := toTopicDetail(loaded, ProjectURI(projectID, topic))
		s.emitMemoryChange(ctx, ProjectURI(projectID, topic), dal.ChangeActionUpdated, map[string]string{"project_id": projectID}, memoryChangePatch{
			Scope:    "project",
			Topic:    topic,
			URI:      d.URI,
			Revision: d.Revision,
		})
		return &d, nil
	}

	if _, err := s.requireBot(ctx, botID); err != nil {
		return nil, err
	}
	rootRel, err := botRootRel(botID)
	if err != nil {
		return nil, err
	}
	if _, err := s.EnsureBotLayout(ctx, botID, ""); err != nil {
		return nil, err
	}
	unlock := s.locks.Lock("bot:" + botID)
	defer unlock()
	memRel := rootRel + "/memory"
	curRev, exists, err := s.currentTopicRevisionLocked(memRel, topic)
	if err != nil {
		return nil, err
	}
	var expectedRev *string
	if exists {
		expectedRev = &curRev
	}
	loaded, _, err := writeTopicInSandboxDir(s.sandbox, memRel, TopicDraft{
		Name:        topic,
		Description: desc,
		Type:        TypeReference,
		Body:        content,
	}, expectedRev, false)
	if err != nil {
		return nil, err
	}
	if rmErr := s.sandbox.RemoveRegularFile(rootRel + "/memory/inferred/" + topic + ".md"); rmErr != nil && !errors.Is(rmErr, os.ErrNotExist) {
		s.logger.WarnContext(ctx, "memory: failed to clean up promoted inferred topic file",
			"bot_id", botID, "topic", topic, "error", rmErr)
	}
	if _, err := rebuildIndexInSandboxDir(s.sandbox, memRel, rootRel+"/"+MemoryIndexFilename); err != nil {
		return nil, err
	}
	d := toTopicDetail(loaded, BotURI(botID, topic))
	s.emitMemoryChange(ctx, BotURI(botID, topic), dal.ChangeActionUpdated, map[string]string{"bot_id": botID}, memoryChangePatch{
		Scope:    "bot",
		Topic:    topic,
		URI:      d.URI,
		Revision: d.Revision,
	})
	return &d, nil
}

func (s *Service) currentTopicRevisionLocked(relMemDir, topic string) (string, bool, error) {
	raw, _, exists, err := s.sandbox.ReadRegularFile(relMemDir + "/" + topic + ".md")
	if err != nil {
		return "", false, err
	}
	if !exists {
		return "", false, nil
	}
	return ComputeTopicRevision(raw), true, nil
}

// InternalList lists all memory topics visible to the calling Run in bot or project scope.
func (s *Service) InternalList(
	ctx context.Context,
	botID string,
	projectID *string,
	rawScope, cursor string,
	limit int,
) (*InternalListResult, error) {
	scope, pid, err := ResolveInternalScope(rawScope, projectID)
	if err != nil {
		return nil, err
	}
	var (
		rawItems   []TopicItem
		nextCursor *string
		hasMore    bool
	)
	if scope == "project" {
		view, lErr := s.ListProjectMemory(ctx, pid, cursor, limit, true)
		if lErr != nil {
			return nil, lErr
		}
		rawItems, nextCursor, hasMore = view.Items, view.NextCursor, view.HasMore
	} else {
		view, lErr := s.ListBotMemory(ctx, botID, cursor, limit, true)
		if lErr != nil {
			return nil, lErr
		}
		rawItems, nextCursor, hasMore = view.Items, view.NextCursor, view.HasMore
	}
	items := make([]InternalSearchItem, len(rawItems))
	for i, it := range rawItems {
		items[i] = InternalSearchItem{
			Topic:       it.Name,
			Description: it.Description,
			Type:        string(it.Type),
			Revision:    it.Revision,
			URI:         it.URI,
			Scope:       scope,
		}
	}
	return &InternalListResult{
		OK:         true,
		Scope:      scope,
		Items:      items,
		NextCursor: nextCursor,
		HasMore:    hasMore,
	}, nil
}

// InternalDelete deletes a memory topic in bot or project scope. When
// expectedRev is omitted (nil), the current revision is read atomically under
// lock before deletion; when provided, strict optimistic locking is enforced.
func (s *Service) InternalDelete(
	ctx context.Context,
	botID string,
	projectID *string,
	topic string,
	expectedRev *string,
	rawScope string,
) (*InternalDeleteResult, error) {
	scope, pid, err := ResolveInternalScope(rawScope, projectID)
	if err != nil {
		return nil, err
	}
	if err := ValidateTopicName(topic); err != nil {
		return nil, err
	}
	if expectedRev != nil && strings.TrimSpace(*expectedRev) != "" {
		if scope == "project" {
			err = s.DeleteProjectTopic(ctx, pid, topic, strings.TrimSpace(*expectedRev))
		} else {
			err = s.DeleteBotTopic(ctx, botID, topic, strings.TrimSpace(*expectedRev))
		}
	} else {
		err = s.internalDeleteAutoRevision(ctx, scope, botID, pid, topic)
	}
	if err != nil {
		return nil, err
	}
	return &InternalDeleteResult{
		OK:      true,
		Scope:   scope,
		Topic:   topic,
		Deleted: true,
	}, nil
}

func (s *Service) internalDeleteAutoRevision(ctx context.Context, scope, botID, projectID, topic string) error {
	if scope == "project" {
		if err := s.requireProject(ctx, projectID); err != nil {
			return err
		}
		memRel, err := projectMemRel(projectID)
		if err != nil {
			return err
		}
		unlock := s.locks.Lock("project:" + projectID)
		defer unlock()
		curRev, exists, err := s.currentTopicRevisionLocked(memRel, topic)
		if err != nil {
			return err
		}
		if !exists {
			return errno.MemoryNotFound.WithMessage(fmt.Sprintf("Memory topic %q was not found.", topic))
		}
		if err := deleteTopicInSandboxDir(s.sandbox, memRel, topic, curRev, false); err != nil {
			return err
		}
		if _, err := rebuildIndexInSandboxDir(s.sandbox, memRel, ""); err != nil {
			return err
		}
		s.emitMemoryChange(ctx, ProjectURI(projectID, topic), dal.ChangeActionDeleted, map[string]string{"project_id": projectID}, memoryChangePatch{
			Scope: "project",
			Topic: topic,
			URI:   ProjectURI(projectID, topic),
		})
		return nil
	}

	if _, err := s.requireBot(ctx, botID); err != nil {
		return err
	}
	rootRel, err := botRootRel(botID)
	if err != nil {
		return err
	}
	unlock := s.locks.Lock("bot:" + botID)
	defer unlock()
	memRel := rootRel + "/memory"
	curRev, exists, err := s.currentTopicRevisionLocked(memRel, topic)
	if err != nil {
		return err
	}
	if !exists {
		return errno.MemoryNotFound.WithMessage(fmt.Sprintf("Memory topic %q was not found.", topic))
	}
	if err := deleteTopicInSandboxDir(s.sandbox, memRel, topic, curRev, false); err != nil {
		return err
	}
	if _, err := rebuildIndexInSandboxDir(s.sandbox, memRel, rootRel+"/"+MemoryIndexFilename); err != nil {
		return err
	}
	s.emitMemoryChange(ctx, BotURI(botID, topic), dal.ChangeActionDeleted, map[string]string{"bot_id": botID}, memoryChangePatch{
		Scope: "bot",
		Topic: topic,
		URI:   BotURI(botID, topic),
	})
	return nil
}

// emitMemoryChange appends a best-effort "memory" Outbox event to SQLite
// change_events so GUI clients subscribed to Global SSE refresh Bot/Project
// memory lists immediately after CLI or API mutations.
func (s *Service) emitMemoryChange(
	ctx context.Context,
	entityID, action string,
	scope map[string]string,
	patch memoryChangePatch,
) {
	if s == nil || s.db == nil {
		return
	}
	if err := s.db.WriteTx(ctx, func(_ *query.Query) ([]dal.OutboxEvent, error) {
		return []dal.OutboxEvent{{
			Entity:   "memory",
			Action:   action,
			EntityID: entityID,
			Scope:    scope,
			Patch:    patch,
		}}, nil
	}); err != nil {
		s.logger.WarnContext(ctx, "memory: failed to emit change_events outbox entry",
			"entity_id", entityID, "action", action, "error", err)
	}
}

func botRootRel(botID string) (string, error) {
	safeID, err := ValidateSafeSegment(botID, "bot_id")
	if err != nil {
		return "", err
	}
	return "bots/" + safeID, nil
}

func projectMemRel(projectID string) (string, error) {
	safePID, err := ValidateSafeSegment(projectID, "project_id")
	if err != nil {
		return "", err
	}
	return "projects/" + safePID + "/memory", nil
}

func (s *Service) requireBot(ctx context.Context, botID string) (*model.Bot, error) {
	row, err := s.db.ReaderQuery.Bot.WithContext(ctx).Where(s.db.ReaderQuery.Bot.ID.Eq(botID)).First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, errno.ResourceNotFound.WithMessage(fmt.Sprintf("Bot %q was not found.", botID))
		}
		return nil, fmt.Errorf("lookup bot %q: %w", botID, err)
	}
	return row, nil
}

func (s *Service) requireProject(ctx context.Context, projectID string) error {
	_, err := s.db.ReaderQuery.Project.WithContext(ctx).Where(s.db.ReaderQuery.Project.ID.Eq(projectID)).First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return errno.ResourceNotFound.WithMessage(fmt.Sprintf("Project %q was not found.", projectID))
		}
		return fmt.Errorf("lookup project %q: %w", projectID, err)
	}
	return nil
}

func toTopicItem(p *parsedTopicFile, uri string) TopicItem {
	return TopicItem{
		URI:         uri,
		Name:        p.Name,
		Description: p.Description,
		Type:        p.Type,
		Maintenance: p.Maintenance,
		Revision:    p.Revision,
		UpdatedAt:   p.UpdatedAt,
	}
}

func toTopicDetail(p *parsedTopicFile, uri string) TopicDetail {
	return TopicDetail{
		TopicItem: toTopicItem(p, uri),
		Body:      p.Body,
	}
}

func extractMemoryDescription(content, fallback string) string {
	for _, line := range strings.Split(content, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed != "" {
			runes := []rune(trimmed)
			if len(runes) > 110 {
				return string(runes[:110])
			}
			return trimmed
		}
	}
	return fallback
}
