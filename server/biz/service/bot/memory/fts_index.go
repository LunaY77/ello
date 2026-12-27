package memory

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"gorm.io/gorm/clause"

	"github.com/LunaY77/ello/server/biz/dal"
	daljournal "github.com/LunaY77/ello/server/biz/dal/journal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
)

// Progressive disclosure and search response budget limits.
const (
	TargetChunkMinRunes         = 800
	TargetChunkMaxRunes         = 1200
	MaxL0SummaryRunes           = 256
	MaxL1OutlineHeadings        = 24
	MaxL1FirstParaRunes         = 400
	MaxSearchSnippetChars       = 2000
	MaxSearchTotalResponseChars = 8000
	AutomationSessionBM25Weight = 0.35
)

// MarkdownChunk represents a single code-fence-safe chunk extracted from a
// Markdown document.
type MarkdownChunk struct {
	Index   int
	Heading string
	RawText string
}

// ChunkMarkdown splits a Markdown body into chunks targeting ~800-1200 runes
// around heading and paragraph boundaries while guaranteeing that fenced code
// blocks (``` or ~~~) are never split mid-fence.
func ChunkMarkdown(body string) []MarkdownChunk {
	normalized := strings.TrimSpace(strings.ReplaceAll(body, "\r\n", "\n"))
	if normalized == "" {
		return nil
	}
	lines := strings.Split(normalized, "\n")

	type headingEntry struct {
		level int
		title string
	}
	var (
		headingStack []headingEntry
		chunks       []MarkdownChunk
		buf          strings.Builder
		bufRunes     int
		chunkHeading string
		inFence      bool
		fenceChar    byte
		fenceLen     int
	)

	currentBreadcrumb := func() string {
		if len(headingStack) == 0 {
			return ""
		}
		parts := make([]string, len(headingStack))
		for i, h := range headingStack {
			parts[i] = h.title
		}
		return strings.Join(parts, " > ")
	}

	flush := func() {
		txt := strings.TrimSpace(buf.String())
		buf.Reset()
		bufRunes = 0
		if txt == "" {
			return
		}
		chunks = append(chunks, MarkdownChunk{
			Index:   len(chunks),
			Heading: chunkHeading,
			RawText: txt,
		})
	}

	for _, line := range lines {
		trimmed := strings.TrimSpace(line)

		// Detect opening or closing CommonMark code fences.
		if ch, count, ok := parseCodeFencePrefix(trimmed); ok {
			if !inFence {
				inFence = true
				fenceChar = ch
				fenceLen = count
			} else if ch == fenceChar && count >= fenceLen && strings.TrimSpace(trimmed[count:]) == "" {
				// Append closing fence line to the current chunk before allowing splits.
				if buf.Len() > 0 {
					buf.WriteByte('\n')
					bufRunes++
				}
				buf.WriteString(line)
				bufRunes += utf8.RuneCountInString(line)
				inFence = false
				fenceChar = 0
				fenceLen = 0
				if bufRunes >= TargetChunkMaxRunes {
					flush()
					chunkHeading = currentBreadcrumb()
				}
				continue
			}
		}

		if !inFence {
			if level, title, isHeading := parseATXHeading(trimmed); isHeading {
				if bufRunes >= TargetChunkMinRunes/2 && buf.Len() > 0 {
					flush()
				}
				for len(headingStack) > 0 && headingStack[len(headingStack)-1].level >= level {
					headingStack = headingStack[:len(headingStack)-1]
				}
				headingStack = append(headingStack, headingEntry{level: level, title: title})
				if buf.Len() == 0 {
					chunkHeading = currentBreadcrumb()
				}
			} else if trimmed == "" && bufRunes >= TargetChunkMinRunes {
				flush()
				chunkHeading = currentBreadcrumb()
				continue
			} else if bufRunes > 0 && bufRunes+utf8.RuneCountInString(line) > TargetChunkMaxRunes {
				flush()
				chunkHeading = currentBreadcrumb()
			}
		}

		if buf.Len() == 0 && chunkHeading == "" {
			chunkHeading = currentBreadcrumb()
		}
		if buf.Len() > 0 {
			buf.WriteByte('\n')
			bufRunes++
		}
		buf.WriteString(line)
		bufRunes += utf8.RuneCountInString(line)
	}
	flush()
	return chunks
}

func parseCodeFencePrefix(trimmed string) (byte, int, bool) {
	if len(trimmed) < 3 {
		return 0, 0, false
	}
	ch := trimmed[0]
	if ch != '`' && ch != '~' {
		return 0, 0, false
	}
	count := 0
	for count < len(trimmed) && trimmed[count] == ch {
		count++
	}
	if count < 3 {
		return 0, 0, false
	}
	return ch, count, true
}

func parseATXHeading(trimmed string) (int, string, bool) {
	if !strings.HasPrefix(trimmed, "#") {
		return 0, "", false
	}
	level := 0
	for level < len(trimmed) && level < 6 && trimmed[level] == '#' {
		level++
	}
	if level == 0 || level >= len(trimmed) || trimmed[level] != ' ' {
		return 0, "", false
	}
	title := strings.TrimSpace(strings.TrimRight(trimmed[level:], "# "))
	if title == "" {
		return 0, "", false
	}
	return level, title, true
}

// BuildL0AndL1 deterministically derives zero-LLM progressive-disclosure
// previews:
//   - L0: concise <= 256-rune summary combining description and leading prose.
//   - L1: up to 24 Markdown headings plus the first prose paragraph (<= 400 runes).
func BuildL0AndL1(description, body string) (l0Summary, l1Outline string) {
	normalized := strings.TrimSpace(strings.ReplaceAll(body, "\r\n", "\n"))
	lines := strings.Split(normalized, "\n")

	var (
		headings       []string
		firstParaLines []string
		inFence        bool
		fenceChar      byte
		fenceLen       int
		paraDone       bool
	)

	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if ch, count, ok := parseCodeFencePrefix(trimmed); ok {
			if !inFence {
				inFence = true
				fenceChar = ch
				fenceLen = count
			} else if ch == fenceChar && count >= fenceLen && strings.TrimSpace(trimmed[count:]) == "" {
				inFence = false
				fenceChar = 0
				fenceLen = 0
			}
			continue
		}
		if inFence {
			continue
		}
		if level, title, isHeading := parseATXHeading(trimmed); isHeading {
			if len(headings) < MaxL1OutlineHeadings {
				headings = append(headings, strings.Repeat("#", level)+" "+title)
			}
			if len(firstParaLines) > 0 {
				paraDone = true
			}
			continue
		}
		if trimmed == "" {
			if len(firstParaLines) > 0 {
				paraDone = true
			}
			continue
		}
		if !paraDone {
			firstParaLines = append(firstParaLines, trimmed)
		}
	}

	firstPara := strings.Join(firstParaLines, " ")
	cleanDesc := strings.TrimSpace(description)
	switch {
	case cleanDesc != "" && firstPara != "" && !strings.EqualFold(cleanDesc, firstPara):
		l0Summary = truncateRunesClean(cleanDesc+" — "+firstPara, MaxL0SummaryRunes)
	case cleanDesc != "":
		l0Summary = truncateRunesClean(cleanDesc, MaxL0SummaryRunes)
	default:
		l0Summary = truncateRunesClean(firstPara, MaxL0SummaryRunes)
	}

	var l1Parts []string
	if len(headings) > 0 {
		l1Parts = append(l1Parts, strings.Join(headings, "\n"))
	}
	if firstPara != "" {
		l1Parts = append(l1Parts, truncateRunesClean(firstPara, MaxL1FirstParaRunes))
	}
	l1Outline = truncateRunesClean(strings.Join(l1Parts, "\n\n"), MaxSearchSnippetChars)
	if l1Outline == "" {
		l1Outline = l0Summary
	}
	return l0Summary, l1Outline
}

func truncateRunesClean(s string, maxRunes int) string {
	s = strings.TrimSpace(s)
	if maxRunes <= 0 || s == "" {
		return ""
	}
	rs := []rune(s)
	if len(rs) <= maxRunes {
		return s
	}
	if maxRunes <= 3 {
		return string(rs[:maxRunes])
	}
	return strings.TrimSpace(string(rs[:maxRunes-3])) + "..."
}

func topicDocKey(scopeKind, scopeID, topic string) string {
	return scopeKind + ":" + scopeID + ":topic:" + topic
}

func journalDocKey(botID, monthSlug string) string {
	return "bot:" + botID + ":journal:" + monthSlug
}

type indexedDocSpec struct {
	DocKey        string
	ScopeKind     string
	ScopeID       string
	Topic         string
	Description   string
	Type          Type
	Status        TopicStatus
	SourceTrust   string
	UpdatedAt     string
	ContentSHA256 string
	Body          string
	CodeRefs      []string
}

func (s *Service) upsertIndexedDoc(ctx context.Context, spec indexedDocSpec) error {
	return s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		return nil, s.upsertIndexedDocInTx(ctx, tx, spec)
	})
}

func (s *Service) upsertIndexedDocInTx(ctx context.Context, tx *query.Query, spec indexedDocSpec) error {
	statusStr := string(spec.Status)
	if statusStr == "" {
		statusStr = string(TopicStatusActive)
	}
	sourceStr := strings.TrimSpace(spec.SourceTrust)
	if sourceStr == "" {
		sourceStr = SourceOwner
	}
	updatedAt := strings.TrimSpace(spec.UpdatedAt)
	nowISO := s.db.NowISO()
	if updatedAt == "" {
		updatedAt = nowISO
	}
	codeRefs := spec.CodeRefs
	if codeRefs == nil {
		codeRefs = []string{}
	}
	codeRefsBytes, err := json.Marshal(codeRefs)
	if err != nil {
		codeRefsBytes = []byte("[]")
	}
	l0, l1 := BuildL0AndL1(spec.Description, spec.Body)

	if _, err := tx.MemoryChunk.WithContext(ctx).
		Where(tx.MemoryChunk.DocKey.Eq(spec.DocKey)).
		Delete(); err != nil {
		return fmt.Errorf("delete old memory_chunks for %q: %w", spec.DocKey, err)
	}
	if _, err := tx.MemoryIndexMeta.WithContext(ctx).
		Where(tx.MemoryIndexMeta.DocKey.Eq(spec.DocKey)).
		Delete(); err != nil {
		return fmt.Errorf("delete old memory_index_meta for %q: %w", spec.DocKey, err)
	}

	metaRow := &model.MemoryIndexMeta{
		DocKey:        spec.DocKey,
		ScopeKind:     spec.ScopeKind,
		ScopeID:       spec.ScopeID,
		Topic:         spec.Topic,
		Status:        statusStr,
		SourceTrust:   sourceStr,
		UpdatedAt:     updatedAt,
		ContentSHA256: spec.ContentSHA256,
		L0Summary:     l0,
		L1Outline:     l1,
		CodeRefsJSON:  string(codeRefsBytes),
		IndexedAt:     nowISO,
	}
	if err := tx.MemoryIndexMeta.WithContext(ctx).Create(metaRow); err != nil {
		return fmt.Errorf("insert memory_index_meta for %q: %w", spec.DocKey, err)
	}

	mdChunks := ChunkMarkdown(spec.Body)
	if len(mdChunks) == 0 {
		mdChunks = []MarkdownChunk{{
			Index:   0,
			Heading: spec.Topic,
			RawText: spec.Description,
		}}
	}
	headerTokens := TokenizeForIndex(spec.Topic + " " + spec.Description + " " + string(spec.Type) + " " + strings.Join(codeRefs, " "))
	chunkRows := make([]*model.MemoryChunk, 0, len(mdChunks))
	for _, ch := range mdChunks {
		tokStream := strings.TrimSpace(headerTokens + " " + TokenizeForIndex(ch.Heading+" "+ch.RawText))
		if tokStream == "" {
			tokStream = strings.ToLower(spec.Topic)
		}
		chunkRows = append(chunkRows, &model.MemoryChunk{
			DocKey:       spec.DocKey,
			ScopeKind:    spec.ScopeKind,
			ScopeID:      spec.ScopeID,
			Topic:        spec.Topic,
			Status:       statusStr,
			ChunkIndex:   int64(ch.Index),
			Heading:      ch.Heading,
			RawText:      ch.RawText,
			SearchTokens: tokStream,
		})
	}
	if err := tx.MemoryChunk.WithContext(ctx).Create(chunkRows...); err != nil {
		return fmt.Errorf("insert memory_chunks for %q: %w", spec.DocKey, err)
	}
	return nil
}

func (s *Service) deleteIndexedDoc(ctx context.Context, docKey string) error {
	return s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		return nil, s.deleteIndexedDocInTx(ctx, tx, docKey)
	})
}

func (s *Service) deleteIndexedDocInTx(ctx context.Context, tx *query.Query, docKey string) error {
	if _, err := tx.MemoryChunk.WithContext(ctx).Where(tx.MemoryChunk.DocKey.Eq(docKey)).Delete(); err != nil {
		return err
	}
	if _, err := tx.MemoryIndexMeta.WithContext(ctx).Where(tx.MemoryIndexMeta.DocKey.Eq(docKey)).Delete(); err != nil {
		return err
	}
	return nil
}

func specFromParsedTopic(scopeKind, scopeID string, p *parsedTopicFile) indexedDocSpec {
	return indexedDocSpec{
		DocKey:        topicDocKey(scopeKind, scopeID, p.Name),
		ScopeKind:     scopeKind,
		ScopeID:       scopeID,
		Topic:         p.Name,
		Description:   p.Description,
		Type:          p.Type,
		Status:        p.Status,
		SourceTrust:   p.Source,
		UpdatedAt:     p.UpdatedAt,
		ContentSHA256: ComputeSHA256(p.RawBytes),
		Body:          p.Body,
		CodeRefs:      p.CodeRefs,
	}
}

// RebuildBotMemoryIndex deterministically wipes and rebuilds all SQLite FTS5
// derived tables (memory_index_meta, memory_chunks, memory_chunks_fts,
// session_chunks, session_chunks_fts) and bots/<bot_id>/MEMORY.md from the Bot's
// on-disk Markdown truth files (memory/*.md, memory/archive/*.md,
// memory/journal/*.md, and sessions/*.v4.jsonl).
func (s *Service) RebuildBotMemoryIndex(ctx context.Context, botID string) (*RebuildResult, error) {
	if _, err := s.requireBot(ctx, botID); err != nil {
		return nil, err
	}
	rootRel, err := botRootRel(botID)
	if err != nil {
		return nil, err
	}

	unlock := s.locks.Lock("bot:" + botID)
	res, err := s.rebuildBotScopeLocked(ctx, botID, rootRel)
	unlock()
	return res, err
}

func (s *Service) rebuildBotScopeLocked(ctx context.Context, botID, rootRel string) (*RebuildResult, error) {
	activeTopics, activeProblems, err := listTopicsInSandboxDir(s.sandbox, rootRel+"/memory", true)
	if err != nil {
		return nil, err
	}
	archivedTopics, archivedProblems, err := listTopicsInSandboxDir(s.sandbox, rootRel+"/memory/archive", true)
	if err != nil {
		return nil, err
	}
	for _, p := range append(activeProblems, archivedProblems...) {
		s.logger.WarnContext(ctx, "memory rebuild: skipped corrupted bot topic file",
			"bot_id", botID, "file", p.File, "reason", p.Message)
	}
	journals, err := s.readJournalFilesLocked(rootRel + "/memory/journal")
	if err != nil {
		return nil, err
	}

	if _, err := rebuildIndexInSandboxDir(s.sandbox, rootRel+"/memory", rootRel+"/"+MemoryIndexFilename); err != nil {
		return nil, err
	}

	activeNames := make(map[string]struct{}, len(activeTopics))
	specs := make([]indexedDocSpec, 0, len(activeTopics)+len(archivedTopics)+len(journals))
	for _, t := range activeTopics {
		t.Status = TopicStatusActive
		activeNames[t.Name] = struct{}{}
		specs = append(specs, specFromParsedTopic("bot", botID, t))
	}
	for _, t := range archivedTopics {
		if _, dup := activeNames[t.Name]; dup {
			continue
		}
		if t.Status == "" || t.Status == TopicStatusActive {
			t.Status = TopicStatusArchived
		}
		specs = append(specs, specFromParsedTopic("bot", botID, t))
	}
	for _, j := range journals {
		specs = append(specs, indexedDocSpec{
			DocKey:        journalDocKey(botID, j.monthSlug),
			ScopeKind:     "bot",
			ScopeID:       botID,
			Topic:         "journal/" + j.monthSlug,
			Description:   "Work item closure journal " + j.monthSlug,
			Type:          TypeReference,
			Status:        TopicStatusActive,
			SourceTrust:   SourceOwner,
			UpdatedAt:     j.updatedAt,
			ContentSHA256: ComputeSHA256(j.raw),
			Body:          string(j.raw),
		})
	}

	var chunksCount int
	if err := s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		if _, err := tx.MemoryChunk.WithContext(ctx).
			Where(tx.MemoryChunk.ScopeKind.Eq("bot"), tx.MemoryChunk.ScopeID.Eq(botID)).
			Delete(); err != nil {
			return nil, err
		}
		if _, err := tx.MemoryIndexMeta.WithContext(ctx).
			Where(tx.MemoryIndexMeta.ScopeKind.Eq("bot"), tx.MemoryIndexMeta.ScopeID.Eq(botID)).
			Delete(); err != nil {
			return nil, err
		}
		if _, err := tx.SessionChunk.WithContext(ctx).
			Where(tx.SessionChunk.BotID.Eq(botID)).
			Delete(); err != nil {
			return nil, err
		}
		for _, sp := range specs {
			if err := s.upsertIndexedDocInTx(ctx, tx, sp); err != nil {
				return nil, err
			}
		}
		cnt, cErr := tx.MemoryChunk.WithContext(ctx).
			Where(tx.MemoryChunk.ScopeKind.Eq("bot"), tx.MemoryChunk.ScopeID.Eq(botID)).
			Count()
		if cErr != nil {
			return nil, cErr
		}
		chunksCount = int(cnt)
		return nil, nil
	}); err != nil {
		return nil, err
	}

	sessionsIndexed, sessionChunks, err := s.syncBotSessionChunksLocked(ctx, botID, true)
	if err != nil {
		return nil, err
	}

	return &RebuildResult{
		OK:              true,
		Scope:           "bot",
		BotID:           botID,
		TopicsIndexed:   len(activeTopics) + len(archivedTopics),
		JournalsIndexed: len(journals),
		SessionsIndexed: sessionsIndexed,
		ChunksIndexed:   chunksCount + sessionChunks,
	}, nil
}

// RebuildProjectMemoryIndex deterministically wipes and rebuilds all SQLite
// FTS5 derived tables and projects/<project_id>/memory/MEMORY.md for projectID.
func (s *Service) RebuildProjectMemoryIndex(ctx context.Context, projectID string) (*RebuildResult, error) {
	if err := s.requireProject(ctx, projectID); err != nil {
		return nil, err
	}
	memRel, err := projectMemRel(projectID)
	if err != nil {
		return nil, err
	}

	unlock := s.locks.Lock("project:" + projectID)
	res, err := s.rebuildProjectScopeLocked(ctx, projectID, memRel)
	unlock()
	return res, err
}

func (s *Service) rebuildProjectScopeLocked(ctx context.Context, projectID, memRel string) (*RebuildResult, error) {
	activeTopics, activeProblems, err := listTopicsInSandboxDir(s.sandbox, memRel, true)
	if err != nil {
		return nil, err
	}
	archivedTopics, archivedProblems, err := listTopicsInSandboxDir(s.sandbox, memRel+"/archive", true)
	if err != nil {
		return nil, err
	}
	for _, p := range append(activeProblems, archivedProblems...) {
		s.logger.WarnContext(ctx, "memory rebuild: skipped corrupted project topic file",
			"project_id", projectID, "file", p.File, "reason", p.Message)
	}
	if _, err := rebuildIndexInSandboxDir(s.sandbox, memRel, ""); err != nil {
		return nil, err
	}

	activeNames := make(map[string]struct{}, len(activeTopics))
	specs := make([]indexedDocSpec, 0, len(activeTopics)+len(archivedTopics))
	for _, t := range activeTopics {
		t.Status = TopicStatusActive
		activeNames[t.Name] = struct{}{}
		specs = append(specs, specFromParsedTopic("project", projectID, t))
	}
	for _, t := range archivedTopics {
		if _, dup := activeNames[t.Name]; dup {
			continue
		}
		if t.Status == "" || t.Status == TopicStatusActive {
			t.Status = TopicStatusArchived
		}
		specs = append(specs, specFromParsedTopic("project", projectID, t))
	}

	var chunksCount int
	if err := s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		if _, err := tx.MemoryChunk.WithContext(ctx).
			Where(tx.MemoryChunk.ScopeKind.Eq("project"), tx.MemoryChunk.ScopeID.Eq(projectID)).
			Delete(); err != nil {
			return nil, err
		}
		if _, err := tx.MemoryIndexMeta.WithContext(ctx).
			Where(tx.MemoryIndexMeta.ScopeKind.Eq("project"), tx.MemoryIndexMeta.ScopeID.Eq(projectID)).
			Delete(); err != nil {
			return nil, err
		}
		for _, sp := range specs {
			if err := s.upsertIndexedDocInTx(ctx, tx, sp); err != nil {
				return nil, err
			}
		}
		cnt, cErr := tx.MemoryChunk.WithContext(ctx).
			Where(tx.MemoryChunk.ScopeKind.Eq("project"), tx.MemoryChunk.ScopeID.Eq(projectID)).
			Count()
		if cErr != nil {
			return nil, cErr
		}
		chunksCount = int(cnt)
		return nil, nil
	}); err != nil {
		return nil, err
	}

	return &RebuildResult{
		OK:            true,
		Scope:         "project",
		ProjectID:     projectID,
		TopicsIndexed: len(activeTopics) + len(archivedTopics),
		ChunksIndexed: chunksCount,
	}, nil
}

type rawJournalFile struct {
	monthSlug string
	updatedAt string
	raw       []byte
}

func (s *Service) readJournalFilesLocked(relJournalDir string) ([]rawJournalFile, error) {
	entries, err := s.sandbox.ListDirEntries(relJournalDir)
	if err != nil || len(entries) == 0 {
		return nil, err
	}
	var names []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".md") {
			names = append(names, e.Name())
		}
	}
	slices.Sort(names)
	out := make([]rawJournalFile, 0, len(names))
	for _, name := range names {
		raw, updatedAt, exists, rErr := s.sandbox.ReadRegularFile(relJournalDir + "/" + name)
		if rErr != nil {
			return nil, rErr
		}
		if !exists || len(bytes.TrimSpace(raw)) == 0 {
			continue
		}
		out = append(out, rawJournalFile{
			monthSlug: strings.TrimSuffix(name, ".md"),
			updatedAt: updatedAt,
			raw:       raw,
		})
	}
	return out, nil
}

// ensureScopeIndexed guarantees that out-of-band or fixture Markdown files on
// disk are indexed into FTS5 before executing a search query, while skipping
// lock acquisition and write amplification when the scope has no indexable files.
func (s *Service) ensureScopeIndexed(ctx context.Context, scopeKind, scopeID string) error {
	cnt, err := s.db.ReaderQuery.MemoryIndexMeta.WithContext(ctx).
		Where(
			s.db.ReaderQuery.MemoryIndexMeta.ScopeKind.Eq(scopeKind),
			s.db.ReaderQuery.MemoryIndexMeta.ScopeID.Eq(scopeID),
		).
		Count()
	if err != nil || cnt > 0 {
		return err
	}
	hasFiles, err := s.hasIndexableFilesOnDisk(scopeKind, scopeID)
	if err != nil || !hasFiles {
		return err
	}
	if scopeKind == "project" {
		memRel, rErr := projectMemRel(scopeID)
		if rErr != nil {
			return rErr
		}
		unlock := s.locks.Lock("project:" + scopeID)
		_, err = s.rebuildProjectScopeLocked(ctx, scopeID, memRel)
		unlock()
		return err
	}
	rootRel, rErr := botRootRel(scopeID)
	if rErr != nil {
		return rErr
	}
	unlock := s.locks.Lock("bot:" + scopeID)
	_, err = s.rebuildBotScopeLocked(ctx, scopeID, rootRel)
	unlock()
	return err
}

func (s *Service) hasIndexableFilesOnDisk(scopeKind, scopeID string) (bool, error) {
	if scopeKind == "project" {
		memRel, err := projectMemRel(scopeID)
		if err != nil {
			return false, err
		}
		if ok, err := s.dirHasMarkdownFiles(memRel, MemoryIndexFilename, ArchiveLogFilename); err != nil || ok {
			return ok, err
		}
		return s.dirHasMarkdownFiles(memRel + "/archive")
	}
	rootRel, err := botRootRel(scopeID)
	if err != nil {
		return false, err
	}
	if ok, err := s.dirHasMarkdownFiles(rootRel+"/memory", MemoryIndexFilename, ArchiveLogFilename); err != nil || ok {
		return ok, err
	}
	if ok, err := s.dirHasMarkdownFiles(rootRel + "/memory/archive"); err != nil || ok {
		return ok, err
	}
	return s.dirHasMarkdownFiles(rootRel + "/memory/journal")
}

func (s *Service) dirHasMarkdownFiles(relDir string, ignoreNames ...string) (bool, error) {
	entries, err := s.sandbox.ListDirEntries(relDir)
	if err != nil || len(entries) == 0 {
		return false, err
	}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		if !strings.HasSuffix(strings.ToLower(name), ".md") {
			continue
		}
		ignored := false
		for _, ig := range ignoreNames {
			if strings.EqualFold(name, ig) {
				ignored = true
				break
			}
		}
		if !ignored {
			return true, nil
		}
	}
	return false, nil
}

// SyncBotSessionChunks incrementally synchronizes active-branch transcript
// turns from a Bot's .v4.jsonl journals into session_chunks / session_chunks_fts,
// serializing on the per-Bot mutex and isolating rows strictly by bot_id.
func (s *Service) SyncBotSessionChunks(ctx context.Context, botID string) error {
	unlock := s.locks.Lock("bot:" + botID)
	defer unlock()
	_, _, err := s.syncBotSessionChunksLocked(ctx, botID, false)
	return err
}

// syncBotSessionChunksLocked requires the caller to hold s.locks.Lock("bot:" + botID).
func (s *Service) syncBotSessionChunksLocked(ctx context.Context, botID string, full bool) (sessionsIndexed, chunksAdded int, err error) {
	sq := s.db.ReaderQuery.Session
	sessions, err := sq.WithContext(ctx).
		Where(sq.BotID.Eq(botID), sq.Ephemeral.Eq(0)).
		Order(sq.UpdatedAt.Asc(), sq.ID.Asc()).
		Find()
	if err != nil || len(sessions) == 0 {
		return 0, 0, err
	}

	type maxSeqRow struct {
		SessionID string `gorm:"column:session_id"`
		MaxSeq    int64  `gorm:"column:max_seq"`
		RowCount  int64  `gorm:"column:row_count"`
	}
	existingMax := make(map[string]maxSeqRow, len(sessions))
	rewoundSessions := make(map[string]struct{})
	if !full {
		var aggs []maxSeqRow
		if qErr := s.db.ReaderDB.WithContext(ctx).
			Raw(`SELECT session_id, COALESCE(MAX(node_seq), 0) AS max_seq, COUNT(*) AS row_count FROM session_chunks WHERE bot_id = ? GROUP BY session_id`, botID).
			Scan(&aggs).Error; qErr == nil {
			for _, a := range aggs {
				existingMax[a.SessionID] = a
			}
		}
		// Detect sessions where already-indexed chunks now belong to inactive
		// (rewound) branch nodes. Real Ello Rewind keeps sessions.latest_seq
		// monotonically increasing on the new branch, so seq comparison alone
		// cannot spot ghost chunks from the deactivated branch.
		var rewoundIDs []string
		if qErr := s.db.ReaderDB.WithContext(ctx).
			Raw(`SELECT DISTINCT sc.session_id
				FROM session_chunks sc
				JOIN session_nodes sn ON sn.session_id = sc.session_id AND sn.seq = sc.node_seq
				WHERE sc.bot_id = ? AND sn.is_on_active_branch = 0`, botID).
			Scan(&rewoundIDs).Error; qErr == nil {
			for _, sid := range rewoundIDs {
				rewoundSessions[sid] = struct{}{}
			}
		}
	}

	for _, sess := range sessions {
		safeSID, vErr := ValidateSafeSegment(sess.ID, "session_id")
		if vErr != nil {
			continue
		}
		raw, fileUpdatedAt, exists, rErr := s.sandbox.ReadRegularFile("sessions/" + safeSID + ".v4.jsonl")
		if rErr != nil || !exists || len(bytes.TrimSpace(raw)) == 0 {
			continue
		}

		agg, hasExisting := existingMax[sess.ID]
		_, hasRewoundChunks := rewoundSessions[sess.ID]
		// Only short-circuit when indexed max_seq matches LatestSeq exactly and
		// no indexed chunk belongs to a deactivated (rewound) branch node.
		if !full && hasExisting && !hasRewoundChunks && sess.LatestSeq > 0 && agg.MaxSeq == sess.LatestSeq {
			sessionsIndexed++
			continue
		}

		turns := s.extractSessionTurnsForIndex(ctx, sess, raw, fileUpdatedAt)
		if len(turns) == 0 {
			if !full && hasExisting {
				if err := s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
					_, dErr := tx.SessionChunk.WithContext(ctx).
						Where(tx.SessionChunk.SessionID.Eq(sess.ID), tx.SessionChunk.BotID.Eq(botID)).
						Delete()
					return nil, dErr
				}); err != nil {
					return sessionsIndexed, chunksAdded, err
				}
			}
			continue
		}
		sessionsIndexed++

		isAuto := int64(0)
		if strings.EqualFold(strings.TrimSpace(sess.SessionKind), "automation") {
			isAuto = 1
		}

		needResetSession := full || hasRewoundChunks
		if !full && !needResetSession && hasExisting {
			// Trigger full session chunk reset if the active branch rewound below
			// previously indexed max_seq.
			maxTurnSeq := turns[len(turns)-1].seq
			if maxTurnSeq < agg.MaxSeq || (sess.LatestSeq > 0 && agg.MaxSeq > sess.LatestSeq) {
				needResetSession = true
			}
		}

		var toInsert []*model.SessionChunk
		seenSeq := make(map[int64]int, len(turns))
		for _, turn := range turns {
			if !full && !needResetSession && hasExisting && turn.seq <= agg.MaxSeq {
				continue
			}
			text := turn.text
			if s.redactor != nil {
				text = s.redactor.RedactText(text)
			}
			text = truncateRunesClean(text, MaxSearchSnippetChars)
			tokens := TokenizeForIndex(text)
			if tokens == "" {
				continue
			}
			chunk := &model.SessionChunk{
				SessionID:    sess.ID,
				BotID:        botID,
				SessionKind:  sess.SessionKind,
				IsAutomation: isAuto,
				NodeSeq:      turn.seq,
				Role:         turn.role,
				UpdatedAt:    turn.updatedAt,
				RawText:      text,
				SearchTokens: tokens,
			}
			if idx, dup := seenSeq[turn.seq]; dup {
				toInsert[idx] = chunk
			} else {
				seenSeq[turn.seq] = len(toInsert)
				toInsert = append(toInsert, chunk)
			}
		}

		if len(toInsert) == 0 && !needResetSession {
			continue
		}
		if err := s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
			if needResetSession {
				if _, dErr := tx.SessionChunk.WithContext(ctx).
					Where(tx.SessionChunk.SessionID.Eq(sess.ID), tx.SessionChunk.BotID.Eq(botID)).
					Delete(); dErr != nil {
					return nil, dErr
				}
			}
			if len(toInsert) > 0 {
				if cErr := tx.SessionChunk.WithContext(ctx).
					Clauses(clause.OnConflict{
						Columns: []clause.Column{{Name: "session_id"}, {Name: "node_seq"}},
						DoUpdates: clause.AssignmentColumns([]string{
							"bot_id", "session_kind", "is_automation", "role", "updated_at", "raw_text", "search_tokens",
						}),
					}).
					Create(toInsert...); cErr != nil {
					return nil, cErr
				}
			}
			return nil, nil
		}); err != nil {
			return sessionsIndexed, chunksAdded, err
		}
		chunksAdded += len(toInsert)
	}
	return sessionsIndexed, chunksAdded, nil
}

type indexedSessionTurn struct {
	seq       int64
	role      string
	updatedAt string
	text      string
}

func (s *Service) extractSessionTurnsForIndex(
	ctx context.Context,
	sess *model.Session,
	raw []byte,
	fallbackUpdatedAt string,
) []indexedSessionTurn {
	sn := s.db.ReaderQuery.SessionNode
	allNodesCnt, _ := sn.WithContext(ctx).Where(sn.SessionID.Eq(sess.ID)).Count()

	var turns []indexedSessionTurn
	if allNodesCnt > 0 {
		nodes, err := sn.WithContext(ctx).
			Where(
				sn.SessionID.Eq(sess.ID),
				sn.IsOnActiveBranch.Eq(1),
				sn.Kind.Eq(daljournal.KindItem),
			).
			Order(sn.Seq.Asc()).
			Find()
		if err != nil {
			return nil
		}
		fileLen := int64(len(raw))
		for _, n := range nodes {
			if n.ByteOffset < 0 || n.ByteLength <= 0 || n.ByteOffset+n.ByteLength > fileLen {
				continue
			}
			rec, decErr := daljournal.DecodeLine(raw[n.ByteOffset : n.ByteOffset+n.ByteLength])
			if decErr != nil || rec.Kind != daljournal.KindItem {
				continue
			}
			role, txt := extractConversationalTurnText(rec.Data)
			if txt == "" {
				continue
			}
			ts := n.CreatedAt
			if ts == "" {
				ts = sess.UpdatedAt
			}
			turns = append(turns, indexedSessionTurn{
				seq:       n.Seq,
				role:      role,
				updatedAt: ts,
				text:      txt,
			})
		}
		return turns
	}

	// Fallback when .v4.jsonl was written directly without session_nodes metadata rows.
	var seqCounter int64
	for _, line := range bytes.Split(raw, []byte{'\n'}) {
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		rec, decErr := daljournal.DecodeLine(line)
		if decErr != nil || rec.Kind != daljournal.KindItem {
			continue
		}
		role, txt := extractConversationalTurnText(rec.Data)
		if txt == "" {
			continue
		}
		seqCounter++
		seq := rec.Seq
		if seq <= 0 {
			seq = seqCounter
		}
		ts := rec.CreatedAt
		if ts == "" {
			ts = fallbackUpdatedAt
		}
		turns = append(turns, indexedSessionTurn{
			seq:       seq,
			role:      role,
			updatedAt: ts,
			text:      txt,
		})
	}
	return turns
}

func extractConversationalTurnText(data json.RawMessage) (role, text string) {
	var wrapper struct {
		Item struct {
			Type    string          `json:"type"`
			Role    string          `json:"role"`
			Content json.RawMessage `json:"content"`
		} `json:"item"`
	}
	if err := json.Unmarshal(data, &wrapper); err != nil {
		return "", ""
	}
	role = strings.ToLower(strings.TrimSpace(wrapper.Item.Role))
	if role != "user" && role != "assistant" {
		return "", ""
	}
	trimmed := bytes.TrimSpace(wrapper.Item.Content)
	if len(trimmed) == 0 {
		return "", ""
	}
	if trimmed[0] == '"' {
		var str string
		if err := json.Unmarshal(trimmed, &str); err == nil {
			return role, strings.TrimSpace(str)
		}
	}
	if trimmed[0] == '[' {
		var parts []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		}
		if err := json.Unmarshal(trimmed, &parts); err == nil {
			var sb strings.Builder
			for _, p := range parts {
				t := strings.TrimSpace(p.Text)
				if t == "" {
					continue
				}
				if p.Type == "" || p.Type == "input_text" || p.Type == "output_text" || p.Type == "text" {
					if sb.Len() > 0 {
						sb.WriteByte('\n')
					}
					sb.WriteString(t)
				}
			}
			return role, sb.String()
		}
	}
	return "", ""
}

// SearchMemoryInput specifies structured parameters for SQLite FTS5 memory,
// journal, and optional Bot-isolated session transcript search.
type SearchMemoryInput struct {
	Scope           string
	BotID           string
	ProjectID       *string
	Query           string
	Limit           int
	IncludeArchive  bool
	IncludeSessions bool
}

type scoredSearchCandidate struct {
	docKey      string
	topic       string
	description string
	memType     string
	revision    string
	uri         string
	scope       string
	status      string
	source      string
	l0Summary   string
	l1Outline   string
	kind        string // "memory" | "journal" | "session"
	snippet     string
	score       float64
	updatedAt   string
}

// SearchMemory executes BM25 + mild recency-decayed SQLite FTS5 retrieval over
// memory_chunks_fts (and optionally session_chunks_fts with 0.35x automation
// down-weighting), enforcing scope and status filtering at the SQL layer as
// well as 2,000-rune single-entry and 8,000-rune total-response hard caps.
func (s *Service) SearchMemory(ctx context.Context, in SearchMemoryInput) (*InternalSearchResult, error) {
	scope, pid, err := ResolveInternalScope(in.Scope, in.ProjectID)
	if err != nil {
		return nil, err
	}
	limit := in.Limit
	if limit <= 0 {
		limit = 10
	}
	if limit > 50 {
		limit = 50
	}

	var scopeID string
	if scope == "project" {
		if err := s.requireProject(ctx, pid); err != nil {
			return nil, err
		}
		scopeID = pid
	} else {
		if _, err := s.requireBot(ctx, in.BotID); err != nil {
			return nil, err
		}
		scopeID = in.BotID
	}

	if err := s.ensureScopeIndexed(ctx, scope, scopeID); err != nil {
		return nil, err
	}

	ftsQuery := BuildFTSMatchQuery(in.Query)
	now := s.db.Now()

	var candidates []scoredSearchCandidate
	if ftsQuery == "" {
		candidates, err = s.listFallbackSearchCandidates(ctx, scope, scopeID, in.IncludeArchive, limit)
		if err != nil {
			return nil, err
		}
	} else {
		candidates, err = s.queryMemoryChunkFTS(ctx, scope, scopeID, ftsQuery, in.Query, in.IncludeArchive, limit*4, now)
		if err != nil {
			return nil, err
		}
		if in.IncludeSessions {
			sessBotID := strings.TrimSpace(in.BotID)
			if scope == "bot" && sessBotID != "" {
				if syncErr := s.SyncBotSessionChunks(ctx, sessBotID); syncErr != nil {
					s.logger.WarnContext(ctx, "memory search: session chunk sync failed",
						"bot_id", sessBotID, "error", syncErr)
				}
				sessHits, sErr := s.querySessionChunkFTS(ctx, sessBotID, ftsQuery, in.Query, limit*3, now)
				if sErr != nil {
					return nil, sErr
				}
				candidates = append(candidates, sessHits...)
			}
		}
	}

	slices.SortFunc(candidates, func(a, b scoredSearchCandidate) int {
		if a.score != b.score {
			if b.score > a.score {
				return 1
			}
			return -1
		}
		if c := cmp.Compare(b.updatedAt, a.updatedAt); c != 0 {
			return c
		}
		return cmp.Compare(a.topic, b.topic)
	})

	items := make([]InternalSearchItem, 0, min(len(candidates), limit))
	hits := make([]InternalSearchHit, 0, min(len(candidates), limit))
	// Account for the serialized JSON envelope plus both items[] and hits[]
	// payloads so the full JSON response never exceeds MaxSearchTotalResponseChars.
	const searchEnvelopeOverheadRunes = 64
	totalRunesUsed := searchEnvelopeOverheadRunes + len(scope)

	for _, cand := range candidates {
		if len(items) >= limit || totalRunesUsed >= MaxSearchTotalResponseChars {
			break
		}
		snippet := truncateRunesClean(cand.snippet, MaxSearchSnippetChars)
		l0 := truncateRunesClean(cand.l0Summary, MaxSearchSnippetChars)
		l1 := truncateRunesClean(cand.l1Outline, MaxSearchSnippetChars)
		desc := truncateRunesClean(cand.description, MaxSearchSnippetChars)

		buildPair := func(sn, l0Val, l1Val string) (InternalSearchItem, InternalSearchHit) {
			return InternalSearchItem{
				Topic:       cand.topic,
				Description: desc,
				Type:        cand.memType,
				Revision:    cand.revision,
				URI:         cand.uri,
				Scope:       cand.scope,
				Status:      cand.status,
				Source:      cand.source,
				L0Summary:   l0Val,
				L1Outline:   l1Val,
				Kind:        cand.kind,
			}, InternalSearchHit{
				Path:      cand.uri,
				Snippet:   sn,
				Score:     math.Round(cand.score*10000) / 10000,
				Status:    cand.status,
				Source:    cand.source,
				L0Summary: l0Val,
				L1Outline: l1Val,
				Kind:      cand.kind,
			}
		}

		remaining := MaxSearchTotalResponseChars - totalRunesUsed
		item, hit := buildPair(snippet, l0, l1)
		entryRunes := measureSearchEntryJSONRunes(item, hit)
		if entryRunes > remaining {
			// First drop L1 outline from both items and hits to keep high-signal snippets.
			l1 = ""
			item, hit = buildPair(snippet, l0, l1)
			entryRunes = measureSearchEntryJSONRunes(item, hit)
		}
		if entryRunes > remaining {
			// Trim snippet to fit inside the remaining serialized JSON budget.
			emptyItem, emptyHit := buildPair("", l0, "")
			baseRunes := measureSearchEntryJSONRunes(emptyItem, emptyHit)
			allowSnippet := remaining - baseRunes
			if allowSnippet <= 16 {
				break
			}
			snippet = truncateRunesClean(snippet, allowSnippet)
			item, hit = buildPair(snippet, l0, "")
			entryRunes = measureSearchEntryJSONRunes(item, hit)
			for entryRunes > remaining && allowSnippet > 16 {
				excess := entryRunes - remaining
				allowSnippet -= max(excess, 8)
				if allowSnippet <= 16 {
					break
				}
				snippet = truncateRunesClean(snippet, allowSnippet)
				item, hit = buildPair(snippet, l0, "")
				entryRunes = measureSearchEntryJSONRunes(item, hit)
			}
			if entryRunes > remaining {
				break
			}
		}
		totalRunesUsed += entryRunes
		items = append(items, item)
		hits = append(hits, hit)
	}

	return &InternalSearchResult{
		OK:    true,
		Scope: scope,
		Items: items,
		Hits:  hits,
	}, nil
}

func measureSearchEntryJSONRunes(item InternalSearchItem, hit InternalSearchHit) int {
	itemBytes, err1 := json.Marshal(item)
	hitBytes, err2 := json.Marshal(hit)
	if err1 != nil || err2 != nil {
		return utf8.RuneCountInString(hit.Snippet) +
			2*utf8.RuneCountInString(item.L0Summary) +
			2*utf8.RuneCountInString(item.L1Outline) +
			utf8.RuneCountInString(item.Description) + 256
	}
	// +2 accounts for array comma separators in items[] and hits[].
	return utf8.RuneCount(itemBytes) + utf8.RuneCount(hitBytes) + 2
}

func (s *Service) queryMemoryChunkFTS(
	ctx context.Context,
	scope, scopeID, ftsQuery, rawQuery string,
	includeArchive bool,
	rowLimit int,
	now time.Time,
) ([]scoredSearchCandidate, error) {
	type ftsJoinRow struct {
		DocKey        string  `gorm:"column:doc_key"`
		Topic         string  `gorm:"column:topic"`
		Status        string  `gorm:"column:status"`
		SourceTrust   string  `gorm:"column:source_trust"`
		UpdatedAt     string  `gorm:"column:updated_at"`
		ContentSHA256 string  `gorm:"column:content_sha256"`
		L0Summary     string  `gorm:"column:l0_summary"`
		L1Outline     string  `gorm:"column:l1_outline"`
		Heading       string  `gorm:"column:heading"`
		RawText       string  `gorm:"column:raw_text"`
		BM25Score     float64 `gorm:"column:bm25_score"`
	}

	statusClause := "mc.status = 'active'"
	if includeArchive {
		statusClause = "mc.status IN ('active', 'archived', 'superseded')"
	}

	sqlQuery := fmt.Sprintf(`
SELECT
    mc.doc_key,
    mc.topic,
    mc.status,
    m.source_trust,
    m.updated_at,
    m.content_sha256,
    m.l0_summary,
    m.l1_outline,
    mc.heading,
    mc.raw_text,
    (-bm25(memory_chunks_fts, 2.0, 1.0)) AS bm25_score
FROM memory_chunks_fts
JOIN memory_chunks mc ON mc.id = memory_chunks_fts.rowid
JOIN memory_index_meta m ON m.doc_key = mc.doc_key
WHERE memory_chunks_fts MATCH ?
  AND mc.scope_kind = ?
  AND mc.scope_id = ?
  AND %s
ORDER BY bm25_score DESC, mc.id ASC
LIMIT ?`, statusClause)

	var rows []ftsJoinRow
	if err := s.db.ReaderDB.WithContext(ctx).
		Raw(sqlQuery, ftsQuery, scope, scopeID, max(rowLimit, 20)).
		Scan(&rows).Error; err != nil {
		return nil, fmt.Errorf("query memory_chunks_fts: %w", err)
	}

	byDoc := make(map[string]scoredSearchCandidate, len(rows))
	for _, r := range rows {
		baseScore := 1.0 + max(0.0, r.BM25Score)
		score := applyMildRecencyDecay(baseScore, r.UpdatedAt, now)
		if existing, seen := byDoc[r.DocKey]; seen && existing.score >= score {
			continue
		}
		kind := "memory"
		uri := ""
		memType := string(TypeReference)
		desc := r.L0Summary
		rev := ""
		if len(r.ContentSHA256) >= 12 {
			rev = r.ContentSHA256[:12]
		}
		if strings.HasPrefix(r.Topic, "journal/") {
			kind = "journal"
			uri = fmt.Sprintf("ello://bots/%s/memory/%s", scopeID, r.Topic)
		} else {
			if scope == "project" {
				uri = ProjectURI(scopeID, r.Topic)
				memType = string(TypeProject)
			} else {
				uri = BotURI(scopeID, r.Topic)
			}
			// Enrich exact type & description from disk frontmatter when available.
			if parsed := s.readTopicForMetadata(scope, scopeID, r.Topic, r.Status); parsed != nil {
				memType = string(parsed.Type)
				desc = parsed.Description
				rev = parsed.Revision
			}
		}

		snippet := buildFocusedChunkSnippet(r.Heading, r.RawText, rawQuery)
		byDoc[r.DocKey] = scoredSearchCandidate{
			docKey:      r.DocKey,
			topic:       r.Topic,
			description: desc,
			memType:     memType,
			revision:    rev,
			uri:         uri,
			scope:       scope,
			status:      r.Status,
			source:      r.SourceTrust,
			l0Summary:   r.L0Summary,
			l1Outline:   r.L1Outline,
			kind:        kind,
			snippet:     snippet,
			score:       score,
			updatedAt:   r.UpdatedAt,
		}
	}

	out := make([]scoredSearchCandidate, 0, len(byDoc))
	for _, v := range byDoc {
		out = append(out, v)
	}
	return out, nil
}

func (s *Service) querySessionChunkFTS(
	ctx context.Context,
	botID, ftsQuery, rawQuery string,
	rowLimit int,
	now time.Time,
) ([]scoredSearchCandidate, error) {
	type sessFTSRow struct {
		ID           int64   `gorm:"column:id"`
		SessionID    string  `gorm:"column:session_id"`
		SessionKind  string  `gorm:"column:session_kind"`
		IsAutomation int64   `gorm:"column:is_automation"`
		NodeSeq      int64   `gorm:"column:node_seq"`
		Role         string  `gorm:"column:role"`
		UpdatedAt    string  `gorm:"column:updated_at"`
		RawText      string  `gorm:"column:raw_text"`
		BM25Score    float64 `gorm:"column:bm25_score"`
	}

	const sqlQuery = `
SELECT
    sc.id,
    sc.session_id,
    sc.session_kind,
    sc.is_automation,
    sc.node_seq,
    sc.role,
    sc.updated_at,
    sc.raw_text,
    (-bm25(session_chunks_fts, 1.0)) AS bm25_score
FROM session_chunks_fts
JOIN session_chunks sc ON sc.id = session_chunks_fts.rowid
WHERE session_chunks_fts MATCH ?
  AND sc.bot_id = ?
ORDER BY ((1.0 + MAX(0.0, -bm25(session_chunks_fts, 1.0))) * CASE WHEN sc.is_automation = 1 THEN 0.35 ELSE 1.0 END) DESC, sc.id ASC
LIMIT ?`

	var rows []sessFTSRow
	if err := s.db.ReaderDB.WithContext(ctx).
		Raw(sqlQuery, ftsQuery, botID, max(rowLimit, 20)).
		Scan(&rows).Error; err != nil {
		return nil, fmt.Errorf("query session_chunks_fts: %w", err)
	}

	out := make([]scoredSearchCandidate, 0, len(rows))
	for _, r := range rows {
		baseScore := 1.0 + max(0.0, r.BM25Score)
		if r.IsAutomation == 1 {
			baseScore *= AutomationSessionBM25Weight
		}
		score := applyMildRecencyDecay(baseScore, r.UpdatedAt, now)
		snippet := buildFocusedChunkSnippet("", r.RawText, rawQuery)
		l0 := truncateRunesClean(r.RawText, MaxL0SummaryRunes)
		uri := fmt.Sprintf("ello://bots/%s/sessions/%s#seq-%d", botID, r.SessionID, r.NodeSeq)
		topic := fmt.Sprintf("session/%s#%d", r.SessionID, r.NodeSeq)
		source := SourceOwner
		if r.IsAutomation == 1 {
			source = "untrusted:automation"
		} else if r.SessionKind == "delegation" {
			source = "untrusted:delegation"
		}
		out = append(out, scoredSearchCandidate{
			docKey:      uri,
			topic:       topic,
			description: fmt.Sprintf("Session %s (%s turn #%d)", r.SessionID, r.Role, r.NodeSeq),
			memType:     "session",
			revision:    fmt.Sprintf("seq-%d", r.NodeSeq),
			uri:         uri,
			scope:       "bot",
			status:      string(TopicStatusActive),
			source:      source,
			l0Summary:   l0,
			l1Outline:   l0,
			kind:        "session",
			snippet:     snippet,
			score:       score,
			updatedAt:   r.UpdatedAt,
		})
	}
	return out, nil
}

func (s *Service) listFallbackSearchCandidates(
	ctx context.Context,
	scope, scopeID string,
	includeArchive bool,
	limit int,
) ([]scoredSearchCandidate, error) {
	mq := s.db.ReaderQuery.MemoryIndexMeta
	q := mq.WithContext(ctx).Where(mq.ScopeKind.Eq(scope), mq.ScopeID.Eq(scopeID))
	if !includeArchive {
		q = q.Where(mq.Status.Eq(string(TopicStatusActive)))
	}
	rows, err := q.Order(mq.UpdatedAt.Desc(), mq.Topic.Asc()).Limit(limit).Find()
	if err != nil {
		return nil, err
	}
	out := make([]scoredSearchCandidate, 0, len(rows))
	for _, m := range rows {
		kind := "memory"
		uri := BotURI(scopeID, m.Topic)
		memType := string(TypeReference)
		desc := m.L0Summary
		rev := ""
		if len(m.ContentSHA256) >= 12 {
			rev = m.ContentSHA256[:12]
		}
		if strings.HasPrefix(m.Topic, "journal/") {
			kind = "journal"
			uri = fmt.Sprintf("ello://bots/%s/memory/%s", scopeID, m.Topic)
		} else if scope == "project" {
			uri = ProjectURI(scopeID, m.Topic)
			memType = string(TypeProject)
		}
		if kind == "memory" {
			if parsed := s.readTopicForMetadata(scope, scopeID, m.Topic, m.Status); parsed != nil {
				memType = string(parsed.Type)
				desc = parsed.Description
				rev = parsed.Revision
			}
		}
		out = append(out, scoredSearchCandidate{
			docKey:      m.DocKey,
			topic:       m.Topic,
			description: desc,
			memType:     memType,
			revision:    rev,
			uri:         uri,
			scope:       scope,
			status:      m.Status,
			source:      m.SourceTrust,
			l0Summary:   m.L0Summary,
			l1Outline:   m.L1Outline,
			kind:        kind,
			snippet:     m.L0Summary,
			score:       1.0,
			updatedAt:   m.UpdatedAt,
		})
	}
	return out, nil
}

func (s *Service) readTopicForMetadata(scope, scopeID, topic, status string) *parsedTopicFile {
	var relDir string
	if scope == "project" {
		rel, err := projectMemRel(scopeID)
		if err != nil {
			return nil
		}
		relDir = rel
	} else {
		root, err := botRootRel(scopeID)
		if err != nil {
			return nil
		}
		relDir = root + "/memory"
	}
	if status != string(TopicStatusActive) {
		if p, err := readTopicInSandboxDir(s.sandbox, relDir+"/archive", topic); err == nil {
			return p
		}
	}
	if p, err := readTopicInSandboxDir(s.sandbox, relDir, topic); err == nil {
		return p
	}
	if p, err := readTopicInSandboxDir(s.sandbox, relDir+"/archive", topic); err == nil {
		return p
	}
	return nil
}

func applyMildRecencyDecay(baseScore float64, updatedAt string, now time.Time) float64 {
	ts, err := parseTimestampFlexible(updatedAt)
	if err != nil {
		return baseScore
	}
	ageDays := now.Sub(ts).Hours() / 24.0
	if ageDays <= 0 {
		return baseScore
	}
	return baseScore * (1.0 / (1.0 + 0.004*ageDays))
}

func parseTimestampFlexible(raw string) (time.Time, error) {
	clean := strings.TrimSpace(raw)
	if clean == "" {
		return time.Time{}, fmt.Errorf("empty timestamp")
	}
	if t, err := dal.ParseISO(clean); err == nil {
		return t, nil
	}
	if t, err := time.Parse("2006-01-02", clean); err == nil {
		return t.UTC(), nil
	}
	return time.Parse(time.RFC3339, clean)
}

func buildFocusedChunkSnippet(heading, rawText, rawQuery string) string {
	cleanText := strings.TrimSpace(rawText)
	if cleanText == "" {
		return strings.TrimSpace(heading)
	}
	needle := strings.ToLower(strings.TrimSpace(rawQuery))
	if needle != "" && utf8.RuneCountInString(cleanText) > MaxSearchSnippetChars {
		// Center window around the first query substring hit when chunk exceeds 2,000 runes.
		lowerText := strings.ToLower(cleanText)
		if byteIdx := strings.Index(lowerText, needle); byteIdx >= 0 {
			runeIdx := utf8.RuneCountInString(lowerText[:byteIdx])
			rs := []rune(cleanText)
			start := max(0, runeIdx-MaxSearchSnippetChars/3)
			end := min(len(rs), start+MaxSearchSnippetChars-10)
			excerpt := strings.TrimSpace(string(rs[start:end]))
			if start > 0 {
				excerpt = "..." + excerpt
			}
			if end < len(rs) {
				excerpt += "..."
			}
			return truncateRunesClean(excerpt, MaxSearchSnippetChars)
		}
	}
	if heading != "" && !strings.Contains(cleanText, heading) {
		return truncateRunesClean("["+heading+"] "+cleanText, MaxSearchSnippetChars)
	}
	return truncateRunesClean(cleanText, MaxSearchSnippetChars)
}
