// Package memory manages per-Bot SOUL.md documents, per-Bot and per-Project
// Markdown topic files, pure-Go SQLite FTS5 progressive-disclosure search,
// provenance-taint and secret/injection guardrails, monthly work-item closure
// journals, and snapshot-backed structured Memory Tidy with atomic rollback.
//
// Security and concurrency invariants:
//   - All filesystem access is strictly confined inside a RootSandbox backed by
//     Go 1.25 os.OpenRoot and pkg/safefs symlink/NTFS-junction validation.
//   - Per-Bot and per-Project writes serialize through a reference-counted
//     pkg/keylock.Map so concurrent mutations cannot corrupt derived MEMORY.md
//     indexes while idle lock entries are automatically reclaimed.
//   - SOUL.md updates enforce a 256 KiB payload ceiling and 16-hex SHA-256
//     strong ETag optimistic locking; topic mutations enforce 12-hex SHA-256
//     revision locking and increment bots.memory_generation monotonically.
//   - MEMORY.md is a strictly read-only derived index of active topics (capped
//     at 200 lines and 16 KiB); forgetting/retiring moves topics into
//     memory/archive/<topic>.md so archived topics never silently resurrect.
package memory

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"sync"

	"gorm.io/gorm"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/eventbus"
	"github.com/LunaY77/ello/server/pkg/keylock"
)

// CandidatePublisher surfaces inferred or downgraded memory candidates as
// pending memory_candidate Inbox items without coupling package memory directly
// to package inbox's service constructor.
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

// WithSecretRedactor attaches a shared SecretRedactor used for pre-disk secret
// blocking and journal/session search scrubbing.
func WithSecretRedactor(r *eventbus.SecretRedactor) Option {
	return func(s *Service) {
		s.redactor = r
	}
}

// WithTidyPlanner overrides the default deterministic TidyOp planner.
func WithTidyPlanner(p TidyPlanner) Option {
	return func(s *Service) {
		if p != nil {
			s.tidyPlanner = p
		}
	}
}

// WithOnMemoryMutation registers a callback invoked after any active Bot or
// Project memory mutation commits (runID is non-empty for Agent Run writes and
// empty for host operator, Inbox approval, or Memory Tidy mutations).
func WithOnMemoryMutation(fn func(runID, scopeKind, scopeID string)) Option {
	return func(s *Service) {
		s.onMemoryMutation = fn
	}
}

// Service coordinates Bot SOUL.md, Bot/Project Markdown topic memory,
// SQLite FTS5 progressive search, provenance guardrails, and Memory Tidy.
type Service struct {
	db                 *dal.DBPair
	sandbox            *RootSandbox
	maxSnapshots       int
	logger             *slog.Logger
	locks              *keylock.Map[string]
	candidatePublisher CandidatePublisher
	redactor           *eventbus.SecretRedactor
	tidyPlanner        TidyPlanner

	mutationHookMu   sync.RWMutex
	onMemoryMutation func(runID, scopeKind, scopeID string)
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
		tidyPlanner:  DefaultDeterministicTidyPlanner{},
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

// SetTidyPlanner replaces the structured TidyOp planner.
func (s *Service) SetTidyPlanner(p TidyPlanner) {
	if p != nil {
		s.tidyPlanner = p
	}
}

// SetOnMemoryMutation sets the observer notified whenever active Bot or Project
// memory changes on disk so the RunScheduler can track per-run self-writes and
// concurrent external mutations without false zero-echo suppression.
func (s *Service) SetOnMemoryMutation(fn func(runID, scopeKind, scopeID string)) {
	if s == nil {
		return
	}
	s.mutationHookMu.Lock()
	s.onMemoryMutation = fn
	s.mutationHookMu.Unlock()
}

func (s *Service) notifyMemoryMutation(caller WriteCaller, scopeKind, scopeID string) {
	if s == nil {
		return
	}
	s.mutationHookMu.RLock()
	fn := s.onMemoryMutation
	s.mutationHookMu.RUnlock()
	if fn == nil {
		return
	}
	runID := ""
	if caller.IsAgentRun {
		runID = strings.TrimSpace(caller.RunID)
	}
	fn(runID, scopeKind, scopeID)
}

// EnsureBotLayout creates $ELLO_HOME/bots/<bot_id>/{memory,memory/inferred,memory/archive,memory/journal,snapshots,workspace}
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
		rootRel + "/memory/archive",
		rootRel + "/memory/journal",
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
// (returning errno.PayloadTooLarge above 256 KiB and errno.RevisionConflict 409
// on mismatch) and updates bots.soul_revision.
func (s *Service) WriteSoul(ctx context.Context, botID, content, expectedETag string) (*SoulDocument, error) {
	if len(content) > MaxSoulBytes {
		return nil, errno.PayloadTooLarge.WithMessage(
			fmt.Sprintf("SOUL.md exceeds maximum size of %d bytes.", MaxSoulBytes),
		)
	}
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
// (unless force is true), returning 413 PAYLOAD_TOO_LARGE above 256 KiB and
// 409 REVISION_CONFLICT when SOUL.md has drifted since proposal creation.
func (s *Service) WriteSoulBySHA256(
	ctx context.Context,
	botID, content, expectedBaseSHA256 string,
	force bool,
) (*SoulDocument, error) {
	if len(content) > MaxSoulBytes {
		return nil, errno.PayloadTooLarge.WithMessage(
			fmt.Sprintf("SOUL.md exceeds maximum size of %d bytes.", MaxSoulBytes),
		)
	}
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
	if len(content) > MaxSoulBytes {
		return "", "", errno.PayloadTooLarge.WithMessage(
			fmt.Sprintf("SOUL.md exceeds maximum size of %d bytes.", MaxSoulBytes),
		)
	}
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
		return "", "", false, errno.RevisionConflict.WithMessage(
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
// latest tidy run statistics by inspecting bounded YAML frontmatter headers
// without loading topic bodies.
func (s *Service) GetMemoryStats(ctx context.Context, botID string) (Stats, error) {
	if _, err := s.requireBot(ctx, botID); err != nil {
		return Stats{}, err
	}
	rootRel, err := botRootRel(botID)
	if err != nil {
		return Stats{}, err
	}
	topicCount, manualCount, problemCount, err := collectTopicStatsInSandboxDir(s.sandbox, rootRel+"/memory")
	if err != nil {
		return Stats{}, err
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
		TopicCount:       topicCount,
		ManualTopicCount: manualCount,
		ProblemCount:     problemCount,
		InferredCount:    inferredCount,
		LastTidyRun:      latest,
	}, nil
}

// ListBotMemory returns a cursor-paginated listing of a Bot's active memory topics.
func (s *Service) ListBotMemory(
	ctx context.Context,
	botID, cursor string,
	limit int,
	includeManual bool,
) (*ListView, error) {
	return s.ListBotMemoryTopics(ctx, botID, cursor, limit, includeManual, false)
}

// ListBotMemoryTopics returns a cursor-paginated listing of a Bot's memory
// topics, optionally including archived topics under memory/archive/*.md.
func (s *Service) ListBotMemoryTopics(
	ctx context.Context,
	botID, cursor string,
	limit int,
	includeManual, includeArchived bool,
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
	if includeArchived {
		archTopics, archProblems, aErr := listTopicsInSandboxDir(s.sandbox, rootRel+"/memory/archive", includeManual)
		if aErr != nil {
			return nil, aErr
		}
		activeSet := make(map[string]struct{}, len(topics))
		for _, t := range topics {
			activeSet[t.Name] = struct{}{}
		}
		for _, at := range archTopics {
			if _, dup := activeSet[at.Name]; dup {
				continue
			}
			if at.Status == "" || at.Status == TopicStatusActive {
				at.Status = TopicStatusArchived
			}
			topics = append(topics, at)
		}
		problems = append(problems, archProblems...)
	}
	allItems := make([]TopicItem, len(topics))
	for i, t := range topics {
		allItems[i] = toTopicItem(t, BotURI(botID, t.Name))
	}
	pageItems, nextCursor, hasMore, err := paginateTopicItems(allItems, cursor, limit)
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
		Items:         pageItems,
		NextCursor:    nextCursor,
		HasMore:       hasMore,
		Problems:      problems,
		InferredCount: inferredCount,
		LatestTidyRun: latest,
	}, nil
}

// GetBotTopic reads a single Bot memory topic file (active or archived) via os.OpenRoot.
func (s *Service) GetBotTopic(ctx context.Context, botID, topic string) (*TopicDetail, error) {
	if _, err := s.requireBot(ctx, botID); err != nil {
		return nil, err
	}
	rootRel, err := botRootRel(botID)
	if err != nil {
		return nil, err
	}
	parsed, err := readTopicInSandboxDir(s.sandbox, rootRel+"/memory", topic)
	if errors.Is(err, errno.NotFound) {
		if archParsed, aErr := readTopicInSandboxDir(s.sandbox, rootRel+"/memory/archive", topic); aErr == nil {
			if archParsed.Status == "" || archParsed.Status == TopicStatusActive {
				archParsed.Status = TopicStatusArchived
			}
			parsed = archParsed
			err = nil
		}
	}
	if err != nil {
		return nil, err
	}
	d := toTopicDetail(parsed, BotURI(botID, parsed.Name))
	return &d, nil
}

// PutBotTopic creates or updates a Bot memory topic under optimistic locking,
// enforcing pre-disk secret/injection scanning, provenance taint downgrading,
// manual topic protection, derived MEMORY.md rebuild, FTS5 indexing, and
// monotonic bots.memory_generation increment.
func (s *Service) PutBotTopic(ctx context.Context, botID, topic string, in PutTopicInput) (*TopicDetail, error) {
	if _, err := s.requireBot(ctx, botID); err != nil {
		return nil, err
	}
	if err := ValidateTopicName(topic); err != nil {
		return nil, err
	}
	if err := s.ValidateMemoryContentSafety(in.Description, in.Body); err != nil {
		return nil, err
	}
	prov, err := s.ResolveWriteProvenance(ctx, in.Caller)
	if err != nil {
		return nil, err
	}
	rootRel, err := botRootRel(botID)
	if err != nil {
		return nil, err
	}
	if _, err := s.EnsureBotLayout(ctx, botID, ""); err != nil {
		return nil, err
	}

	memRel := rootRel + "/memory"
	unlock := s.locks.Lock("bot:" + botID)
	locked := true
	release := func() {
		if locked {
			locked = false
			unlock()
		}
	}
	defer release()

	// Inspect existing topic metadata inside the per-Bot mutex to avoid TOCTOU
	// races on manual lock or feedback category protection.
	existingRaw, existingMtime, exists, rErr := s.sandbox.ReadRegularFile(memRel + "/" + topic + ".md")
	if rErr != nil {
		return nil, rErr
	}
	var existingParsed *parsedTopicFile
	if exists {
		p, pErr := parseTopicMarkdown(topic, existingRaw, existingMtime)
		if pErr != nil {
			return nil, backupCorruptTopicFile(s.sandbox, memRel, topic, existingRaw, pErr)
		}
		existingParsed = p
	}

	effectiveType := in.Type
	if effectiveType == "" && existingParsed != nil {
		effectiveType = existingParsed.Type
	}
	manualViolation := !prov.ExplicitOwner &&
		(in.Maintenance == MaintenanceManual || (existingParsed != nil && existingParsed.Maintenance == MaintenanceManual))
	taintedFeedback := prov.Tainted &&
		(effectiveType == TypeFeedback || (existingParsed != nil && existingParsed.Type == TypeFeedback))
	if taintedFeedback || manualViolation {
		release()
		var sid *string
		if sTrim := strings.TrimSpace(in.Caller.SessionID); sTrim != "" {
			sid = &sTrim
		}
		return s.downgradeWriteToCandidate(ctx, botID, "bot", "", topic, in.Description, effectiveType, in.Body, prov.Source, sid)
	}

	nowISO := s.db.NowISO()
	codeRefs := in.CodeRefs
	if codeRefs == nil && existingParsed != nil {
		codeRefs = existingParsed.CodeRefs
	}

	loaded, _, wErr := writeTopicInSandboxDir(s.sandbox, memRel, TopicDraft{
		Name:        topic,
		Description: in.Description,
		Type:        effectiveType,
		Body:        in.Body,
		Maintenance: in.Maintenance,
		Status:      TopicStatusActive,
		UpdatedAt:   nowISO,
		Source:      prov.Source,
		CodeRefs:    codeRefs,
	}, in.ExpectedRevision, false)
	if wErr == nil {
		if rmErr := s.sandbox.RemoveRegularFile(rootRel + "/memory/inferred/" + topic + ".md"); rmErr != nil && !errors.Is(rmErr, os.ErrNotExist) {
			s.logger.WarnContext(ctx, "memory: failed to clean up promoted inferred topic file",
				"bot_id", botID, "topic", topic, "error", rmErr)
		}
		_, wErr = rebuildIndexInSandboxDir(s.sandbox, memRel, rootRel+"/"+MemoryIndexFilename)
	}
	if wErr == nil {
		wErr = s.persistBotTopicIndexAndGen(ctx, botID, loaded, nowISO)
	}
	release()
	if wErr != nil {
		return nil, wErr
	}

	s.notifyMemoryMutation(in.Caller, "bot", botID)
	d := toTopicDetail(loaded, BotURI(botID, topic))
	s.emitMemoryChange(ctx, BotURI(botID, topic), dal.ChangeActionUpdated, map[string]string{"bot_id": botID}, memoryChangePatch{
		Scope:    "bot",
		Topic:    topic,
		URI:      d.URI,
		Revision: d.Revision,
		Status:   string(d.Status),
	})
	return &d, nil
}

// PatchBotTopic performs an exact single-occurrence replacement of OldText with
// NewText inside an active Bot memory topic. Returns errno.Conflict if OldText
// is absent or matches multiple locations.
func (s *Service) PatchBotTopic(ctx context.Context, botID, topic string, in PatchTopicInput) (*TopicDetail, error) {
	if _, err := s.requireBot(ctx, botID); err != nil {
		return nil, err
	}
	if err := ValidateTopicName(topic); err != nil {
		return nil, err
	}
	if in.OldText == "" {
		return nil, errno.ValidationError.WithMessage("old_text is required for memory patch.")
	}
	prov, err := s.ResolveWriteProvenance(ctx, in.Caller)
	if err != nil {
		return nil, err
	}
	rootRel, err := botRootRel(botID)
	if err != nil {
		return nil, err
	}
	memRel := rootRel + "/memory"

	unlock := s.locks.Lock("bot:" + botID)
	existingRaw, fileUpdatedAt, exists, rErr := s.sandbox.ReadRegularFile(memRel + "/" + topic + ".md")
	if rErr != nil {
		unlock()
		return nil, rErr
	}
	if !exists {
		unlock()
		return nil, errno.NotFound.WithMessage(fmt.Sprintf("Memory topic %q was not found.", topic))
	}
	parsed, pErr := parseTopicMarkdown(topic, existingRaw, fileUpdatedAt)
	if pErr != nil {
		bErr := backupCorruptTopicFile(s.sandbox, memRel, topic, existingRaw, pErr)
		unlock()
		return nil, bErr
	}
	curRev := ComputeTopicRevision(existingRaw)
	if in.ExpectedRevision != nil && strings.TrimSpace(*in.ExpectedRevision) != "" && strings.TrimSpace(*in.ExpectedRevision) != curRev {
		unlock()
		return nil, errno.RevisionConflict.WithMessage(
			fmt.Sprintf("Topic %q revision conflict (expected=%s, current=%s).", topic, strings.TrimSpace(*in.ExpectedRevision), curRev),
		)
	}
	oldText := strings.ReplaceAll(in.OldText, "\r\n", "\n")
	newText := strings.ReplaceAll(in.NewText, "\r\n", "\n")
	matches := strings.Count(parsed.Body, oldText)
	if matches == 0 {
		unlock()
		return nil, errno.Conflict.WithMessage(fmt.Sprintf("Patch target old_text was not found in topic %q.", topic))
	}
	if matches > 1 {
		unlock()
		return nil, errno.Conflict.WithMessage(
			fmt.Sprintf("Patch target old_text matched %d locations in topic %q; include surrounding lines so old_text is unique.", matches, topic),
		)
	}
	nextBody := strings.Replace(parsed.Body, oldText, newText, 1)
	if err := s.ValidateMemoryContentSafety(parsed.Description, nextBody); err != nil {
		unlock()
		return nil, err
	}

	if (prov.Tainted && parsed.Type == TypeFeedback) ||
		(!prov.ExplicitOwner && parsed.Maintenance == MaintenanceManual) {
		unlock()
		var sid *string
		if sTrim := strings.TrimSpace(in.Caller.SessionID); sTrim != "" {
			sid = &sTrim
		}
		return s.downgradeWriteToCandidate(ctx, botID, "bot", "", topic, parsed.Description, parsed.Type, nextBody, prov.Source, sid)
	}

	nowISO := s.db.NowISO()
	loaded, _, wErr := writeTopicInSandboxDir(s.sandbox, memRel, TopicDraft{
		Name:        topic,
		Description: parsed.Description,
		Type:        parsed.Type,
		Body:        nextBody,
		Maintenance: parsed.Maintenance,
		Status:      TopicStatusActive,
		UpdatedAt:   nowISO,
		Source:      prov.Source,
		CodeRefs:    parsed.CodeRefs,
	}, &curRev, false)
	if wErr == nil {
		_, wErr = rebuildIndexInSandboxDir(s.sandbox, memRel, rootRel+"/"+MemoryIndexFilename)
	}
	if wErr == nil {
		wErr = s.persistBotTopicIndexAndGen(ctx, botID, loaded, nowISO)
	}
	unlock()
	if wErr != nil {
		return nil, wErr
	}

	s.notifyMemoryMutation(in.Caller, "bot", botID)
	d := toTopicDetail(loaded, BotURI(botID, topic))
	s.emitMemoryChange(ctx, d.URI, dal.ChangeActionUpdated, map[string]string{"bot_id": botID}, memoryChangePatch{
		Scope:    "bot",
		Topic:    topic,
		URI:      d.URI,
		Revision: d.Revision,
		Status:   string(d.Status),
	})
	return &d, nil
}

// ArchiveBotTopic moves an active Bot memory topic into memory/archive/<topic>.md
// (marking status="archived" or "superseded" when SupersededBy is set), logs an
// entry in memory/archive.md, recomputes MEMORY.md, updates FTS5, and increments
// bots.memory_generation.
func (s *Service) ArchiveBotTopic(ctx context.Context, botID, topic string, in ArchiveTopicInput) (*TopicDetail, error) {
	if _, err := s.requireBot(ctx, botID); err != nil {
		return nil, err
	}
	if err := ValidateTopicName(topic); err != nil {
		return nil, err
	}
	prov, err := s.ResolveWriteProvenance(ctx, in.Caller)
	if err != nil {
		return nil, err
	}
	rootRel, err := botRootRel(botID)
	if err != nil {
		return nil, err
	}
	memRel := rootRel + "/memory"

	unlock := s.locks.Lock("bot:" + botID)
	existingRaw, fileUpdatedAt, exists, rErr := s.sandbox.ReadRegularFile(memRel + "/" + topic + ".md")
	if rErr != nil {
		unlock()
		return nil, rErr
	}
	if !exists {
		unlock()
		return nil, errno.NotFound.WithMessage(fmt.Sprintf("Memory topic %q was not found.", topic))
	}
	parsed, pErr := parseTopicMarkdown(topic, existingRaw, fileUpdatedAt)
	if pErr != nil {
		bErr := backupCorruptTopicFile(s.sandbox, memRel, topic, existingRaw, pErr)
		unlock()
		return nil, bErr
	}
	if !prov.ExplicitOwner && parsed.Maintenance == MaintenanceManual {
		unlock()
		return nil, errno.PolicyBlocked.WithMessage(
			fmt.Sprintf("Topic %q is protected by maintenance: manual and can only be archived by the Owner.", topic),
		)
	}
	if prov.Tainted && parsed.Type == TypeFeedback {
		unlock()
		return nil, errno.PolicyBlocked.WithMessage(
			fmt.Sprintf("Untrusted run (%s) cannot archive feedback rule topic %q.", prov.Source, topic),
		)
	}

	nowISO := s.db.NowISO()
	archived, aErr := archiveTopicInSandboxDir(s.sandbox, memRel, topic, in.ExpectedRevision, in.SupersededBy, in.Reason, nowISO, false)
	if aErr == nil {
		_, aErr = rebuildIndexInSandboxDir(s.sandbox, memRel, rootRel+"/"+MemoryIndexFilename)
	}
	if aErr == nil {
		aErr = s.persistBotTopicIndexAndGen(ctx, botID, archived, nowISO)
	}
	unlock()
	if aErr != nil {
		return nil, aErr
	}

	s.notifyMemoryMutation(in.Caller, "bot", botID)
	d := toTopicDetail(archived, BotURI(botID, topic))
	s.emitMemoryChange(ctx, d.URI, dal.ChangeActionUpdated, map[string]string{"bot_id": botID}, memoryChangePatch{
		Scope:    "bot",
		Topic:    topic,
		URI:      d.URI,
		Revision: d.Revision,
		Status:   string(d.Status),
	})
	return &d, nil
}

// SupersedeTopic archives topic with status="superseded" and superseded_by=replacementSlug
// in either "bot" or "project" scope.
func (s *Service) SupersedeTopic(
	ctx context.Context,
	scope, scopeID, topic, replacementSlug string,
	expectedRevision *string,
	caller WriteCaller,
) (*TopicDetail, error) {
	if strings.TrimSpace(replacementSlug) == "" {
		return nil, errno.ValidationError.WithMessage("superseded_by topic slug is required.")
	}
	in := ArchiveTopicInput{
		ExpectedRevision: expectedRevision,
		SupersededBy:     replacementSlug,
		Caller:           caller,
	}
	if strings.EqualFold(strings.TrimSpace(scope), "project") {
		return s.ArchiveProjectTopic(ctx, scopeID, topic, in)
	}
	return s.ArchiveBotTopic(ctx, scopeID, topic, in)
}

// RestoreArchivedTopic restores memory/archive/<topic>.md back into active
// memory/<topic>.md (status="active"), recomputes MEMORY.md, updates FTS5, and
// increments bots.memory_generation.
func (s *Service) RestoreArchivedTopic(
	ctx context.Context,
	botID, topic string,
	expectedRevision *string,
) (*TopicDetail, error) {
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
	memRel := rootRel + "/memory"
	nowISO := s.db.NowISO()

	unlock := s.locks.Lock("bot:" + botID)
	restored, err := restoreArchivedTopicInSandboxDir(s.sandbox, memRel, topic, expectedRevision, nowISO)
	if err == nil {
		_, err = rebuildIndexInSandboxDir(s.sandbox, memRel, rootRel+"/"+MemoryIndexFilename)
	}
	if err == nil {
		err = s.persistBotTopicIndexAndGen(ctx, botID, restored, nowISO)
	}
	unlock()
	if err != nil {
		return nil, err
	}

	s.notifyMemoryMutation(WriteCaller{}, "bot", botID)
	d := toTopicDetail(restored, BotURI(botID, topic))
	s.emitMemoryChange(ctx, d.URI, dal.ChangeActionUpdated, map[string]string{"bot_id": botID}, memoryChangePatch{
		Scope:    "bot",
		Topic:    topic,
		URI:      d.URI,
		Revision: d.Revision,
		Status:   string(d.Status),
	})
	return &d, nil
}

// DeleteBotTopic removes a Bot memory topic under optimistic revision locking,
// rebuilds MEMORY.md, cleans FTS5 index entries, and increments bots.memory_generation.
func (s *Service) DeleteBotTopic(ctx context.Context, botID, topic, expectedRevision string) error {
	return s.DeleteBotTopicWithCaller(ctx, botID, topic, expectedRevision, WriteCaller{})
}

// DeleteBotTopicWithCaller removes a Bot memory topic after enforcing manual and
// provenance taint protections when called from an Agent Run.
func (s *Service) DeleteBotTopicWithCaller(
	ctx context.Context,
	botID, topic, expectedRevision string,
	caller WriteCaller,
) error {
	if _, err := s.requireBot(ctx, botID); err != nil {
		return err
	}
	if err := ValidateTopicName(topic); err != nil {
		return err
	}
	prov, err := s.ResolveWriteProvenance(ctx, caller)
	if err != nil {
		return err
	}
	rootRel, err := botRootRel(botID)
	if err != nil {
		return err
	}
	memRel := rootRel + "/memory"

	unlock := s.locks.Lock("bot:" + botID)
	targetDir := memRel
	raw, mtime, exists, rErr := s.sandbox.ReadRegularFile(memRel + "/" + topic + ".md")
	if rErr == nil && !exists {
		if archRaw, archMtime, archExists, aErr := s.sandbox.ReadRegularFile(memRel + "/archive/" + topic + ".md"); aErr == nil && archExists {
			targetDir = memRel + "/archive"
			raw, mtime, exists = archRaw, archMtime, true
		}
	}
	if rErr != nil {
		unlock()
		return rErr
	}
	if exists {
		if parsed, pErr := parseTopicMarkdown(topic, raw, mtime); pErr == nil {
			if !prov.ExplicitOwner && parsed.Maintenance == MaintenanceManual {
				unlock()
				return errno.PolicyBlocked.WithMessage(
					fmt.Sprintf("Topic %q is protected by maintenance: manual and can only be deleted by the Owner.", topic),
				)
			}
			if prov.Tainted && parsed.Type == TypeFeedback {
				unlock()
				return errno.PolicyBlocked.WithMessage(
					fmt.Sprintf("Untrusted run (%s) cannot delete feedback rule topic %q.", prov.Source, topic),
				)
			}
		}
	}

	err = deleteTopicInSandboxDir(s.sandbox, targetDir, topic, expectedRevision, false)
	if err == nil {
		_, err = rebuildIndexInSandboxDir(s.sandbox, memRel, rootRel+"/"+MemoryIndexFilename)
	}
	if err == nil {
		nowISO := s.db.NowISO()
		err = s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
			if dErr := s.deleteIndexedDocInTx(ctx, tx, topicDocKey("bot", botID, topic)); dErr != nil {
				return nil, dErr
			}
			return nil, incrementBotMemoryGenerationInTx(ctx, tx, botID, nowISO)
		})
	}
	unlock()
	if err == nil {
		s.notifyMemoryMutation(caller, "bot", botID)
		s.emitMemoryChange(ctx, BotURI(botID, topic), dal.ChangeActionDeleted, map[string]string{"bot_id": botID}, memoryChangePatch{
			Scope: "bot",
			Topic: topic,
			URI:   BotURI(botID, topic),
		})
	}
	return err
}

func (s *Service) persistBotTopicIndexAndGen(ctx context.Context, botID string, loaded *parsedTopicFile, nowISO string) error {
	return s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		if err := s.upsertIndexedDocInTx(ctx, tx, specFromParsedTopic("bot", botID, loaded)); err != nil {
			return nil, err
		}
		return nil, incrementBotMemoryGenerationInTx(ctx, tx, botID, nowISO)
	})
}

// ListProjectMemory returns a cursor-paginated listing of active shared project memory topics.
func (s *Service) ListProjectMemory(
	ctx context.Context,
	projectID, cursor string,
	limit int,
	includeManual bool,
) (*ProjectListView, error) {
	return s.ListProjectMemoryTopics(ctx, projectID, cursor, limit, includeManual, false)
}

// ListProjectMemoryTopics returns a cursor-paginated listing of shared project
// memory topics, optionally including archived topics under memory/archive/*.md.
func (s *Service) ListProjectMemoryTopics(
	ctx context.Context,
	projectID, cursor string,
	limit int,
	includeManual, includeArchived bool,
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
	if includeArchived {
		archTopics, archProblems, aErr := listTopicsInSandboxDir(s.sandbox, memRel+"/archive", includeManual)
		if aErr != nil {
			return nil, aErr
		}
		activeSet := make(map[string]struct{}, len(topics))
		for _, t := range topics {
			activeSet[t.Name] = struct{}{}
		}
		for _, at := range archTopics {
			if _, dup := activeSet[at.Name]; dup {
				continue
			}
			if at.Status == "" || at.Status == TopicStatusActive {
				at.Status = TopicStatusArchived
			}
			topics = append(topics, at)
		}
		problems = append(problems, archProblems...)
	}
	allItems := make([]TopicItem, len(topics))
	for i, t := range topics {
		allItems[i] = toTopicItem(t, ProjectURI(projectID, t.Name))
	}
	pageItems, nextCursor, hasMore, err := paginateTopicItems(allItems, cursor, limit)
	if err != nil {
		return nil, err
	}
	if problems == nil {
		problems = []ProblemItem{}
	}
	return &ProjectListView{
		ProjectID:  projectID,
		Items:      pageItems,
		NextCursor: nextCursor,
		HasMore:    hasMore,
		Problems:   problems,
	}, nil
}

// GetProjectTopic reads a single shared project memory topic (active or archived) via os.OpenRoot.
func (s *Service) GetProjectTopic(ctx context.Context, projectID, topic string) (*TopicDetail, error) {
	if err := s.requireProject(ctx, projectID); err != nil {
		return nil, err
	}
	memRel, err := projectMemRel(projectID)
	if err != nil {
		return nil, err
	}
	parsed, err := readTopicInSandboxDir(s.sandbox, memRel, topic)
	if errors.Is(err, errno.NotFound) {
		if archParsed, aErr := readTopicInSandboxDir(s.sandbox, memRel+"/archive", topic); aErr == nil {
			if archParsed.Status == "" || archParsed.Status == TopicStatusActive {
				archParsed.Status = TopicStatusArchived
			}
			parsed = archParsed
			err = nil
		}
	}
	if err != nil {
		return nil, err
	}
	d := toTopicDetail(parsed, ProjectURI(projectID, parsed.Name))
	return &d, nil
}

// PutProjectTopic creates or updates a shared project memory topic via os.OpenRoot,
// enforcing non-readonly member access, secret/injection scanning, provenance
// taint downgrading (tainted runs cannot write project memory directly),
// derived MEMORY.md rebuild, and FTS5 indexing.
func (s *Service) PutProjectTopic(ctx context.Context, projectID, topic string, in PutTopicInput) (*TopicDetail, error) {
	if err := s.requireProject(ctx, projectID); err != nil {
		return nil, err
	}
	if in.Caller.BotID != "" {
		if err := s.CheckBotProjectWriteAccess(ctx, in.Caller.BotID, projectID); err != nil {
			return nil, err
		}
	}
	if err := ValidateTopicName(topic); err != nil {
		return nil, err
	}
	if err := s.ValidateMemoryContentSafety(in.Description, in.Body); err != nil {
		return nil, err
	}
	prov, err := s.ResolveWriteProvenance(ctx, in.Caller)
	if err != nil {
		return nil, err
	}
	memRel, err := projectMemRel(projectID)
	if err != nil {
		return nil, err
	}

	unlock := s.locks.Lock("project:" + projectID)
	locked := true
	release := func() {
		if locked {
			locked = false
			unlock()
		}
	}
	defer release()

	existingRaw, existingMtime, exists, rErr := s.sandbox.ReadRegularFile(memRel + "/" + topic + ".md")
	if rErr != nil {
		return nil, rErr
	}
	var existingParsed *parsedTopicFile
	if exists {
		p, pErr := parseTopicMarkdown(topic, existingRaw, existingMtime)
		if pErr != nil {
			return nil, backupCorruptTopicFile(s.sandbox, memRel, topic, existingRaw, pErr)
		}
		existingParsed = p
	}

	effectiveType := in.Type
	if effectiveType == "" {
		if existingParsed != nil {
			effectiveType = existingParsed.Type
		} else {
			effectiveType = TypeProject
		}
	}
	manualViolation := !prov.ExplicitOwner &&
		(in.Maintenance == MaintenanceManual || (existingParsed != nil && existingParsed.Maintenance == MaintenanceManual))
	if prov.Tainted || manualViolation {
		release()
		if strings.TrimSpace(in.Caller.BotID) == "" {
			return nil, errno.PolicyBlocked.WithMessage("Untrusted caller cannot directly modify shared project memory.")
		}
		var sid *string
		if sTrim := strings.TrimSpace(in.Caller.SessionID); sTrim != "" {
			sid = &sTrim
		}
		return s.downgradeWriteToCandidate(ctx, in.Caller.BotID, "project", projectID, topic, in.Description, effectiveType, in.Body, prov.Source, sid)
	}

	nowISO := s.db.NowISO()
	codeRefs := in.CodeRefs
	if codeRefs == nil && existingParsed != nil {
		codeRefs = existingParsed.CodeRefs
	}

	if err := s.sandbox.EnsureDir(memRel); err != nil {
		return nil, err
	}
	loaded, _, err := writeTopicInSandboxDir(s.sandbox, memRel, TopicDraft{
		Name:        topic,
		Description: in.Description,
		Type:        effectiveType,
		Body:        in.Body,
		Maintenance: in.Maintenance,
		Status:      TopicStatusActive,
		UpdatedAt:   nowISO,
		Source:      prov.Source,
		CodeRefs:    codeRefs,
	}, in.ExpectedRevision, false)
	if err != nil {
		return nil, err
	}
	if _, err := rebuildIndexInSandboxDir(s.sandbox, memRel, ""); err != nil {
		return nil, err
	}
	if err := s.upsertIndexedDoc(ctx, specFromParsedTopic("project", projectID, loaded)); err != nil {
		return nil, err
	}
	release()

	s.notifyMemoryMutation(in.Caller, "project", projectID)
	d := toTopicDetail(loaded, ProjectURI(projectID, topic))
	s.emitMemoryChange(ctx, ProjectURI(projectID, topic), dal.ChangeActionUpdated, map[string]string{"project_id": projectID}, memoryChangePatch{
		Scope:    "project",
		Topic:    topic,
		URI:      d.URI,
		Revision: d.Revision,
		Status:   string(d.Status),
	})
	return &d, nil
}

// PatchProjectTopic performs an exact single-occurrence replacement of OldText
// with NewText inside an active shared project memory topic.
func (s *Service) PatchProjectTopic(ctx context.Context, projectID, topic string, in PatchTopicInput) (*TopicDetail, error) {
	if err := s.requireProject(ctx, projectID); err != nil {
		return nil, err
	}
	if in.Caller.BotID != "" {
		if err := s.CheckBotProjectWriteAccess(ctx, in.Caller.BotID, projectID); err != nil {
			return nil, err
		}
	}
	if err := ValidateTopicName(topic); err != nil {
		return nil, err
	}
	if in.OldText == "" {
		return nil, errno.ValidationError.WithMessage("old_text is required for memory patch.")
	}
	prov, err := s.ResolveWriteProvenance(ctx, in.Caller)
	if err != nil {
		return nil, err
	}
	memRel, err := projectMemRel(projectID)
	if err != nil {
		return nil, err
	}

	unlock := s.locks.Lock("project:" + projectID)
	existingRaw, fileUpdatedAt, exists, rErr := s.sandbox.ReadRegularFile(memRel + "/" + topic + ".md")
	if rErr != nil {
		unlock()
		return nil, rErr
	}
	if !exists {
		unlock()
		return nil, errno.NotFound.WithMessage(fmt.Sprintf("Memory topic %q was not found.", topic))
	}
	parsed, pErr := parseTopicMarkdown(topic, existingRaw, fileUpdatedAt)
	if pErr != nil {
		bErr := backupCorruptTopicFile(s.sandbox, memRel, topic, existingRaw, pErr)
		unlock()
		return nil, bErr
	}
	curRev := ComputeTopicRevision(existingRaw)
	if in.ExpectedRevision != nil && strings.TrimSpace(*in.ExpectedRevision) != "" && strings.TrimSpace(*in.ExpectedRevision) != curRev {
		unlock()
		return nil, errno.RevisionConflict.WithMessage(
			fmt.Sprintf("Topic %q revision conflict (expected=%s, current=%s).", topic, strings.TrimSpace(*in.ExpectedRevision), curRev),
		)
	}
	oldText := strings.ReplaceAll(in.OldText, "\r\n", "\n")
	newText := strings.ReplaceAll(in.NewText, "\r\n", "\n")
	matches := strings.Count(parsed.Body, oldText)
	if matches == 0 {
		unlock()
		return nil, errno.Conflict.WithMessage(fmt.Sprintf("Patch target old_text was not found in topic %q.", topic))
	}
	if matches > 1 {
		unlock()
		return nil, errno.Conflict.WithMessage(
			fmt.Sprintf("Patch target old_text matched %d locations in topic %q; include surrounding lines so old_text is unique.", matches, topic),
		)
	}
	nextBody := strings.Replace(parsed.Body, oldText, newText, 1)
	if err := s.ValidateMemoryContentSafety(parsed.Description, nextBody); err != nil {
		unlock()
		return nil, err
	}

	if prov.Tainted || (!prov.ExplicitOwner && parsed.Maintenance == MaintenanceManual) {
		unlock()
		if strings.TrimSpace(in.Caller.BotID) == "" {
			return nil, errno.PolicyBlocked.WithMessage("Untrusted caller cannot directly modify shared project memory.")
		}
		var sid *string
		if sTrim := strings.TrimSpace(in.Caller.SessionID); sTrim != "" {
			sid = &sTrim
		}
		return s.downgradeWriteToCandidate(ctx, in.Caller.BotID, "project", projectID, topic, parsed.Description, parsed.Type, nextBody, prov.Source, sid)
	}

	nowISO := s.db.NowISO()
	loaded, _, wErr := writeTopicInSandboxDir(s.sandbox, memRel, TopicDraft{
		Name:        topic,
		Description: parsed.Description,
		Type:        parsed.Type,
		Body:        nextBody,
		Maintenance: parsed.Maintenance,
		Status:      TopicStatusActive,
		UpdatedAt:   nowISO,
		Source:      prov.Source,
		CodeRefs:    parsed.CodeRefs,
	}, &curRev, false)
	if wErr == nil {
		_, wErr = rebuildIndexInSandboxDir(s.sandbox, memRel, "")
	}
	if wErr == nil {
		wErr = s.upsertIndexedDoc(ctx, specFromParsedTopic("project", projectID, loaded))
	}
	unlock()
	if wErr != nil {
		return nil, wErr
	}

	s.notifyMemoryMutation(in.Caller, "project", projectID)
	d := toTopicDetail(loaded, ProjectURI(projectID, topic))
	s.emitMemoryChange(ctx, d.URI, dal.ChangeActionUpdated, map[string]string{"project_id": projectID}, memoryChangePatch{
		Scope:    "project",
		Topic:    topic,
		URI:      d.URI,
		Revision: d.Revision,
		Status:   string(d.Status),
	})
	return &d, nil
}

// ArchiveProjectTopic moves an active shared project memory topic into
// projects/<project_id>/memory/archive/<topic>.md, updates archive.md,
// recomputes MEMORY.md, and updates SQLite FTS5.
func (s *Service) ArchiveProjectTopic(ctx context.Context, projectID, topic string, in ArchiveTopicInput) (*TopicDetail, error) {
	if err := s.requireProject(ctx, projectID); err != nil {
		return nil, err
	}
	if in.Caller.BotID != "" {
		if err := s.CheckBotProjectWriteAccess(ctx, in.Caller.BotID, projectID); err != nil {
			return nil, err
		}
	}
	if err := ValidateTopicName(topic); err != nil {
		return nil, err
	}
	prov, err := s.ResolveWriteProvenance(ctx, in.Caller)
	if err != nil {
		return nil, err
	}
	if prov.Tainted {
		return nil, errno.PolicyBlocked.WithMessage(
			fmt.Sprintf("Untrusted run (%s) cannot archive shared project memory topic %q.", prov.Source, topic),
		)
	}
	memRel, err := projectMemRel(projectID)
	if err != nil {
		return nil, err
	}

	unlock := s.locks.Lock("project:" + projectID)
	existingRaw, fileUpdatedAt, exists, rErr := s.sandbox.ReadRegularFile(memRel + "/" + topic + ".md")
	if rErr != nil {
		unlock()
		return nil, rErr
	}
	if !exists {
		unlock()
		return nil, errno.NotFound.WithMessage(fmt.Sprintf("Memory topic %q was not found.", topic))
	}
	parsed, pErr := parseTopicMarkdown(topic, existingRaw, fileUpdatedAt)
	if pErr != nil {
		bErr := backupCorruptTopicFile(s.sandbox, memRel, topic, existingRaw, pErr)
		unlock()
		return nil, bErr
	}
	if !prov.ExplicitOwner && parsed.Maintenance == MaintenanceManual {
		unlock()
		return nil, errno.PolicyBlocked.WithMessage(
			fmt.Sprintf("Topic %q is protected by maintenance: manual and can only be archived by the Owner.", topic),
		)
	}

	nowISO := s.db.NowISO()
	archived, aErr := archiveTopicInSandboxDir(s.sandbox, memRel, topic, in.ExpectedRevision, in.SupersededBy, in.Reason, nowISO, false)
	if aErr == nil {
		_, aErr = rebuildIndexInSandboxDir(s.sandbox, memRel, "")
	}
	if aErr == nil {
		aErr = s.upsertIndexedDoc(ctx, specFromParsedTopic("project", projectID, archived))
	}
	unlock()
	if aErr != nil {
		return nil, aErr
	}

	s.notifyMemoryMutation(in.Caller, "project", projectID)
	d := toTopicDetail(archived, ProjectURI(projectID, topic))
	s.emitMemoryChange(ctx, d.URI, dal.ChangeActionUpdated, map[string]string{"project_id": projectID}, memoryChangePatch{
		Scope:    "project",
		Topic:    topic,
		URI:      d.URI,
		Revision: d.Revision,
		Status:   string(d.Status),
	})
	return &d, nil
}

// DeleteProjectTopic deletes a shared project memory topic under optimistic locking.
func (s *Service) DeleteProjectTopic(ctx context.Context, projectID, topic, expectedRevision string) error {
	return s.DeleteProjectTopicWithCaller(ctx, projectID, topic, expectedRevision, WriteCaller{})
}

// DeleteProjectTopicWithCaller deletes a shared project memory topic after
// verifying member write permissions and provenance guardrails.
func (s *Service) DeleteProjectTopicWithCaller(
	ctx context.Context,
	projectID, topic, expectedRevision string,
	caller WriteCaller,
) error {
	if err := s.requireProject(ctx, projectID); err != nil {
		return err
	}
	if caller.BotID != "" {
		if err := s.CheckBotProjectWriteAccess(ctx, caller.BotID, projectID); err != nil {
			return err
		}
	}
	if err := ValidateTopicName(topic); err != nil {
		return err
	}
	prov, err := s.ResolveWriteProvenance(ctx, caller)
	if err != nil {
		return err
	}
	if prov.Tainted {
		return errno.PolicyBlocked.WithMessage(
			fmt.Sprintf("Untrusted run (%s) cannot delete shared project memory topic %q.", prov.Source, topic),
		)
	}
	memRel, err := projectMemRel(projectID)
	if err != nil {
		return err
	}

	unlock := s.locks.Lock("project:" + projectID)
	released := false
	release := func() {
		if !released {
			released = true
			unlock()
		}
	}
	defer release()

	targetDir := memRel
	raw, mtime, exists, rErr := s.sandbox.ReadRegularFile(memRel + "/" + topic + ".md")
	if rErr == nil && !exists {
		if archRaw, archMtime, archExists, aErr := s.sandbox.ReadRegularFile(memRel + "/archive/" + topic + ".md"); aErr == nil && archExists {
			targetDir = memRel + "/archive"
			raw, mtime, exists = archRaw, archMtime, true
		}
	}
	if rErr != nil {
		return rErr
	}
	if exists {
		if parsed, pErr := parseTopicMarkdown(topic, raw, mtime); pErr == nil && !prov.ExplicitOwner && parsed.Maintenance == MaintenanceManual {
			return errno.PolicyBlocked.WithMessage(
				fmt.Sprintf("Topic %q is protected by maintenance: manual and can only be deleted by the Owner.", topic),
			)
		}
	}

	if err := deleteTopicInSandboxDir(s.sandbox, targetDir, topic, expectedRevision, false); err != nil {
		return err
	}
	if _, err := rebuildIndexInSandboxDir(s.sandbox, memRel, ""); err != nil {
		return err
	}
	if err := s.deleteIndexedDoc(ctx, topicDocKey("project", projectID, topic)); err != nil {
		return err
	}
	release()
	s.notifyMemoryMutation(caller, "project", projectID)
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
	Query           string
	Limit           int
	Scope           string
	BotID           string
	ProjectID       string
	IncludeArchive  bool
	IncludeSessions bool
	IsAgentCaller   bool
	CallerBotID     string
	CallerProject   *string
	CheckProjectOK  func(ctx context.Context, projectID string) error
}

// PublicSearch resolves caller scope boundaries and defaults for public memory
// search before delegating to the SQLite FTS5 SearchMemory engine.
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
			return nil, errno.AuthForbidden.WithMessage("Authenticated agent run scope is required.")
		}
		if reqBotID != "" && reqBotID != callerBotID {
			return nil, errno.AuthForbidden.WithMessage("Agent run callers may not search another Bot's memory.")
		}
		botID = callerBotID
		projectID = in.CallerProject
		if reqProjectID != "" {
			if in.CheckProjectOK == nil {
				return nil, errno.AuthForbidden.WithMessage("Project is outside the calling Bot's authorized project scope.")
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

	return s.SearchMemory(ctx, SearchMemoryInput{
		Scope:           rawScope,
		BotID:           botID,
		ProjectID:       projectID,
		Query:           in.Query,
		Limit:           in.Limit,
		IncludeArchive:  in.IncludeArchive,
		IncludeSessions: in.IncludeSessions,
	})
}

// InternalSearch searches topics visible to the calling Run in the requested
// scope via SQLite FTS5 while maintaining backward-compatible parameters.
func (s *Service) InternalSearch(
	ctx context.Context,
	botID string,
	projectID *string,
	queryText string,
	limit int,
	rawScope string,
) (*InternalSearchResult, error) {
	return s.SearchMemory(ctx, SearchMemoryInput{
		Scope:     rawScope,
		BotID:     botID,
		ProjectID: projectID,
		Query:     queryText,
		Limit:     limit,
	})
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
			Topic:        detail.Name,
			Description:  detail.Description,
			Type:         string(detail.Type),
			Body:         detail.Body,
			Revision:     detail.Revision,
			Maintenance:  string(detail.Maintenance),
			URI:          detail.URI,
			Scope:        scope,
			Status:       string(detail.Status),
			UpdatedAt:    detail.UpdatedAt,
			SupersededBy: detail.SupersededBy,
			Source:       detail.Source,
			CodeRefs:     detail.CodeRefs,
		},
	}, nil
}

// InternalWrite writes or updates a topic visible to the calling Run in the requested scope.
// Existing topic type and maintenance are preserved on update; manual topics
// reject non-owner overwrites by downgrading to inferred/ candidate review.
func (s *Service) InternalWrite(
	ctx context.Context,
	botID string,
	projectID *string,
	topic, content string,
	expectedRev *string,
	rawScope string,
) (*InternalWriteResult, error) {
	caller := WriteCaller{}
	if strings.TrimSpace(botID) != "" {
		caller = WriteCaller{IsAgentRun: true, BotID: strings.TrimSpace(botID)}
	}
	return s.InternalWriteWithCaller(ctx, botID, projectID, topic, content, expectedRev, rawScope, caller)
}

// InternalWriteOptions carries optional explicit metadata overrides for
// InternalWriteWithOptions when writing a topic via raw Markdown content.
type InternalWriteOptions struct {
	Maintenance *Maintenance
	Type        *Type
	CodeRefs    []string
}

// InternalWriteWithCaller executes InternalWrite using an explicit verified
// WriteCaller identity (host operator vs RoleAgentRun with session/run context).
func (s *Service) InternalWriteWithCaller(
	ctx context.Context,
	botID string,
	projectID *string,
	topic, content string,
	expectedRev *string,
	rawScope string,
	caller WriteCaller,
) (*InternalWriteResult, error) {
	return s.InternalWriteWithOptions(ctx, botID, projectID, topic, content, expectedRev, rawScope, caller, InternalWriteOptions{})
}

// InternalWriteWithOptions executes a scoped memory topic write from raw
// Markdown content while applying explicit metadata overrides (maintenance,
// type, code_refs) and YAML frontmatter metadata with precedence:
// explicit request parameter > embedded YAML frontmatter > existing topic > default.
func (s *Service) InternalWriteWithOptions(
	ctx context.Context,
	botID string,
	projectID *string,
	topic, content string,
	expectedRev *string,
	rawScope string,
	caller WriteCaller,
	opts InternalWriteOptions,
) (*InternalWriteResult, error) {
	scope, pid, err := ResolveInternalScope(rawScope, projectID)
	if err != nil {
		return nil, err
	}
	if err := ValidateTopicName(topic); err != nil {
		return nil, err
	}
	if scope == "project" && strings.TrimSpace(botID) != "" {
		if err := s.CheckBotProjectWriteAccess(ctx, botID, pid); err != nil {
			return nil, err
		}
	}

	cleanBody, fmDesc, fmType, fmMaint := stripEmbeddedFrontmatter(content)
	if err := s.ValidateMemoryContentSafety(fmDesc, cleanBody); err != nil {
		return nil, err
	}

	var explicitMaint Maintenance
	if opts.Maintenance != nil {
		explicitMaint = Maintenance(strings.TrimSpace(string(*opts.Maintenance)))
	}
	if explicitMaint != "" && explicitMaint != MaintenanceAuto && explicitMaint != MaintenanceManual {
		return nil, errno.ValidationError.WithMessage(fmt.Sprintf("Invalid memory maintenance %q.", explicitMaint))
	}
	if fmMaint != "" && fmMaint != MaintenanceAuto && fmMaint != MaintenanceManual {
		return nil, errno.ValidationError.WithMessage(fmt.Sprintf("Invalid memory maintenance %q.", fmMaint))
	}

	var explicitType Type
	if opts.Type != nil {
		explicitType = Type(strings.TrimSpace(string(*opts.Type)))
		if explicitType != "" {
			if _, ok := validTypes[explicitType]; !ok {
				return nil, errno.ValidationError.WithMessage(fmt.Sprintf("Invalid memory type %q.", explicitType))
			}
		}
	}

	detail, err := s.internalWritePreservingMetadata(
		ctx, scope, botID, pid, topic, cleanBody, fmDesc,
		fmType, fmMaint, explicitType, explicitMaint, opts.CodeRefs, expectedRev, caller,
	)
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
			Status:   string(detail.Status),
			Source:   detail.Source,
		},
	}, nil
}

func (s *Service) internalWritePreservingMetadata(
	ctx context.Context,
	scope, botID, projectID, topic, cleanBody, fmDesc string,
	fmType Type,
	fmMaint Maintenance,
	explicitType Type,
	explicitMaint Maintenance,
	explicitCodeRefs []string,
	expectedRev *string,
	caller WriteCaller,
) (*TopicDetail, error) {
	var relMemDir string
	if scope == "project" {
		if err := s.requireProject(ctx, projectID); err != nil {
			return nil, err
		}
		rel, err := projectMemRel(projectID)
		if err != nil {
			return nil, err
		}
		relMemDir = rel
	} else {
		if _, err := s.requireBot(ctx, botID); err != nil {
			return nil, err
		}
		root, err := botRootRel(botID)
		if err != nil {
			return nil, err
		}
		relMemDir = root + "/memory"
	}

	// Inspect existing topic to preserve its Type, Maintenance, CodeRefs, and
	// Revision (when expectedRev was omitted).
	existingRaw, existingMtime, exists, err := s.sandbox.ReadRegularFile(relMemDir + "/" + topic + ".md")
	if err != nil {
		return nil, err
	}
	var (
		existingParsed *parsedTopicFile
		resolvedRev    = expectedRev
	)
	if exists {
		p, pErr := parseTopicMarkdown(topic, existingRaw, existingMtime)
		if pErr != nil {
			lockKey := "bot:" + botID
			if scope == "project" {
				lockKey = "project:" + projectID
			}
			unlock := s.locks.Lock(lockKey)
			bErr := backupCorruptTopicFile(s.sandbox, relMemDir, topic, existingRaw, pErr)
			unlock()
			return nil, bErr
		}
		existingParsed = p
		if resolvedRev == nil {
			cur := ComputeTopicRevision(existingRaw)
			resolvedRev = &cur
		}
	}

	targetType := TypeReference
	if scope == "project" {
		targetType = TypeProject
	}
	if existingParsed != nil {
		targetType = existingParsed.Type
	}
	if _, ok := validTypes[fmType]; ok {
		targetType = fmType
	}
	if explicitType != "" {
		targetType = explicitType
	}

	targetMaint := MaintenanceAuto
	if existingParsed != nil && existingParsed.Maintenance != "" {
		targetMaint = existingParsed.Maintenance
	}
	if fmMaint != "" {
		targetMaint = fmMaint
	}
	if explicitMaint != "" {
		targetMaint = explicitMaint
	}

	var targetCodeRefs []string
	targetDesc := fmDesc
	if existingParsed != nil {
		targetCodeRefs = existingParsed.CodeRefs
		if targetDesc == "" && existingParsed.Description != "" {
			targetDesc = existingParsed.Description
		}
	}
	if explicitCodeRefs != nil {
		targetCodeRefs = explicitCodeRefs
	}
	if targetDesc == "" {
		targetDesc = extractMemoryDescription(cleanBody, topic)
	}

	putIn := PutTopicInput{
		Description:      targetDesc,
		Type:             targetType,
		Body:             cleanBody,
		ExpectedRevision: resolvedRev,
		Maintenance:      targetMaint,
		CodeRefs:         targetCodeRefs,
		Caller:           caller,
	}
	if scope == "project" {
		return s.PutProjectTopic(ctx, projectID, topic, putIn)
	}
	return s.PutBotTopic(ctx, botID, topic, putIn)
}

// InternalList lists all active memory topics visible to the calling Run in bot or project scope.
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
			Status:      string(it.Status),
			Source:      it.Source,
			Kind:        "memory",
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
// expectedRev is omitted (nil), the current revision is read atomically before
// deletion; when provided, strict optimistic locking is enforced.
func (s *Service) InternalDelete(
	ctx context.Context,
	botID string,
	projectID *string,
	topic string,
	expectedRev *string,
	rawScope string,
) (*InternalDeleteResult, error) {
	caller := WriteCaller{}
	if strings.TrimSpace(botID) != "" {
		caller = WriteCaller{IsAgentRun: true, BotID: strings.TrimSpace(botID)}
	}
	return s.InternalDeleteWithCaller(ctx, botID, projectID, topic, expectedRev, rawScope, caller)
}

// InternalDeleteWithCaller deletes a memory topic using an explicit WriteCaller
// identity so readonly project grants and provenance taint rules are enforced.
func (s *Service) InternalDeleteWithCaller(
	ctx context.Context,
	botID string,
	projectID *string,
	topic string,
	expectedRev *string,
	rawScope string,
	caller WriteCaller,
) (*InternalDeleteResult, error) {
	scope, pid, err := ResolveInternalScope(rawScope, projectID)
	if err != nil {
		return nil, err
	}
	if err := ValidateTopicName(topic); err != nil {
		return nil, err
	}
	if scope == "project" && strings.TrimSpace(botID) != "" {
		if err := s.CheckBotProjectWriteAccess(ctx, botID, pid); err != nil {
			return nil, err
		}
	}

	resolvedRev := ""
	if expectedRev != nil && strings.TrimSpace(*expectedRev) != "" {
		resolvedRev = strings.TrimSpace(*expectedRev)
	} else {
		var detail *TopicDetail
		if scope == "project" {
			detail, err = s.GetProjectTopic(ctx, pid, topic)
		} else {
			detail, err = s.GetBotTopic(ctx, botID, topic)
		}
		if err != nil {
			return nil, err
		}
		resolvedRev = detail.Revision
	}

	if scope == "project" {
		err = s.DeleteProjectTopicWithCaller(ctx, pid, topic, resolvedRev, caller)
	} else {
		err = s.DeleteBotTopicWithCaller(ctx, botID, topic, resolvedRev, caller)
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
			return nil, errno.NotFound.WithMessage(fmt.Sprintf("Bot %q was not found.", botID))
		}
		return nil, fmt.Errorf("lookup bot %q: %w", botID, err)
	}
	return row, nil
}

func (s *Service) requireProject(ctx context.Context, projectID string) error {
	_, err := s.db.ReaderQuery.Project.WithContext(ctx).Where(s.db.ReaderQuery.Project.ID.Eq(projectID)).First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return errno.NotFound.WithMessage(fmt.Sprintf("Project %q was not found.", projectID))
		}
		return fmt.Errorf("lookup project %q: %w", projectID, err)
	}
	return nil
}

func toTopicItem(p *parsedTopicFile, uri string) TopicItem {
	status := p.Status
	if status == "" {
		status = TopicStatusActive
	}
	source := p.Source
	if source == "" {
		source = SourceOwner
	}
	codeRefs := p.CodeRefs
	if codeRefs == nil {
		codeRefs = []string{}
	}
	return TopicItem{
		URI:          uri,
		Name:         p.Name,
		Description:  p.Description,
		Type:         p.Type,
		Maintenance:  p.Maintenance,
		Revision:     p.Revision,
		UpdatedAt:    p.UpdatedAt,
		Status:       status,
		SupersededBy: p.SupersededBy,
		Source:       source,
		CodeRefs:     codeRefs,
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
