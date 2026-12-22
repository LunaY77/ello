package memory

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"gorm.io/gorm"

	daljournal "github.com/LunaY77/ello/server/biz/dal/journal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/pkg/errno"
)

const (
	maxAutoTidySessionsScanned = 25
	maxAutoTidyExtractedItems  = 12
	maxAutoTidyLineRunes       = 240
)

var (
	asciiSlugTokenRe = regexp.MustCompile(`[a-z0-9][a-z0-9_-]{1,24}`)
	bulletPrefixRe   = regexp.MustCompile(`^[-*•\d.)\s]+`)
)

var explicitFeedbackCues = []string{
	"请记住", "记住", "以后", "严禁", "禁止", "绝不", "不要", "务必", "必须",
	"统一使用", "约定", "规范",
	"remember", "always ", "never ", "must ", "do not ", "don't ",
	"convention", "rule:",
}

var explicitUserPrefCues = []string{
	"我喜欢", "我偏好", "我的偏好", "默认用", "默认使用",
	"i prefer", "my preference", "by default", "prefer to",
}

var explicitProjectCues = []string{
	"项目使用", "技术栈", "架构约定", "目标分支", "默认端口", "目录结构",
	"project uses", "tech stack", "target branch", "default port",
}

var inferredSoftPrefCues = []string{
	"我平时", "我一般", "我习惯", "习惯用", "希望你", "尽量",
	"i usually", "i like ", "please keep", "try to always",
}

var slugStopwords = map[string]struct{}{
	"the": {}, "and": {}, "for": {}, "with": {}, "that": {}, "this": {},
	"from": {}, "into": {}, "when": {}, "always": {}, "never": {},
	"remember": {}, "must": {}, "prefer": {}, "default": {}, "rule": {},
	"please": {}, "use": {}, "using": {}, "not": {}, "dont": {},
}

// ExecuteAutoTidy scans recent un-tidied dialogue sessions for the prepared
// tidyRunID, constructs a structured TidyPlan (respecting maintenance="manual"
// topics and deduplicating existing memory/inbox items), and commits the tidy
// snapshot, diff summary, and inferred candidates via ExecutePreparedTidy.
func (s *Service) ExecuteAutoTidy(ctx context.Context, tidyRunID string) (*TidyRunView, error) {
	started := time.Now()
	row, err := s.db.ReaderQuery.MemoryTidyRun.WithContext(ctx).
		Where(s.db.ReaderQuery.MemoryTidyRun.ID.Eq(tidyRunID)).
		First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, errno.ResourceNotFound.WithMessage(fmt.Sprintf("Memory tidy run %q was not found.", tidyRunID))
		}
		return nil, err
	}
	if row.Status != string(TidyStatusRunning) {
		return nil, errno.TidyRunStateConflict.WithMessage(
			fmt.Sprintf("Memory tidy run %q has status %q and cannot be executed (expected %q).", tidyRunID, row.Status, TidyStatusRunning),
		)
	}

	plan, planErr := s.BuildAutoTidyPlan(ctx, row.BotID, row.SessionID, tidyRunID)
	if planErr != nil {
		durationMS := max(int64(0), time.Since(started).Milliseconds())
		if failErr := s.finishTidyRunTx(ctx, tidyRunID, row.BotID, TidyStatusFailed, 0, 0, TidyDiffSummary{}, durationMS); failErr != nil {
			s.logger.ErrorContext(ctx, "memory auto tidy: failed to persist failed status after plan error",
				"tidy_run_id", tidyRunID, "bot_id", row.BotID, "plan_error", planErr, "persist_error", failErr)
		}
		return nil, planErr
	}
	return s.ExecutePreparedTidy(ctx, tidyRunID, plan)
}

// BuildAutoTidyPlan inspects un-tidied non-ephemeral sessions of botID (or the
// single session specified by targetSessionID) and derives deterministic topic
// additions/updates plus inferred candidate proposals.
func (s *Service) BuildAutoTidyPlan(
	ctx context.Context,
	botID string,
	targetSessionID *string,
	excludeTidyRunID string,
) (TidyPlan, error) {
	if _, err := s.requireBot(ctx, botID); err != nil {
		return TidyPlan{}, err
	}
	rootRel, err := botRootRel(botID)
	if err != nil {
		return TidyPlan{}, err
	}
	existingTopics, _, err := listTopicsInSandboxDir(s.sandbox, rootRel+"/memory", true)
	if err != nil {
		return TidyPlan{}, err
	}
	sessionsToScan, err := s.selectSessionsForAutoTidy(ctx, botID, targetSessionID, excludeTidyRunID)
	if err != nil {
		return TidyPlan{}, err
	}

	plan := TidyPlan{
		SessionsScanned: len(sessionsToScan),
	}
	if len(sessionsToScan) == 0 {
		return plan, nil
	}

	existingByName := make(map[string]*parsedTopicFile, len(existingTopics))
	knownTextFingerprints := make(map[string]struct{}, len(existingTopics)*2)
	for _, t := range existingTopics {
		existingByName[t.Name] = t
		for _, line := range strings.Split(t.Body, "\n") {
			if fp := normalizeMemoryLineFingerprint(line); fp != "" {
				knownTextFingerprints[fp] = struct{}{}
			}
		}
	}

	pendingCandTopics, err := s.loadPendingCandidateTopics(ctx, botID, rootRel+"/memory/inferred")
	if err != nil {
		return TidyPlan{}, err
	}

	addedByName := make(map[string]int)
	updatedByName := make(map[string]int)
	totalExtracted := 0

	for _, sess := range sessionsToScan {
		if totalExtracted >= maxAutoTidyExtractedItems {
			break
		}
		userTurns := s.readSessionUserTurnTexts(ctx, sess.ID)
		for _, turn := range userTurns {
			if totalExtracted >= maxAutoTidyExtractedItems {
				break
			}
			for _, note := range extractMemoryNotesFromTurn(turn, sess.ID) {
				if totalExtracted >= maxAutoTidyExtractedItems {
					break
				}
				fp := normalizeMemoryLineFingerprint(note.cleanLine)
				if fp == "" {
					continue
				}
				if _, dup := knownTextFingerprints[fp]; dup {
					continue
				}
				knownTextFingerprints[fp] = struct{}{}
				totalExtracted++

				if note.inferredOnly {
					if _, exists := existingByName[note.topicSlug]; exists {
						continue
					}
					if _, pending := pendingCandTopics[note.topicSlug]; pending {
						continue
					}
					pendingCandTopics[note.topicSlug] = struct{}{}
					sid := sess.ID
					plan.InferredCandidates = append(plan.InferredCandidates, InferredCandidate{
						TopicName:       note.topicSlug,
						Description:     note.description,
						Body:            "- " + note.cleanLine,
						SourceSessionID: &sid,
						Confidence:      note.confidence,
					})
					continue
				}

				bullet := "- " + note.cleanLine
				if existing, ok := existingByName[note.topicSlug]; ok {
					if existing.Maintenance == MaintenanceManual {
						continue
					}
					if idx, alreadyQueued := updatedByName[note.topicSlug]; alreadyQueued {
						plan.Updates[idx].Body = strings.TrimSpace(plan.Updates[idx].Body) + "\n" + bullet
					} else {
						updatedByName[note.topicSlug] = len(plan.Updates)
						mergedBody := strings.TrimSpace(existing.Body)
						if mergedBody != "" {
							mergedBody += "\n" + bullet
						} else {
							mergedBody = bullet
						}
						plan.Updates = append(plan.Updates, TopicDraft{
							Name:        existing.Name,
							Description: existing.Description,
							Type:        existing.Type,
							Body:        mergedBody,
							Maintenance: MaintenanceAuto,
						})
					}
					continue
				}

				if idx, alreadyAdded := addedByName[note.topicSlug]; alreadyAdded {
					plan.Adds[idx].Body = strings.TrimSpace(plan.Adds[idx].Body) + "\n" + bullet
					continue
				}
				addedByName[note.topicSlug] = len(plan.Adds)
				plan.Adds = append(plan.Adds, TopicDraft{
					Name:        note.topicSlug,
					Description: note.description,
					Type:        note.memType,
					Body:        bullet,
					Maintenance: MaintenanceAuto,
				})
			}
		}
	}

	return plan, nil
}

func (s *Service) selectSessionsForAutoTidy(
	ctx context.Context,
	botID string,
	targetSessionID *string,
	excludeTidyRunID string,
) ([]*model.Session, error) {
	if targetSessionID != nil && strings.TrimSpace(*targetSessionID) != "" {
		sid := strings.TrimSpace(*targetSessionID)
		row, err := s.db.ReaderQuery.Session.WithContext(ctx).
			Where(
				s.db.ReaderQuery.Session.ID.Eq(sid),
				s.db.ReaderQuery.Session.BotID.Eq(botID),
			).
			First()
		if err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil, errno.ResourceNotFound.WithMessage(fmt.Sprintf("Session %q was not found for bot %q.", sid, botID))
			}
			return nil, err
		}
		return []*model.Session{row}, nil
	}

	var watermark string
	tr := s.db.ReaderQuery.MemoryTidyRun
	q := tr.WithContext(ctx).Where(
		tr.BotID.Eq(botID),
		tr.Status.Eq(string(TidyStatusCompleted)),
	)
	if strings.TrimSpace(excludeTidyRunID) != "" {
		q = q.Where(tr.ID.Neq(strings.TrimSpace(excludeTidyRunID)))
	}
	lastCompleted, err := q.Order(tr.CreatedAt.Desc(), tr.ID.Desc()).First()
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, fmt.Errorf("lookup last completed tidy run: %w", err)
	}
	if lastCompleted != nil {
		watermark = lastCompleted.CreatedAt
	}

	sq := s.db.ReaderQuery.Session
	sessQ := sq.WithContext(ctx).Where(
		sq.BotID.Eq(botID),
		sq.Ephemeral.Eq(0),
	)
	if watermark != "" {
		sessQ = sessQ.Where(sq.UpdatedAt.Gt(watermark))
	}
	candidates, err := sessQ.
		Order(sq.UpdatedAt.Desc(), sq.ID.Desc()).
		Limit(maxAutoTidySessionsScanned).
		Find()
	if err != nil {
		return nil, fmt.Errorf("list sessions for auto tidy: %w", err)
	}

	var active []*model.Session
	for _, sess := range candidates {
		if sess.LatestSeq > 0 || s.sessionJournalExists(sess.ID) {
			active = append(active, sess)
		}
	}
	return active, nil
}

func (s *Service) sessionJournalExists(sessionID string) bool {
	safeID, err := ValidateSafeSegment(sessionID, "session_id")
	if err != nil {
		return false
	}
	raw, _, exists, rErr := s.sandbox.ReadRegularFile("sessions/" + safeID + ".v4.jsonl")
	return rErr == nil && exists && len(bytes.TrimSpace(raw)) > 0
}

func (s *Service) readSessionUserTurnTexts(ctx context.Context, sessionID string) []string {
	safeID, err := ValidateSafeSegment(sessionID, "session_id")
	if err != nil {
		return nil
	}
	raw, _, exists, err := s.sandbox.ReadRegularFile("sessions/" + safeID + ".v4.jsonl")
	if err != nil || !exists || len(raw) == 0 {
		return nil
	}

	sn := s.db.ReaderQuery.SessionNode
	nodes, nErr := sn.WithContext(ctx).
		Where(
			sn.SessionID.Eq(sessionID),
			sn.IsOnActiveBranch.Eq(1),
			sn.Kind.Eq(daljournal.KindItem),
		).
		Order(sn.Seq.Asc()).
		Find()

	var lines [][]byte
	if nErr == nil && len(nodes) > 0 {
		fileLen := int64(len(raw))
		for _, node := range nodes {
			if node.ByteOffset < 0 || node.ByteLength <= 0 || node.ByteOffset+node.ByteLength > fileLen {
				continue
			}
			lines = append(lines, raw[node.ByteOffset:node.ByteOffset+node.ByteLength])
		}
	} else {
		for _, line := range bytes.Split(raw, []byte{'\n'}) {
			if len(bytes.TrimSpace(line)) > 0 {
				lines = append(lines, line)
			}
		}
	}

	var texts []string
	for _, line := range lines {
		rec, decErr := daljournal.DecodeLine(line)
		if decErr != nil || rec.Kind != daljournal.KindItem {
			continue
		}
		if txt := extractUserTextFromItemData(rec.Data); txt != "" {
			texts = append(texts, txt)
		}
	}
	return texts
}

func extractUserTextFromItemData(data json.RawMessage) string {
	var wrapper struct {
		Item struct {
			Type    string          `json:"type"`
			Role    string          `json:"role"`
			Content json.RawMessage `json:"content"`
		} `json:"item"`
	}
	if err := json.Unmarshal(data, &wrapper); err != nil {
		return ""
	}
	if strings.ToLower(strings.TrimSpace(wrapper.Item.Role)) != "user" {
		return ""
	}
	trimmed := bytes.TrimSpace(wrapper.Item.Content)
	if len(trimmed) == 0 {
		return ""
	}
	if trimmed[0] == '"' {
		var s string
		if err := json.Unmarshal(trimmed, &s); err == nil {
			return strings.TrimSpace(s)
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
				if p.Type == "" || p.Type == "input_text" || p.Type == "text" {
					if sb.Len() > 0 {
						sb.WriteByte('\n')
					}
					sb.WriteString(t)
				}
			}
			return sb.String()
		}
	}
	return ""
}

func (s *Service) loadPendingCandidateTopics(ctx context.Context, botID, inferredRel string) (map[string]struct{}, error) {
	seen := make(map[string]struct{})
	entries, err := s.sandbox.ListDirEntries(inferredRel)
	if err != nil {
		return nil, err
	}
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".md") {
			seen[strings.TrimSuffix(e.Name(), ".md")] = struct{}{}
		}
	}
	inb := s.db.ReaderQuery.InboxItem
	pendingRows, err := inb.WithContext(ctx).
		Select(inb.PayloadJSON).
		Where(
			inb.BotID.Eq(botID),
			inb.Kind.Eq("memory_candidate"),
			inb.State.Eq("pending"),
		).
		Find()
	if err != nil {
		return nil, err
	}
	for _, r := range pendingRows {
		var payload struct {
			TopicName string `json:"topic_name"`
		}
		if json.Unmarshal([]byte(r.PayloadJSON), &payload) == nil && payload.TopicName != "" {
			seen[payload.TopicName] = struct{}{}
		}
	}
	return seen, nil
}

type extractedMemoryNote struct {
	topicSlug    string
	description  string
	cleanLine    string
	memType      Type
	inferredOnly bool
	confidence   float64
}

func extractMemoryNotesFromTurn(turnText, _ string) []extractedMemoryNote {
	normalized := strings.ReplaceAll(turnText, "\r\n", "\n")
	rawLines := strings.Split(normalized, "\n")
	inFence := false
	var out []extractedMemoryNote

	for _, rawLine := range rawLines {
		trimmed := strings.TrimSpace(rawLine)
		if strings.HasPrefix(trimmed, "```") {
			inFence = !inFence
			continue
		}
		if inFence || trimmed == "" || strings.HasPrefix(trimmed, "/") {
			continue
		}
		cleaned := strings.TrimSpace(bulletPrefixRe.ReplaceAllString(trimmed, ""))
		if cleaned == "" || strings.HasSuffix(cleaned, "?") || strings.HasSuffix(cleaned, "？") {
			continue
		}
		runeCount := utf8.RuneCountInString(cleaned)
		if runeCount < 6 {
			continue
		}
		if runeCount > maxAutoTidyLineRunes {
			runes := []rune(cleaned)
			cleaned = strings.TrimSpace(string(runes[:maxAutoTidyLineRunes]))
		}

		lower := strings.ToLower(cleaned)
		switch {
		case containsAnyCue(lower, explicitFeedbackCues):
			slug := deriveDeterministicTopicSlug("rule", cleaned)
			out = append(out, extractedMemoryNote{
				topicSlug:   slug,
				description: buildNoteDescription(cleaned),
				cleanLine:   cleaned,
				memType:     TypeFeedback,
			})
		case containsAnyCue(lower, explicitUserPrefCues):
			slug := deriveDeterministicTopicSlug("pref", cleaned)
			out = append(out, extractedMemoryNote{
				topicSlug:   slug,
				description: buildNoteDescription(cleaned),
				cleanLine:   cleaned,
				memType:     TypeUser,
			})
		case containsAnyCue(lower, explicitProjectCues):
			slug := deriveDeterministicTopicSlug("project", cleaned)
			out = append(out, extractedMemoryNote{
				topicSlug:   slug,
				description: buildNoteDescription(cleaned),
				cleanLine:   cleaned,
				memType:     TypeProject,
			})
		case containsAnyCue(lower, inferredSoftPrefCues):
			slug := deriveDeterministicTopicSlug("candidate", cleaned)
			out = append(out, extractedMemoryNote{
				topicSlug:    slug,
				description:  buildNoteDescription(cleaned),
				cleanLine:    cleaned,
				memType:      TypeUser,
				inferredOnly: true,
				confidence:   0.85,
			})
		}
	}
	return out
}

func containsAnyCue(lowerText string, cues []string) bool {
	for _, cue := range cues {
		if strings.Contains(lowerText, cue) {
			return true
		}
	}
	return false
}

func deriveDeterministicTopicSlug(prefix, line string) string {
	lower := strings.ToLower(line)
	tokens := asciiSlugTokenRe.FindAllString(lower, -1)
	var chosen []string
	for _, tok := range tokens {
		tok = strings.Trim(tok, "_-")
		if len(tok) < 2 {
			continue
		}
		if _, stop := slugStopwords[tok]; stop {
			continue
		}
		chosen = append(chosen, tok)
		if len(chosen) == 2 {
			break
		}
	}
	sum := sha256.Sum256([]byte(normalizeMemoryLineFingerprint(line)))
	shortHash := hex.EncodeToString(sum[:])[:6]

	var candidate string
	if len(chosen) > 0 {
		candidate = prefix + "-" + strings.Join(chosen, "-")
	} else {
		candidate = prefix + "-" + shortHash
	}
	if len(candidate) > 56 {
		candidate = strings.TrimRight(candidate[:56], "_-")
	}
	if ValidateTopicName(candidate) != nil {
		return prefix + "-" + shortHash
	}
	return candidate
}

func buildNoteDescription(line string) string {
	runes := []rune(strings.TrimSpace(line))
	if len(runes) <= 100 {
		return string(runes)
	}
	return strings.TrimSpace(string(runes[:100])) + "..."
}

func normalizeMemoryLineFingerprint(line string) string {
	cleaned := strings.TrimSpace(bulletPrefixRe.ReplaceAllString(strings.TrimSpace(line), ""))
	if cleaned == "" {
		return ""
	}
	return strings.ToLower(strings.Join(strings.Fields(cleaned), " "))
}
