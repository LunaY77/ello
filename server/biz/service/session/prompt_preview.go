package session

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"google.golang.org/protobuf/types/known/structpb"
	"gorm.io/gorm"

	"github.com/LunaY77/ello/server/biz/dal/model"
	sessionmodel "github.com/LunaY77/ello/server/biz/model/public/session"
	sessionprompt "github.com/LunaY77/ello/server/biz/service/session/prompt"
	"github.com/LunaY77/ello/server/biz/service/session/scheduler"
	"github.com/LunaY77/ello/server/biz/service/session/sse"
	"github.com/LunaY77/ello/server/pkg/agent/compaction"
)

// SetPromptAssembler attaches the shared Bot Host System Prompt assembler to
// both the RunScheduler (live runs) and prompt-preview endpoints so previews
// execute the exact same assembly and SecretRedactor pipeline.
func (s *Service) SetPromptAssembler(a *sessionprompt.Assembler) {
	if s == nil || s.scheduler == nil {
		return
	}
	s.scheduler.SetPromptAssembler(a)
}

// SetAGYFallbackHostContextProvider registers a callback reporting whether the
// AGY harness currently injects host context via first-turn fallback instead of
// native ACP system prompt append.
func (s *Service) SetAGYFallbackHostContextProvider(fn func(ctx context.Context) bool) {
	if s == nil {
		return
	}
	s.promptMu.Lock()
	s.agyFallbackProvider = fn
	s.promptMu.Unlock()
}

// GetSessionPromptPreview assembles the structured Host System Prompt preview
// for an existing session (GET /v1/sessions/:sid/prompt-preview), reusing
// prompt.Assembler with the session's live Bot, Harness, Workspace, Tools
// policy, AGY capability channel, and First Run state.
func (s *Service) GetSessionPromptPreview(ctx context.Context, sessionID string) (*sessionmodel.PromptPreviewView, error) {
	sessRow, err := s.requireSession(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	botRow, err := s.requireBot(ctx, sessRow.BotID)
	if err != nil {
		return nil, err
	}

	globalPerm := scheduler.ReadGlobalDefaultPermissionMode(ctx, s.db)
	eff := scheduler.ResolveEffectiveConfig(sessRow, botRow, globalPerm)
	harnessID := sse.NormalizeHarnessID(sessRow.HarnessID)
	ws := s.resolveSessionWorkspaceForPreview(ctx, sessRow)

	botName := botRow.ID
	if trimmed := strings.TrimSpace(botRow.Name); trimmed != "" {
		botName = trimmed
	}

	var (
		forkedFromID  string
		forkedAtNode  string
		forkAnchorSeq int64
		originSnippet string
	)
	if sessRow.ForkedFromSessionID != nil {
		forkedFromID = strings.TrimSpace(*sessRow.ForkedFromSessionID)
	}
	if sessRow.ForkedAtNodeID != nil {
		forkedAtNode = strings.TrimSpace(*sessRow.ForkedAtNodeID)
	}
	if sessRow.SessionKind == string(KindBtw) && forkedFromID != "" && s.journal != nil {
		anchorMeta := s.journal.ResolveForkAnchorMeta(ctx, forkedFromID, sessRow.ForkedAtNodeID)
		if anchorMeta.AnchorSeq != nil {
			forkAnchorSeq = *anchorMeta.AnchorSeq
		}
		if anchorMeta.OriginSnippet != nil {
			originSnippet = *anchorMeta.OriginSnippet
		}
	}

	var boundProjects []sessionprompt.BoundProject
	if s.scheduler != nil {
		boundProjects = s.scheduler.LoadBotBoundProjects(ctx, botRow.ID)
	}
	asm := s.effectivePromptAssembler()
	promptIn := sessionprompt.Input{
		BotID:                  botRow.ID,
		BotName:                botName,
		BotRole:                botRow.Role,
		SessionID:              sessRow.ID,
		SessionKind:            sessRow.SessionKind,
		ForkedFromSessionID:    forkedFromID,
		ForkedAtNodeID:         forkedAtNode,
		ForkAnchorSeq:          forkAnchorSeq,
		OriginSnippet:          originSnippet,
		HarnessID:              harnessID,
		AGYFallbackHostContext: s.resolveAGYFallbackHostContext(ctx),
		ProjectID:              ws.projectID,
		ProjectName:            ws.projectName,
		ProjectRootPath:        ws.projectRootPath,
		BoundProjects:          boundProjects,
		WorktreeBranch:         ws.worktreeBranch,
		WorktreePath:           ws.worktreePath,
		PermissionMode:         eff.PermissionMode,
		FirstRun:               s.scheduler.IsFirstRun(ctx, sessRow, ""),
	}
	preview, err := asm.AssemblePreview(ctx, promptIn)
	if err != nil {
		return nil, err
	}
	view := toPromptPreviewModel(preview, harnessID)
	s.hydrateSessionPromptAccounting(ctx, asm, sessRow, promptIn, view)
	return view, nil
}

// GetBotPromptPreview assembles the structured Host System Prompt preview for
// a Bot's default configuration without an active session
// (GET /v1/bots/:bot_id/prompt-preview, returning session_id: "").
func (s *Service) GetBotPromptPreview(ctx context.Context, botID string) (*sessionmodel.PromptPreviewView, error) {
	botRow, err := s.requireBot(ctx, botID)
	if err != nil {
		return nil, err
	}

	harnessID := sse.NormalizeHarnessID(botRow.DefaultHarnessID)
	permMode := scheduler.ReadGlobalDefaultPermissionMode(ctx, s.db)
	if botRow.DefaultPermissionMode != "" && botRow.DefaultPermissionMode != "inherit" {
		permMode = botRow.DefaultPermissionMode
	}
	ws := s.resolveDefaultBotWorkspaceForPreview(ctx, botRow.ID)

	botName := botRow.ID
	if trimmed := strings.TrimSpace(botRow.Name); trimmed != "" {
		botName = trimmed
	}

	var boundProjects []sessionprompt.BoundProject
	if s.scheduler != nil {
		boundProjects = s.scheduler.LoadBotBoundProjects(ctx, botRow.ID)
	}
	asm := s.effectivePromptAssembler()
	preview, err := asm.AssemblePreview(ctx, sessionprompt.Input{
		BotID:                  botRow.ID,
		BotName:                botName,
		BotRole:                botRow.Role,
		SessionID:              "",
		SessionKind:            string(KindHome),
		HarnessID:              harnessID,
		AGYFallbackHostContext: s.resolveAGYFallbackHostContext(ctx),
		ProjectID:              ws.projectID,
		ProjectName:            ws.projectName,
		ProjectRootPath:        ws.projectRootPath,
		BoundProjects:          boundProjects,
		WorktreeBranch:         ws.worktreeBranch,
		WorktreePath:           ws.worktreePath,
		PermissionMode:         permMode,
		FirstRun:               false,
	})
	if err != nil {
		return nil, err
	}
	return toPromptPreviewModel(preview, harnessID), nil
}

type previewWorkspaceContext struct {
	projectID       string
	projectName     string
	projectRootPath string
	worktreeBranch  string
	worktreePath    string
}

func (s *Service) resolveSessionWorkspaceForPreview(ctx context.Context, sessRow *model.Session) previewWorkspaceContext {
	var out previewWorkspaceContext
	if sessRow == nil {
		return out
	}
	if sessRow.WorktreeID != nil && *sessRow.WorktreeID != "" {
		wtTbl := s.db.ReaderQuery.Worktree
		if wt, err := wtTbl.WithContext(ctx).Where(wtTbl.ID.Eq(*sessRow.WorktreeID)).First(); err == nil {
			out.worktreeBranch = wt.Branch
			out.worktreePath = wt.Path
			if sessRow.ProjectID == nil && wt.ProjectID != "" {
				out.projectID = wt.ProjectID
			}
		} else if !errors.Is(err, gorm.ErrRecordNotFound) {
			s.logger.WarnContext(ctx, "failed to load worktree for prompt preview", "session_id", sessRow.ID, "error", err)
		}
	}
	if sessRow.ProjectID != nil && *sessRow.ProjectID != "" {
		out.projectID = *sessRow.ProjectID
	}
	if out.projectID != "" {
		pTbl := s.db.ReaderQuery.Project
		if p, err := pTbl.WithContext(ctx).Where(pTbl.ID.Eq(out.projectID)).First(); err == nil {
			out.projectName = p.Name
			out.projectRootPath = p.RootPath
		} else if !errors.Is(err, gorm.ErrRecordNotFound) {
			s.logger.WarnContext(ctx, "failed to load project for prompt preview", "session_id", sessRow.ID, "error", err)
		}
	}
	return out
}

func (s *Service) resolveDefaultBotWorkspaceForPreview(ctx context.Context, botID string) previewWorkspaceContext {
	var out previewWorkspaceContext
	proj := s.findDefaultProjectForBot(ctx, botID)
	if proj == nil {
		return out
	}
	out.projectID = proj.ID
	out.projectName = proj.Name
	out.projectRootPath = proj.RootPath

	wtTbl := s.db.ReaderQuery.Worktree
	if owned, err := wtTbl.WithContext(ctx).
		Where(wtTbl.ProjectID.Eq(proj.ID), wtTbl.OwnerBotID.Eq(botID)).
		Order(wtTbl.IsPrimary.Desc(), wtTbl.CreatedAt.Asc()).
		First(); err == nil {
		out.worktreeBranch = owned.Branch
		out.worktreePath = owned.Path
		return out
	}
	if primary, err := wtTbl.WithContext(ctx).
		Where(wtTbl.ProjectID.Eq(proj.ID), wtTbl.IsPrimary.Eq(1)).
		Order(wtTbl.CreatedAt.Asc()).
		First(); err == nil {
		out.worktreeBranch = primary.Branch
		out.worktreePath = primary.Path
	}
	return out
}

func (s *Service) findDefaultProjectForBot(ctx context.Context, botID string) *model.Project {
	pTbl := s.db.ReaderQuery.Project
	if p, err := pTbl.WithContext(ctx).
		Where(pTbl.DefaultBotID.Eq(botID), pTbl.ArchivedAt.IsNull()).
		Order(pTbl.CreatedAt.Asc()).
		First(); err == nil {
		return p
	}
	bpTbl := s.db.ReaderQuery.BotProject
	grants, err := bpTbl.WithContext(ctx).
		Where(bpTbl.BotID.Eq(botID)).
		Order(bpTbl.CreatedAt.Asc()).
		Find()
	if err != nil {
		return nil
	}
	for _, g := range grants {
		if p, pErr := pTbl.WithContext(ctx).
			Where(pTbl.ID.Eq(g.ProjectID), pTbl.ArchivedAt.IsNull()).
			First(); pErr == nil {
			return p
		}
	}
	return nil
}

func (s *Service) effectivePromptAssembler() *sessionprompt.Assembler {
	if s.scheduler != nil {
		if asm := s.scheduler.PromptAssembler(); asm != nil {
			return asm
		}
	}
	return sessionprompt.NewAssembler(sessionprompt.Options{ElloHome: s.elloHome})
}

type agyFallbackHostContextReporter interface {
	AGYUsesFallbackHostContext(ctx context.Context) bool
}

func (s *Service) resolveAGYFallbackHostContext(ctx context.Context) bool {
	s.promptMu.RLock()
	fn := s.agyFallbackProvider
	s.promptMu.RUnlock()
	if fn != nil {
		return fn(ctx)
	}
	if s.scheduler != nil {
		if rep, ok := s.scheduler.Runner().(agyFallbackHostContextReporter); ok && rep != nil {
			return rep.AGYUsesFallbackHostContext(ctx)
		}
	}
	return false
}

func toPromptPreviewModel(res sessionprompt.PreviewResult, harnessID sse.HarnessID) *sessionmodel.PromptPreviewView {
	layers := make([]*sessionmodel.PromptPreviewLayer, 0, len(res.Layers))
	for _, l := range res.Layers {
		item := &sessionmodel.PromptPreviewLayer{
			Id:             l.ID,
			Category:       l.Category,
			Label:          l.Label,
			MonospaceLabel: l.MonospaceLabel,
			Editable:       l.Editable,
			EditTarget:     l.EditTarget,
			Tokens:         l.Tokens,
			Content:        l.Content,
		}
		if l.ETag != "" {
			etag := l.ETag
			item.Etag = &etag
		}
		if l.TruncatedLines > 0 {
			trunc := l.TruncatedLines
			item.TruncatedLines = &trunc
		}
		layers = append(layers, item)
	}
	return &sessionmodel.PromptPreviewView{
		BotId:                      res.BotID,
		SessionId:                  res.SessionID,
		HarnessId:                  res.HarnessID,
		EngineChannel:              res.EngineChannel,
		ChannelLabel:               res.ChannelLabel,
		TotalPromptTokens:          res.TotalPromptTokens,
		Layers:                     layers,
		ReservedOutputTokens:       defaultCompactionBufferTokens,
		ToolsIncludedInHarnessBase: harnessID != sse.HarnessNative,
	}
}

func (s *Service) hydrateSessionPromptAccounting(
	ctx context.Context,
	asm *sessionprompt.Assembler,
	sessRow *model.Session,
	promptIn sessionprompt.Input,
	view *sessionmodel.PromptPreviewView,
) {
	if sessRow == nil || view == nil {
		return
	}
	if bd := parseContextBreakdown(sessRow.ContextBreakdownJSON); bd != nil && bd.AutocompactBuffer > 0 {
		view.ReservedOutputTokens = bd.AutocompactBuffer
	}
	frozenText := strings.TrimSpace(sessRow.FrozenPromptText)
	if frozenText != "" {
		view.PromptFrozen = true
		view.FrozenPromptTokens = int64(compaction.EstimateText(frozenText))
		rawCopy := sessRow.FrozenPromptText
		view.FrozenPromptText = &rawCopy
	}
	view.FrozenPromptMeta = parseOptionalJSONObjectStruct(sessRow.FrozenPromptMetaJSON)
	view.LastSyncedContextMeta = parseOptionalJSONObjectStruct(sessRow.LastSyncedContextMetaJSON)

	frozenSnap, hasFrozen := parsePreviewContextSnapshot(sessRow.FrozenPromptMetaJSON)
	syncedSnap, hasSynced := parsePreviewContextSnapshot(sessRow.LastSyncedContextMetaJSON)
	if !view.PromptFrozen && !hasFrozen && !hasSynced {
		return
	}

	var activeChats []sessionprompt.ActiveChatDigest
	if s.scheduler != nil {
		activeChats = s.scheduler.QueryRecentActiveBotChats(ctx, sessRow.BotID, sessRow.ID)
	}
	currSnap := asm.CaptureContextSnapshot(promptIn)

	pendingBaseline := syncedSnap
	if !hasSynced && hasFrozen {
		pendingBaseline = frozenSnap
	}
	if !pendingBaseline.IsZero() {
		if pendingDelta, changed := sessionprompt.BuildContextDelta(pendingBaseline, currSnap, activeChats); changed && strings.TrimSpace(pendingDelta) != "" {
			d := pendingDelta
			view.PendingContextDeltaPreview = &d
		}
	}

	cumulativeBaseline := frozenSnap
	if !hasFrozen {
		cumulativeBaseline = syncedSnap
	}
	if !cumulativeBaseline.IsZero() {
		cumulativeBaseline.ActiveChatsDigestSig = ""
		if cumDelta, changed := sessionprompt.BuildContextDelta(cumulativeBaseline, currSnap, activeChats); changed && strings.TrimSpace(cumDelta) != "" {
			view.DeltaMemoryTokens = int64(compaction.EstimateText(cumDelta))
			view.DeltaMemoryEntries = countContextDeltaEntries(cumulativeBaseline, currSnap, activeChats)
		}
	}
}

func parseOptionalJSONObjectStruct(raw string) *structpb.Struct {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || trimmed == "{}" {
		return nil
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(trimmed), &m); err != nil || len(m) == 0 {
		return nil
	}
	st, err := structpb.NewStruct(m)
	if err != nil {
		return nil
	}
	return st
}

func parsePreviewContextSnapshot(raw string) (sessionprompt.ContextSnapshot, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || trimmed == "{}" {
		return sessionprompt.ContextSnapshot{}, false
	}
	var snap sessionprompt.ContextSnapshot
	if err := json.Unmarshal([]byte(trimmed), &snap); err != nil || snap.IsZero() {
		return sessionprompt.ContextSnapshot{}, false
	}
	return snap, true
}

func countContextDeltaEntries(prev, curr sessionprompt.ContextSnapshot, activeChats []sessionprompt.ActiveChatDigest) int32 {
	var count int32
	if prev.RulesETag != curr.RulesETag {
		count++
	}
	if prev.SoulETag != curr.SoulETag {
		count++
	}
	if prev.BotMemoryETag != curr.BotMemoryETag {
		count++
	}
	for pid, etag := range curr.ProjectMemoryETags {
		if prev.ProjectMemoryETags[pid] != etag {
			count++
		}
	}
	for pid := range prev.ProjectMemoryETags {
		if _, ok := curr.ProjectMemoryETags[pid]; !ok {
			count++
		}
	}
	for topic, fp := range curr.TopicFingerprints {
		if prev.TopicFingerprints[topic] != fp {
			count++
		}
	}
	for topic := range prev.TopicFingerprints {
		if _, ok := curr.TopicFingerprints[topic]; !ok {
			count++
		}
	}
	if len(activeChats) > 0 && sessionprompt.FormatActiveChatsDigest(activeChats) != "" {
		count += int32(len(activeChats))
	}
	if count == 0 {
		count = 1
	}
	return count
}
