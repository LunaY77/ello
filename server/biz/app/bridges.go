package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/url"
	"strings"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	authmodel "github.com/LunaY77/ello/server/biz/model/public/auth"
	authsvc "github.com/LunaY77/ello/server/biz/service/auth"
	"github.com/LunaY77/ello/server/biz/service/automation/browser"
	botsvc "github.com/LunaY77/ello/server/biz/service/bot"
	"github.com/LunaY77/ello/server/biz/service/bot/workitem"
	conncore "github.com/LunaY77/ello/server/biz/service/connector/core"
	harnesssvc "github.com/LunaY77/ello/server/biz/service/harness"
	sessionsvc "github.com/LunaY77/ello/server/biz/service/session"
	"github.com/LunaY77/ello/server/biz/service/session/scheduler"
	"github.com/LunaY77/ello/server/biz/service/session/sse"
	wssvc "github.com/LunaY77/ello/server/biz/service/workspace"
	"github.com/LunaY77/ello/server/biz/service/workspace/git"
	"github.com/LunaY77/ello/server/biz/service/workspacert/workbench"
	"github.com/LunaY77/ello/server/pkg/constants"
	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/tracer"
)

// botOfferCreatorAdapter bridges session.BotOfferCreatorPort to bot.Service and
// connector compliance/ACL persistence so accepting a Bot creation offer inserts
// the Bot, Home session, project grants, and connector ACLs inside the exact
// same SQLite WriteTx that claims the pending bot_offer inbox_items row.
type botOfferCreatorAdapter struct {
	bundle *domainBundle
	db     *dal.DBPair
}

var _ sessionsvc.BotOfferCreatorPort = (*botOfferCreatorAdapter)(nil)

// PrepareBotForOffer validates Bot inputs and connector ToS compliance,
// prepares the Bot's disk home layout, and returns an ApplyTx callback executed
// inside the caller's single WriteTx alongside the inbox_items CAS update.
func (a *botOfferCreatorAdapter) PrepareBotForOffer(
	ctx context.Context,
	in sessionsvc.AtomicBotOfferCreateInput,
) (*sessionsvc.PreparedOfferBot, error) {
	if a == nil || a.bundle == nil || a.bundle.botSvc == nil || a.db == nil {
		return nil, errno.ServiceUnavailable.WithMessage("Bot service is not configured.")
	}
	if len(in.ConnectorIDs) > 0 && a.bundle.connectorMgr == nil {
		return nil, errno.ServiceUnavailable.WithMessage("Connector manager is not configured.")
	}

	var initialSoul *string
	if trimmed := strings.TrimSpace(in.InitialSoul); trimmed != "" {
		formatted := trimmed + "\n"
		if !strings.HasPrefix(trimmed, "# ") && !strings.HasPrefix(trimmed, "#\t") {
			formatted = fmt.Sprintf("# %s\n\n%s\n", in.Name, trimmed)
		}
		initialSoul = &formatted
	}
	role := strings.TrimSpace(in.Role)
	if role == "" {
		role = in.Name
	}

	prep, err := a.bundle.botSvc.PrepareBotForTx(ctx, botsvc.CreateBotInput{
		Name:                  in.Name,
		Role:                  role,
		AvatarRef:             in.AvatarRef,
		DefaultHarnessID:      string(in.DefaultHarnessID),
		DefaultModel:          in.DefaultModel,
		DefaultEffort:         in.DefaultEffort,
		DefaultFast:           in.DefaultFast,
		DefaultPermissionMode: in.DefaultPermissionMode,
		ProjectIDs:            in.ProjectIDs,
		InitialSoul:           initialSoul,
	})
	if err != nil {
		return nil, err
	}

	// Pre-check connector existence and ToS compliance before opening WriteTx;
	// clean up prepared disk files immediately on failure.
	if len(in.ConnectorIDs) > 0 {
		authResolver := &connectorAuthModeAdapter{registry: a.bundle.harnessRegistry}
		for _, cid := range in.ConnectorIDs {
			connRow, cErr := a.db.ReaderQuery.Connector.WithContext(ctx).
				Where(a.db.ReaderQuery.Connector.ID.Eq(cid)).First()
			if cErr != nil {
				prep.Cleanup()
				if errors.Is(cErr, gorm.ErrRecordNotFound) {
					return nil, errno.ResourceNotFound.WithMessage(fmt.Sprintf("Connector %q was not found.", cid))
				}
				return nil, cErr
			}
			wl, wErr := a.db.ReaderQuery.ConnectorWhitelist.WithContext(ctx).
				Where(a.db.ReaderQuery.ConnectorWhitelist.ConnectorID.Eq(cid)).Find()
			if wErr != nil {
				prep.Cleanup()
				return nil, fmt.Errorf("load whitelist for connector %q: %w", cid, wErr)
			}
			if compErr := conncore.EnforceBotBindingCompliance(ctx, prep.Row, json.RawMessage(connRow.ConfigJSON), wl, authResolver); compErr != nil {
				prep.Cleanup()
				return nil, compErr
			}
		}
	}

	connectorIDs := append([]string(nil), in.ConnectorIDs...)
	authResolver := &connectorAuthModeAdapter{registry: a.bundle.harnessRegistry}

	return &sessionsvc.PreparedOfferBot{
		Bot: &sessionsvc.AtomicBotOfferCreatedBot{
			BotID:     prep.Row.ID,
			BotName:   prep.Row.Name,
			AvatarRef: cloneOptionalString(prep.Row.AvatarRef),
		},
		ApplyTx: func(txCtx context.Context, tx *query.Query, now string) ([]dal.OutboxEvent, error) {
			events, insErr := a.bundle.botSvc.InsertPreparedBotInTx(txCtx, tx, prep, now)
			if insErr != nil {
				return nil, insErr
			}
			for _, cid := range connectorIDs {
				connRow, cErr := tx.Connector.WithContext(txCtx).Where(tx.Connector.ID.Eq(cid)).First()
				if cErr != nil {
					if errors.Is(cErr, gorm.ErrRecordNotFound) {
						return nil, errno.ResourceNotFound.WithMessage(fmt.Sprintf("Connector %q was not found.", cid))
					}
					return nil, cErr
				}
				wl, wErr := tx.ConnectorWhitelist.WithContext(txCtx).
					Where(tx.ConnectorWhitelist.ConnectorID.Eq(cid)).Find()
				if wErr != nil {
					return nil, fmt.Errorf("load whitelist for connector %q: %w", cid, wErr)
				}
				if compErr := conncore.EnforceBotBindingCompliance(txCtx, prep.Row, json.RawMessage(connRow.ConfigJSON), wl, authResolver); compErr != nil {
					return nil, compErr
				}
				entry := &model.ConnectorBotACL{ConnectorID: cid, BotID: prep.Row.ID}
				if aclErr := tx.UnderlyingDB().WithContext(txCtx).
					Clauses(clause.OnConflict{DoNothing: true}).
					Create(entry).Error; aclErr != nil {
					return nil, fmt.Errorf("grant connector %q acl for bot %q: %w", cid, prep.Row.ID, aclErr)
				}
				events = append(events, dal.OutboxEvent{
					Entity:   "connector",
					Action:   dal.ChangeActionUpdated,
					EntityID: cid,
					Patch: struct {
						BotID string `json:"bot_id"`
					}{BotID: prep.Row.ID},
				})
			}
			return events, nil
		},
		AfterCommit: func(commitCtx context.Context) {
			a.bundle.botSvc.EnsureSessionScratchDir(commitCtx, prep.HomeSessionID)
		},
		Cleanup: prep.Cleanup,
	}, nil
}

// workItemCommentWakeAdapter bridges workitem.CommentWakePort to the Session
// RunScheduler so user comments and Needs you ask answers on a Work Item wake
// the associated Bot session with their distinct SourceKind preserved.
type workItemCommentWakeAdapter struct {
	sessions *sessionsvc.Service
}

var _ workitem.CommentWakePort = (*workItemCommentWakeAdapter)(nil)

// WakeSession submits a user-triggered work item comment or ask-answer wake
// turn into the target session scheduler, preserving req.SourceKind
// ("work_item_ask_answered" or "work_item_comment") for scheduler live-steer
// and batch-coalescing policies, and returns the persisted node/run metadata
// when immediately started or live-steered.
func (a *workItemCommentWakeAdapter) WakeSession(ctx context.Context, req workitem.CommentWakeRequest) (workitem.CommentWakeResult, error) {
	if a == nil || a.sessions == nil || a.sessions.Scheduler() == nil {
		return workitem.CommentWakeResult{}, errno.ServiceUnavailable.WithMessage("Session scheduler is not configured.")
	}
	inputID := strings.TrimSpace(req.InputID)
	if inputID == "" {
		inputID = constants.MustNewPrefixedID(constants.PrefixWorkItemComment)
	}
	sourceKind := strings.TrimSpace(req.SourceKind)
	if sourceKind == "" {
		sourceKind = "work_item_comment"
	}
	triggerKind := strings.TrimSpace(req.TriggerKind)
	if triggerKind == "" {
		triggerKind = "user"
	}
	sub, err := a.sessions.Scheduler().SubmitMessage(
		ctx,
		req.SessionID,
		scheduler.RunInputItem{
			InputID:    inputID,
			Text:       req.Text,
			SourceKind: sourceKind,
		},
		scheduler.DeliveryAuto,
		triggerKind,
		nil,
	)
	if err != nil {
		return workitem.CommentWakeResult{}, err
	}
	return workitem.CommentWakeResult{
		SessionID:   sub.SessionID,
		NodeID:      sub.NodeID,
		RunID:       sub.RunID,
		QueueItemID: sub.QueueItemID,
	}, nil
}

// workbenchBrowserOpenerAdapter bridges workbench.ManagedBrowserOpener to
// browser.Service so `ello space stage` and `ello space browser open` open or
// reuse real managed browser_tabs rows controllable via `ello browser`.
type workbenchBrowserOpenerAdapter struct {
	db      *dal.DBPair
	browser *browser.Service
}

var _ workbench.ManagedBrowserOpener = (*workbenchBrowserOpenerAdapter)(nil)

// OpenOrReuseTab reuses the most recently active managed browser tab matching
// the same origin in the caller's session when in.ReuseOrigin is true, or
// creates a new managed browser tab under the default profile otherwise.
func (a *workbenchBrowserOpenerAdapter) OpenOrReuseTab(
	ctx context.Context,
	in workbench.ManagedBrowserOpenInput,
) (workbench.ManagedBrowserOpenResult, error) {
	if a == nil || a.browser == nil {
		return workbench.ManagedBrowserOpenResult{}, errno.ServiceUnavailable.WithMessage("Browser service is not configured.")
	}
	var sessPtr, projPtr *string
	if sid := strings.TrimSpace(in.SessionID); sid != "" {
		if a.db != nil {
			if row, err := a.db.ReaderQuery.Session.WithContext(ctx).
				Select(a.db.ReaderQuery.Session.ID, a.db.ReaderQuery.Session.ProjectID).
				Where(a.db.ReaderQuery.Session.ID.Eq(sid)).
				First(); err == nil && row != nil {
				idCopy := row.ID
				sessPtr = &idCopy
				projPtr = cloneOptionalString(row.ProjectID)
			}
		} else {
			idCopy := sid
			sessPtr = &idCopy
		}
	}

	targetOrigin := managedBrowserOriginKey(in.URL)
	if in.ReuseOrigin && targetOrigin != "" && sessPtr != nil {
		if tabs, err := a.browser.ListTabs(ctx, sessPtr, nil); err == nil {
			for _, tab := range tabs {
				if managedBrowserOriginKey(tab.URL) != targetOrigin {
					continue
				}
				effURL := tab.URL
				title := strings.TrimSpace(in.Title)
				needsUpdate := tab.URL != in.URL || (title != "" && tab.Title != title)
				if needsUpdate {
					urlCopy := in.URL
					updIn := browser.UpdateTabInput{URL: &urlCopy}
					if title != "" {
						updIn.Title = &title
					}
					if updated, uErr := a.browser.UpdateTab(ctx, tab.BrowserTabID, updIn); uErr == nil {
						effURL = updated.URL
					}
				}
				return workbench.ManagedBrowserOpenResult{
					BrowserTabID: tab.BrowserTabID,
					URL:          effURL,
					Reused:       true,
				}, nil
			}
		}
	}

	openedBy := "user"
	if bid := strings.TrimSpace(in.BotID); bid != "" {
		openedBy = "bot:" + bid
	}
	tab, err := a.browser.CreateTab(ctx, browser.CreateTabInput{
		ProfileID: browser.DefaultProfileID,
		SessionID: sessPtr,
		ProjectID: projPtr,
		URL:       in.URL,
		Title:     strings.TrimSpace(in.Title),
		OpenedBy:  openedBy,
	})
	if err != nil {
		return workbench.ManagedBrowserOpenResult{}, err
	}
	return workbench.ManagedBrowserOpenResult{
		BrowserTabID: tab.BrowserTabID,
		URL:          tab.URL,
		Reused:       false,
	}, nil
}

func managedBrowserOriginKey(rawURL string) string {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return ""
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme == "http" || scheme == "https" {
		if u.Host == "" {
			return ""
		}
		return scheme + "://" + strings.ToLower(u.Host)
	}
	if scheme == "file" {
		return u.String()
	}
	return ""
}

// SessionEventBusBridge adapts session.EventBus to workspacert.SessionEventPublisher
// so WorkbenchService emits workbench.command frames onto the live Session SSE stream.
type SessionEventBusBridge struct {
	Bus *sse.EventBus
}

var _ workbench.SessionEventPublisher = (*SessionEventBusBridge)(nil)

// SubscriberCount reports the active SSE subscriber count for sessionID.
func (b *SessionEventBusBridge) SubscriberCount(sessionID string) int {
	if b == nil || b.Bus == nil {
		return 0
	}
	return b.Bus.SubscriberCount(sessionID)
}

// PublishSessionEvent publishes a session-scoped SSE event onto b.Bus.
func (b *SessionEventBusBridge) PublishSessionEvent(
	sessionID, eventType, harness, runID string,
	payload any,
) {
	if b == nil || b.Bus == nil || b.Bus.IsClosed() {
		return
	}
	var runPtr *string
	if strings.TrimSpace(runID) != "" {
		r := strings.TrimSpace(runID)
		runPtr = &r
	}
	_, _ = b.Bus.Publish(
		sessionID, sse.EventType(eventType), sse.NormalizeHarnessID(harness), runPtr,
		payload,
	)
}

// GitCheckpointAdapter adapts workspace.Service's worktree-scoped Git
// checkpoint operations to session.GitCheckpointPort.
type GitCheckpointAdapter struct {
	DB        *dal.DBPair
	Workspace *wssvc.Service
}

var _ scheduler.GitCheckpointPort = (*GitCheckpointAdapter)(nil)

// CreateCheckpoint resolves the worktree ID for worktreePath and creates a Git
// checkpoint commit/ref via workspace.Service.
func (a *GitCheckpointAdapter) CreateCheckpoint(ctx context.Context, worktreePath, label string) (string, error) {
	wtID, err := a.lookupWorktreeIDByPath(ctx, worktreePath)
	if err != nil {
		return "", err
	}
	res, err := a.Workspace.CreateCheckpoint(ctx, wtID, label, nil)
	if err != nil {
		return "", err
	}
	if res == nil {
		return "", nil
	}
	return res.GetCheckpointRef(), nil
}

// RestoreCheckpoint resolves the worktree ID for worktreePath and restores
// checkpointRef via workspace.Service.
func (a *GitCheckpointAdapter) RestoreCheckpoint(ctx context.Context, worktreePath, checkpointRef string) error {
	wtID, err := a.lookupWorktreeIDByPath(ctx, worktreePath)
	if err != nil {
		return err
	}
	_, err = a.Workspace.RestoreCheckpoint(ctx, wtID, checkpointRef, true, false, nil)
	return err
}

func (a *GitCheckpointAdapter) lookupWorktreeIDByPath(ctx context.Context, worktreePath string) (string, error) {
	if a == nil || a.DB == nil || a.Workspace == nil {
		return "", errno.ServiceUnavailable.WithMessage("Git checkpoint adapter is not configured.")
	}
	cleaned := strings.TrimSpace(worktreePath)
	if cleaned == "" {
		return "", errno.InvalidParameter.WithMessage("worktree path must not be empty.")
	}
	wtQ := a.DB.ReaderQuery.Worktree
	row, err := wtQ.WithContext(ctx).Where(wtQ.Path.Eq(cleaned)).First()
	if err == nil && row != nil {
		return row.ID, nil
	}
	if canonical, cErr := git.CanonicalizePath(cleaned); cErr == nil && canonical != cleaned {
		row, err = wtQ.WithContext(ctx).Where(wtQ.Path.Eq(canonical)).First()
		if err == nil && row != nil {
			return row.ID, nil
		}
	}
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return "", errno.ResourceNotFound.WithMessage(fmt.Sprintf("Worktree for path %q not found.", cleaned))
	}
	return "", fmt.Errorf("lookup worktree by path %q: %w", cleaned, err)
}

// BootstrapObservabilityAdapter adapts harness.ObservabilityService to
// auth.ObservabilityStatusProvider so GET /v1/health and GET /v1/bootstrap
// expose real tracer/exporter state and export health counters instead of
// static fallback values.
type BootstrapObservabilityAdapter struct {
	Observability *harnesssvc.ObservabilityService
}

var _ authsvc.ObservabilityStatusProvider = (*BootstrapObservabilityAdapter)(nil)

// ObservabilitySummary returns the current secret-free observability summary
// derived from the process-wide OpenTelemetry tracer state and export health.
func (a *BootstrapObservabilityAdapter) ObservabilitySummary() *authmodel.BootstrapObservabilitySummary {
	if a == nil || a.Observability == nil {
		return nil
	}
	st := a.Observability.GetStatus(context.Background())
	exporter := string(st.Exporter)
	if exporter == "" {
		exporter = string(tracer.ExporterNone)
	}
	contentPolicy := string(st.ContentPolicy)
	if contentPolicy == "" {
		contentPolicy = string(tracer.ContentPolicyMetadata)
	}
	return &authmodel.BootstrapObservabilitySummary{
		Enabled:            st.Exporter != "" && st.Exporter != tracer.ExporterNone,
		Exporter:           exporter,
		ContentPolicy:      contentPolicy,
		LangfuseConfigured: st.LangfuseConfigured,
		LangfuseBaseUrl:    cloneOptionalString(st.LangfuseBaseURL),
		TraceUrlTemplate:   cloneOptionalString(st.TraceURLTemplate),
		ExportedSpans:      clampInt64ToInt32(st.ExportHealth.ExportedSpans),
		FailedExports:      clampInt64ToInt32(st.ExportHealth.FailedExports),
	}
}

// BootstrapHarnessAdapter adapts harness.Registry to auth.HarnessSummaryProvider
// so GET /v1/bootstrap returns live capability and model-count summaries for
// all registered harnesses without coupling auth to harness internals.
type BootstrapHarnessAdapter struct {
	Registry *harnesssvc.Registry
}

var _ authsvc.HarnessSummaryProvider = (*BootstrapHarnessAdapter)(nil)

// ListBootstrapHarnesses converts live harness probe results into lightweight
// BootstrapHarnessSummary DTOs in canonical harness order.
func (a *BootstrapHarnessAdapter) ListBootstrapHarnesses(ctx context.Context) ([]*authmodel.BootstrapHarnessSummary, error) {
	if a == nil || a.Registry == nil {
		return []*authmodel.BootstrapHarnessSummary{}, nil
	}
	res, err := a.Registry.ListHarnesses(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]*authmodel.BootstrapHarnessSummary, 0, len(res.Items))
	for _, item := range res.Items {
		out = append(out, &authmodel.BootstrapHarnessSummary{
			HarnessId:        string(item.HarnessID),
			Installed:        item.Installed,
			Healthy:          item.Healthy,
			CliVersion:       cloneOptionalString(item.CLIVersion),
			UpgradeAvailable: item.UpgradeAvailable,
			ModelCount:       clampIntToInt32(len(item.Models)),
		})
	}
	return out, nil
}

func cloneOptionalString(p *string) *string {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

func clampInt64ToInt32(v int64) int32 {
	if v > math.MaxInt32 {
		return math.MaxInt32
	}
	if v < 0 {
		return 0
	}
	return int32(v)
}

func clampIntToInt32(v int) int32 {
	return clampInt64ToInt32(int64(v))
}
