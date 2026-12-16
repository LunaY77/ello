package automation

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"gorm.io/gorm"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	"github.com/LunaY77/ello/server/biz/service/bot"
	"github.com/LunaY77/ello/server/biz/service/permission"
	"github.com/LunaY77/ello/server/biz/service/session"
	"github.com/LunaY77/ello/server/pkg/constants"
	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/eventbus"
)

// BrowserServiceConfig configures dependencies for BrowserService.
type BrowserServiceConfig struct {
	DB               *dal.DBPair
	Dispatcher       HostBridgeDispatcher
	Driver           *HeadlessDriver
	HeadlessPool     *HeadlessBrowserPool
	Permissions      PermissionEvaluator
	Inbox            InboxStore
	SessionBus       *session.EventBus
	Realtime         RealtimePublisher
	SecretResolver   SecretResolver
	Redactor         *eventbus.SecretRedactor
	Ledger           *PageLedger
	Snapshots        *SnapshotDeltaTracker
	HandoffDetector  *HandoffDetector
	AllowedFileRoots []string
	Logger           *slog.Logger
}

// BrowserService orchestrates browser profiles, tabs, ownership ledger,
// single/batch actions, incremental snapshots, 18-category human handoff,
// headless fallback, and design page annotations.
type BrowserService struct {
	db               *dal.DBPair
	dispatcher       HostBridgeDispatcher
	driver           *HeadlessDriver
	headlessPool     *HeadlessBrowserPool
	permissions      PermissionEvaluator
	inbox            InboxStore
	sessionBus       *session.EventBus
	realtime         RealtimePublisher
	secretResolver   SecretResolver
	redactor         *eventbus.SecretRedactor
	ledger           *PageLedger
	snapshots        *SnapshotDeltaTracker
	handoffDetector  *HandoffDetector
	allowedFileRoots []string
	logger           *slog.Logger
}

// NewBrowserService constructs a BrowserService with production-safe defaults.
func NewBrowserService(cfg BrowserServiceConfig) (*BrowserService, error) {
	if cfg.DB == nil {
		return nil, errno.InternalError.WithMessage("database pair is required for browser service")
	}
	redactor := cfg.Redactor
	if redactor == nil {
		redactor = eventbus.NewSecretRedactor()
	}
	driver := cfg.Driver
	if driver == nil {
		driver = NewHeadlessDriver("", nil, redactor)
	}
	pool := cfg.HeadlessPool
	if pool == nil {
		pool = NewHeadlessBrowserPool("", driver, HeadlessBrowserPoolConfig{}, nil)
	}
	perms := cfg.Permissions
	if perms == nil {
		perms = permission.NewEngine(nil, cfg.Logger)
	}
	ledger := cfg.Ledger
	if ledger == nil {
		ledger = NewPageLedger("")
	}
	snaps := cfg.Snapshots
	if snaps == nil {
		snaps = NewSnapshotDeltaTracker(0, 0, 0, 0)
	}
	detector := cfg.HandoffDetector
	if detector == nil {
		detector = NewHandoffDetector()
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.Default()
	}
	roots := make([]string, len(cfg.AllowedFileRoots))
	copy(roots, cfg.AllowedFileRoots)

	return &BrowserService{
		db:               cfg.DB,
		dispatcher:       cfg.Dispatcher,
		driver:           driver,
		headlessPool:     pool,
		permissions:      perms,
		inbox:            cfg.Inbox,
		sessionBus:       cfg.SessionBus,
		realtime:         cfg.Realtime,
		secretResolver:   cfg.SecretResolver,
		redactor:         redactor,
		ledger:           ledger,
		snapshots:        snaps,
		handoffDetector:  detector,
		allowedFileRoots: roots,
		logger:           logger,
	}, nil
}

// Ledger returns the underlying PageLedger.
func (s *BrowserService) Ledger() *PageLedger { return s.ledger }

// HandoffDetector returns the configured 18-category HandoffDetector.
func (s *BrowserService) HandoffDetector() *HandoffDetector { return s.handoffDetector }

// Redactor returns the SecretRedactor used across browser outputs.
func (s *BrowserService) Redactor() *eventbus.SecretRedactor { return s.redactor }

// AllowedFileRoots returns a copy of workspace roots allowed for file:// navigation.
func (s *BrowserService) AllowedFileRoots() []string {
	out := make([]string, len(s.allowedFileRoots))
	copy(out, s.allowedFileRoots)
	return out
}

type browserProfileOutboxPatch struct {
	Name      string              `json:"name"`
	ScopeKind BrowserProfileScope `json:"scope_kind"`
}

// ListProfiles returns browser profiles optionally filtered by scope_kind.
func (s *BrowserService) ListProfiles(ctx context.Context, scopeKind *BrowserProfileScope) ([]BrowserProfileView, error) {
	q := s.db.ReaderQuery.BrowserProfile.WithContext(ctx)
	if scopeKind != nil {
		if err := ValidateProfileScope(*scopeKind); err != nil {
			return nil, err
		}
		q = q.Where(s.db.ReaderQuery.BrowserProfile.ScopeKind.Eq(string(*scopeKind)))
	}
	rows, err := q.Order(s.db.ReaderQuery.BrowserProfile.CreatedAt.Asc()).Find()
	if err != nil {
		return nil, fmt.Errorf("list browser profiles: %w", err)
	}
	out := make([]BrowserProfileView, len(rows))
	for i, row := range rows {
		out[i] = profileRowToView(row)
	}
	return out, nil
}

// GetProfile returns a single browser profile by ID.
func (s *BrowserService) GetProfile(ctx context.Context, profileID string) (BrowserProfileView, error) {
	validID, err := ValidateProfileID(profileID)
	if err != nil {
		return BrowserProfileView{}, err
	}
	row, err := s.db.ReaderQuery.BrowserProfile.WithContext(ctx).
		Where(s.db.ReaderQuery.BrowserProfile.ID.Eq(validID)).First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return BrowserProfileView{}, errno.ResourceNotFound.WithMessage(fmt.Sprintf("Browser profile %q was not found.", validID))
		}
		return BrowserProfileView{}, fmt.Errorf("get browser profile: %w", err)
	}
	return profileRowToView(row), nil
}

// CreateProfile validates inputs, persists a new browser profile row, and
// records an atomic Outbox event.
func (s *BrowserService) CreateProfile(ctx context.Context, in CreateProfileInput) (BrowserProfileView, error) {
	name := strings.TrimSpace(in.Name)
	if name == "" || len(name) > 128 {
		return BrowserProfileView{}, errno.ValidationError.WithMessage("Browser profile name must be between 1 and 128 characters.")
	}
	scopeKind := in.ScopeKind
	if scopeKind == "" {
		scopeKind = ProfileScopeGlobal
	}
	if err := ValidateProfileScope(scopeKind); err != nil {
		return BrowserProfileView{}, err
	}
	pid, err := resolveNewProfileID(in.ProfileID)
	if err != nil {
		return BrowserProfileView{}, err
	}
	pkey, err := resolvePartitionKey(pid, in.PartitionKey)
	if err != nil {
		return BrowserProfileView{}, err
	}

	now := s.db.NowISO()
	row := &model.BrowserProfile{
		ID:           pid,
		Name:         name,
		ScopeKind:    string(scopeKind),
		OwnerID:      cloneStrPtr(in.OwnerID),
		PartitionKey: pkey,
		CreatedAt:    now,
	}

	err = s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		if cErr := tx.BrowserProfile.WithContext(ctx).Create(row); cErr != nil {
			if errors.Is(cErr, gorm.ErrDuplicatedKey) {
				return nil, errno.Conflict.WithMessage(fmt.Sprintf("Browser profile %q or partition_key %q already exists.", pid, pkey))
			}
			return nil, cErr
		}
		return []dal.OutboxEvent{{
			Entity:   "browser",
			Action:   dal.ChangeActionCreated,
			EntityID: pid,
			Patch:    browserProfileOutboxPatch{Name: name, ScopeKind: scopeKind},
		}}, nil
	})
	if err != nil {
		return BrowserProfileView{}, err
	}
	return profileRowToView(row), nil
}

// DeleteProfile deletes a browser profile and releases its headless pool lease.
func (s *BrowserService) DeleteProfile(ctx context.Context, profileID string) error {
	validID, err := ValidateProfileID(profileID)
	if err != nil {
		return err
	}
	err = s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		res, dErr := tx.BrowserProfile.WithContext(ctx).Where(tx.BrowserProfile.ID.Eq(validID)).Delete()
		if dErr != nil {
			return nil, dErr
		}
		if res.RowsAffected == 0 {
			return nil, errno.ResourceNotFound.WithMessage(fmt.Sprintf("Browser profile %q was not found.", validID))
		}
		return []dal.OutboxEvent{{
			Entity:   "browser",
			Action:   dal.ChangeActionDeleted,
			EntityID: validID,
		}}, nil
	})
	if err != nil {
		return err
	}
	if s.headlessPool != nil {
		_ = s.headlessPool.ReleaseProfile(validID)
	}
	return nil
}

// TakeoverHandoff atomically switches tab control_owner to human, enables
// handoff_active, increments control_epoch, and broadcasts browser.tab_updated.
func (s *BrowserService) TakeoverHandoff(ctx context.Context, browserTabID string, reason, note *string) (BrowserTabView, error) {
	validID, err := ValidateBrowserTabID(browserTabID)
	if err != nil {
		return BrowserTabView{}, err
	}
	mu := s.ledger.TabMutex(validID)
	mu.Lock()
	if _, err := s.GetTab(ctx, validID); err != nil {
		mu.Unlock()
		return BrowserTabView{}, err
	}
	if _, _, err := s.ledger.SetHumanTakeover(validID); err != nil {
		mu.Unlock()
		return BrowserTabView{}, err
	}
	refreshed, err := s.GetTab(ctx, validID)
	mu.Unlock()
	if err != nil {
		return BrowserTabView{}, err
	}

	s.broadcastTabUpdated(ctx, dal.ChangeActionUpdated, refreshed, "human_takeover")
	s.logger.InfoContext(
		ctx,
		"human takeover acquired browser tab control",
		"event_name", "browser_handoff_takeover",
		"browser_tab_id", validID,
		"control_owner", string(refreshed.ControlOwner),
		"control_epoch", refreshed.ControlEpoch,
		"reason", derefStr(reason),
		"has_note", note != nil && strings.TrimSpace(*note) != "",
	)
	return refreshed, nil
}

// ResumeHandoff resolves any pending browser_handoff Inbox item linked to the
// tab, restores agent ownership, increments control_epoch, and broadcasts
// browser.tab_updated.
func (s *BrowserService) ResumeHandoff(
	ctx context.Context,
	browserTabID string,
	action string,
	note *string,
	expectedArgsHash *string,
	decidedVia string,
) (BrowserTabView, *string, error) {
	validID, err := ValidateBrowserTabID(browserTabID)
	if err != nil {
		return BrowserTabView{}, nil, err
	}
	normAction, err := normalizeHandoffResumeAction(action)
	if err != nil {
		return BrowserTabView{}, nil, err
	}
	if strings.TrimSpace(decidedVia) == "" {
		decidedVia = "app"
	}

	mu := s.ledger.TabMutex(validID)
	mu.Lock()
	tab, err := s.GetTab(ctx, validID)
	if err != nil {
		mu.Unlock()
		return BrowserTabView{}, nil, err
	}
	resolvedID, hasResolved, err := s.resolvePendingHandoffInbox(ctx, tab.HandoffInboxItemID, normAction, note, expectedArgsHash, decidedVia)
	if err != nil {
		mu.Unlock()
		return BrowserTabView{}, nil, err
	}
	if _, _, err := s.ledger.SetHandoffState(validID, false, nil); err != nil {
		mu.Unlock()
		return BrowserTabView{}, nil, err
	}
	refreshed, err := s.GetTab(ctx, validID)
	mu.Unlock()
	if err != nil {
		return BrowserTabView{}, nil, err
	}

	s.broadcastTabUpdated(ctx, dal.ChangeActionUpdated, refreshed, "resumed")
	if !hasResolved {
		return refreshed, nil, nil
	}
	return refreshed, &resolvedID, nil
}

func (s *BrowserService) resolvePendingHandoffInbox(
	ctx context.Context,
	inboxItemID *string,
	action string,
	note *string,
	expectedArgsHash *string,
	decidedVia string,
) (string, bool, error) {
	if inboxItemID == nil || strings.TrimSpace(*inboxItemID) == "" {
		return "", false, nil
	}
	id := strings.TrimSpace(*inboxItemID)
	if s.inbox == nil {
		return id, true, nil
	}
	existing, err := s.inbox.GetItem(ctx, id)
	if err != nil {
		if errors.Is(err, errno.ResourceNotFound) {
			return id, true, nil
		}
		return "", false, err
	}
	if existing.State != bot.InboxStatePending {
		return id, true, nil
	}
	res, err := s.inbox.Resolve(ctx, id, bot.ResolveInboxInput{
		Decision:         action,
		ExpectedArgsHash: expectedArgsHash,
		DecidedVia:       decidedVia,
		Note:             note,
	})
	if err != nil {
		return "", false, err
	}
	return res.Item.ID, true, nil
}

// HandleHostEvent processes inbound browser.event JSON-RPC notifications from a
// connected desktop host and updates tab metadata or handoff state safely.
func (s *BrowserService) HandleHostEvent(ctx context.Context, eventName string, payload json.RawMessage) error {
	if err := RejectBrowserPageIDJSON(payload); err != nil {
		return err
	}
	var ev struct {
		BrowserTabID string  `json:"browser_tab_id"`
		URL          *string `json:"url"`
		Title        *string `json:"title"`
		Reason       *string `json:"reason"`
	}
	if len(payload) > 0 {
		if err := json.Unmarshal(payload, &ev); err != nil {
			return errno.ValidationError.WithMessage(fmt.Sprintf("Invalid browser.event payload: %v", err))
		}
	}
	if strings.TrimSpace(ev.BrowserTabID) == "" {
		return nil
	}
	switch strings.ToLower(strings.TrimSpace(eventName)) {
	case "tab.updated", "tab.navigated":
		_, err := s.UpdateTab(ctx, ev.BrowserTabID, UpdateTabInput{URL: ev.URL, Title: ev.Title})
		return err
	case "handoff.takeover":
		_, err := s.TakeoverHandoff(ctx, ev.BrowserTabID, ev.Reason, nil)
		return err
	default:
		return nil
	}
}

func resolveNewProfileID(override *string) (string, error) {
	if override != nil {
		return ValidateProfileID(*override)
	}
	genID, err := constants.NewPrefixedID(constants.PrefixBrowserProfile)
	if err != nil {
		return "", fmt.Errorf("generate browser profile id: %w", err)
	}
	return genID, nil
}

func resolvePartitionKey(profileID string, override *string) (string, error) {
	if override == nil {
		return "persist:" + profileID, nil
	}
	trimmed := strings.TrimSpace(*override)
	if trimmed == "" {
		return "", errno.ValidationError.WithMessage("partition_key must not be empty.")
	}
	return trimmed, nil
}

func normalizeHandoffResumeAction(action string) (string, error) {
	if action == "" || action == "completed" {
		return "completed", nil
	}
	if action == "cancel" {
		return "cancel", nil
	}
	return "", errno.ValidationError.WithMessage(fmt.Sprintf("Invalid handoff resume action %q.", action))
}

func profileRowToView(row *model.BrowserProfile) BrowserProfileView {
	return BrowserProfileView{
		ID:           row.ID,
		Name:         row.Name,
		ScopeKind:    BrowserProfileScope(row.ScopeKind),
		OwnerID:      cloneStrPtr(row.OwnerID),
		PartitionKey: row.PartitionKey,
		CreatedAt:    row.CreatedAt,
	}
}
