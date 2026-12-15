package adapters

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"gorm.io/gorm"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	authsvc "github.com/LunaY77/ello/server/biz/service/auth"
	sessionsvc "github.com/LunaY77/ello/server/biz/service/session"
	wssvc "github.com/LunaY77/ello/server/biz/service/workspace"
	wsrt "github.com/LunaY77/ello/server/biz/service/workspacert"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// SessionEventBusBridge adapts session.EventBus to workspacert.SessionEventPublisher
// so WorkbenchService emits workbench.command frames onto the live Session SSE stream.
type SessionEventBusBridge struct {
	Bus *sessionsvc.EventBus
}

var _ wsrt.SessionEventPublisher = (*SessionEventBusBridge)(nil)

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
	payload map[string]any,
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
		sessionID,
		sessionsvc.SSEEventType(eventType),
		sessionsvc.NormalizeHarnessID(harness),
		runPtr,
		payload,
	)
}

// GitCheckpointAdapter adapts workspace.Service's worktree-scoped Git
// checkpoint operations to session.GitCheckpointPort.
type GitCheckpointAdapter struct {
	DB        *dal.DBPair
	Workspace *wssvc.Service
}

var _ sessionsvc.GitCheckpointPort = (*GitCheckpointAdapter)(nil)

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
	if canonical, cErr := wssvc.CanonicalizePath(cleaned); cErr == nil && canonical != cleaned {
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

// ConvertModelChangeEvent translates a persisted dal/model.ChangeEvent row into
// an authsvc.ChangeEventRecord for GlobalEventBus fan-out.
func ConvertModelChangeEvent(ev *model.ChangeEvent) authsvc.ChangeEventRecord {
	if ev == nil {
		return authsvc.ChangeEventRecord{}
	}
	var rev *int32
	if ev.Revision != nil {
		v := int32(*ev.Revision)
		rev = &v
	}
	return authsvc.ChangeEventRecord{
		Seq:       int32(ev.Seq),
		Entity:    ev.Entity,
		Action:    ev.Action,
		EntityID:  ev.EntityID,
		Scope:     decodeScopeJSON(ev.ScopeJSON),
		Revision:  rev,
		Patch:     decodePatchJSON(ev.PatchJSON),
		CreatedAt: ev.CreatedAt,
	}
}

func decodeScopeJSON(raw string) map[string]string {
	scope := make(map[string]string)
	if strings.TrimSpace(raw) == "" {
		return scope
	}
	var parsed map[string]any
	if err := json.Unmarshal([]byte(raw), &parsed); err != nil {
		return scope
	}
	for k, v := range parsed {
		if s, ok := v.(string); ok {
			scope[k] = s
		}
	}
	return scope
}

func decodePatchJSON(raw *string) map[string]string {
	patch := make(map[string]string)
	if raw == nil || strings.TrimSpace(*raw) == "" {
		return patch
	}
	var parsed map[string]any
	if err := json.Unmarshal([]byte(*raw), &parsed); err != nil {
		return patch
	}
	for k, v := range parsed {
		if s, ok := v.(string); ok {
			patch[k] = s
			continue
		}
		if encoded, err := json.Marshal(v); err == nil {
			patch[k] = string(encoded)
		}
	}
	return patch
}
