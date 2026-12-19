package app

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"

	"gorm.io/gorm"

	"github.com/LunaY77/ello/server/biz/dal"
	authmodel "github.com/LunaY77/ello/server/biz/model/public/auth"
	authsvc "github.com/LunaY77/ello/server/biz/service/auth"
	"github.com/LunaY77/ello/server/biz/service/bot/workitem"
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

// workItemCommentWakeAdapter bridges workitem.CommentWakePort to the Session
// RunScheduler so user comments on a Work Item wake the associated Bot session.
type workItemCommentWakeAdapter struct {
	sessions *sessionsvc.Service
}

var _ workitem.CommentWakePort = (*workItemCommentWakeAdapter)(nil)

// WakeSession submits a user-triggered work item comment turn into the target
// session scheduler.
func (a *workItemCommentWakeAdapter) WakeSession(ctx context.Context, req workitem.CommentWakeRequest) error {
	if a == nil || a.sessions == nil || a.sessions.Scheduler() == nil {
		return errno.ServiceUnavailable.WithMessage("Session scheduler is not configured.")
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
	_, err := a.sessions.Scheduler().SubmitMessage(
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
	return err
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
