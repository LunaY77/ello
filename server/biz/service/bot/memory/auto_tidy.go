package memory

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"gorm.io/gorm"

	daljournal "github.com/LunaY77/ello/server/biz/dal/journal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/safefs"
)

const (
	maxAutoTidySessionsScanned = 25
	// MaxTidySingleRunRetireRatio caps net topic retirements/deletions in a single
	// tidy run at floor(active_topics * 0.25). For small libraries (1-3 topics)
	// the auto-retire budget is conservatively 0 so automated tidy never retires
	// 33%-100% of a Bot's memory without Owner approval (drifted topics instead
	// fall back to memory_candidate approval cards).
	MaxTidySingleRunRetireRatio = 0.25
)

var bulletPrefixRe = regexp.MustCompile(`^[-*•\d.)\s]+`)

// TidyOpKind enumerates the four allowed tool-less structured tidy operations.
type TidyOpKind string

// Supported structured Memory Tidy operations.
const (
	TidyOpMerge            TidyOpKind = "merge"
	TidyOpRetire           TidyOpKind = "retire"
	TidyOpDemote           TidyOpKind = "demote"
	TidyOpProposeCandidate TidyOpKind = "propose_candidate"
)

// TidyOp describes a single structured, tool-less memory hygiene operation
// emitted by a TidyPlanner (either the built-in deterministic hygiene planner
// or an injected single-shot JSON LLM planner).
type TidyOp struct {
	Op              TidyOpKind `json:"op"`
	TargetTopic     string     `json:"target_topic"`
	SourceTopics    []string   `json:"source_topics,omitempty"`
	SupersededBy    string     `json:"superseded_by,omitempty"`
	Description     string     `json:"description,omitempty"`
	Type            Type       `json:"type,omitempty"`
	Body            string     `json:"body,omitempty"`
	Reason          string     `json:"reason,omitempty"`
	SourceSessionID *string    `json:"source_session_id,omitempty"`
	Confidence      float64    `json:"confidence,omitempty"`
}

// TidySessionTurn holds clean, pure-Owner user dialogue lines from a single
// interactive session (excluding automation/delegation sessions, external
// connector/webhook/mail turns, <pasted_content> spans, and '>' blockquotes).
type TidySessionTurn struct {
	SessionID string   `json:"session_id"`
	Texts     []string `json:"texts"`
}

// TidyPlannerInput supplies sanitized context to a tool-less TidyPlanner.
type TidyPlannerInput struct {
	BotID           string
	BaseGeneration  int64
	Topics          []TopicDetail
	CleanOwnerTurns []TidySessionTurn
	MissingCodeRefs map[string][]string // topic -> missing relative paths across bound project repos
}

// TidyPlanner plans tool-less structured TidyOp mutations without direct
// filesystem or tool-calling access.
type TidyPlanner interface {
	PlanTidy(ctx context.Context, in TidyPlannerInput) ([]TidyOp, error)
}

// DefaultDeterministicTidyPlanner performs conservative, zero-LLM memory
// hygiene without keyword-regex scraping of random chat turns:
//   - Deduplicates repeated lines inside active maintenance="auto" topics.
//   - Merges duplicate maintenance="auto" topics with identical normalized bodies.
//   - Retires drifted maintenance="auto" topics whose declared code_refs all
//     disappeared from bound repositories (or proposes a candidate alert when
//     a manual topic's code_refs disappeared or retire budget is 0).
type DefaultDeterministicTidyPlanner struct{}

// PlanTidy implements TidyPlanner deterministically.
func (DefaultDeterministicTidyPlanner) PlanTidy(_ context.Context, in TidyPlannerInput) ([]TidyOp, error) {
	var ops []TidyOp
	activeAutoCount := 0
	for _, t := range in.Topics {
		if t.Status == "" || t.Status == TopicStatusActive {
			activeAutoCount++
		}
	}
	maxRetires := int(float64(len(in.Topics)) * MaxTidySingleRunRetireRatio)
	_ = activeAutoCount

	retiredSet := make(map[string]struct{})
	// 1. Handle drifted code_refs in bound project repositories.
	topicNames := make([]string, 0, len(in.MissingCodeRefs))
	for name := range in.MissingCodeRefs {
		topicNames = append(topicNames, name)
	}
	slices.Sort(topicNames)

	topicByName := make(map[string]TopicDetail, len(in.Topics))
	for _, t := range in.Topics {
		topicByName[t.Name] = t
	}

	for _, name := range topicNames {
		missing := in.MissingCodeRefs[name]
		t, ok := topicByName[name]
		if !ok || len(missing) == 0 {
			continue
		}
		allMissing := len(t.CodeRefs) > 0 && len(missing) == len(t.CodeRefs)
		if t.Maintenance != MaintenanceManual && allMissing && len(retiredSet) < maxRetires {
			retiredSet[name] = struct{}{}
			ops = append(ops, TidyOp{
				Op:          TidyOpRetire,
				TargetTopic: name,
				Reason:      fmt.Sprintf("all declared code_refs missing (%s)", strings.Join(missing, ", ")),
			})
			continue
		}
		candSlug := sanitizeCandidateSlug("drift-" + name)
		ops = append(ops, TidyOp{
			Op:          TidyOpProposeCandidate,
			TargetTopic: candSlug,
			Description: fmt.Sprintf("Missing code_refs detected on topic %s", name),
			Type:        t.Type,
			Body: fmt.Sprintf(
				"Topic `%s` references repository path(s) that were not found: `%s`.\n\nReview and update or archive `%s`.",
				name, strings.Join(missing, "`, `"), name,
			),
			Confidence: 0.9,
		})
	}

	// 2. Deduplicate exact/normalized duplicate lines within active auto topics
	// and consolidate duplicate auto topics sharing identical normalized bodies.
	bodyOwner := make(map[string]string, len(in.Topics))
	for _, t := range in.Topics {
		if _, alreadyRetired := retiredSet[t.Name]; alreadyRetired {
			continue
		}
		if t.Maintenance == MaintenanceManual {
			continue
		}
		dedupedBody, removedCount := deduplicateTopicMarkdownLines(t.Body)
		normBody := normalizeTopicBodyFingerprint(dedupedBody)
		if normBody != "" {
			if primaryTopic, dupTopic := bodyOwner[normBody]; dupTopic && primaryTopic != t.Name && len(retiredSet) < maxRetires {
				retiredSet[t.Name] = struct{}{}
				ops = append(ops, TidyOp{
					Op:           TidyOpRetire,
					TargetTopic:  t.Name,
					SupersededBy: primaryTopic,
					Reason:       fmt.Sprintf("duplicate content of %s", primaryTopic),
				})
				continue
			}
			bodyOwner[normBody] = t.Name
		}
		if removedCount > 0 && strings.TrimSpace(dedupedBody) != "" && dedupedBody != strings.TrimSpace(t.Body) {
			ops = append(ops, TidyOp{
				Op:          TidyOpMerge,
				TargetTopic: t.Name,
				Description: t.Description,
				Type:        t.Type,
				Body:        dedupedBody,
				Reason:      fmt.Sprintf("deduplicated %d duplicate line(s)", removedCount),
			})
		}
	}

	return ops, nil
}

func sanitizeCandidateSlug(raw string) string {
	clean := strings.ToLower(strings.TrimSpace(raw))
	if len(clean) > 60 {
		clean = strings.TrimRight(clean[:60], "_-")
	}
	if ValidateTopicName(clean) != nil {
		return "candidate-drift"
	}
	return clean
}

func deduplicateTopicMarkdownLines(body string) (string, int) {
	normalized := strings.ReplaceAll(strings.TrimSpace(body), "\r\n", "\n")
	if normalized == "" {
		return "", 0
	}
	lines := strings.Split(normalized, "\n")
	seen := make(map[string]struct{}, len(lines))
	out := make([]string, 0, len(lines))
	var (
		inFence   bool
		fenceChar byte
		fenceLen  int
	)
	removed := 0
	prevBlank := false

	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if ch, count, ok := parseCodeFencePrefix(trimmed); ok {
			if !inFence {
				inFence = true
				fenceChar = ch
				fenceLen = count
				out = append(out, line)
				prevBlank = false
				continue
			}
			if ch == fenceChar && count >= fenceLen && strings.TrimSpace(trimmed[count:]) == "" {
				inFence = false
				fenceChar = 0
				fenceLen = 0
				out = append(out, line)
				prevBlank = false
				continue
			}
		}
		if inFence {
			out = append(out, line)
			continue
		}
		if trimmed == "" {
			if !prevBlank && len(out) > 0 {
				out = append(out, "")
				prevBlank = true
			}
			continue
		}
		prevBlank = false
		if strings.HasPrefix(trimmed, "#") {
			out = append(out, line)
			continue
		}
		fp := normalizeMemoryLineFingerprint(trimmed)
		if fp != "" {
			if _, dup := seen[fp]; dup {
				removed++
				continue
			}
			seen[fp] = struct{}{}
		}
		out = append(out, line)
	}
	return strings.TrimSpace(strings.Join(out, "\n")), removed
}

func normalizeTopicBodyFingerprint(body string) string {
	lines := strings.Split(strings.TrimSpace(body), "\n")
	var parts []string
	for _, l := range lines {
		if fp := normalizeMemoryLineFingerprint(l); fp != "" {
			parts = append(parts, fp)
		}
	}
	return strings.Join(parts, "\n")
}

// ExecuteAutoTidy scans recent pure-Owner dialogue sessions for tidyRunID,
// invokes the configured structured TidyPlanner, enforces all TidyOp safety
// guardrails (NO-OP signal floor, 25% retire cap, manual/SOUL/RULES immutability,
// code_refs check, and memory_generation fence), and commits via ExecutePreparedTidy.
func (s *Service) ExecuteAutoTidy(ctx context.Context, tidyRunID string) (*TidyRunView, error) {
	started := time.Now()
	row, err := s.db.ReaderQuery.MemoryTidyRun.WithContext(ctx).
		Where(s.db.ReaderQuery.MemoryTidyRun.ID.Eq(tidyRunID)).
		First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, errno.NotFound.WithMessage(fmt.Sprintf("Memory tidy run %q was not found.", tidyRunID))
		}
		return nil, err
	}
	if row.Status != string(TidyStatusRunning) {
		return nil, errno.Conflict.WithMessage(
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

// BuildAutoTidyPlan inspects active topics, bound repository code_refs, and
// sanitized pure-Owner session turns, then compiles structured TidyOps into a
// guarded TidyPlan anchored to bots.memory_generation.
func (s *Service) BuildAutoTidyPlan(
	ctx context.Context,
	botID string,
	targetSessionID *string,
	excludeTidyRunID string,
) (TidyPlan, error) {
	botRow, err := s.requireBot(ctx, botID)
	if err != nil {
		return TidyPlan{}, err
	}
	baseGen := botRow.MemoryGeneration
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

	cleanTurns := make([]TidySessionTurn, 0, len(sessionsToScan))
	for _, sess := range sessionsToScan {
		texts := s.readSessionUserTurnTexts(ctx, sess.ID)
		if len(texts) > 0 {
			cleanTurns = append(cleanTurns, TidySessionTurn{
				SessionID: sess.ID,
				Texts:     texts,
			})
		}
	}

	topicDetails := make([]TopicDetail, len(existingTopics))
	for i, t := range existingTopics {
		topicDetails[i] = toTopicDetail(t, BotURI(botID, t.Name))
	}
	missingRefs := s.inspectMissingCodeRefs(ctx, botID, existingTopics)

	planner := s.tidyPlanner
	if planner == nil {
		planner = DefaultDeterministicTidyPlanner{}
	}
	ops, err := planner.PlanTidy(ctx, TidyPlannerInput{
		BotID:           botID,
		BaseGeneration:  baseGen,
		Topics:          topicDetails,
		CleanOwnerTurns: cleanTurns,
		MissingCodeRefs: missingRefs,
	})
	if err != nil {
		return TidyPlan{}, err
	}

	pendingCandTopics, err := s.loadPendingCandidateTopics(ctx, botID, rootRel+"/memory/inferred")
	if err != nil {
		return TidyPlan{}, err
	}

	plan := compileGuardedTidyOps(botID, existingTopics, pendingCandTopics, ops, len(sessionsToScan), baseGen)
	return plan, nil
}

func compileGuardedTidyOps(
	botID string,
	existingTopics []*parsedTopicFile,
	pendingCandTopics map[string]struct{},
	ops []TidyOp,
	sessionsScanned int,
	baseGen int64,
) TidyPlan {
	plan := TidyPlan{
		SessionsScanned: sessionsScanned,
		BaseGeneration:  &baseGen,
	}
	// Minimum signal threshold: zero ops -> strict NO-OP without disk churn.
	if len(ops) == 0 {
		return plan
	}

	existingByName := make(map[string]*parsedTopicFile, len(existingTopics))
	for _, t := range existingTopics {
		existingByName[t.Name] = t
	}
	maxRetires := int(float64(len(existingTopics)) * MaxTidySingleRunRetireRatio)
	retireCount := 0
	retiredSeen := make(map[string]struct{})
	preSkippedSeen := make(map[string]struct{})
	updatedByName := make(map[string]int)

	recordPreSkip := func(topic, reasonCode string) {
		if topic == "" || reasonCode == "" {
			return
		}
		uri := BotURI(botID, topic)
		key := uri + "|" + reasonCode
		if _, dup := preSkippedSeen[key]; dup {
			return
		}
		preSkippedSeen[key] = struct{}{}
		plan.PreSkipped = append(plan.PreSkipped, TidySkippedEntry{
			URI:        uri,
			ReasonCode: reasonCode,
		})
	}

	isProtectedDocName := func(raw string) bool {
		low := strings.ToLower(strings.TrimSpace(strings.TrimSuffix(raw, ".md")))
		return low == "soul" || low == "rules" || low == "memory" || low == "index"
	}

	queueRetire := func(topic, supersededBy, reason string) bool {
		if isProtectedDocName(topic) {
			recordPreSkip(topic, ReasonProtectedDocument)
			return false
		}
		if ValidateTopicName(topic) != nil {
			return false
		}
		ex, ok := existingByName[topic]
		if !ok || ex.Maintenance == MaintenanceManual {
			return false
		}
		if _, dup := retiredSeen[topic]; dup {
			return true
		}
		if retireCount >= maxRetires {
			recordPreSkip(topic, ReasonRetireCapExceeded)
			return false
		}
		retiredSeen[topic] = struct{}{}
		retireCount++
		plan.Retires = append(plan.Retires, topic)
		cleanSuper := strings.TrimSpace(supersededBy)
		cleanReason := strings.TrimSpace(reason)
		if cleanSuper != "" || cleanReason != "" {
			if plan.RetireMeta == nil {
				plan.RetireMeta = make(map[string]TidyRetireMeta)
			}
			plan.RetireMeta[topic] = TidyRetireMeta{
				SupersededBy: cleanSuper,
				Reason:       cleanReason,
			}
		}
		return true
	}

	for _, op := range ops {
		target := strings.TrimSpace(op.TargetTopic)
		if isProtectedDocName(target) {
			recordPreSkip(target, ReasonProtectedDocument)
			continue
		}
		switch op.Op {
		case TidyOpMerge:
			if ValidateTopicName(target) != nil {
				continue
			}
			ex, exists := existingByName[target]
			if !exists || ex.Maintenance == MaintenanceManual {
				continue
			}
			body := strings.TrimSpace(op.Body)
			if body == "" {
				continue
			}
			desc := strings.TrimSpace(op.Description)
			if desc == "" {
				desc = ex.Description
			}
			memType := op.Type
			if _, ok := validTypes[memType]; !ok {
				memType = ex.Type
			}
			draft := TopicDraft{
				Name:        target,
				Description: desc,
				Type:        memType,
				Body:        body,
				Maintenance: MaintenanceAuto,
				CodeRefs:    ex.CodeRefs,
				Source:      ex.Source,
			}
			if idx, already := updatedByName[target]; already {
				plan.Updates[idx] = draft
			} else {
				updatedByName[target] = len(plan.Updates)
				plan.Updates = append(plan.Updates, draft)
			}
			for _, srcTopic := range op.SourceTopics {
				srcClean := strings.TrimSpace(srcTopic)
				if srcClean != "" && srcClean != target {
					_ = queueRetire(srcClean, target, op.Reason)
				}
			}

		case TidyOpRetire:
			_ = queueRetire(target, op.SupersededBy, op.Reason)

		case TidyOpDemote:
			ex, exists := existingByName[target]
			if !exists || ex.Maintenance == MaintenanceManual {
				continue
			}
			if queueRetire(target, "", op.Reason) {
				candSlug := sanitizeCandidateSlug("review-" + target)
				if _, existsActive := existingByName[candSlug]; !existsActive {
					if _, pending := pendingCandTopics[candSlug]; !pending {
						pendingCandTopics[candSlug] = struct{}{}
						body := strings.TrimSpace(op.Body)
						if body == "" {
							body = ex.Body
						}
						desc := strings.TrimSpace(op.Description)
						if desc == "" {
							desc = ex.Description
						}
						conf := op.Confidence
						if conf <= 0 || conf > 1 {
							conf = 0.8
						}
						plan.InferredCandidates = append(plan.InferredCandidates, InferredCandidate{
							TopicName:       candSlug,
							Description:     desc,
							Body:            body,
							MemoryType:      ex.Type,
							Source:          SourceAgent,
							SourceSessionID: op.SourceSessionID,
							Confidence:      conf,
						})
					}
				}
			}

		case TidyOpProposeCandidate:
			if ValidateTopicName(target) != nil {
				continue
			}
			if _, existsActive := existingByName[target]; existsActive {
				continue
			}
			if _, pending := pendingCandTopics[target]; pending {
				continue
			}
			body := strings.TrimSpace(op.Body)
			if body == "" {
				continue
			}
			desc := strings.TrimSpace(op.Description)
			if desc == "" {
				desc = extractMemoryDescription(body, target)
			}
			memType := op.Type
			if _, ok := validTypes[memType]; !ok {
				memType = TypeUser
			}
			conf := op.Confidence
			if conf <= 0 || conf > 1 {
				conf = 0.85
			}
			pendingCandTopics[target] = struct{}{}
			plan.InferredCandidates = append(plan.InferredCandidates, InferredCandidate{
				TopicName:       target,
				Description:     desc,
				Body:            body,
				MemoryType:      memType,
				Source:          SourceAgent,
				SourceSessionID: op.SourceSessionID,
				Confidence:      conf,
			})
		}
	}

	return plan
}

// inspectMissingCodeRefs checks each topic's declared code_refs against the
// root_path directories of projects linked to botID. If the Bot has no readable
// local project roots configured, no false-positive missing refs are reported.
func (s *Service) inspectMissingCodeRefs(
	ctx context.Context,
	botID string,
	topics []*parsedTopicFile,
) map[string][]string {
	hasAnyRefs := false
	for _, t := range topics {
		if len(t.CodeRefs) > 0 {
			hasAnyRefs = true
			break
		}
	}
	if !hasAnyRefs {
		return nil
	}

	roots := s.resolveBotProjectRootPaths(ctx, botID)
	if len(roots) == 0 {
		return nil
	}

	missingByTopic := make(map[string][]string)
	for _, t := range topics {
		if len(t.CodeRefs) == 0 {
			continue
		}
		var missing []string
		for _, ref := range t.CodeRefs {
			cleanRel, vErr := validateRelativeSandboxPath(ref)
			if vErr != nil {
				missing = append(missing, ref)
				continue
			}
			foundInAnyRepo := false
			for _, repoRoot := range roots {
				if pathExistsInsideRoot(repoRoot, cleanRel) {
					foundInAnyRepo = true
					break
				}
			}
			if !foundInAnyRepo {
				missing = append(missing, cleanRel)
			}
		}
		if len(missing) > 0 {
			missingByTopic[t.Name] = missing
		}
	}
	return missingByTopic
}

func (s *Service) resolveBotProjectRootPaths(ctx context.Context, botID string) []string {
	projIDs := make(map[string]struct{})
	bp := s.db.ReaderQuery.BotProject
	if grants, err := bp.WithContext(ctx).Where(bp.BotID.Eq(botID)).Find(); err == nil {
		for _, g := range grants {
			projIDs[g.ProjectID] = struct{}{}
		}
	}
	pq := s.db.ReaderQuery.Project
	if defaults, err := pq.WithContext(ctx).Where(pq.DefaultBotID.Eq(botID)).Find(); err == nil {
		for _, p := range defaults {
			projIDs[p.ID] = struct{}{}
		}
	}
	if len(projIDs) == 0 {
		return nil
	}

	ids := make([]string, 0, len(projIDs))
	for id := range projIDs {
		ids = append(ids, id)
	}
	projs, err := pq.WithContext(ctx).Where(pq.ID.In(ids...)).Find()
	if err != nil {
		return nil
	}
	var roots []string
	for _, p := range projs {
		if p.ArchivedAt != nil {
			continue
		}
		cleaned := filepath.Clean(strings.TrimSpace(p.RootPath))
		if cleaned == "" {
			continue
		}
		if fi, sErr := os.Stat(cleaned); sErr == nil && fi.IsDir() {
			roots = append(roots, cleaned)
		}
	}
	return roots
}

func pathExistsInsideRoot(repoRoot, cleanRelSlash string) bool {
	if isLink, err := safefs.IsSymlinkOrReparsePoint(repoRoot); err == nil && isLink {
		return false
	}
	root, err := os.OpenRoot(repoRoot)
	if err != nil {
		return false
	}
	defer func() { _ = root.Close() }()
	_, statErr := root.Stat(cleanRelSlash)
	return statErr == nil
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
				return nil, errno.NotFound.WithMessage(fmt.Sprintf("Session %q was not found for bot %q.", sid, botID))
			}
			return nil, err
		}
		if isNonOwnerTidySessionKind(row.SessionKind) {
			return nil, nil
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
		if isNonOwnerTidySessionKind(sess.SessionKind) {
			continue
		}
		if sess.LatestSeq > 0 || s.sessionJournalExists(sess.ID) {
			active = append(active, sess)
		}
	}
	return active, nil
}

func isNonOwnerTidySessionKind(sessionKind string) bool {
	k := strings.ToLower(strings.TrimSpace(sessionKind))
	return k == "automation" || k == "delegation"
}

func (s *Service) sessionJournalExists(sessionID string) bool {
	safeID, err := ValidateSafeSegment(sessionID, "session_id")
	if err != nil {
		return false
	}
	raw, _, exists, rErr := s.sandbox.ReadRegularFile("sessions/" + safeID + ".v4.jsonl")
	return rErr == nil && exists && len(bytes.TrimSpace(raw)) > 0
}

// readSessionUserTurnTexts extracts strictly pure-Owner user messages from
// sessionID:
//   - Rejects automation and delegation sessions completely.
//   - Filters session_nodes using isTrustedOwnerSourceKind with empty
//     source_connector_id, and NEVER falls back to raw .v4.jsonl scanning when
//     any session_nodes row exists for sessionID (preventing full-rewind or
//     connector/webhook/mail turns from bypassing node provenance filters).
//   - Strips <pasted_content>...</pasted_content>, fenced code blocks, and '>'
//     Markdown blockquotes before returning text.
func (s *Service) readSessionUserTurnTexts(ctx context.Context, sessionID string) []string {
	safeID, err := ValidateSafeSegment(sessionID, "session_id")
	if err != nil {
		return nil
	}
	sq := s.db.ReaderQuery.Session
	sessRow, sErr := sq.WithContext(ctx).Where(sq.ID.Eq(sessionID)).First()
	if sErr != nil || sessRow == nil || isNonOwnerTidySessionKind(sessRow.SessionKind) {
		return nil
	}

	raw, _, exists, err := s.sandbox.ReadRegularFile("sessions/" + safeID + ".v4.jsonl")
	if err != nil || !exists || len(raw) == 0 {
		return nil
	}

	sn := s.db.ReaderQuery.SessionNode
	totalNodesCnt, cntErr := sn.WithContext(ctx).Where(sn.SessionID.Eq(sessionID)).Count()
	if cntErr != nil {
		return nil
	}

	var lines [][]byte
	if totalNodesCnt > 0 {
		allNodes, nErr := sn.WithContext(ctx).
			Where(
				sn.SessionID.Eq(sessionID),
				sn.IsOnActiveBranch.Eq(1),
				sn.Kind.Eq(daljournal.KindItem),
			).
			Order(sn.Seq.Asc()).
			Find()
		if nErr != nil {
			return nil
		}
		fileLen := int64(len(raw))
		for _, node := range allNodes {
			if node.SourceConnectorID != nil && strings.TrimSpace(*node.SourceConnectorID) != "" {
				continue
			}
			if node.SourceKind != nil && !isTrustedOwnerSourceKind(*node.SourceKind) {
				continue
			}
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
		if hasExternalRecordMetaSource(rec.Data) {
			continue
		}
		rawTxt := extractUserTextFromItemData(rec.Data)
		if rawTxt == "" {
			continue
		}
		sanitized := StripPastedAndQuotedBlocks(rawTxt)
		if sanitized != "" {
			texts = append(texts, sanitized)
		}
	}
	return texts
}

func hasExternalRecordMetaSource(data json.RawMessage) bool {
	var wrapper struct {
		Meta struct {
			SourceKind        string `json:"source_kind"`
			SourceConnectorID string `json:"source_connector_id"`
			ConnectorID       string `json:"connector_id"`
		} `json:"meta"`
	}
	if json.Unmarshal(data, &wrapper) != nil {
		return false
	}
	if strings.TrimSpace(wrapper.Meta.SourceConnectorID) != "" || strings.TrimSpace(wrapper.Meta.ConnectorID) != "" {
		return true
	}
	return !isTrustedOwnerSourceKind(wrapper.Meta.SourceKind)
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

func normalizeMemoryLineFingerprint(line string) string {
	cleaned := strings.TrimSpace(bulletPrefixRe.ReplaceAllString(strings.TrimSpace(line), ""))
	if cleaned == "" {
		return ""
	}
	return strings.ToLower(strings.Join(strings.Fields(cleaned), " "))
}
