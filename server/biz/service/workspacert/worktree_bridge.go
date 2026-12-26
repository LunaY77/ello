// Package workspacert implements Ello's internal Agent Bridge worktree lease
// orchestration alongside cohesive runtime subpackages (files, terminal,
// ports, and workbench).
package workspacert

import (
	"context"
	"fmt"
	"log/slog"
	"strings"

	"gorm.io/gen/field"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	wsmodel "github.com/LunaY77/ello/server/biz/model/public/workspace"
	"github.com/LunaY77/ello/server/biz/service/workspace"
	wsports "github.com/LunaY77/ello/server/biz/service/workspacert/ports"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// InternalWorktreeScope represents the authenticated single-run agent caller
// for scoped /v1/worktrees/* and /v1/projects/:pid/worktrees endpoints.
type InternalWorktreeScope struct {
	RunID      string
	SessionID  string
	BotID      string
	ProjectID  string
	WorktreeID string
	DispatchID *string
}

// WorktreeLeaseInfo exposes one active lease row on a worktree.
type WorktreeLeaseInfo struct {
	Mode             string  `json:"mode"`
	HolderDispatchID *string `json:"holder_dispatch_id"`
	HolderSessionID  *string `json:"holder_session_id"`
	AcquiredAt       string  `json:"acquired_at"`
	ExpiresAt        *string `json:"expires_at"`
}

// InternalWorktreeItem pairs a WorktreeInfo with its active leases.
type InternalWorktreeItem struct {
	Worktree *wsmodel.WorktreeInfo `json:"worktree"`
	Lease    *WorktreeLeaseInfo    `json:"lease"`
	Leases   []WorktreeLeaseInfo   `json:"leases"`
}

// InternalWorktreeListInput configures scoped worktree listing.
type InternalWorktreeListInput struct {
	ProjectID         string
	HideBotWorkspaces bool
	Cursor            string
	Limit             int
}

// InternalWorktreeListResponse is returned by scoped worktree listing.
type InternalWorktreeListResponse struct {
	ProjectID  string                 `json:"project_id"`
	Items      []InternalWorktreeItem `json:"items"`
	NextCursor *string                `json:"next_cursor"`
	HasMore    bool                   `json:"has_more"`
}

// InternalCreateWorktreeInput configures POST /v1/projects/:pid/worktrees for agent runs.
type InternalCreateWorktreeInput struct {
	ProjectID        string
	Branch           string
	BaseBranch       *string
	CreateBranch     bool
	StartFromRemote  bool
	RepoRelPaths     []string
	DisplayName      *string
	ParentWorktreeID *string
	AcquireLease     bool
	LeaseMode        string
}

// InternalCreateWorktreeResponse is returned by agent worktree creation.
type InternalCreateWorktreeResponse struct {
	Worktrees         []*wsmodel.WorktreeInfo `json:"worktrees"`
	LeasedWorktreeIDs []string                `json:"leased_worktree_ids"`
	LeaseMode         *string                 `json:"lease_mode"`
}

// InternalReleaseWorktreeInput configures POST /v1/worktrees/:wid/release.
type InternalReleaseWorktreeInput struct {
	WorktreeID     string
	DeleteWorktree bool
	DeleteBranch   bool
}

// InternalReleaseWorktreeResponse is returned by POST /v1/worktrees/:wid/release.
type InternalReleaseWorktreeResponse struct {
	WorktreeID      string `json:"worktree_id"`
	LeaseReleased   bool   `json:"lease_released"`
	WorktreeDeleted bool   `json:"worktree_deleted"`
}

// InternalHandoverWorktreeInput configures POST /v1/worktrees/:wid/handover.
type InternalHandoverWorktreeInput struct {
	WorktreeID       string
	TargetBotID      string
	Instruction      *string
	HarnessPolicy    string
	ExpectedRevision *int32
}

// PortCacheReader reads in-memory cached listening ports for a worktree
// without executing filesystem walks or external socket subprocesses.
type PortCacheReader func(worktreeID string) []wsports.ListeningPort

// InternalWorktreeService implements the internal Agent Bridge worktree
// control operations on top of workspace.Service and the worktree_leases table.
type InternalWorktreeService struct {
	db        *dal.DBPair
	workspace *workspace.Service
	portCache PortCacheReader
}

// NewInternalWorktreeService constructs an InternalWorktreeService.
func NewInternalWorktreeService(db *dal.DBPair, ws *workspace.Service) *InternalWorktreeService {
	return &InternalWorktreeService{
		db:        db,
		workspace: ws,
	}
}

// SetPortCacheReader attaches an in-memory listening port cache reader used by
// pure-SQLite GET /v1/worktrees/ps queries.
func (s *InternalWorktreeService) SetPortCacheReader(fn PortCacheReader) {
	if s != nil {
		s.portCache = fn
	}
}

func nullableStringAssign(col field.String, val *string) field.AssignExpr {
	if val == nil {
		return col.Null()
	}
	return col.Value(*val)
}

func assertInternalProjectScope(scope InternalWorktreeScope, requestedProjectID string) (string, error) {
	req := strings.TrimSpace(requestedProjectID)
	if scope.ProjectID != "" && req != "" && req != scope.ProjectID {
		return "", errno.AuthForbidden.WithMessage(
			fmt.Sprintf("Run scope is bound to project %q and cannot access %q.", scope.ProjectID, req),
		)
	}
	resolved := req
	if resolved == "" {
		resolved = scope.ProjectID
	}
	if resolved == "" {
		return "", errno.InvalidRequest.WithMessage("project_id is required when run scope has no bound project.")
	}
	return resolved, nil
}

// ListWorktrees lists project worktrees enriched with active leases in a single
// batch SQL query (zero N+1).
func (s *InternalWorktreeService) ListWorktrees(
	ctx context.Context,
	scope InternalWorktreeScope,
	in InternalWorktreeListInput,
) (*InternalWorktreeListResponse, error) {
	if s.workspace == nil || s.db == nil {
		return nil, errno.ServiceUnavailable.WithMessage("Worktree service is not configured.")
	}
	projectID, err := assertInternalProjectScope(scope, in.ProjectID)
	if err != nil {
		return nil, err
	}
	listResp, err := s.workspace.ListWorktrees(ctx, projectID, in.HideBotWorkspaces, in.Cursor, in.Limit)
	if err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(listResp.Items))
	for _, wt := range listResp.Items {
		ids = append(ids, wt.Id)
	}
	leasesByWT, err := s.getWorktreeLeasesBatch(ctx, ids)
	if err != nil {
		return nil, err
	}

	items := make([]InternalWorktreeItem, 0, len(listResp.Items))
	for _, wt := range listResp.Items {
		wtLeases := leasesByWT[wt.Id]
		if wtLeases == nil {
			wtLeases = []WorktreeLeaseInfo{}
		}
		var first *WorktreeLeaseInfo
		if len(wtLeases) > 0 {
			cp := wtLeases[0]
			first = &cp
		}
		items = append(items, InternalWorktreeItem{
			Worktree: wt,
			Lease:    first,
			Leases:   wtLeases,
		})
	}
	return &InternalWorktreeListResponse{
		ProjectID:  projectID,
		Items:      items,
		NextCursor: listResp.NextCursor,
		HasMore:    listResp.HasMore,
	}, nil
}

// CreateWorktree creates isolated Git worktree(s) owned by scope.BotID and
// optionally acquires exclusive or shared_readonly leases. If lease acquisition
// fails partway through, all newly acquired leases and newly created worktrees
// are rolled back so zero orphan worktrees remain on disk or in SQLite.
func (s *InternalWorktreeService) CreateWorktree(
	ctx context.Context,
	scope InternalWorktreeScope,
	in InternalCreateWorktreeInput,
) (*InternalCreateWorktreeResponse, error) {
	if s.workspace == nil || s.db == nil {
		return nil, errno.ServiceUnavailable.WithMessage("Worktree service is not configured.")
	}
	projectID, err := assertInternalProjectScope(scope, in.ProjectID)
	if err != nil {
		return nil, err
	}
	leaseMode := strings.TrimSpace(in.LeaseMode)
	if leaseMode == "" {
		leaseMode = "exclusive"
	}
	if leaseMode != "exclusive" && leaseMode != "shared_readonly" {
		return nil, errno.ValidationError.WithMessage("lease_mode must be 'exclusive' or 'shared_readonly'.")
	}
	var ownerBot *string
	if strings.TrimSpace(scope.BotID) != "" {
		b := strings.TrimSpace(scope.BotID)
		ownerBot = &b
	}
	created, err := s.workspace.CreateWorktree(ctx, projectID, workspace.WorktreeCreateInput{
		Branch:           in.Branch,
		BaseBranch:       in.BaseBranch,
		CreateBranch:     in.CreateBranch,
		StartFromRemote:  in.StartFromRemote,
		RepoRelPaths:     in.RepoRelPaths,
		DisplayName:      in.DisplayName,
		OwnerBotID:       ownerBot,
		ParentWorktreeID: in.ParentWorktreeID,
	})
	if err != nil {
		return nil, err
	}

	leasedIDs := make([]string, 0, len(created.Items))
	var outLeaseMode *string
	if in.AcquireLease {
		for _, info := range created.Items {
			if err := s.AcquireWorktreeLease(ctx, info.Id, scope.DispatchID, scope.SessionID, leaseMode); err != nil {
				s.rollbackCreatedWorktrees(ctx, scope, leasedIDs, created.Items, in.CreateBranch)
				return nil, err
			}
			leasedIDs = append(leasedIDs, info.Id)
		}
		outLeaseMode = &leaseMode
	}
	return &InternalCreateWorktreeResponse{
		Worktrees:         created.Items,
		LeasedWorktreeIDs: leasedIDs,
		LeaseMode:         outLeaseMode,
	}, nil
}

func (s *InternalWorktreeService) rollbackCreatedWorktrees(
	ctx context.Context,
	scope InternalWorktreeScope,
	leasedIDs []string,
	created []*wsmodel.WorktreeInfo,
	deleteCreatedBranch bool,
) {
	cleanupCtx := context.WithoutCancel(ctx)
	for _, wid := range leasedIDs {
		if _, err := s.ReleaseWorktreeLease(cleanupCtx, wid, scope.DispatchID, scope.SessionID); err != nil {
			slog.Warn("rollback failed to release worktree lease", "worktree_id", wid, "err", err)
		}
	}
	for i := len(created) - 1; i >= 0; i-- {
		wt := created[i]
		if err := s.workspace.DeleteWorktree(cleanupCtx, wt.Id, true, deleteCreatedBranch); err != nil {
			slog.Warn("rollback failed to delete newly created worktree", "worktree_id", wt.Id, "err", err)
		}
	}
}

// HandoverWorktree transfers a worktree owned by or leased to the caller to
// TargetBotID without interrupting live runs.
func (s *InternalWorktreeService) HandoverWorktree(
	ctx context.Context,
	scope InternalWorktreeScope,
	in InternalHandoverWorktreeInput,
) (*wsmodel.WorktreeHandoverResult, error) {
	if s.workspace == nil || s.db == nil {
		return nil, errno.ServiceUnavailable.WithMessage("Worktree service is not configured.")
	}
	wt, err := s.workspace.GetWorktree(ctx, in.WorktreeID)
	if err != nil {
		return nil, err
	}
	if scope.ProjectID != "" && wt.ProjectId != scope.ProjectID {
		return nil, errno.AuthForbidden.WithMessage(
			fmt.Sprintf("Worktree %q belongs to project %q, not %q.", in.WorktreeID, wt.ProjectId, scope.ProjectID),
		)
	}
	leases, err := s.ListWorktreeLeases(ctx, in.WorktreeID)
	if err != nil {
		return nil, err
	}
	holdsLease := callerHoldsLease(scope, leases)
	ownsWorktree := wt.OwnerBotId != nil && *wt.OwnerBotId == scope.BotID
	if !ownsWorktree && !holdsLease {
		return nil, errno.AuthForbidden.WithMessage(
			fmt.Sprintf("Bot %q cannot hand over worktree %q.", scope.BotID, in.WorktreeID),
		)
	}
	return s.workspace.HandoverWorktree(ctx, in.WorktreeID, in.TargetBotID, in.Instruction, in.HarnessPolicy, in.ExpectedRevision)
}

// ReleaseWorktree releases caller's lease on WorktreeID and optionally deletes
// a clean non-primary worktree without force.
func (s *InternalWorktreeService) ReleaseWorktree(
	ctx context.Context,
	scope InternalWorktreeScope,
	in InternalReleaseWorktreeInput,
) (*InternalReleaseWorktreeResponse, error) {
	if s.workspace == nil || s.db == nil {
		return nil, errno.ServiceUnavailable.WithMessage("Worktree service is not configured.")
	}
	wt, err := s.workspace.GetWorktree(ctx, in.WorktreeID)
	if err != nil {
		return nil, err
	}
	if scope.ProjectID != "" && wt.ProjectId != scope.ProjectID {
		return nil, errno.AuthForbidden.WithMessage(
			fmt.Sprintf("Worktree %q belongs to project %q, not %q.", in.WorktreeID, wt.ProjectId, scope.ProjectID),
		)
	}
	released, err := s.ReleaseWorktreeLease(ctx, in.WorktreeID, scope.DispatchID, scope.SessionID)
	if err != nil {
		return nil, err
	}
	deleted := false
	if in.DeleteWorktree {
		owns := wt.OwnerBotId != nil && *wt.OwnerBotId == scope.BotID
		if !released && !owns {
			return nil, errno.AuthForbidden.WithMessage(
				fmt.Sprintf("Bot %q does not own or hold a lease on worktree %q.", scope.BotID, in.WorktreeID),
			)
		}
		if err := s.workspace.DeleteWorktree(ctx, in.WorktreeID, false, in.DeleteBranch); err != nil {
			return nil, err
		}
		deleted = true
	}
	return &InternalReleaseWorktreeResponse{
		WorktreeID:      in.WorktreeID,
		LeaseReleased:   released,
		WorktreeDeleted: deleted,
	}, nil
}

// ReleaseWorktreeAdmin releases all active leases on worktreeID for an
// authenticated control-plane operator (local_admin / ui_client) and optionally
// deletes a clean non-primary worktree without force.
func (s *InternalWorktreeService) ReleaseWorktreeAdmin(
	ctx context.Context,
	worktreeID string,
	deleteWorktree bool,
	deleteBranch bool,
) (*InternalReleaseWorktreeResponse, error) {
	if s.workspace == nil || s.db == nil {
		return nil, errno.ServiceUnavailable.WithMessage("Worktree service is not configured.")
	}
	if _, err := s.workspace.GetWorktree(ctx, worktreeID); err != nil {
		return nil, err
	}
	released := false
	err := s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		l := tx.WorktreeLease
		info, dErr := l.WithContext(ctx).
			Where(l.WorktreeID.Eq(worktreeID)).
			Delete()
		if dErr != nil {
			return nil, dErr
		}
		released = info.RowsAffected > 0
		return nil, nil
	})
	if err != nil {
		return nil, err
	}
	deleted := false
	if deleteWorktree {
		if err := s.workspace.DeleteWorktree(ctx, worktreeID, false, deleteBranch); err != nil {
			return nil, err
		}
		deleted = true
	}
	return &InternalReleaseWorktreeResponse{
		WorktreeID:      worktreeID,
		LeaseReleased:   released,
		WorktreeDeleted: deleted,
	}, nil
}

// AcquireWorktreeLease atomically acquires an exclusive or shared_readonly
// lease on worktreeID inside worktree_leases, rejecting conflicting active holders.
func (s *InternalWorktreeService) AcquireWorktreeLease(
	ctx context.Context,
	worktreeID string,
	holderDispatchID *string,
	holderSessionID string,
	mode string,
) error {
	holderKey := deriveLeaseHolderKey(holderDispatchID, holderSessionID)
	if holderKey == "" {
		return errno.InvalidRequest.WithMessage("Worktree lease requires holder dispatch_id or session_id.")
	}
	now := s.db.NowISO()
	var sessPtr *string
	if strings.TrimSpace(holderSessionID) != "" {
		v := strings.TrimSpace(holderSessionID)
		sessPtr = &v
	}

	return s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		return nil, acquireWorktreeLeaseTx(ctx, tx, worktreeID, holderKey, holderDispatchID, sessPtr, mode, now)
	})
}

func acquireWorktreeLeaseTx(
	ctx context.Context,
	tx *query.Query,
	worktreeID, holderKey string,
	holderDispatchID, sessPtr *string,
	mode, now string,
) error {
	wl := tx.WorktreeLease
	existing, err := wl.WithContext(ctx).Where(wl.WorktreeID.Eq(worktreeID)).Find()
	if err != nil {
		return fmt.Errorf("load worktree leases %q: %w", worktreeID, err)
	}
	ownFound, err := reconcileExistingWorktreeLeases(ctx, tx, existing, worktreeID, holderKey, mode, now)
	if err != nil {
		return err
	}
	if ownFound {
		if _, uErr := wl.WithContext(ctx).
			Where(wl.WorktreeID.Eq(worktreeID), wl.HolderKey.Eq(holderKey)).
			UpdateSimple(
				nullableStringAssign(wl.HolderDispatchID, holderDispatchID),
				nullableStringAssign(wl.HolderSessionID, sessPtr),
				wl.Mode.Value(mode),
				wl.AcquiredAt.Value(now),
			); uErr != nil {
			return fmt.Errorf("update worktree lease: %w", uErr)
		}
		return nil
	}
	if err := wl.WithContext(ctx).Create(&model.WorktreeLease{
		WorktreeID:       worktreeID,
		HolderKey:        holderKey,
		HolderDispatchID: holderDispatchID,
		HolderSessionID:  sessPtr,
		Mode:             mode,
		AcquiredAt:       now,
	}); err != nil {
		return fmt.Errorf("insert worktree lease: %w", err)
	}
	return nil
}

func reconcileExistingWorktreeLeases(
	ctx context.Context,
	tx *query.Query,
	existing []*model.WorktreeLease,
	worktreeID, holderKey, mode, now string,
) (bool, error) {
	wl := tx.WorktreeLease
	ownFound := false
	for _, l := range existing {
		if l.ExpiresAt != nil && *l.ExpiresAt <= now {
			if _, dErr := wl.WithContext(ctx).
				Where(wl.WorktreeID.Eq(l.WorktreeID), wl.HolderKey.Eq(l.HolderKey)).
				Delete(); dErr != nil {
				return false, fmt.Errorf("delete expired worktree lease: %w", dErr)
			}
			continue
		}
		if l.HolderKey == holderKey {
			ownFound = true
			continue
		}
		if mode == "exclusive" || l.Mode == "exclusive" {
			return false, errno.Conflict.WithMessage(
				fmt.Sprintf("Worktree %q is already leased (%s) by another holder.", worktreeID, l.Mode),
			).WithDetails(map[string]string{"worktree_id": worktreeID, "lease_mode": l.Mode})
		}
	}
	return ownFound, nil
}

// ReleaseWorktreeLease removes only the caller's own lease entry on worktreeID.
func (s *InternalWorktreeService) ReleaseWorktreeLease(
	ctx context.Context,
	worktreeID string,
	holderDispatchID *string,
	holderSessionID string,
) (bool, error) {
	holderKey := deriveLeaseHolderKey(holderDispatchID, holderSessionID)
	if holderKey == "" {
		return false, nil
	}
	released := false
	err := s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		wl := tx.WorktreeLease
		res, dErr := wl.WithContext(ctx).
			Where(wl.WorktreeID.Eq(worktreeID), wl.HolderKey.Eq(holderKey)).
			Delete()
		if dErr != nil {
			return nil, fmt.Errorf("release worktree lease: %w", dErr)
		}
		released = res.RowsAffected > 0
		return nil, nil
	})
	return released, err
}

// ListWorktreeLeases returns active (non-expired) leases for one worktree.
func (s *InternalWorktreeService) ListWorktreeLeases(ctx context.Context, worktreeID string) ([]WorktreeLeaseInfo, error) {
	batch, err := s.getWorktreeLeasesBatch(ctx, []string{worktreeID})
	if err != nil {
		return nil, err
	}
	return batch[worktreeID], nil
}

func (s *InternalWorktreeService) getWorktreeLeasesBatch(
	ctx context.Context,
	worktreeIDs []string,
) (map[string][]WorktreeLeaseInfo, error) {
	result := make(map[string][]WorktreeLeaseInfo, len(worktreeIDs))
	if len(worktreeIDs) == 0 {
		return result, nil
	}
	now := s.db.NowISO()
	wl := s.db.ReaderQuery.WorktreeLease
	rows, err := wl.WithContext(ctx).
		Where(wl.WorktreeID.In(worktreeIDs...)).
		Order(wl.AcquiredAt.Asc(), wl.HolderKey.Asc()).
		Find()
	if err != nil {
		return nil, fmt.Errorf("batch load worktree leases: %w", err)
	}
	for _, r := range rows {
		if r.ExpiresAt != nil && *r.ExpiresAt <= now {
			continue
		}
		result[r.WorktreeID] = append(result[r.WorktreeID], WorktreeLeaseInfo{
			Mode:             r.Mode,
			HolderDispatchID: r.HolderDispatchID,
			HolderSessionID:  r.HolderSessionID,
			AcquiredAt:       r.AcquiredAt,
			ExpiresAt:        r.ExpiresAt,
		})
	}
	return result, nil
}

func deriveLeaseHolderKey(dispatchID *string, sessionID string) string {
	if dispatchID != nil && strings.TrimSpace(*dispatchID) != "" {
		return "dispatch:" + strings.TrimSpace(*dispatchID)
	}
	if strings.TrimSpace(sessionID) != "" {
		return "session:" + strings.TrimSpace(sessionID)
	}
	return ""
}

func callerHoldsLease(scope InternalWorktreeScope, leases []WorktreeLeaseInfo) bool {
	for _, l := range leases {
		if scope.DispatchID != nil && *scope.DispatchID != "" && l.HolderDispatchID != nil && *l.HolderDispatchID == *scope.DispatchID {
			return true
		}
		if scope.SessionID != "" && l.HolderSessionID != nil && *l.HolderSessionID == scope.SessionID {
			return true
		}
	}
	return false
}
