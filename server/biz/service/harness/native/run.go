package native

// In-process Native ReAct execution handle, Records v4 journal load/persist,
// SSE event forwarding, and depth-bounded subagent runner.
//
// Persistence & context invariants:
//   - loadSessionHistory returns an error on SQLite or JSONL read failure so
//     launchHandle aborts instead of silently starting a turn with empty history.
//   - persistRunJournalItems logs every journal append error with structured
//     slog fields and emits EventError (JOURNAL_PERSISTENCE_FAILED) if any write
//     fails so persistence loss is never silently swallowed.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/bytedance/gopkg/util/gopool"
	"github.com/google/uuid"

	"github.com/LunaY77/ello/server/biz/dal/journal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/service/harness/core"
	sessjournal "github.com/LunaY77/ello/server/biz/service/session/journal"
	"github.com/LunaY77/ello/server/biz/service/session/scheduler"
	"github.com/LunaY77/ello/server/biz/service/session/sse"
	"github.com/LunaY77/ello/server/pkg/agent"
	"github.com/LunaY77/ello/server/pkg/agent/builtin"
	"github.com/LunaY77/ello/server/pkg/agent/compaction"
	"github.com/LunaY77/ello/server/pkg/agent/loop"
	"github.com/LunaY77/ello/server/pkg/agent/provider"
	"github.com/LunaY77/ello/server/pkg/agent/skill"
	"github.com/LunaY77/ello/server/pkg/agent/tool"
	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/eventbus"
)

type nativeRunHandle struct {
	runID       string
	state       *loop.RunState
	genProvider *otelGenerationProvider
	cancel      context.CancelFunc
	done        chan struct{}

	mu      sync.Mutex
	outcome scheduler.RunOutcome
	err     error
}

// EmittedGenerationUsage reports whether at least one recording per-turn
// `ello.generation` span emitted token usage for this run.
func (h *nativeRunHandle) EmittedGenerationUsage() bool {
	if h == nil || h.genProvider == nil {
		return false
	}
	return h.genProvider.EmittedUsage()
}

func (a *Adapter) launchHandle(
	ctx context.Context,
	req core.RunRequest,
	effectiveModel string,
	resolved provider.ResolvedModel,
) (*nativeRunHandle, error) {
	workDir := strings.TrimSpace(req.Boundary.CWD)
	if workDir == "" {
		workDir = a.defaultWorkDir
	}
	if workDir == "" {
		if wd, err := os.Getwd(); err == nil {
			workDir = wd
		}
	}

	redactor := core.DefaultRedactor(req.Redactor)
	if req.Redactor == nil {
		redactor = a.redactor
	}
	approvalHook := buildNativeApprovalHook(req, redactor)

	ctxWindow := int64(resolved.Profile.ContextWindow)
	if ctxWindow <= 0 {
		ctxWindow = defaultContextWindow
	}
	maxOut := resolved.Profile.MaxOutputTokens
	if maxOut <= 0 {
		maxOut = defaultNativeMaxOutTokens
	}
	ledger := compaction.NewWorkingLedger(nil, nil)
	threshold := a.compaction.Threshold(int(ctxWindow), maxOut)
	compactor := compaction.NewCompactor(a.compaction, threshold, workDir, ledger)

	reg, err := a.buildToolRegistry(req, workDir, redactor, resolved, approvalHook, ledger)
	if err != nil {
		return nil, err
	}

	systemMsgs := a.buildSystemMessages(ctx, req, redactor)
	historyMsgs, histErr := a.loadSessionHistory(ctx, req)
	if histErr != nil {
		slog.ErrorContext(ctx, "failed to load native session history; aborting run start",
			"session_id", req.SessionID,
			"run_id", req.RunID,
			"error", histErr,
		)
		return nil, fmt.Errorf("load native session history: %w", histErr)
	}
	initialPrevTokens := a.loadSessionContextTokens(ctx, req.SessionID)
	forwarder := newNativeEventForwarder(req, nil, ctxWindow, initialPrevTokens)
	runState := loop.NewRunState(req.RunID, systemMsgs, historyMsgs, a.maxTurns, 0, forwarder)
	forwarder.state = runState

	modelName := resolved.Profile.APIModel
	if strings.TrimSpace(modelName) == "" {
		modelName = effectiveModel
	}
	genProvider := newOTelGenerationProvider(resolved.Provider, req, modelName)
	var engProvider agent.Provider
	if genProvider != nil {
		engProvider = genProvider
	}
	eng, err := loop.NewEngine(loop.Config{
		Provider:        engProvider,
		Model:           modelName,
		MaxOutputTokens: maxOut,
		ReasoningEffort: req.Effort,
		CacheControl:    &agent.CacheControl{Type: "ephemeral"},
		Tools:           reg,
		Approval:        approvalHook,
		Compactor:       compactor,
		Guard:           loop.GuardConfig{MaxTurns: a.maxTurns},
		WorkDir:         workDir,
	})
	if err != nil {
		return nil, err
	}

	runCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	handle := &nativeRunHandle{
		runID:       req.RunID,
		state:       runState,
		genProvider: genProvider,
		cancel:      cancel,
		done:        make(chan struct{}),
	}
	userMsg, userInput := prepareNativeTurnInput(req)
	if userMsg != nil {
		runState.Append(*userMsg)
	}
	gopool.CtxGo(runCtx, func() {
		a.executeRun(runCtx, handle, eng, runState, compactor, forwarder, req, modelName, userInput, redactor)
	})
	return handle, nil
}

func (a *Adapter) executeRun(
	runCtx context.Context,
	handle *nativeRunHandle,
	eng *loop.Engine,
	runState *loop.RunState,
	compactor *compaction.Compactor,
	forwarder *nativeEventForwarder,
	req core.RunRequest,
	modelName string,
	userInput string,
	redactor *eventbus.SecretRedactor,
) {
	defer close(handle.done)
	defer handle.cancel()

	core.EmitEvent(req, sse.EventRunState, nativeRunStatePayload{State: "streaming"})
	res, err := eng.Run(runCtx, runState, userInput)

	var outcome scheduler.RunOutcome
	extraSecrets := a.dynamicSecretsSnapshot()
	switch {
	case err == nil:
		outcome = buildCompletedOutcome(res, forwarder, modelName, redactor, extraSecrets)
	case errors.Is(err, context.Canceled) || agent.IsKind(err, agent.ErrKindCancelled):
		outcome = buildCancelledOutcome(runState, forwarder, modelName, redactor, extraSecrets)
	default:
		rawErrMsg := err.Error()
		if existing, ok := errno.AsError(err); ok {
			rawErrMsg = existing.Detail()
		}
		safeMsg := redactor.RedactText(rawErrMsg, extraSecrets...)
		appErr := classifyAgentError(err, safeMsg)
		code := appErr.Code()
		detail := redactor.RedactText(appErr.Detail(), extraSecrets...)
		appErr = appErr.WithMessage(detail)
		core.EmitErrorEvent(req, appErr)
		outcome = buildFailedOutcome(runState, forwarder, modelName, redactor, extraSecrets, code, detail)
	}

	persisted, persistErr := a.persistRunJournalItems(
		context.WithoutCancel(runCtx),
		req,
		runState,
		compactor,
		modelName,
		outcome.HasFileChanges,
		redactor,
	)
	outcome.AssistantPersisted = persisted
	if persistErr != nil {
		core.EmitErrorEvent(req, errno.InternalError.
			WithMessage("Failed to persist one or more native run journal items.").
			WithCause(persistErr).
			WithDiagnosis(errno.CategoryStorage, errno.StageDALTx, "journal_persistence_failed"))
	}

	handle.mu.Lock()
	handle.outcome = outcome
	handle.mu.Unlock()
}

func (a *Adapter) buildToolRegistry(
	req core.RunRequest,
	workDir string,
	redactor *eventbus.SecretRedactor,
	resolved provider.ResolvedModel,
	approvalHook agent.ApprovalHook,
	ledger *compaction.WorkingLedger,
) (*tool.Registry, error) {
	reg, err := tool.NewRegistry()
	if err != nil {
		return nil, err
	}
	var memStore builtin.MemoryStore
	if a.domain.Memory != nil && req.BotID != "" {
		memStore = &botMemoryBridge{
			svc:       a.domain.Memory,
			botID:     req.BotID,
			projectID: req.ProjectID,
			sessionID: req.SessionID,
			runID:     req.RunID,
		}
	}
	skillSources := a.buildSkillSources(req, workDir)
	var allowedSkills []string
	if len(req.AllowedSkills) > 0 {
		allowedSkills = slices.Clone(req.AllowedSkills)
	}
	skillLoader := skill.NewLoader(skillSources, allowedSkills)
	subRunner := &nativeSubagentRunner{
		req:      req,
		provider: resolved.Provider,
		model:    resolved.Profile.APIModel,
		workDir:  workDir,
		approval: approvalHook,
		redactor: redactor,
	}
	if err := builtin.RegisterAll(reg, builtin.Dependencies{
		WorkDir:        workDir,
		Redactor:       redactor,
		ExtraEnv:       req.Boundary.Env,
		ExtraEnvPass:   req.Boundary.ExtraPass,
		Memory:         memStore,
		Plan:           ledger,
		Skills:         skillLoader,
		SubagentRunner: subRunner,
		WebSearcher:    a.webSearcher,
	}); err != nil {
		return nil, err
	}
	if err := registerDomainControlTools(reg, a.domain, req); err != nil {
		return nil, err
	}
	if a.mcpManager != nil {
		if err := a.mcpManager.RegisterInto(reg); err != nil {
			return nil, err
		}
	}
	for _, extra := range a.extraTools {
		if err := reg.Replace(extra); err != nil {
			return nil, err
		}
	}
	return reg, nil
}

func (a *Adapter) buildSkillSources(req core.RunRequest, workDir string) []skill.SourceDir {
	skillSources := make([]skill.SourceDir, 0, 10)
	if a.skills != nil {
		for _, rootPath := range a.skills.RootPaths() {
			skillSources = append(skillSources, skill.SourceDir{Level: skill.LevelUser, Dir: rootPath})
		}
	}
	if a.elloHome != "" && isSafeSingleSegment(req.BotID) {
		botDir := filepath.Join(a.elloHome, "bots", req.BotID)
		skillSources = append(skillSources,
			skill.SourceDir{Level: skill.LevelUser, Dir: filepath.Join(botDir, "skills")},
			skill.SourceDir{Level: skill.LevelUser, Dir: botDir},
		)
	}
	if trimmedWork := strings.TrimSpace(workDir); trimmedWork != "" {
		skillSources = append(skillSources,
			skill.SourceDir{Level: skill.LevelProject, Dir: filepath.Join(trimmedWork, ".ello", "skills")},
			skill.SourceDir{Level: skill.LevelProject, Dir: filepath.Join(trimmedWork, ".agents", "skills")},
			skill.SourceDir{Level: skill.LevelProject, Dir: filepath.Join(trimmedWork, ".claude", "skills")},
			skill.SourceDir{Level: skill.LevelProject, Dir: filepath.Join(trimmedWork, ".codex", "skills")},
		)
	}
	return skillSources
}

func isSafeSingleSegment(id string) bool {
	trimmed := strings.TrimSpace(id)
	return trimmed != "" && trimmed != "." && trimmed != ".." && !strings.ContainsAny(trimmed, `/\:`)
}

// buildSystemMessages emits strictly the frozen host SystemPrompt so upstream
// LLM prefix KV caches remain 100% stable across turns. Turn-scoped payloads
// (`FirstRunPrompt`, `ContextDeltaMarkdown`, and `HandoffMarkdown`) are never
// concatenated into the system message; they ride along on the inbound user
// message constructed by prepareNativeTurnInput.
func (a *Adapter) buildSystemMessages(ctx context.Context, req core.RunRequest, redactor *eventbus.SecretRedactor) []agent.Message {
	if s := strings.TrimSpace(req.SystemPrompt); s != "" {
		return []agent.Message{agent.NewSystemMessage(s)}
	}
	// When no host SystemPrompt was assembled (e.g. standalone unit callers),
	// fall back to reading redacted SOUL.md once.
	if a.domain.Memory != nil && req.BotID != "" {
		if soul, err := a.domain.Memory.ReadSoul(ctx, req.BotID); err == nil && soul != nil {
			soulText := strings.TrimSpace(soul.Content)
			if redactor != nil {
				soulText = strings.TrimSpace(redactor.RedactText(soulText))
			}
			if soulText != "" {
				return []agent.Message{agent.NewSystemMessage(soulText)}
			}
		}
	}
	return nil
}

// RunID returns the active run identifier.
func (h *nativeRunHandle) RunID() string { return h.runID }

// PID returns 0 because NativeAdapter executes in-process.
func (h *nativeRunHandle) PID() int { return 0 }

// Steer pushes a mid-run user steering message into the live ReAct SteerQueue.
func (h *nativeRunHandle) Steer(_ context.Context, item scheduler.RunInputItem) (bool, error) {
	select {
	case <-h.done:
		return false, nil
	default:
	}
	if text := strings.TrimSpace(item.Text); text != "" && h.state != nil {
		h.state.Steer.Push(text)
		return true, nil
	}
	return false, nil
}

// Cancel requests cooperative cancellation of the in-process ReAct loop.
func (h *nativeRunHandle) Cancel(_ context.Context) error {
	if h.cancel != nil {
		h.cancel()
	}
	return nil
}

// ForceKill cancels the in-process run context immediately.
func (h *nativeRunHandle) ForceKill(ctx context.Context) error {
	return h.Cancel(ctx)
}

// Wait blocks until the in-process run finishes or ctx is cancelled.
// On cancellation, it cancels the in-process loop and waits for executeRun to
// finish building and persisting partial outcome state before returning.
func (h *nativeRunHandle) Wait(ctx context.Context) (scheduler.RunOutcome, error) {
	select {
	case <-h.done:
		h.mu.Lock()
		defer h.mu.Unlock()
		return h.outcome, h.err
	case <-ctx.Done():
		_ = h.Cancel(ctx)
		<-h.done
		h.mu.Lock()
		defer h.mu.Unlock()
		return h.outcome, ctx.Err()
	}
}

func buildCompletedOutcome(
	res *loop.Result,
	fwd *nativeEventForwarder,
	modelName string,
	redactor *eventbus.SecretRedactor,
	extraSecrets []string,
) scheduler.RunOutcome {
	text := ""
	var usage *scheduler.RunUsage
	hasChanges := false
	if res != nil {
		text = redactor.RedactText(res.Text, extraSecrets...)
		usage = toSessionRunUsage(res.Usage, modelName)
		hasChanges = detectChangedFiles(res.Messages)
	}
	costUSD, savingsUSD := core.EstimateRunCostUSD(sse.HarnessNative, modelName, usage)
	ctxTokens, ctxWindow, breakdown, ctxEmitted := fwd.latestContextSnapshot()
	return scheduler.RunOutcome{
		Status:             scheduler.RunStatusCompleted,
		Silent:             scheduler.IsNoReplyText(text),
		AssistantText:      text,
		ContextEmitted:     ctxEmitted,
		Usage:              usage,
		CostUSDEst:         costUSD,
		CacheSavingsUSDEst: savingsUSD,
		ContextTokens:      ctxTokens,
		ContextWindow:      ctxWindow,
		ContextBreakdown:   breakdown,
		HasFileChanges:     hasChanges,
	}
}

func buildCancelledOutcome(
	state *loop.RunState,
	fwd *nativeEventForwarder,
	modelName string,
	redactor *eventbus.SecretRedactor,
	extraSecrets []string,
) scheduler.RunOutcome {
	ctxTokens, ctxWindow, breakdown, ctxEmitted := fwd.latestContextSnapshot()
	partialText := ""
	if raw := fwd.pendingPartialText(); raw != "" {
		partialText = redactor.RedactText(raw, extraSecrets...)
	}
	usage := toSessionRunUsage(state.Usage, modelName)
	costUSD, savingsUSD := core.EstimateRunCostUSD(sse.HarnessNative, modelName, usage)
	return scheduler.RunOutcome{
		Status:             scheduler.RunStatusCancelled,
		AssistantText:      partialText,
		ContextEmitted:     ctxEmitted,
		Usage:              usage,
		CostUSDEst:         costUSD,
		CacheSavingsUSDEst: savingsUSD,
		ContextTokens:      ctxTokens,
		ContextWindow:      ctxWindow,
		ContextBreakdown:   breakdown,
		HasFileChanges:     detectChangedFiles(state.History),
	}
}

func buildFailedOutcome(
	state *loop.RunState,
	fwd *nativeEventForwarder,
	modelName string,
	redactor *eventbus.SecretRedactor,
	extraSecrets []string,
	code, msg string,
) scheduler.RunOutcome {
	ctxTokens, ctxWindow, breakdown, ctxEmitted := fwd.latestContextSnapshot()
	partialText := ""
	if raw := fwd.pendingPartialText(); raw != "" {
		partialText = redactor.RedactText(raw, extraSecrets...)
	}
	usage := toSessionRunUsage(state.Usage, modelName)
	costUSD, savingsUSD := core.EstimateRunCostUSD(sse.HarnessNative, modelName, usage)
	c := code
	m := msg
	return scheduler.RunOutcome{
		Status:             scheduler.RunStatusFailed,
		AssistantText:      partialText,
		ContextEmitted:     ctxEmitted,
		Usage:              usage,
		CostUSDEst:         costUSD,
		CacheSavingsUSDEst: savingsUSD,
		ContextTokens:      ctxTokens,
		ContextWindow:      ctxWindow,
		ContextBreakdown:   breakdown,
		HasFileChanges:     detectChangedFiles(state.History),
		ErrorCode:          &c,
		ErrorMessage:       &m,
	}
}

func (a *Adapter) loadSessionContextTokens(ctx context.Context, sessionID string) int64 {
	if a.db == nil || strings.TrimSpace(sessionID) == "" {
		return 0
	}
	row, err := a.db.ReaderQuery.Session.WithContext(ctx).
		Where(a.db.ReaderQuery.Session.ID.Eq(sessionID)).
		First()
	if err != nil || row == nil || row.ContextTokens <= 0 {
		return 0
	}
	return row.ContextTokens
}

func toSessionRunUsage(u agent.UsageTotals, modelName string) *scheduler.RunUsage {
	return &scheduler.RunUsage{
		Model:            strings.TrimSpace(modelName),
		InputTokens:      int64(u.InputTokens),
		OutputTokens:     int64(u.OutputTokens),
		CacheReadTokens:  int64(u.CachedTokens),
		CacheWriteTokens: int64(u.CacheWriteTokens),
		ReasoningTokens:  int64(u.ReasoningTokens),
	}
}

func detectChangedFiles(messages []agent.Message) bool {
	for _, m := range messages {
		if m.Role == agent.RoleTool && m.Outcome == agent.OutcomeSuccess && (m.ToolName == "write" || m.ToolName == "edit") {
			return true
		}
	}
	return false
}

// prepareNativeTurnInput constructs either a multimodal agent.Message (when
// req.Inputs contains `input_image` attachments) or a merged plain-text prompt
// string for loop.Engine.Run, prepending transient turn-scoped blocks
// (`FirstRunPrompt`, `ContextDeltaMarkdown`, `HandoffMarkdown`) to the inbound
// user message without mutating persisted `.v4.jsonl` user turns.
func prepareNativeTurnInput(req core.RunRequest) (*agent.Message, string) {
	images := core.ExtractRunInputImages(req.Inputs, req.ScratchDir)
	text := buildNativeTurnPromptText(req)
	if len(images) == 0 {
		return nil, text
	}
	parts := make([]agent.ContentPart, 0, len(images)+1)
	if text != "" {
		parts = append(parts, agent.ContentPart{Type: agent.PartTypeText, Text: text})
	}
	for _, img := range images {
		parts = append(parts, agent.ContentPart{
			Type:      agent.PartTypeImage,
			MediaType: img.MediaType,
			Data:      img.Data,
			ImageURL:  img.DataURL,
		})
	}
	msg := agent.Message{
		Role:  agent.RoleUser,
		Parts: parts,
		RunID: req.RunID,
	}
	return &msg, ""
}

func buildNativeTurnPromptText(req core.RunRequest) string {
	blocks := make([]string, 0, 4)
	if fr := strings.TrimSpace(req.FirstRunPrompt); fr != "" {
		blocks = append(blocks, "<ello_first_run>\n"+fr+"\n</ello_first_run>")
	}
	if cd := strings.TrimSpace(req.ContextDeltaMarkdown); cd != "" {
		blocks = append(blocks, cd)
	}
	if hm := strings.TrimSpace(req.HandoffMarkdown); hm != "" {
		blocks = append(blocks, hm)
	}
	if userText := mergeNativeInputs(req); userText != "" {
		blocks = append(blocks, userText)
	}
	return strings.Join(blocks, "\n\n")
}

func mergeNativeInputs(req core.RunRequest) string {
	parts := make([]string, 0, len(req.Inputs))
	for _, inp := range req.Inputs {
		if text := strings.TrimSpace(inp.Text); text != "" {
			parts = append(parts, text)
		}
	}
	return strings.Join(parts, "\n\n")
}

// --- Records v4 Journal Synchronization ---

type storedRecordItemEnvelope struct {
	Item *storedRecordItemBody `json:"item"`
	Meta *storedRecordItemMeta `json:"meta"`
}

type storedRecordItemBody struct {
	Type      string          `json:"type"`
	Role      string          `json:"role"`
	Content   json.RawMessage `json:"content"`
	CallID    string          `json:"call_id"`
	Name      string          `json:"name"`
	Arguments string          `json:"arguments"`
	Output    json.RawMessage `json:"output"`
}

type storedRecordItemMeta struct {
	Outcome string `json:"outcome"`
}

type storedRecordPart struct {
	Type         string          `json:"type"`
	Text         json.RawMessage `json:"text"`
	Refusal      json.RawMessage `json:"refusal"`
	ExpandedText json.RawMessage `json:"expanded_text"`
}

type storedCompactionRecord struct {
	Summary         string `json:"summary"`
	FirstKeptNodeID string `json:"first_kept_node_id"`
	TokensBefore    int64  `json:"tokens_before"`
}

type storedSystemNoticeRecord struct {
	Code       string          `json:"code"`
	Text       string          `json:"text"`
	Metadata   json.RawMessage `json:"metadata"`
	NoticeType string          `json:"notice_type"`
	Summary    string          `json:"summary"`
	Details    json.RawMessage `json:"details"`
}

func (a *Adapter) loadSessionHistory(ctx context.Context, req core.RunRequest) ([]agent.Message, error) {
	if a.db == nil || a.journal == nil || strings.TrimSpace(req.SessionID) == "" {
		return nil, nil
	}
	sn := a.db.ReaderQuery.SessionNode
	nodes, err := sn.WithContext(ctx).
		Where(
			sn.SessionID.Eq(req.SessionID),
			sn.IsOnActiveBranch.Eq(1),
			sn.Kind.In(journal.KindItem, journal.KindSystemNotice, journal.KindCompaction),
		).
		Order(sn.Seq.Asc()).
		Find()
	if err != nil {
		return nil, fmt.Errorf("query active branch nodes: %w", err)
	}
	if len(nodes) == 0 {
		return nil, nil
	}
	currentInputIDs := make(map[string]struct{}, len(req.Inputs))
	for _, inp := range req.Inputs {
		if inp.InputID != "" {
			currentInputIDs[inp.InputID] = struct{}{}
		}
	}
	for len(nodes) > 0 {
		last := nodes[len(nodes)-1]
		if last.InputID == nil {
			break
		}
		if _, dup := currentInputIDs[*last.InputID]; !dup {
			break
		}
		nodes = nodes[:len(nodes)-1]
	}
	if len(nodes) == 0 {
		return nil, nil
	}

	var checkpointMsg *agent.Message
	nodes, checkpointMsg, err = a.applyLatestCompactionWindow(ctx, req.SessionID, nodes)
	if err != nil {
		return nil, err
	}
	if len(nodes) == 0 {
		if checkpointMsg != nil {
			return []agent.Message{*checkpointMsg}, nil
		}
		return nil, nil
	}
	locs := make([]journal.Location, 0, len(nodes))
	for _, n := range nodes {
		locs = append(locs, journal.LocationFromNode(n))
	}
	records, err := a.journal.ReadBatch(ctx, req.SessionID, locs)
	if err != nil {
		return nil, fmt.Errorf("read session journal batch: %w", err)
	}
	msgs := recordsToAgentMessages(nodes, records)
	if checkpointMsg != nil {
		out := make([]agent.Message, 0, 1+len(msgs))
		out = append(out, *checkpointMsg)
		out = append(out, msgs...)
		return out, nil
	}
	return msgs, nil
}

// applyLatestCompactionWindow locates the latest KindCompaction node on the
// active branch, renders its checkpoint summary message, and slices nodes down
// to the kept tail starting at FirstKeptNodeID (or strictly after the
// compaction record when FirstKeptNodeID is empty or absent).
func (a *Adapter) applyLatestCompactionWindow(
	ctx context.Context,
	sessionID string,
	nodes []*model.SessionNode,
) ([]*model.SessionNode, *agent.Message, error) {
	latestCompIdx := -1
	for i := len(nodes) - 1; i >= 0; i-- {
		if nodes[i].Kind == journal.KindCompaction {
			latestCompIdx = i
			break
		}
	}
	if latestCompIdx < 0 {
		return nodes, nil, nil
	}
	compNode := nodes[latestCompIdx]
	recs, err := a.journal.ReadBatch(ctx, sessionID, []journal.Location{journal.LocationFromNode(compNode)})
	if err != nil {
		return nil, nil, fmt.Errorf("read compaction checkpoint record: %w", err)
	}
	var compData storedCompactionRecord
	if len(recs) > 0 && recs[0] != nil && len(recs[0].Data) > 0 {
		_ = json.Unmarshal(recs[0].Data, &compData)
	}

	var cpMsg *agent.Message
	if summary := strings.TrimSpace(compData.Summary); summary != "" {
		rendered := compaction.Checkpoint{
			Summary:         summary,
			FirstKeptNodeID: compData.FirstKeptNodeID,
			TokensBefore:    int(compData.TokensBefore),
		}.Render()
		m := agent.NewUserMessage(rendered)
		m.ID = compNode.NodeID
		cpMsg = &m
	}

	startIdx := latestCompIdx + 1
	if targetID := strings.TrimSpace(compData.FirstKeptNodeID); targetID != "" {
		for i, n := range nodes {
			if n.NodeID == targetID {
				startIdx = i
				break
			}
		}
	}
	kept := make([]*model.SessionNode, 0, max(0, len(nodes)-startIdx))
	for i := startIdx; i < len(nodes); i++ {
		if nodes[i].Kind == journal.KindCompaction {
			continue
		}
		kept = append(kept, nodes[i])
	}
	return kept, cpMsg, nil
}

func (a *Adapter) persistRunJournalItems(
	ctx context.Context,
	req core.RunRequest,
	state *loop.RunState,
	compactor *compaction.Compactor,
	defaultModel string,
	hasFileChanges bool,
	redactor *eventbus.SecretRedactor,
) (bool, error) {
	if a.journalCoord == nil || strings.TrimSpace(req.SessionID) == "" || state == nil {
		return false, nil
	}
	rid := req.RunID
	assistantPersisted := false
	var firstErr error
	if compactor != nil {
		if cp := compactor.Checkpoint(); cp != nil && strings.TrimSpace(cp.Summary) != "" {
			safeSummary := redactor.RedactText(cp.Summary)
			if _, cErr := a.journalCoord.AppendCompaction(
				ctx,
				req.SessionID,
				safeSummary,
				cp.FirstKeptNodeID,
				int64(cp.TokensBefore),
			); cErr != nil {
				slog.ErrorContext(ctx, "failed to persist native in-run compaction checkpoint",
					"session_id", req.SessionID,
					"run_id", req.RunID,
					"error", cErr,
				)
				firstErr = cErr
			}
		}
	}
	for _, msg := range state.History {
		if msg.RunID != req.RunID {
			continue
		}
		switch msg.Role {
		case agent.RoleAssistant:
			persisted, err := a.persistAssistantTurn(ctx, req.SessionID, &rid, msg, defaultModel, hasFileChanges, redactor)
			if persisted {
				assistantPersisted = true
			}
			if err != nil && firstErr == nil {
				firstErr = err
			}
		case agent.RoleTool:
			if err := a.persistToolOutputTurn(ctx, req.SessionID, &rid, msg, redactor); err != nil && firstErr == nil {
				firstErr = err
			}
		}
	}
	return assistantPersisted, firstErr
}

func (a *Adapter) persistAssistantTurn(
	ctx context.Context,
	sessionID string,
	runID *string,
	msg agent.Message,
	defaultModel string,
	hasFileChanges bool,
	redactor *eventbus.SecretRedactor,
) (bool, error) {
	modelName := strings.TrimSpace(msg.Model)
	if modelName == "" {
		modelName = defaultModel
	}
	var firstErr error
	if reasoning := strings.TrimSpace(redactor.RedactText(msg.Reasoning)); reasoning != "" {
		if _, err := a.journalCoord.AppendReasoning(ctx, sessjournal.AppendReasoningParams{
			SessionID:   sessionID,
			SummaryText: reasoning,
			RunID:       runID,
			ResponseID:  msg.ResponseID,
			Model:       modelName,
		}); err != nil {
			slog.ErrorContext(ctx, "failed to persist native reasoning item",
				"session_id", sessionID,
				"run_id", derefStr(runID),
				"error", err,
			)
			firstErr = err
		}
	}

	finalPersisted := false
	if text := redactor.RedactText(msg.Text()); strings.TrimSpace(text) != "" {
		if len(msg.ToolCalls) == 0 && scheduler.IsNoReplyText(text) {
			// Exact single-turn NO_REPLY marker suppresses persisting a visible
			// assistant message item so silent turns exit without UI noise.
		} else {
			_, err := a.journalCoord.AppendItem(ctx, sessjournal.AppendItemParams{
				SessionID:      sessionID,
				Role:           "assistant",
				Content:        []sessjournal.OutputContentPart{{Type: "output_text", Text: text}},
				RunID:          runID,
				ResponseID:     msg.ResponseID,
				Model:          modelName,
				Usage:          toJournalItemUsage(msg.Usage),
				HasFileChanges: hasFileChanges && len(msg.ToolCalls) == 0,
			})
			if err != nil {
				slog.ErrorContext(ctx, "failed to persist native assistant message item",
					"session_id", sessionID,
					"run_id", derefStr(runID),
					"error", err,
				)
				if firstErr == nil {
					firstErr = err
				}
			} else if len(msg.ToolCalls) == 0 {
				finalPersisted = true
			}
		}
	}

	for _, tc := range msg.ToolCalls {
		if _, err := a.journalCoord.AppendFunctionCall(ctx, sessjournal.AppendFunctionCallParams{
			SessionID:  sessionID,
			CallID:     tc.ID,
			Name:       tc.Name,
			Arguments:  redactToolArgumentsJSON(redactor, tc.Arguments),
			RunID:      runID,
			ResponseID: msg.ResponseID,
			Model:      modelName,
		}); err != nil {
			slog.ErrorContext(ctx, "failed to persist native function_call item",
				"session_id", sessionID,
				"run_id", derefStr(runID),
				"call_id", tc.ID,
				"tool_name", tc.Name,
				"error", err,
			)
			if firstErr == nil {
				firstErr = err
			}
		}
	}
	return finalPersisted, firstErr
}

func (a *Adapter) persistToolOutputTurn(
	ctx context.Context,
	sessionID string,
	runID *string,
	msg agent.Message,
	redactor *eventbus.SecretRedactor,
) error {
	safeOutput := redactJSONOrText(redactor, msg.Text())
	var safeMeta json.RawMessage
	if len(msg.Metadata) > 0 {
		if raw, err := json.Marshal(msg.Metadata); err == nil {
			safeMeta = sse.RedactEventPayload(redactor, json.RawMessage(raw))
		}
	}
	changedFiles := msg.Outcome == agent.OutcomeSuccess && (msg.ToolName == "write" || msg.ToolName == "edit")
	if _, err := a.journalCoord.AppendFunctionCallOutput(ctx, sessjournal.AppendFunctionCallOutputParams{
		SessionID:      sessionID,
		CallID:         msg.ToolCallID,
		Output:         safeOutput,
		Outcome:        string(msg.Outcome),
		RunID:          runID,
		Metadata:       safeMeta,
		HasFileChanges: changedFiles,
	}); err != nil {
		slog.ErrorContext(ctx, "failed to persist native function_call_output item",
			"session_id", sessionID,
			"run_id", derefStr(runID),
			"call_id", msg.ToolCallID,
			"error", err,
		)
		return err
	}
	return nil
}

func derefStr(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func redactToolArgumentsJSON(redactor *eventbus.SecretRedactor, rawArgs string) string {
	trimmed := strings.TrimSpace(rawArgs)
	if trimmed == "" {
		return "{}"
	}
	return redactJSONOrText(redactor, trimmed)
}

func redactJSONOrText(redactor *eventbus.SecretRedactor, raw string) string {
	if raw == "" || redactor == nil {
		return raw
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return raw
	}
	if (trimmed[0] == '{' || trimmed[0] == '[') && json.Valid([]byte(trimmed)) {
		return string(sse.RedactEventPayload(redactor, json.RawMessage(trimmed)))
	}
	return redactor.RedactText(raw)
}

func toJournalItemUsage(u *agent.Usage) *sessjournal.ItemUsage {
	if u == nil {
		return nil
	}
	return &sessjournal.ItemUsage{
		InputTokens:     int64(u.InputTokens),
		OutputTokens:    int64(u.OutputTokens),
		CachedTokens:    int64(u.CachedTokens),
		ReasoningTokens: int64(u.ReasoningTokens),
	}
}

func recordsToAgentMessages(nodes []*model.SessionNode, records []*journal.Record) []agent.Message {
	history := make([]agent.Message, 0, len(records))
	knownCalls := make(map[string]string, 8)
	for i, rec := range records {
		nodeID := ""
		if i < len(nodes) && nodes[i] != nil {
			nodeID = nodes[i].NodeID
		}
		history = appendStoredRecordToHistory(history, knownCalls, nodeID, rec)
	}
	return history
}

func appendStoredRecordToHistory(
	history []agent.Message,
	knownCalls map[string]string,
	nodeID string,
	rec *journal.Record,
) []agent.Message {
	if rec == nil || len(rec.Data) == 0 {
		return history
	}
	if rec.Kind == journal.KindSystemNotice {
		return appendStoredSystemNotice(history, nodeID, rec.Data)
	}
	if rec.Kind != journal.KindItem {
		return history
	}
	var env storedRecordItemEnvelope
	if err := json.Unmarshal(rec.Data, &env); err != nil || env.Item == nil {
		return history
	}
	beforeLen := len(history)
	switch env.Item.Type {
	case "message", "user_message", "assistant_message":
		history = appendStoredDialogueMessage(history, env.Item)
	case "function_call":
		history = appendStoredFunctionCall(history, knownCalls, env.Item)
	case "function_call_output":
		history = appendStoredFunctionOutput(history, knownCalls, env.Item, env.Meta)
	}
	if len(history) > beforeLen && nodeID != "" && history[len(history)-1].ID == "" {
		history[len(history)-1].ID = nodeID
	}
	return history
}

func appendStoredSystemNotice(history []agent.Message, nodeID string, raw json.RawMessage) []agent.Message {
	var notice storedSystemNoticeRecord
	if err := json.Unmarshal(raw, &notice); err != nil {
		return history
	}
	body := formatContextNoticeBody(notice)
	if body == "" {
		return history
	}
	msg := agent.NewUserMessage(body)
	msg.ID = nodeID
	return append(history, msg)
}

func formatContextNoticeBody(notice storedSystemNoticeRecord) string {
	nt := core.FirstNonEmpty(strings.TrimSpace(notice.Code), strings.TrimSpace(notice.NoticeType))
	switch nt {
	case "side_chat.merged", "handoff.received", "handoff.pack", "session.handover", sessjournal.BtwBranchBoundaryNoticeCode:
	default:
		return ""
	}
	primaryText := core.FirstNonEmpty(strings.TrimSpace(notice.Text), strings.TrimSpace(notice.Summary))
	rawMeta := notice.Metadata
	if len(rawMeta) == 0 {
		rawMeta = notice.Details
	}
	var detailFields map[string]json.RawMessage
	if len(rawMeta) > 0 && rawMeta[0] == '{' {
		_ = json.Unmarshal(rawMeta, &detailFields)
	}
	for _, key := range []string{"handoff_markdown", "markdown", "conclusion", "summary"} {
		if rawVal, ok := detailFields[key]; ok {
			var s string
			if err := json.Unmarshal(rawVal, &s); err == nil {
				trimmedS := strings.TrimSpace(s)
				if trimmedS == "" {
					continue
				}
				if nt == "side_chat.merged" && primaryText != "" {
					if sessjournal.StripSideChatConclusionXML(primaryText) == trimmedS {
						return fmt.Sprintf("<system-context type=%q>\n%s\n</system-context>", nt, primaryText)
					}
					return fmt.Sprintf("<system-context type=%q>\n%s\n%s\n</system-context>", nt, primaryText, trimmedS)
				}
				return fmt.Sprintf("<system-context type=%q>\n%s\n</system-context>", nt, trimmedS)
			}
		}
	}
	if primaryText != "" {
		return fmt.Sprintf("<system-context type=%q>\n%s\n</system-context>", nt, primaryText)
	}
	return ""
}

func appendStoredDialogueMessage(history []agent.Message, item *storedRecordItemBody) []agent.Message {
	isUser := item.Role == "user" || item.Type == "user_message"
	isAssistant := item.Role == "assistant" || item.Type == "assistant_message"
	if !isUser && !isAssistant {
		return history
	}
	if isUser {
		if parts, hasImages := extractStoredUserContentParts(item.Content); hasImages {
			return append(history, agent.Message{
				Role:  agent.RoleUser,
				Parts: parts,
			})
		}
	}
	text := extractStoredRecordText(item.Content)
	if text == "" {
		return history
	}
	if isUser {
		return append(history, agent.NewUserMessage(text))
	}
	return append(history, agent.NewAssistantMessage(text))
}

func extractStoredUserContentParts(raw json.RawMessage) ([]agent.ContentPart, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '[' {
		return nil, false
	}
	var elems []json.RawMessage
	if err := json.Unmarshal(trimmed, &elems); err != nil {
		return nil, false
	}
	parts := make([]agent.ContentPart, 0, len(elems))
	hasImages := false
	for _, elem := range elems {
		if img, ok := core.ParseRawImagePart(elem, ""); ok {
			hasImages = true
			parts = append(parts, agent.ContentPart{
				Type:      agent.PartTypeImage,
				MediaType: img.MediaType,
				Data:      img.Data,
				ImageURL:  img.DataURL,
			})
			continue
		}
		if txt := extractSingleStoredPartText(elem); txt != "" {
			parts = append(parts, agent.ContentPart{
				Type: agent.PartTypeText,
				Text: txt,
			})
		}
	}
	return parts, hasImages
}

func appendStoredFunctionCall(
	history []agent.Message,
	knownCalls map[string]string,
	item *storedRecordItemBody,
) []agent.Message {
	if item.CallID == "" || item.Name == "" {
		return history
	}
	call := agent.ToolCall{ID: item.CallID, Name: item.Name, Arguments: item.Arguments}
	knownCalls[item.CallID] = item.Name
	if n := len(history); n > 0 && history[n-1].Role == agent.RoleAssistant {
		history[n-1].ToolCalls = append(history[n-1].ToolCalls, call)
		return history
	}
	return append(history, agent.NewAssistantMessage("", call))
}

func appendStoredFunctionOutput(
	history []agent.Message,
	knownCalls map[string]string,
	item *storedRecordItemBody,
	meta *storedRecordItemMeta,
) []agent.Message {
	if item.CallID == "" {
		return history
	}
	toolName, ok := knownCalls[item.CallID]
	if !ok {
		return history
	}
	outcome := agent.OutcomeSuccess
	if meta != nil && meta.Outcome != "" {
		outcome = agent.ToolOutcome(meta.Outcome)
	}
	return append(history, agent.NewToolMessage(item.CallID, toolName, extractStoredRecordText(item.Output), outcome, nil))
}

func extractStoredRecordText(raw json.RawMessage) string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return ""
	}
	switch trimmed[0] {
	case '"':
		var s string
		if err := json.Unmarshal(trimmed, &s); err == nil {
			return s
		}
		return ""
	case '[':
		var elems []json.RawMessage
		if err := json.Unmarshal(trimmed, &elems); err != nil {
			return ""
		}
		parts := make([]string, 0, len(elems))
		for _, elem := range elems {
			if txt := extractSingleStoredPartText(elem); txt != "" {
				parts = append(parts, txt)
			}
		}
		return strings.Join(parts, "\n")
	default:
		return ""
	}
}

func extractSingleStoredPartText(elem json.RawMessage) string {
	var p storedRecordPart
	if err := json.Unmarshal(elem, &p); err != nil {
		return ""
	}
	var txt string
	if err := json.Unmarshal(p.Text, &txt); err == nil && txt != "" {
		return txt
	}
	if err := json.Unmarshal(p.ExpandedText, &txt); err == nil && txt != "" {
		return txt
	}
	if err := json.Unmarshal(p.Refusal, &txt); err == nil && txt != "" {
		return txt
	}
	return ""
}

// --- Native SSE Event Forwarder & Subagent Runner ---

type nativeRunStatePayload struct {
	State     string  `json:"state"`
	Reason    string  `json:"reason,omitempty"`
	Attempt   int     `json:"attempt,omitempty"`
	DelaySec  float64 `json:"delay,omitempty"`
	ErrorCode string  `json:"error_code,omitempty"`
	Trigger   string  `json:"trigger,omitempty"`
	Disabled  bool    `json:"disabled,omitempty"`
}

type nativeToolStartedPayload struct {
	CallID          string          `json:"call_id"`
	Name            string          `json:"name"`
	DisplayTitle    string          `json:"display_title"`
	DisplaySubtitle string          `json:"display_subtitle,omitempty"`
	Arguments       json.RawMessage `json:"arguments,omitempty"`
}

type nativeToolFinishedPayload struct {
	CallID  string          `json:"call_id"`
	Name    string          `json:"name"`
	Outcome string          `json:"outcome"`
	Summary string          `json:"summary,omitempty"`
	Output  json.RawMessage `json:"output"`
}

type subagentStartedPayload struct {
	SubagentID    string `json:"subagent_id"`
	Role          string `json:"role"`
	PromptPreview string `json:"prompt_preview"`
}

type subagentProgressPayload struct {
	SubagentID string `json:"subagent_id"`
	Role       string `json:"role"`
	Turns      int    `json:"turns"`
	ToolName   string `json:"tool_name,omitempty"`
	Message    string `json:"message"`
}

type subagentUsagePayload struct {
	InputTokens      int `json:"input_tokens"`
	OutputTokens     int `json:"output_tokens"`
	CachedTokens     int `json:"cached_tokens,omitempty"`
	CacheWriteTokens int `json:"cache_write_tokens,omitempty"`
	ReasoningTokens  int `json:"reasoning_tokens,omitempty"`
	Requests         int `json:"requests"`
	ToolCalls        int `json:"tool_calls"`
}

type subagentCompletedPayload struct {
	SubagentID string               `json:"subagent_id"`
	Role       string               `json:"role"`
	Status     string               `json:"status"`
	Turns      int                  `json:"turns"`
	Summary    string               `json:"summary"`
	Usage      subagentUsagePayload `json:"usage"`
}

type nativeEventForwarder struct {
	req           core.RunRequest
	contextWindow int64
	state         *loop.RunState
	redactor      *eventbus.SecretRedactor

	mu             sync.Mutex
	prevTokens     int64
	latestTokens   int64
	latestBreak    *sse.ContextBreakdown
	contextEmitted bool
	turnTextChunks []string
	deltaPhase     core.DeltaPhaseTracker
}

func newNativeEventForwarder(req core.RunRequest, state *loop.RunState, contextWindow, initialPrevTokens int64) *nativeEventForwarder {
	if contextWindow <= 0 {
		contextWindow = defaultContextWindow
	}
	return &nativeEventForwarder{
		req:           req,
		contextWindow: contextWindow,
		state:         state,
		redactor:      core.DefaultRedactor(req.Redactor),
		prevTokens:    max(int64(0), initialPrevTokens),
	}
}

// Emit translates a pkg/agent loop.Event into canonical Session SSE frames.
func (f *nativeEventForwarder) Emit(ev loop.Event) {
	switch ev.Kind {
	case loop.EventModelDelta:
		if ev.TextDelta != "" || ev.ThinkingDelta != "" {
			f.mu.Lock()
			itemIdx := f.deltaPhase.CurrentItemIndex()
			if ev.TextDelta != "" {
				f.turnTextChunks = append(f.turnTextChunks, ev.TextDelta)
			}
			f.mu.Unlock()
			if ev.TextDelta != "" {
				core.EmitEvent(f.req, sse.EventTextDelta, core.DeltaEventPayload{Delta: ev.TextDelta, ItemIndex: itemIdx})
			}
			if ev.ThinkingDelta != "" {
				core.EmitEvent(f.req, sse.EventThinkingDelta, core.DeltaEventPayload{Delta: ev.ThinkingDelta, ItemIndex: itemIdx})
			}
		}
	case loop.EventToolCalled:
		f.emitToolCalled(ev)
	case loop.EventToolFinished:
		f.emitToolFinished(ev)
	case loop.EventModelCompleted:
		f.mu.Lock()
		f.turnTextChunks = nil
		f.mu.Unlock()
		f.emitContextUpdate()
	case loop.EventModelRetrying:
		f.mu.Lock()
		f.turnTextChunks = nil
		f.mu.Unlock()
		core.EmitEvent(f.req, sse.EventRunState, nativeRunStatePayload{
			State:     "retrying",
			Attempt:   ev.RetryAttempt,
			DelaySec:  ev.RetryDelay.Seconds(),
			ErrorCode: classifyAgentErrorCode(ev.Err),
		})
	case loop.EventContextPruned:
		f.emitCompactionContextUpdate("context_pruned", "", ev.TokensBefore, ev.TokensAfter, ev.PrunedCount)
	case loop.EventCompactionStarted:
		core.EmitEvent(f.req, sse.EventRunState, nativeRunStatePayload{
			State:   "compacting",
			Trigger: string(ev.CompactionKind),
		})
	case loop.EventContextCompacted:
		f.emitCompactionContextUpdate("context_compacted", string(ev.CompactionKind), ev.TokensBefore, ev.TokensAfter, 0)
	case loop.EventCompactionFailed:
		core.EmitEvent(f.req, sse.EventRunState, nativeRunStatePayload{
			State:     "compaction_failed",
			Trigger:   string(ev.CompactionKind),
			ErrorCode: classifyAgentErrorCode(ev.Err),
		})
	case loop.EventApprovalRequested, loop.EventApprovalResolved, loop.EventRunCompleted, loop.EventRunFailed:
	}
}

func (f *nativeEventForwarder) emitToolCalled(ev loop.Event) {
	if ev.ToolCall == nil {
		return
	}
	title := ev.ToolCall.Name
	subtitle := ""
	if ev.ToolDisplay != nil {
		if strings.TrimSpace(ev.ToolDisplay.Title) != "" {
			title = ev.ToolDisplay.Title
		}
		subtitle = f.redactor.RedactText(ev.ToolDisplay.Summary)
	}
	var rawArgs json.RawMessage
	if trimmed := strings.TrimSpace(ev.ToolCall.Arguments); trimmed != "" && json.Valid([]byte(trimmed)) {
		rawArgs = sse.RedactEventPayload(f.redactor, json.RawMessage(trimmed))
	}
	f.mu.Lock()
	f.deltaPhase.MarkToolPhase()
	f.mu.Unlock()
	core.EmitEvent(f.req, sse.EventToolStarted, nativeToolStartedPayload{
		CallID:          ev.ToolCall.ID,
		Name:            ev.ToolCall.Name,
		DisplayTitle:    title,
		DisplaySubtitle: subtitle,
		Arguments:       rawArgs,
	})
}

func (f *nativeEventForwarder) emitToolFinished(ev loop.Event) {
	callID := ""
	name := ""
	if ev.ToolCall != nil {
		callID = ev.ToolCall.ID
		name = ev.ToolCall.Name
	}
	outcome := "ok"
	outputText := ""
	if ev.ToolResult != nil {
		if callID == "" {
			callID = ev.ToolResult.ToolCallID
		}
		if name == "" {
			name = ev.ToolResult.ToolName
		}
		if ev.ToolResult.Outcome != "" {
			if ev.ToolResult.Outcome == agent.OutcomeSuccess {
				outcome = "ok"
			} else {
				outcome = string(ev.ToolResult.Outcome)
			}
		}
		outputText = redactJSONOrText(f.redactor, ev.ToolResult.Text())
	}
	encodedOutput, _ := json.Marshal(outputText)
	f.mu.Lock()
	f.deltaPhase.MarkToolPhase()
	f.mu.Unlock()
	core.EmitEvent(f.req, sse.EventToolFinished, nativeToolFinishedPayload{
		CallID:  callID,
		Name:    name,
		Outcome: outcome,
		Summary: f.redactor.RedactText(ev.ToolSummary),
		Output:  json.RawMessage(encodedOutput),
	})
}

func (f *nativeEventForwarder) emitCompactionContextUpdate(kind, trigger string, tokensBefore, tokensAfter, pruned int) {
	after := int64(max(0, tokensAfter))
	before := int64(max(0, tokensBefore))
	buffer := int64(compaction.DefaultCompactBufferTokens)
	freeSpace := max(int64(0), f.contextWindow-after-buffer)
	breakdown := &sse.ContextBreakdown{
		Precision:         "estimated",
		Messages:          after,
		AutocompactBuffer: buffer,
		FreeSpace:         freeSpace,
	}
	f.mu.Lock()
	f.prevTokens = before
	f.latestTokens = after
	f.latestBreak = breakdown
	f.contextEmitted = true
	f.mu.Unlock()

	core.EmitEvent(f.req, sse.EventContextUpdated, sse.ContextUpdatedEventPayload{
		Tokens:        after,
		PrevTokens:    &before,
		Window:        f.contextWindow,
		ContextTokens: after,
		ContextWindow: f.contextWindow,
		Breakdown:     breakdown,
		Kind:          kind,
		Trigger:       trigger,
		TokensBefore:  before,
		TokensAfter:   after,
		Pruned:        pruned,
	})
}

func (f *nativeEventForwarder) emitContextUpdate() {
	if f.state == nil {
		return
	}
	sysTokens := int64(compaction.EstimateMessages(f.state.System, nil, 1.0))
	msgTokens := int64(compaction.EstimateMessages(f.state.History, nil, 1.0))
	total := sysTokens + msgTokens
	if turnTokens := latestTurnUsageTokens(f.state); turnTokens > total {
		total = turnTokens
	}
	buffer := int64(compaction.DefaultCompactBufferTokens)
	freeSpace := max(int64(0), f.contextWindow-total-buffer)
	breakdown := &sse.ContextBreakdown{
		Precision:         "exact",
		SystemPrompt:      sysTokens,
		Messages:          msgTokens,
		AutocompactBuffer: buffer,
		FreeSpace:         freeSpace,
	}

	f.mu.Lock()
	prev := f.prevTokens
	f.prevTokens = total
	f.latestTokens = total
	f.latestBreak = breakdown
	f.contextEmitted = true
	f.mu.Unlock()

	var prevPtr *int64
	if prev > 0 {
		p := prev
		prevPtr = &p
	}
	core.EmitEvent(f.req, sse.EventContextUpdated, sse.ContextUpdatedEventPayload{
		Tokens:        total,
		PrevTokens:    prevPtr,
		Window:        f.contextWindow,
		ContextTokens: total,
		ContextWindow: f.contextWindow,
		Breakdown:     breakdown,
	})
}

func latestTurnUsageTokens(state *loop.RunState) int64 {
	if state == nil {
		return 0
	}
	for i := len(state.History) - 1; i >= 0; i-- {
		if u := state.History[i].Usage; u != nil && u.Total() > 0 {
			return int64(u.Total())
		}
	}
	if state.Usage.InputTokens > 0 {
		return int64(state.Usage.InputTokens)
	}
	return 0
}

func (f *nativeEventForwarder) pendingPartialText() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return strings.Join(f.turnTextChunks, "")
}

func (f *nativeEventForwarder) latestContextSnapshot() (tokens, window int64, breakdown *sse.ContextBreakdown, emitted bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.latestBreak == nil {
		return f.latestTokens, f.contextWindow, nil, f.contextEmitted
	}
	cp := *f.latestBreak
	return f.latestTokens, f.contextWindow, &cp, f.contextEmitted
}

type nativeSubagentRunner struct {
	req      core.RunRequest
	provider agent.Provider
	model    string
	workDir  string
	approval agent.ApprovalHook
	redactor *eventbus.SecretRedactor
}

// RunSubagent launches an isolated child loop.Engine with role-scoped tools.
func (r *nativeSubagentRunner) RunSubagent(ctx context.Context, subReq builtin.SubagentRequest) (builtin.SubagentResponse, error) {
	subID := "sub_" + strings.ReplaceAll(uuid.NewString(), "-", "")[:12]
	preview := truncatePreview(r.redactor.RedactText(subReq.Prompt), 240)
	core.EmitEvent(r.req, sse.EventSubagentStarted, subagentStartedPayload{
		SubagentID:    subID,
		Role:          subReq.Role,
		PromptPreview: preview,
	})

	childReg, err := r.buildChildRegistry(subReq.AllowedTools)
	if err != nil {
		return builtin.SubagentResponse{}, err
	}
	maxTurns := subReq.MaxTurns
	if maxTurns <= 0 {
		maxTurns = 15
	}
	sysMsg := agent.NewSystemMessage(fmt.Sprintf("You are a focused %s subagent. Complete the task concisely and return your findings.", subReq.Role))
	sink := loop.EventSinkFunc(func(ev loop.Event) {
		switch ev.Kind {
		case loop.EventToolCalled:
			if ev.ToolCall != nil {
				core.EmitEvent(r.req, sse.EventSubagentProgress, subagentProgressPayload{
					SubagentID: subID,
					Role:       subReq.Role,
					Turns:      ev.Turn,
					ToolName:   ev.ToolCall.Name,
					Message:    r.redactor.RedactText("Running tool " + ev.ToolCall.Name),
				})
			}
		case loop.EventModelCompleted:
			core.EmitEvent(r.req, sse.EventSubagentProgress, subagentProgressPayload{
				SubagentID: subID,
				Role:       subReq.Role,
				Turns:      ev.Turn,
				Message:    fmt.Sprintf("Completed turn %d", ev.Turn),
			})
		}
	})
	state := loop.NewRunState(subID, []agent.Message{sysMsg}, nil, maxTurns, 0, sink)
	eng, err := loop.NewEngine(loop.Config{
		Provider:     r.provider,
		Model:        r.model,
		CacheControl: &agent.CacheControl{Type: "ephemeral"},
		Tools:        childReg,
		Approval:     r.approval,
		WorkDir:      r.workDir,
		Guard:        loop.GuardConfig{MaxTurns: maxTurns},
	})
	if err != nil {
		return builtin.SubagentResponse{}, err
	}

	res, runErr := eng.Run(ctx, state, subReq.Prompt)
	return r.finalizeSubagent(ctx, subID, subReq.Role, state, res, runErr)
}

func (r *nativeSubagentRunner) finalizeSubagent(
	ctx context.Context,
	subID, role string,
	state *loop.RunState,
	res *loop.Result,
	runErr error,
) (builtin.SubagentResponse, error) {
	status := "completed"
	summary := ""
	turns := state.Turns
	usage := state.Usage
	if runErr != nil {
		if ctx.Err() != nil {
			status = "cancelled"
		} else {
			status = "failed"
		}
		if appErr, ok := errno.AsError(runErr); ok {
			summary = r.redactor.RedactText(appErr.Detail())
		} else {
			summary = r.redactor.RedactText(runErr.Error())
		}
	} else if res != nil {
		summary = r.redactor.RedactText(res.Text)
		turns = res.Turns
		usage = res.Usage
	}

	core.EmitEvent(r.req, sse.EventSubagentCompleted, subagentCompletedPayload{
		SubagentID: subID,
		Role:       role,
		Status:     status,
		Turns:      turns,
		Summary:    summary,
		Usage: subagentUsagePayload{
			InputTokens:      usage.InputTokens,
			OutputTokens:     usage.OutputTokens,
			CachedTokens:     usage.CachedTokens,
			CacheWriteTokens: usage.CacheWriteTokens,
			ReasoningTokens:  usage.ReasoningTokens,
			Requests:         usage.Requests,
			ToolCalls:        usage.ToolCalls,
		},
	})
	if runErr != nil {
		return builtin.SubagentResponse{}, runErr
	}
	return builtin.SubagentResponse{
		SubagentID: subID,
		Role:       role,
		Status:     status,
		Turns:      turns,
		Summary:    summary,
		Usage:      usage,
	}, nil
}

func (r *nativeSubagentRunner) buildChildRegistry(allowed []string) (*tool.Registry, error) {
	reg, err := tool.NewRegistry()
	if err != nil {
		return nil, err
	}
	fsState := tool.NewFileState()
	shells := builtin.NewShellManager(builtin.WithShellExtraEnv(r.req.Boundary.Env, r.req.Boundary.ExtraPass))
	candidates := []tool.Tool{
		builtin.NewReadTool(r.workDir, fsState),
		builtin.NewGlobTool(r.workDir),
		builtin.NewGrepTool(r.workDir),
		builtin.NewBashTool(
			r.workDir,
			shells,
			r.redactor,
			builtin.WithBashExtraEnv(r.req.Boundary.Env, r.req.Boundary.ExtraPass),
		),
	}
	for _, t := range candidates {
		if len(allowed) == 0 || slices.Contains(allowed, t.Name()) {
			if err := reg.Register(t); err != nil {
				return nil, err
			}
		}
	}
	return reg, nil
}

func truncatePreview(s string, maxRunes int) string {
	runes := []rune(strings.TrimSpace(s))
	if len(runes) <= maxRunes {
		return string(runes)
	}
	return string(runes[:maxRunes-3]) + "..."
}

// classifyAgentError maps all 16 pkg/agent.ErrorKind values to canonical
// control-plane *errno.Error values while preserving stage, reason, provider,
// and retry-after timing.
func classifyAgentError(err error, safeMsg string) *errno.Error {
	if err == nil {
		return nil
	}
	if existing, ok := errno.AsError(err); ok {
		if safeMsg != "" {
			return existing.WithMessage(safeMsg)
		}
		return existing
	}
	var ae *agent.RuntimeError
	if !errors.As(err, &ae) || ae == nil {
		msg := strings.TrimSpace(safeMsg)
		if msg == "" {
			msg = errno.HarnessExecutionError.DefaultDetail
		}
		return errno.HarnessExecutionError.
			WithMessage(msg).
			WithCause(err).
			WithDiag(errno.Diagnosis{
				Category: errno.CategoryUpstream,
				Stage:    errno.StageHarnessExec,
				Reason:   "native_execution_error",
				Provider: "native",
			})
	}

	var (
		spec     errno.Spec
		category errno.Category
		stage    = errno.StageHarnessExec
		details  map[string]string
	)
	switch ae.Kind {
	case agent.ErrKindAuth, agent.ErrKindConfig:
		spec = errno.HarnessAuthRequired
		category = errno.CategoryAuth
	case agent.ErrKindRateLimited:
		spec = errno.UpstreamRateLimited
		category = errno.CategoryUpstream
		details = map[string]string{"provider": "native"}
	case agent.ErrKindContextOverflow:
		spec = errno.HarnessContextOverflow
		category = errno.CategoryValidation
	case agent.ErrKindSecurity:
		spec = errno.HarnessPolicyViolation
		category = errno.CategoryPolicy
		stage = errno.StagePolicyGuard
	case agent.ErrKindCancelled:
		spec = errno.SessionRunCancelled
		category = errno.CategoryRuntime
	case agent.ErrKindTool, agent.ErrKindToolTimeout, agent.ErrKindToolRetryExhausted:
		spec = errno.HarnessExecutionError
		category = errno.CategoryRuntime
		stage = errno.StageToolCall
	case agent.ErrKindTimeout,
		agent.ErrKindProvider,
		agent.ErrKindIncompleteResponse,
		agent.ErrKindRunLimit,
		agent.ErrKindLoopDetected,
		agent.ErrKindCompaction,
		agent.ErrKindMCP:
		spec = errno.HarnessExecutionError
		category = errno.CategoryUpstream
	default:
		spec = errno.HarnessExecutionError
		category = errno.CategoryUpstream
	}

	msg := strings.TrimSpace(safeMsg)
	if msg == "" {
		msg = spec.DefaultDetail
	}
	out := spec.WithMessage(msg).
		WithCause(ae).
		WithDiag(errno.Diagnosis{
			Category: category,
			Stage:    stage,
			Reason:   string(ae.Kind),
			Provider: "native",
		})
	if len(details) > 0 {
		out = out.WithDetails(details)
	}
	if ae.RetryAfter > 0 {
		out = out.WithRetryAfterDuration(ae.RetryAfter)
	}
	return out
}

func classifyAgentErrorCode(err error) string {
	if err == nil {
		return ""
	}
	return classifyAgentError(err, "").Code()
}
