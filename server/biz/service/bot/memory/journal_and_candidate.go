package memory

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/query"
	"github.com/LunaY77/ello/server/biz/service/bot/inbox"
)

// AppendWorkItemJournal appends a zero-LLM single-line closure entry to
// bots/<owner_bot_id>/memory/journal/YYYY-MM.md whenever a work item enters a
// terminal status (done or cancelled), and synchronously updates the Bot's
// SQLite FTS5 index without adding journal entries to MEMORY.md.
func (s *Service) AppendWorkItemJournal(
	ctx context.Context,
	ownerBotID, itemID, status, title, closedAtISO string,
) error {
	cleanBotID := strings.TrimSpace(ownerBotID)
	if cleanBotID == "" {
		return nil
	}
	if _, err := s.requireBot(ctx, cleanBotID); err != nil {
		return err
	}
	rootRel, err := botRootRel(cleanBotID)
	if err != nil {
		return err
	}

	ts, pErr := parseTimestampFlexible(closedAtISO)
	if pErr != nil {
		ts = s.db.Now()
	}
	ts = ts.UTC()
	monthSlug := ts.Format("2006-01")
	dateStr := ts.Format("2006-01-02")

	shortID := shortenWorkItemID(itemID)
	cleanStatus := strings.ToLower(strings.TrimSpace(status))
	cleanTitle := sanitizeSingleLineJournalText(title)
	if s.redactor != nil && cleanTitle != "" {
		cleanTitle = s.redactor.RedactText(cleanTitle)
	}
	if cleanTitle == "" {
		cleanTitle = "Untitled work item"
	}
	entryLine := fmt.Sprintf("- %s | %s | %s (item:%s)", dateStr, cleanStatus, cleanTitle, shortID)

	unlock := s.locks.Lock("bot:" + cleanBotID)
	defer unlock()

	journalRel := rootRel + "/memory/journal/" + monthSlug + ".md"
	existingRaw, _, exists, err := s.sandbox.ReadRegularFile(journalRel)
	if err != nil {
		return err
	}
	var contentBuilder strings.Builder
	if exists && len(strings.TrimSpace(string(existingRaw))) > 0 {
		existingText := strings.TrimRight(strings.ReplaceAll(string(existingRaw), "\r\n", "\n"), "\n")
		// Avoid duplicate consecutive entries on idempotent replay.
		lines := strings.Split(existingText, "\n")
		if len(lines) > 0 && strings.TrimSpace(lines[len(lines)-1]) == entryLine {
			return nil
		}
		contentBuilder.WriteString(existingText)
		contentBuilder.WriteByte('\n')
	} else {
		fmt.Fprintf(&contentBuilder, "# Work Item Journal (%s)\n\n", monthSlug)
	}
	contentBuilder.WriteString(entryLine)
	contentBuilder.WriteByte('\n')

	newBytes := []byte(contentBuilder.String())
	updatedAt, err := s.sandbox.WriteFileAtomic(journalRel, newBytes)
	if err != nil {
		return err
	}

	return s.upsertIndexedDoc(ctx, indexedDocSpec{
		DocKey:        journalDocKey(cleanBotID, monthSlug),
		ScopeKind:     "bot",
		ScopeID:       cleanBotID,
		Topic:         "journal/" + monthSlug,
		Description:   "Work item closure journal " + monthSlug,
		Type:          TypeReference,
		Status:        TopicStatusActive,
		SourceTrust:   SourceOwner,
		UpdatedAt:     updatedAt,
		ContentSHA256: ComputeSHA256(newBytes),
		Body:          string(newBytes),
	})
}

func shortenWorkItemID(raw string) string {
	clean := strings.TrimSpace(raw)
	if clean == "" {
		return "unknown"
	}
	if len(clean) <= 12 {
		return clean
	}
	if prefix, rest, ok := strings.Cut(clean, "_"); ok && len(rest) > 8 {
		return prefix + "_" + rest[len(rest)-8:]
	}
	return clean[:12]
}

func sanitizeSingleLineJournalText(raw string) string {
	replaced := strings.NewReplacer("\r", " ", "\n", " ", "\t", " ", "|", "/").Replace(raw)
	return strings.TrimSpace(strings.Join(strings.Fields(replaced), " "))
}

// downgradeWriteToCandidate persists a tainted or manual-protected write into
// bots/<bot_id>/memory/inferred/<topic>.md and publishes a pending
// memory_candidate Inbox card awaiting explicit Owner review.
func (s *Service) downgradeWriteToCandidate(
	ctx context.Context,
	botID, targetScope, projectID, topic, description string,
	memType Type,
	body, source string,
	sessionID *string,
) (*TopicDetail, error) {
	if _, err := s.requireBot(ctx, botID); err != nil {
		return nil, err
	}
	rootRel, err := botRootRel(botID)
	if err != nil {
		return nil, err
	}
	if err := s.ValidateMemoryContentSafety(description, body); err != nil {
		return nil, err
	}
	if description == "" {
		description = extractMemoryDescription(body, topic)
	}
	if _, ok := validTypes[memType]; !ok {
		if targetScope == "project" {
			memType = TypeProject
		} else {
			memType = TypeReference
		}
	}
	nowISO := s.db.NowISO()

	unlock := s.locks.Lock("bot:" + botID)
	inferredRel := rootRel + "/memory/inferred"
	if err := s.sandbox.EnsureDir(inferredRel); err != nil {
		unlock()
		return nil, err
	}
	raw, err := renderTopicMarkdown(TopicDraft{
		Name:        topic,
		Description: description,
		Type:        memType,
		Body:        body,
		Status:      TopicStatusActive,
		UpdatedAt:   nowISO,
		Source:      source,
	})
	if err != nil {
		unlock()
		return nil, err
	}
	fileRel := inferredRel + "/" + topic + ".md"
	updatedAt, wErr := s.sandbox.WriteFileAtomic(fileRel, raw)
	unlock()
	if wErr != nil {
		return nil, wErr
	}

	var projPtr *string
	if targetScope == "project" && strings.TrimSpace(projectID) != "" {
		pid := strings.TrimSpace(projectID)
		projPtr = &pid
	}
	cand := InferredCandidate{
		TopicName:       topic,
		Description:     description,
		Body:            strings.TrimSpace(body),
		Scope:           targetScope,
		ProjectID:       projPtr,
		MemoryType:      memType,
		Source:          source,
		SourceSessionID: sessionID,
		Confidence:      0.85,
	}
	if s.candidatePublisher != nil {
		if pubErr := s.candidatePublisher.PublishMemoryCandidate(ctx, botID, sessionID, cand); pubErr != nil {
			return nil, pubErr
		}
	}

	uri := fmt.Sprintf("ello://bots/%s/memory/inferred/%s", botID, topic)
	return &TopicDetail{
		TopicItem: TopicItem{
			URI:         uri,
			Name:        topic,
			Description: description,
			Type:        memType,
			Maintenance: MaintenanceAuto,
			Revision:    ComputeTopicRevision(raw),
			UpdatedAt:   updatedAt,
			Status:      TopicStatusPendingApproval,
			Source:      source,
			CodeRefs:    []string{},
		},
		Body: strings.TrimSpace(body),
	}, nil
}

// LockMemoryCandidate acquires per-Bot and optional per-Project locks in
// deterministic order (bot:<botID> before project:<projectID>) for zero-TOCTOU
// memory_candidate resolution. Implements inbox.MemoryCandidateTxApplier.
func (s *Service) LockMemoryCandidate(botID, projectID string) func() {
	var unlocks []func()
	if cleanBot := strings.TrimSpace(botID); cleanBot != "" {
		unlocks = append(unlocks, s.locks.Lock("bot:"+cleanBot))
	}
	if cleanProj := strings.TrimSpace(projectID); cleanProj != "" {
		unlocks = append(unlocks, s.locks.Lock("project:"+cleanProj))
	}
	return func() {
		for i := len(unlocks) - 1; i >= 0; i-- {
			unlocks[i]()
		}
	}
}

// ValidateCandidateContent checks topic slug validity and runs pre-disk secret
// and prompt-injection safety scanning before committing an approved candidate.
// Implements inbox.MemoryCandidateTxApplier.
func (s *Service) ValidateCandidateContent(topicName, description, body string) error {
	if err := ValidateTopicName(topicName); err != nil {
		return err
	}
	cleanBody, fmDesc, _, _ := stripEmbeddedFrontmatter(body)
	if strings.TrimSpace(description) == "" {
		description = fmDesc
	}
	return s.ValidateMemoryContentSafety(description, cleanBody)
}

type diskFileBackup struct {
	relPath string
	existed bool
	raw     []byte
}

func (s *Service) captureDiskFileBackup(relPath string) (diskFileBackup, error) {
	raw, _, existed, err := s.sandbox.ReadRegularFile(relPath)
	if err != nil {
		return diskFileBackup{}, err
	}
	return diskFileBackup{relPath: relPath, existed: existed, raw: raw}, nil
}

func (s *Service) restoreDiskBackups(backups []diskFileBackup) {
	for i := len(backups) - 1; i >= 0; i-- {
		b := backups[i]
		if !b.existed {
			_ = s.sandbox.RemoveRegularFile(b.relPath)
			continue
		}
		_, _ = s.sandbox.WriteFileAtomic(b.relPath, b.raw)
	}
}

// ApplyMemoryCandidateAcceptLocked promotes an approved (or edit-approved)
// memory_candidate into the target Bot or Project memory/<topic>.md (stamping
// source="owner", status="active"), rebuilds MEMORY.md, updates FTS5 tables and
// bots.memory_generation inside tx, cleans inferred/<topic>.md, and returns a
// byte-for-byte rollback closure in case SQLite commit fails.
// Implements inbox.MemoryCandidateTxApplier.
func (s *Service) ApplyMemoryCandidateAcceptLocked(
	ctx context.Context,
	tx *query.Query,
	spec inbox.MemoryCandidateCommitSpec,
) ([]dal.OutboxEvent, func(), error) {
	if err := ValidateTopicName(spec.TopicName); err != nil {
		return nil, nil, err
	}
	botRoot, err := botRootRel(spec.BotID)
	if err != nil {
		return nil, nil, err
	}
	inferredFileRel := botRoot + "/memory/inferred/" + spec.TopicName + ".md"

	scope := strings.ToLower(strings.TrimSpace(spec.Scope))
	if scope == "" {
		scope = "bot"
	}

	var (
		targetMemRel   string
		targetIndexRel string
		scopeID        string
		uri            string
		outboxScope    map[string]string
	)
	if scope == "project" {
		pid := strings.TrimSpace(spec.ProjectID)
		if err := s.requireProject(ctx, pid); err != nil {
			return nil, nil, err
		}
		pRel, rErr := projectMemRel(pid)
		if rErr != nil {
			return nil, nil, rErr
		}
		targetMemRel = pRel
		targetIndexRel = pRel + "/" + MemoryIndexFilename
		scopeID = pid
		uri = ProjectURI(pid, spec.TopicName)
		outboxScope = map[string]string{"project_id": pid}
	} else {
		scope = "bot"
		targetMemRel = botRoot + "/memory"
		targetIndexRel = botRoot + "/" + MemoryIndexFilename
		scopeID = spec.BotID
		uri = BotURI(spec.BotID, spec.TopicName)
		outboxScope = map[string]string{"bot_id": spec.BotID}
	}

	cleanBody, fmDesc, fmType, fmMaint := stripEmbeddedFrontmatter(spec.Body)
	desc := strings.TrimSpace(spec.Description)
	if desc == "" {
		desc = fmDesc
	}
	if desc == "" {
		desc = extractMemoryDescription(cleanBody, spec.TopicName)
	}
	memType := Type(strings.TrimSpace(spec.MemoryType))
	if _, ok := validTypes[memType]; !ok {
		if _, ok2 := validTypes[fmType]; ok2 {
			memType = fmType
		} else if scope == "project" {
			memType = TypeProject
		} else {
			memType = TypeUser
		}
	}
	if err := s.ValidateMemoryContentSafety(desc, cleanBody); err != nil {
		return nil, nil, err
	}

	targetFileRel := targetMemRel + "/" + spec.TopicName + ".md"
	var backups []diskFileBackup
	for _, rel := range []string{targetFileRel, targetIndexRel, inferredFileRel} {
		bk, bErr := s.captureDiskFileBackup(rel)
		if bErr != nil {
			return nil, nil, bErr
		}
		backups = append(backups, bk)
	}

	// Preserve existing maintenance/code_refs if overwriting an existing valid topic;
	// back up and reject if the existing topic file has corrupted YAML frontmatter.
	maint := MaintenanceAuto
	var codeRefs []string
	if backups[0].existed {
		existingParsed, pErr := parseTopicMarkdown(spec.TopicName, backups[0].raw, spec.NowISO)
		if pErr != nil {
			return nil, nil, backupCorruptTopicFile(s.sandbox, targetMemRel, spec.TopicName, backups[0].raw, pErr)
		}
		maint = existingParsed.Maintenance
		codeRefs = existingParsed.CodeRefs
	}
	if fmMaint == MaintenanceAuto || fmMaint == MaintenanceManual {
		maint = fmMaint
	}

	rendered, err := renderTopicMarkdown(TopicDraft{
		Name:        spec.TopicName,
		Description: desc,
		Type:        memType,
		Body:        cleanBody,
		Maintenance: maint,
		Status:      TopicStatusActive,
		UpdatedAt:   spec.NowISO,
		Source:      SourceOwner,
		CodeRefs:    codeRefs,
	})
	if err != nil {
		return nil, nil, err
	}

	rollbackFn := func() {
		s.restoreDiskBackups(backups)
	}

	if scope == "project" {
		if err := s.sandbox.EnsureDir(targetMemRel); err != nil {
			return nil, nil, err
		}
	} else {
		if _, err := s.EnsureBotLayout(ctx, spec.BotID, ""); err != nil {
			return nil, nil, err
		}
	}

	updatedAt, err := s.sandbox.WriteFileAtomic(targetFileRel, rendered)
	if err != nil {
		rollbackFn()
		return nil, nil, err
	}
	if _, err := rebuildIndexInSandboxDir(s.sandbox, targetMemRel, targetIndexRel); err != nil {
		rollbackFn()
		return nil, nil, err
	}
	if rmErr := s.sandbox.RemoveRegularFile(inferredFileRel); rmErr != nil && !errors.Is(rmErr, os.ErrNotExist) {
		rollbackFn()
		return nil, nil, rmErr
	}

	parsed, err := parseTopicMarkdown(spec.TopicName, rendered, updatedAt)
	if err != nil {
		rollbackFn()
		return nil, nil, err
	}
	if err := s.upsertIndexedDocInTx(ctx, tx, specFromParsedTopic(scope, scopeID, parsed)); err != nil {
		rollbackFn()
		return nil, nil, err
	}
	if scope == "bot" {
		if err := incrementBotMemoryGenerationInTx(ctx, tx, spec.BotID, spec.NowISO); err != nil {
			rollbackFn()
			return nil, nil, err
		}
	}

	ev := dal.OutboxEvent{
		Entity:   "memory",
		Action:   dal.ChangeActionUpdated,
		EntityID: uri,
		Scope:    outboxScope,
		Patch: memoryChangePatch{
			Scope:    scope,
			Topic:    spec.TopicName,
			URI:      uri,
			Revision: parsed.Revision,
			Status:   string(TopicStatusActive),
		},
	}
	return []dal.OutboxEvent{ev}, rollbackFn, nil
}

// NotifyMemoryCandidateCommitted fires the memory mutation callback strictly
// after ResolveMemoryCandidate commits its SQLite WriteTx and releases locks.
// Implements inbox.MemoryCandidateTxApplier.
func (s *Service) NotifyMemoryCandidateCommitted(scope, scopeID string) {
	s.notifyMemoryMutation(WriteCaller{}, scope, scopeID)
}

// ApplyMemoryCandidateRejectLocked removes bots/<bot_id>/memory/inferred/<topic>.md
// and returns a byte-for-byte rollback closure in case SQLite commit fails.
// Implements inbox.MemoryCandidateTxApplier.
func (s *Service) ApplyMemoryCandidateRejectLocked(
	botID, topicName string,
) (func(), error) {
	if err := ValidateTopicName(topicName); err != nil {
		return nil, err
	}
	botRoot, err := botRootRel(botID)
	if err != nil {
		return nil, err
	}
	inferredFileRel := botRoot + "/memory/inferred/" + topicName + ".md"
	bk, err := s.captureDiskFileBackup(inferredFileRel)
	if err != nil {
		return nil, err
	}
	if !bk.existed {
		return func() {}, nil
	}
	if rmErr := s.sandbox.RemoveRegularFile(inferredFileRel); rmErr != nil && !errors.Is(rmErr, os.ErrNotExist) {
		return nil, rmErr
	}
	return func() {
		s.restoreDiskBackups([]diskFileBackup{bk})
	}, nil
}

func incrementBotMemoryGenerationInTx(ctx context.Context, tx *query.Query, botID, nowISO string) error {
	cur, err := tx.Bot.WithContext(ctx).
		Select(tx.Bot.ID, tx.Bot.MemoryGeneration).
		Where(tx.Bot.ID.Eq(botID)).
		First()
	if err != nil {
		return err
	}
	_, err = tx.Bot.WithContext(ctx).
		Where(tx.Bot.ID.Eq(botID)).
		UpdateSimple(
			tx.Bot.MemoryGeneration.Value(cur.MemoryGeneration+1),
			tx.Bot.UpdatedAt.Value(nowISO),
		)
	return err
}
