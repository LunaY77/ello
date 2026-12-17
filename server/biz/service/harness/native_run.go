package harness

import (
	"context"
	"errors"
	"os"
	"strings"
	"sync"

	"github.com/bytedance/gopkg/util/gopool"
	"go.opentelemetry.io/otel/attribute"

	"github.com/LunaY77/ello/server/biz/service/session"
	"github.com/LunaY77/ello/server/pkg/agent"
	"github.com/LunaY77/ello/server/pkg/agent/builtin"
	"github.com/LunaY77/ello/server/pkg/agent/compaction"
	"github.com/LunaY77/ello/server/pkg/agent/loop"
	"github.com/LunaY77/ello/server/pkg/agent/provider"
	"github.com/LunaY77/ello/server/pkg/agent/skill"
	"github.com/LunaY77/ello/server/pkg/agent/tool"
	"github.com/LunaY77/ello/server/pkg/eventbus"
	"github.com/LunaY77/ello/server/pkg/tracer"
)

type nativeRunHandle struct {
	runID  string
	state  *loop.RunState
	cancel context.CancelFunc
	done   chan struct{}

	mu      sync.Mutex
	outcome session.RunOutcome
	err     error
}

func (a *NativeAdapter) launchHandle(
	ctx context.Context,
	req RunRequest,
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

	redactor := defaultRedactor(req.Redactor)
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

	systemMsgs := a.buildSystemMessages(ctx, req)
	historyMsgs := a.loadSessionHistory(ctx, req)
	initialPrevTokens := a.loadSessionContextTokens(ctx, req.SessionID)
	forwarder := newNativeEventForwarder(req, nil, ctxWindow, initialPrevTokens)
	runState := loop.NewRunState(req.RunID, systemMsgs, historyMsgs, a.maxTurns, 0, forwarder)
	forwarder.state = runState

	modelName := resolved.Profile.APIModel
	if strings.TrimSpace(modelName) == "" {
		modelName = effectiveModel
	}
	eng, err := loop.NewEngine(loop.Config{
		Provider:        resolved.Provider,
		Model:           modelName,
		MaxOutputTokens: maxOut,
		ReasoningEffort: req.Effort,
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
		runID:  req.RunID,
		state:  runState,
		cancel: cancel,
		done:   make(chan struct{}),
	}
	userInput := mergeNativeInputs(req)
	gopool.CtxGo(runCtx, func() {
		a.executeRun(runCtx, handle, eng, runState, forwarder, req, modelName, userInput, redactor)
	})
	return handle, nil
}

func (a *NativeAdapter) executeRun(
	runCtx context.Context,
	handle *nativeRunHandle,
	eng *loop.Engine,
	runState *loop.RunState,
	forwarder *nativeEventForwarder,
	req RunRequest,
	modelName string,
	userInput string,
	redactor *eventbus.SecretRedactor,
) {
	defer close(handle.done)
	defer handle.cancel()

	spanCtx, span := tracer.StartSpan(
		runCtx,
		"ello.native.run",
		attribute.String("ello.run_id", req.RunID),
		attribute.String("ello.session_id", req.SessionID),
		attribute.String("ello.bot_id", req.BotID),
		attribute.String("gen_ai.request.model", modelName),
	)
	defer span.End()

	emitEvent(req, session.EventRunState, nativeRunStatePayload{State: "streaming"})
	res, err := eng.Run(spanCtx, runState, userInput)

	var outcome session.RunOutcome
	extraSecrets := a.dynamicSecretsSnapshot()
	switch {
	case err == nil:
		outcome = buildCompletedOutcome(res, forwarder, redactor, extraSecrets)
	case errors.Is(err, context.Canceled) || agent.IsKind(err, agent.ErrKindCancelled):
		outcome = buildCancelledOutcome(runState, forwarder)
	default:
		code := classifyAgentErrorCode(err)
		safeMsg := redactor.RedactText(err.Error(), extraSecrets...)
		emitEvent(req, session.EventError, errorEventPayload{Code: code, Message: safeMsg})
		outcome = buildFailedOutcome(runState, forwarder, code, safeMsg)
	}

	outcome.AssistantPersisted = a.persistRunJournalItems(
		context.WithoutCancel(runCtx),
		req,
		runState,
		modelName,
		outcome.HasFileChanges,
		redactor,
	)

	handle.mu.Lock()
	handle.outcome = outcome
	handle.mu.Unlock()
}

func (a *NativeAdapter) buildToolRegistry(
	req RunRequest,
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
		memStore = &botMemoryBridge{svc: a.domain.Memory, botID: req.BotID}
	}
	skillSources := make([]skill.SourceDir, 0, 4)
	if a.skills != nil {
		for _, rootPath := range a.skills.RootPaths() {
			skillSources = append(skillSources, skill.SourceDir{Level: skill.LevelUser, Dir: rootPath})
		}
	}
	skillLoader := skill.NewLoader(skillSources, nil)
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
	if !req.ToolsPolicy.Web {
		reg.Unregister("web_search")
	}
	if !req.ToolsPolicy.Terminal {
		reg.Unregister("bash")
		reg.Unregister("bash_output")
	}
	return reg, nil
}

func (a *NativeAdapter) buildSystemMessages(ctx context.Context, req RunRequest) []agent.Message {
	var parts []string
	if s := strings.TrimSpace(req.SystemPrompt); s != "" {
		parts = append(parts, s)
	}
	if a.domain.Memory != nil && req.BotID != "" {
		if soul, err := a.domain.Memory.ReadSoul(ctx, req.BotID); err == nil && soul != nil && strings.TrimSpace(soul.Content) != "" {
			parts = append(parts, strings.TrimSpace(soul.Content))
		}
	}
	if h := strings.TrimSpace(req.HandoffMarkdown); h != "" {
		parts = append(parts, h)
	}
	if len(parts) == 0 {
		return nil
	}
	return []agent.Message{agent.NewSystemMessage(strings.Join(parts, "\n\n"))}
}

// RunID returns the run identifier.
func (h *nativeRunHandle) RunID() string { return h.runID }

// PID returns 0 because NativeAdapter executes in-process.
func (h *nativeRunHandle) PID() int { return 0 }

// Steer injects a mid-run user steering message into the live ReAct SteerQueue.
func (h *nativeRunHandle) Steer(_ context.Context, item session.RunInputItem) (bool, error) {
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

// ForceKill immediately cancels the in-process run context.
func (h *nativeRunHandle) ForceKill(ctx context.Context) error {
	return h.Cancel(ctx)
}

// Wait blocks until the run finishes or ctx is cancelled.
func (h *nativeRunHandle) Wait(ctx context.Context) (session.RunOutcome, error) {
	select {
	case <-h.done:
		h.mu.Lock()
		defer h.mu.Unlock()
		return h.outcome, h.err
	case <-ctx.Done():
		_ = h.Cancel(ctx)
		return session.RunOutcome{Status: session.RunStatusCancelled}, ctx.Err()
	}
}

func buildCompletedOutcome(
	res *loop.Result,
	fwd *nativeEventForwarder,
	redactor *eventbus.SecretRedactor,
	extraSecrets []string,
) session.RunOutcome {
	text := ""
	var usage *session.RunUsage
	hasChanges := false
	if res != nil {
		text = redactor.RedactText(res.Text, extraSecrets...)
		usage = toSessionRunUsage(res.Usage)
		hasChanges = detectChangedFiles(res.Messages)
	}
	ctxTokens, ctxWindow, breakdown, ctxEmitted := fwd.latestContextSnapshot()
	return session.RunOutcome{
		Status:           session.RunStatusCompleted,
		AssistantText:    text,
		ContextEmitted:   ctxEmitted,
		Usage:            usage,
		ContextTokens:    ctxTokens,
		ContextWindow:    ctxWindow,
		ContextBreakdown: breakdown,
		HasFileChanges:   hasChanges,
	}
}

func buildCancelledOutcome(state *loop.RunState, fwd *nativeEventForwarder) session.RunOutcome {
	ctxTokens, ctxWindow, breakdown, ctxEmitted := fwd.latestContextSnapshot()
	return session.RunOutcome{
		Status:           session.RunStatusCancelled,
		ContextEmitted:   ctxEmitted,
		Usage:            toSessionRunUsage(state.Usage),
		ContextTokens:    ctxTokens,
		ContextWindow:    ctxWindow,
		ContextBreakdown: breakdown,
	}
}

func buildFailedOutcome(state *loop.RunState, fwd *nativeEventForwarder, code, msg string) session.RunOutcome {
	ctxTokens, ctxWindow, breakdown, ctxEmitted := fwd.latestContextSnapshot()
	c := code
	m := msg
	return session.RunOutcome{
		Status:           session.RunStatusFailed,
		ContextEmitted:   ctxEmitted,
		Usage:            toSessionRunUsage(state.Usage),
		ContextTokens:    ctxTokens,
		ContextWindow:    ctxWindow,
		ContextBreakdown: breakdown,
		ErrorCode:        &c,
		ErrorMessage:     &m,
	}
}

func (a *NativeAdapter) loadSessionContextTokens(ctx context.Context, sessionID string) int64 {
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

func toSessionRunUsage(u agent.UsageTotals) *session.RunUsage {
	return &session.RunUsage{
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

func mergeNativeInputs(req RunRequest) string {
	parts := make([]string, 0, len(req.Inputs))
	for _, inp := range req.Inputs {
		if text := strings.TrimSpace(inp.Text); text != "" {
			parts = append(parts, text)
		}
	}
	return strings.Join(parts, "\n\n")
}
