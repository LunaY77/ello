package browser

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"gorm.io/gen/field"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	"github.com/LunaY77/ello/server/biz/service/automation/ports"
	botinbox "github.com/LunaY77/ello/server/biz/service/bot/inbox"
	"github.com/LunaY77/ello/server/biz/service/permission"
	"github.com/LunaY77/ello/server/biz/service/session/sse"
	"github.com/LunaY77/ello/server/pkg/constants"
	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/eventbus"
)

// ServiceConfig configures dependencies for Service.
type ServiceConfig struct {
	DB                   *dal.DBPair
	Dispatcher           ports.HostBridgeDispatcher
	Driver               *HeadlessDriver
	HeadlessPool         *HeadlessBrowserPool
	Permissions          ports.PermissionEvaluator
	Inbox                ports.InboxStore
	SessionBus           *sse.EventBus
	Realtime             RealtimePublisher
	SecretResolver       ports.SecretResolver
	Redactor             *eventbus.SecretRedactor
	Ledger               *PageLedger
	Snapshots            *SnapshotDeltaTracker
	HandoffDetector      *HandoffDetector
	AllowedFileRoots     []string
	AllowedRootsProvider func(ctx context.Context) []string
	Logger               *slog.Logger
}

// Service orchestrates browser profiles, tabs, ownership ledger,
// single/batch actions, incremental snapshots, 18-category human handoff,
// headless fallback, and design page annotations.
type Service struct {
	db                   *dal.DBPair
	dispatcher           ports.HostBridgeDispatcher
	driver               *HeadlessDriver
	headlessPool         *HeadlessBrowserPool
	permissions          ports.PermissionEvaluator
	inbox                ports.InboxStore
	sessionBus           *sse.EventBus
	realtime             RealtimePublisher
	secretResolver       ports.SecretResolver
	redactor             *eventbus.SecretRedactor
	ledger               *PageLedger
	snapshots            *SnapshotDeltaTracker
	handoffDetector      *HandoffDetector
	allowedFileRoots     []string
	allowedRootsProvider func(ctx context.Context) []string
	logger               *slog.Logger
}

// NewBrowserService constructs a Service with production-safe defaults.
func NewBrowserService(cfg ServiceConfig) (*Service, error) {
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
		// Empty elloHome fails closed on headless execution instead of
		// writing ./browser/profiles into the process working directory.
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

	return &Service{
		db:                   cfg.DB,
		dispatcher:           cfg.Dispatcher,
		driver:               driver,
		headlessPool:         pool,
		permissions:          perms,
		inbox:                cfg.Inbox,
		sessionBus:           cfg.SessionBus,
		realtime:             cfg.Realtime,
		secretResolver:       cfg.SecretResolver,
		redactor:             redactor,
		ledger:               ledger,
		snapshots:            snaps,
		handoffDetector:      detector,
		allowedFileRoots:     roots,
		allowedRootsProvider: cfg.AllowedRootsProvider,
		logger:               logger,
	}, nil
}

// Ledger returns the underlying PageLedger.
func (s *Service) Ledger() *PageLedger { return s.ledger }

// HandoffDetector returns the configured 18-category HandoffDetector.
func (s *Service) HandoffDetector() *HandoffDetector { return s.handoffDetector }

// Redactor returns the SecretRedactor used across browser outputs.
func (s *Service) Redactor() *eventbus.SecretRedactor { return s.redactor }

// AllowedFileRoots returns a copy of workspace roots allowed for file:// navigation.
func (s *Service) AllowedFileRoots() []string {
	return s.effectiveAllowedRoots(context.Background())
}

func (s *Service) effectiveAllowedRoots(ctx context.Context) []string {
	seen := make(map[string]struct{}, len(s.allowedFileRoots)+4)
	out := make([]string, 0, len(s.allowedFileRoots)+4)
	for _, r := range s.allowedFileRoots {
		if trimmed := strings.TrimSpace(r); trimmed != "" {
			if _, ok := seen[trimmed]; !ok {
				seen[trimmed] = struct{}{}
				out = append(out, trimmed)
			}
		}
	}
	if s.allowedRootsProvider != nil {
		for _, r := range s.allowedRootsProvider(ctx) {
			if trimmed := strings.TrimSpace(r); trimmed != "" {
				if _, ok := seen[trimmed]; !ok {
					seen[trimmed] = struct{}{}
					out = append(out, trimmed)
				}
			}
		}
	}
	return out
}

// DefaultProfileID is the built-in global browser profile seeded at startup.
const DefaultProfileID = "default"

// EnsureDefaultProfile idempotently seeds the built-in global "default" browser
// profile during daemon startup without emitting a synthetic runtime change_event.
func (s *Service) EnsureDefaultProfile(ctx context.Context) error {
	if s == nil || s.db == nil {
		return nil
	}
	p := s.db.ReaderQuery.BrowserProfile
	if existing, err := p.WithContext(ctx).Where(p.ID.Eq(DefaultProfileID)).First(); err == nil && existing != nil {
		return nil
	}
	defaultPartition := "persist:ello-profile-default"
	pkey, err := resolvePartitionKey(DefaultProfileID, &defaultPartition)
	if err != nil {
		return err
	}
	row := &model.BrowserProfile{
		ID:           DefaultProfileID,
		Name:         "Default",
		ScopeKind:    string(ProfileScopeGlobal),
		PartitionKey: pkey,
		CreatedAt:    s.db.NowISO(),
	}
	return s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		err := tx.UnderlyingDB().WithContext(ctx).
			Clauses(clause.OnConflict{DoNothing: true}).
			Create(row).Error
		return nil, err
	})
}

// --- Profiles ---

type browserProfileOutboxPatch struct {
	Name      string       `json:"name"`
	ScopeKind ProfileScope `json:"scope_kind"`
}

// ListProfiles returns browser profiles optionally filtered by scope_kind.
func (s *Service) ListProfiles(ctx context.Context, scopeKind *ProfileScope) ([]ProfileView, error) {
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
	out := make([]ProfileView, len(rows))
	for i, row := range rows {
		out[i] = profileRowToView(row)
	}
	return out, nil
}

// GetProfile returns a single browser profile by ID.
func (s *Service) GetProfile(ctx context.Context, profileID string) (ProfileView, error) {
	validID, err := ValidateProfileID(profileID)
	if err != nil {
		return ProfileView{}, err
	}
	row, err := s.db.ReaderQuery.BrowserProfile.WithContext(ctx).
		Where(s.db.ReaderQuery.BrowserProfile.ID.Eq(validID)).First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ProfileView{}, errno.ResourceNotFound.WithMessage(fmt.Sprintf("Browser profile %q was not found.", validID))
		}
		return ProfileView{}, fmt.Errorf("get browser profile: %w", err)
	}
	return profileRowToView(row), nil
}

// CreateProfile validates inputs, persists a new browser profile row, and
// records an atomic Outbox event.
func (s *Service) CreateProfile(ctx context.Context, in CreateProfileInput) (ProfileView, error) {
	name := strings.TrimSpace(in.Name)
	if name == "" || len(name) > 128 {
		return ProfileView{}, errno.ValidationError.WithMessage("Browser profile name must be between 1 and 128 characters.")
	}
	scopeKind := in.ScopeKind
	if scopeKind == "" {
		scopeKind = ProfileScopeGlobal
	}
	if err := ValidateProfileScope(scopeKind); err != nil {
		return ProfileView{}, err
	}
	pid, err := resolveNewProfileID(in.ProfileID)
	if err != nil {
		return ProfileView{}, err
	}
	pkey, err := resolvePartitionKey(pid, in.PartitionKey)
	if err != nil {
		return ProfileView{}, err
	}

	now := s.db.NowISO()
	row := &model.BrowserProfile{
		ID:           pid,
		Name:         name,
		ScopeKind:    string(scopeKind),
		OwnerID:      ports.CloneStrPtr(in.OwnerID),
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
		return ProfileView{}, err
	}
	return profileRowToView(row), nil
}

// DeleteProfile deletes a browser profile and releases its headless pool lease.
func (s *Service) DeleteProfile(ctx context.Context, profileID string) error {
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
		if rErr := s.headlessPool.ReleaseProfile(validID); rErr != nil {
			s.logger.WarnContext(ctx, "release headless profile lease failed", "profile_id", validID, "err", rErr)
		}
	}
	return nil
}

// --- Tabs ---

type browserTabOutboxScope struct {
	SessionID *string `json:"session_id,omitempty"`
	ProjectID *string `json:"project_id,omitempty"`
}

type browserTabOutboxPatch struct {
	BrowserTabID string `json:"browser_tab_id"`
	URL          string `json:"url"`
	Title        string `json:"title,omitempty"`
}

// ListTabs lists browser tabs optionally filtered by session_id and project_id,
// combining persisted metadata with live PageLedger ownership and handoff state.
func (s *Service) ListTabs(ctx context.Context, sessionID, projectID *string) ([]TabView, error) {
	q := s.db.ReaderQuery.BrowserTab.WithContext(ctx)
	if sessionID != nil && strings.TrimSpace(*sessionID) != "" {
		q = q.Where(s.db.ReaderQuery.BrowserTab.SessionID.Eq(strings.TrimSpace(*sessionID)))
	}
	if projectID != nil && strings.TrimSpace(*projectID) != "" {
		q = q.Where(s.db.ReaderQuery.BrowserTab.ProjectID.Eq(strings.TrimSpace(*projectID)))
	}
	rows, err := q.Order(s.db.ReaderQuery.BrowserTab.LastActiveAt.Desc()).Find()
	if err != nil {
		return nil, fmt.Errorf("list browser tabs: %w", err)
	}
	out := make([]TabView, len(rows))
	for i, row := range rows {
		entry, hasEntry := s.ledger.Get(row.ID)
		var entryPtr *PageLedgerEntry
		if hasEntry {
			entryPtr = &entry
		}
		out[i] = tabRowToView(row, entryPtr)
	}
	return out, nil
}

// GetTab retrieves a single browser tab by browser_tab_id and hydrates its
// ledger entry if missing.
func (s *Service) GetTab(ctx context.Context, browserTabID string) (TabView, error) {
	validID, err := ValidateBrowserTabID(browserTabID)
	if err != nil {
		return TabView{}, err
	}
	row, err := s.db.ReaderQuery.BrowserTab.WithContext(ctx).
		Where(s.db.ReaderQuery.BrowserTab.ID.Eq(validID)).First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return TabView{}, errno.ResourceNotFound.WithMessage(fmt.Sprintf("Browser tab %q was not found.", validID))
		}
		return TabView{}, fmt.Errorf("get browser tab: %w", err)
	}
	entry, err := s.ensureLedgerEntry(row, "user")
	if err != nil {
		return TabView{}, err
	}
	return tabRowToView(row, &entry), nil
}

// CreateTab validates profile/URL/owner, resolves desktop vs headless routing,
// persists the browser_tabs row, updates PageLedger, and emits browser.tab_updated.
func (s *Service) CreateTab(ctx context.Context, in CreateTabInput) (TabView, error) {
	profileID, validOwner, safeURL, tabID, err := s.prepareCreateTabInputs(ctx, in)
	if err != nil {
		return TabView{}, err
	}
	route := ports.ResolveBrowserRoute(s.dispatcher, ports.DerefStr(in.ComputerTarget), in.IsBackgroundWorkflow, ports.DerefStr(in.PreferredHostID))
	hostKind := HostKind(route.Target)
	now := s.db.NowISO()
	row := &model.BrowserTab{
		ID:           tabID,
		SessionID:    ports.CloneStrPtr(in.SessionID),
		ProjectID:    ports.CloneStrPtr(in.ProjectID),
		ProfileID:    profileID,
		URL:          safeURL,
		Title:        in.Title,
		HostKind:     string(hostKind),
		IsPinned:     boolToInt64(in.IsPinned),
		LastActiveAt: now,
		CreatedAt:    now,
	}

	err = s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		if _, pErr := tx.BrowserProfile.WithContext(ctx).Where(tx.BrowserProfile.ID.Eq(row.ProfileID)).First(); pErr != nil {
			if errors.Is(pErr, gorm.ErrRecordNotFound) {
				return nil, errno.ResourceNotFound.WithMessage(fmt.Sprintf("Browser profile %q was not found.", row.ProfileID))
			}
			return nil, pErr
		}
		if cErr := tx.BrowserTab.WithContext(ctx).Create(row); cErr != nil {
			if errors.Is(cErr, gorm.ErrDuplicatedKey) {
				return nil, errno.Conflict.WithMessage(fmt.Sprintf("Browser tab %q already exists.", row.ID))
			}
			return nil, cErr
		}
		return []dal.OutboxEvent{{
			Entity:   "browser",
			Action:   dal.ChangeActionCreated,
			EntityID: row.ID,
			Scope:    browserTabOutboxScope{SessionID: row.SessionID, ProjectID: row.ProjectID},
			Patch:    browserTabOutboxPatch{BrowserTabID: row.ID, URL: row.URL, Title: row.Title},
		}}, nil
	})
	if err != nil {
		return TabView{}, err
	}

	entry, err := s.ledger.RecordOpen(PageLedgerEntry{
		BrowserTabID: tabID,
		ProfileID:    profileID,
		SessionID:    ports.CloneStrPtr(row.SessionID),
		ProjectID:    ports.CloneStrPtr(row.ProjectID),
		OpenedBy:     validOwner,
		URL:          safeURL,
		Title:        row.Title,
		HostKind:     hostKind,
		IsPinned:     in.IsPinned,
		ControlOwner: ControlOwnerAgent,
		ControlEpoch: 0,
		LastActiveAt: now,
		CreatedAt:    now,
	})
	if err != nil {
		return TabView{}, err
	}
	return tabRowToView(row, &entry), nil
}

func (s *Service) prepareCreateTabInputs(ctx context.Context, in CreateTabInput) (profileID, validOwner, safeURL, tabID string, err error) {
	profileID, err = ValidateProfileID(in.ProfileID)
	if err != nil {
		return "", "", "", "", err
	}
	owner := in.OpenedBy
	if strings.TrimSpace(owner) == "" {
		owner = "user"
	}
	validOwner, err = ValidateOpenedBy(owner)
	if err != nil {
		return "", "", "", "", err
	}
	rawURL := strings.TrimSpace(in.URL)
	if rawURL == "" {
		rawURL = "about:blank"
	}
	if err = ValidateNavigationURL(rawURL, s.effectiveAllowedRoots(ctx), true); err != nil {
		return "", "", "", "", err
	}
	safeURL = RedactURL(s.redactor, rawURL)
	if in.BrowserTabID != nil && strings.TrimSpace(*in.BrowserTabID) != "" {
		tabID, err = ValidateBrowserTabID(*in.BrowserTabID)
	} else {
		tabID, err = constants.NewPrefixedID(constants.PrefixBrowserTab)
	}
	return profileID, validOwner, safeURL, tabID, err
}

// UpdateTab applies partial metadata updates via GORM Gen UpdateSimple (using
// col.Null() for explicit SQL NULL clearing of nullable columns) and records a
// browser Outbox event emitted through DBPair.SetOnCommittedChange.
func (s *Service) UpdateTab(ctx context.Context, browserTabID string, in UpdateTabInput) (TabView, error) {
	validID, err := ValidateBrowserTabID(browserTabID)
	if err != nil {
		return TabView{}, err
	}
	var safeURL *string
	if in.URL != nil {
		if err := ValidateNavigationURL(*in.URL, s.effectiveAllowedRoots(ctx), true); err != nil {
			return TabView{}, err
		}
		redacted := RedactURL(s.redactor, *in.URL)
		safeURL = &redacted
	}
	if in.HostKind != nil {
		if err := ValidateHostKind(*in.HostKind); err != nil {
			return TabView{}, err
		}
	}

	now := s.db.NowISO()
	var updatedRow *model.BrowserTab
	err = s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		existing, gErr := tx.BrowserTab.WithContext(ctx).Where(tx.BrowserTab.ID.Eq(validID)).First()
		if gErr != nil {
			if errors.Is(gErr, gorm.ErrRecordNotFound) {
				return nil, errno.ResourceNotFound.WithMessage(fmt.Sprintf("Browser tab %q was not found.", validID))
			}
			return nil, gErr
		}
		assigns := buildTabUpdateAssigns(tx, in, safeURL, now)
		if _, uErr := tx.BrowserTab.WithContext(ctx).Where(tx.BrowserTab.ID.Eq(existing.ID)).UpdateSimple(assigns...); uErr != nil {
			return nil, uErr
		}
		reloaded, rErr := tx.BrowserTab.WithContext(ctx).Where(tx.BrowserTab.ID.Eq(validID)).First()
		if rErr != nil {
			return nil, rErr
		}
		updatedRow = reloaded
		return []dal.OutboxEvent{{
			Entity:   "browser",
			Action:   dal.ChangeActionUpdated,
			EntityID: validID,
			Scope:    browserTabOutboxScope{SessionID: reloaded.SessionID, ProjectID: reloaded.ProjectID},
			Patch:    browserTabOutboxPatch{BrowserTabID: validID, URL: reloaded.URL, Title: reloaded.Title},
		}}, nil
	})
	if err != nil {
		return TabView{}, err
	}

	if _, err := s.ensureLedgerEntry(updatedRow, "user"); err != nil {
		return TabView{}, err
	}
	hk := HostKind(updatedRow.HostKind)
	pinned := updatedRow.IsPinned != 0
	entry, _, err := s.ledger.UpdateMetadata(
		validID, &updatedRow.URL, &updatedRow.Title, &hk, &pinned,
		updatedRow.SessionID, in.ClearSessionID,
		updatedRow.ProjectID, in.ClearProjectID,
		updatedRow.LastActiveAt,
	)
	if err != nil {
		return TabView{}, err
	}
	return tabRowToView(updatedRow, &entry), nil
}

func buildTabUpdateAssigns(tx *query.Query, in UpdateTabInput, safeURL *string, now string) []field.AssignExpr {
	assigns := make([]field.AssignExpr, 0, 7)
	assigns = append(assigns, tx.BrowserTab.LastActiveAt.Value(now))
	if safeURL != nil {
		assigns = append(assigns, tx.BrowserTab.URL.Value(*safeURL))
	}
	if in.Title != nil {
		assigns = append(assigns, tx.BrowserTab.Title.Value(*in.Title))
	}
	if in.HostKind != nil {
		assigns = append(assigns, tx.BrowserTab.HostKind.Value(string(*in.HostKind)))
	}
	if in.IsPinned != nil {
		assigns = append(assigns, tx.BrowserTab.IsPinned.Value(boolToInt64(*in.IsPinned)))
	}
	if in.ClearSessionID {
		assigns = append(assigns, tx.BrowserTab.SessionID.Null())
	} else if in.SessionID != nil {
		assigns = append(assigns, tx.BrowserTab.SessionID.Value(*in.SessionID))
	}
	if in.ClearProjectID {
		assigns = append(assigns, tx.BrowserTab.ProjectID.Null())
	} else if in.ProjectID != nil {
		assigns = append(assigns, tx.BrowserTab.ProjectID.Value(*in.ProjectID))
	}
	return assigns
}

// CloseTab enforces PageLedger ownership isolation, deletes the browser_tabs
// row with an Outbox event emitted via DBPair.SetOnCommittedChange, and clears
// snapshot baselines.
func (s *Service) CloseTab(ctx context.Context, browserTabID, actor string, force bool) error {
	validID, err := ValidateBrowserTabID(browserTabID)
	if err != nil {
		return err
	}
	if strings.TrimSpace(actor) == "" {
		actor = "user"
	}
	row, err := s.db.ReaderQuery.BrowserTab.WithContext(ctx).
		Where(s.db.ReaderQuery.BrowserTab.ID.Eq(validID)).First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return errno.ResourceNotFound.WithMessage(fmt.Sprintf("Browser tab %q was not found.", validID))
		}
		return fmt.Errorf("lookup browser tab: %w", err)
	}
	if _, err := s.ensureLedgerEntry(row, "user"); err != nil {
		return err
	}
	if _, err := s.ledger.AssertCanClose(validID, actor, force); err != nil {
		return err
	}

	err = s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		res, dErr := tx.BrowserTab.WithContext(ctx).Where(tx.BrowserTab.ID.Eq(validID)).Delete()
		if dErr != nil {
			return nil, dErr
		}
		if res.RowsAffected == 0 {
			return nil, errno.ResourceNotFound.WithMessage(fmt.Sprintf("Browser tab %q was not found.", validID))
		}
		return []dal.OutboxEvent{{
			Entity:   "browser",
			Action:   dal.ChangeActionDeleted,
			EntityID: validID,
			Scope:    browserTabOutboxScope{SessionID: row.SessionID, ProjectID: row.ProjectID},
		}}, nil
	})
	if err != nil {
		return err
	}
	if _, err := s.ledger.RecordClose(validID, actor, force); err != nil {
		return err
	}
	s.snapshots.Clear(validID)
	return nil
}

// --- Handoff Lifecycle & Host Events ---

// TakeoverHandoff atomically switches tab control_owner to human, enables
// handoff_active, increments control_epoch, and broadcasts browser.tab_updated.
func (s *Service) TakeoverHandoff(ctx context.Context, browserTabID string, reason, note *string) (TabView, error) {
	validID, err := ValidateBrowserTabID(browserTabID)
	if err != nil {
		return TabView{}, err
	}
	mu := s.ledger.TabMutex(validID)
	mu.Lock()
	if _, err := s.GetTab(ctx, validID); err != nil {
		mu.Unlock()
		return TabView{}, err
	}
	if _, _, err := s.ledger.SetHumanTakeover(validID); err != nil {
		mu.Unlock()
		return TabView{}, err
	}
	refreshed, err := s.GetTab(ctx, validID)
	mu.Unlock()
	if err != nil {
		return TabView{}, err
	}

	s.broadcastTabUpdated(ctx, dal.ChangeActionUpdated, refreshed, "human_takeover")
	s.logger.InfoContext(
		ctx,
		"human takeover acquired browser tab control",
		"event_name", "browser_handoff_takeover",
		"browser_tab_id", validID,
		"control_owner", string(refreshed.ControlOwner),
		"control_epoch", refreshed.ControlEpoch,
		"reason", ports.DerefStr(reason),
		"has_note", note != nil && strings.TrimSpace(*note) != "",
	)
	return refreshed, nil
}

// ResumeHandoff resolves any pending browser_handoff Inbox item linked to the
// tab, restores agent ownership, increments control_epoch, and broadcasts
// browser.tab_updated.
func (s *Service) ResumeHandoff(
	ctx context.Context,
	browserTabID string,
	action string,
	note *string,
	expectedArgsHash *string,
	decidedVia string,
) (TabView, *string, error) {
	validID, err := ValidateBrowserTabID(browserTabID)
	if err != nil {
		return TabView{}, nil, err
	}
	normAction, err := normalizeHandoffResumeAction(action)
	if err != nil {
		return TabView{}, nil, err
	}
	if strings.TrimSpace(decidedVia) == "" {
		decidedVia = "app"
	}

	mu := s.ledger.TabMutex(validID)
	mu.Lock()
	tab, err := s.GetTab(ctx, validID)
	if err != nil {
		mu.Unlock()
		return TabView{}, nil, err
	}
	resolvedID, hasResolved, err := s.resolvePendingHandoffInbox(ctx, tab.HandoffInboxItemID, normAction, note, expectedArgsHash, decidedVia)
	if err != nil {
		mu.Unlock()
		return TabView{}, nil, err
	}
	if _, _, err := s.ledger.SetHandoffState(validID, false, nil); err != nil {
		mu.Unlock()
		return TabView{}, nil, err
	}
	refreshed, err := s.GetTab(ctx, validID)
	mu.Unlock()
	if err != nil {
		return TabView{}, nil, err
	}

	s.broadcastTabUpdated(ctx, dal.ChangeActionUpdated, refreshed, "resumed")
	if !hasResolved {
		return refreshed, nil, nil
	}
	return refreshed, &resolvedID, nil
}

func (s *Service) resolvePendingHandoffInbox(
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
		s.logger.WarnContext(ctx, "handoff resume skipped inbox resolution because inbox store is unconfigured", "inbox_item_id", id)
		return "", false, nil
	}
	existing, err := s.inbox.GetItem(ctx, id)
	if err != nil {
		if errors.Is(err, errno.ResourceNotFound) {
			return "", false, nil
		}
		return "", false, err
	}
	if existing.State != botinbox.StatePending {
		return id, true, nil
	}
	res, err := s.inbox.Resolve(ctx, id, botinbox.ResolveInput{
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
func (s *Service) HandleHostEvent(ctx context.Context, eventName string, payload json.RawMessage) error {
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

// --- Design Mode Page Annotations ---

type designOutboxScope struct {
	SessionID string `json:"session_id"`
}

type designOutboxPatch struct {
	BrowserTabID *string `json:"browser_tab_id,omitempty"`
	Intent       string  `json:"intent,omitempty"`
	Status       string  `json:"status,omitempty"`
}

// CreateAnnotation validates payload anchor fields and persists a
// page_annotations row with atomic design Outbox emission.
func (s *Service) CreateAnnotation(ctx context.Context, in CreateAnnotationInput) (PageAnnotationView, error) {
	if strings.TrimSpace(in.SessionID) == "" {
		return PageAnnotationView{}, errno.ValidationError.WithMessage("session_id must not be empty.")
	}
	if in.BrowserTabID != nil && strings.TrimSpace(*in.BrowserTabID) != "" {
		validTabID, err := ValidateBrowserTabID(*in.BrowserTabID)
		if err != nil {
			return PageAnnotationView{}, err
		}
		in.BrowserTabID = &validTabID
	}
	if err := validateAnnotationPayload(in.Payload); err != nil {
		return PageAnnotationView{}, err
	}
	intent := ports.FirstNonEmpty(strings.TrimSpace(in.Intent), "change")
	priority := ports.FirstNonEmpty(strings.TrimSpace(in.Priority), "normal")

	aid, err := constants.NewPrefixedID(constants.PrefixPageAnnotation)
	if err != nil {
		return PageAnnotationView{}, fmt.Errorf("generate page annotation id: %w", err)
	}
	now := s.db.NowISO()
	rev := int64(1)
	row := &model.PageAnnotation{
		ID:           aid,
		SessionID:    strings.TrimSpace(in.SessionID),
		BrowserTabID: ports.CloneStrPtr(in.BrowserTabID),
		Intent:       intent,
		Priority:     priority,
		PayloadJSON:  string(in.Payload),
		Status:       "draft",
		Revision:     rev,
		CreatedAt:    now,
		UpdatedAt:    now,
	}

	err = s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		if cErr := tx.PageAnnotation.WithContext(ctx).Create(row); cErr != nil {
			return nil, cErr
		}
		return []dal.OutboxEvent{{
			Entity:   "design",
			Action:   dal.ChangeActionCreated,
			EntityID: aid,
			Scope:    designOutboxScope{SessionID: row.SessionID},
			Revision: &rev,
			Patch:    designOutboxPatch{BrowserTabID: row.BrowserTabID, Intent: intent, Status: "draft"},
		}}, nil
	})
	if err != nil {
		return PageAnnotationView{}, err
	}
	return annotationRowToView(row), nil
}

// UpdateAnnotation updates a page annotation with optimistic revision locking,
// GORM Gen UpdateSimple + col.Null() for nullable browser_tab_id, and records a
// design Outbox event.
func (s *Service) UpdateAnnotation(ctx context.Context, annotationID string, in UpdateAnnotationInput) (PageAnnotationView, error) {
	if len(in.Payload) > 0 {
		if err := validateAnnotationPayload(in.Payload); err != nil {
			return PageAnnotationView{}, err
		}
	}
	if in.BrowserTabID != nil && strings.TrimSpace(*in.BrowserTabID) != "" {
		validTabID, err := ValidateBrowserTabID(*in.BrowserTabID)
		if err != nil {
			return PageAnnotationView{}, err
		}
		in.BrowserTabID = &validTabID
	}

	now := s.db.NowISO()
	var updated *model.PageAnnotation
	err := s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		existing, gErr := tx.PageAnnotation.WithContext(ctx).Where(tx.PageAnnotation.ID.Eq(annotationID)).First()
		if gErr != nil {
			if errors.Is(gErr, gorm.ErrRecordNotFound) {
				return nil, errno.ResourceNotFound.WithMessage(fmt.Sprintf("Page annotation %q was not found.", annotationID))
			}
			return nil, gErr
		}
		if existing.Revision != in.ExpectedRevision {
			return nil, errno.RevisionConflict.WithMessage(fmt.Sprintf("Page annotation %q revision mismatch.", annotationID))
		}
		nextRev := existing.Revision + 1
		assigns := buildAnnotationUpdateAssigns(tx, in, nextRev, now)
		res, uErr := tx.PageAnnotation.WithContext(ctx).
			Where(tx.PageAnnotation.ID.Eq(annotationID), tx.PageAnnotation.Revision.Eq(in.ExpectedRevision)).
			UpdateSimple(assigns...)
		if uErr != nil {
			return nil, uErr
		}
		if res.RowsAffected == 0 {
			return nil, errno.RevisionConflict.WithMessage(fmt.Sprintf("Concurrent update on page annotation %q.", annotationID))
		}
		reloaded, rErr := tx.PageAnnotation.WithContext(ctx).Where(tx.PageAnnotation.ID.Eq(annotationID)).First()
		if rErr != nil {
			return nil, rErr
		}
		updated = reloaded
		return []dal.OutboxEvent{{
			Entity:   "design",
			Action:   dal.ChangeActionUpdated,
			EntityID: annotationID,
			Scope:    designOutboxScope{SessionID: reloaded.SessionID},
			Revision: &reloaded.Revision,
			Patch:    designOutboxPatch{BrowserTabID: reloaded.BrowserTabID, Intent: reloaded.Intent, Status: reloaded.Status},
		}}, nil
	})
	if err != nil {
		return PageAnnotationView{}, err
	}
	return annotationRowToView(updated), nil
}

// DeleteAnnotation deletes a page annotation and records a design Outbox event.
func (s *Service) DeleteAnnotation(ctx context.Context, annotationID string) error {
	return s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		existing, gErr := tx.PageAnnotation.WithContext(ctx).Where(tx.PageAnnotation.ID.Eq(annotationID)).First()
		if gErr != nil {
			if errors.Is(gErr, gorm.ErrRecordNotFound) {
				return nil, errno.ResourceNotFound.WithMessage(fmt.Sprintf("Page annotation %q was not found.", annotationID))
			}
			return nil, gErr
		}
		if _, dErr := tx.PageAnnotation.WithContext(ctx).Where(tx.PageAnnotation.ID.Eq(annotationID)).Delete(); dErr != nil {
			return nil, dErr
		}
		return []dal.OutboxEvent{{
			Entity:   "design",
			Action:   dal.ChangeActionDeleted,
			EntityID: annotationID,
			Scope:    designOutboxScope{SessionID: existing.SessionID},
		}}, nil
	})
}

func buildAnnotationUpdateAssigns(tx *query.Query, in UpdateAnnotationInput, nextRev int64, now string) []field.AssignExpr {
	assigns := make([]field.AssignExpr, 0, 7)
	assigns = append(assigns, tx.PageAnnotation.Revision.Value(nextRev), tx.PageAnnotation.UpdatedAt.Value(now))
	if in.Intent != nil {
		assigns = append(assigns, tx.PageAnnotation.Intent.Value(*in.Intent))
	}
	if in.Priority != nil {
		assigns = append(assigns, tx.PageAnnotation.Priority.Value(*in.Priority))
	}
	if len(in.Payload) > 0 {
		assigns = append(assigns, tx.PageAnnotation.PayloadJSON.Value(string(in.Payload)))
	}
	if in.Status != nil {
		assigns = append(assigns, tx.PageAnnotation.Status.Value(*in.Status))
	}
	if in.ClearBrowserTabID {
		assigns = append(assigns, tx.PageAnnotation.BrowserTabID.Null())
	} else if in.BrowserTabID != nil {
		assigns = append(assigns, tx.PageAnnotation.BrowserTabID.Value(*in.BrowserTabID))
	}
	return assigns
}

func validateAnnotationPayload(raw json.RawMessage) error {
	if len(raw) == 0 || !json.Valid(raw) {
		return errno.ValidationError.WithMessage("Page annotation payload must be a valid JSON object.")
	}
	if err := RejectBrowserPageIDJSON(raw); err != nil {
		return err
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil || fields == nil {
		return errno.ValidationError.WithMessage("Page annotation payload must be a valid JSON object.")
	}
	anchor, ok := fields["anchor"]
	if !ok || len(anchor) == 0 || anchor[0] != '{' {
		return errno.ValidationError.WithMessage("Page annotation payload requires an 'anchor' JSON object.")
	}
	return nil
}

// --- Internal Helpers ---

func (s *Service) ensureLedgerEntry(row *model.BrowserTab, defaultOwner string) (PageLedgerEntry, error) {
	if existing, ok := s.ledger.Get(row.ID); ok {
		return existing, nil
	}
	return s.ledger.RecordOpen(PageLedgerEntry{
		BrowserTabID: row.ID,
		ProfileID:    row.ProfileID,
		SessionID:    ports.CloneStrPtr(row.SessionID),
		ProjectID:    ports.CloneStrPtr(row.ProjectID),
		OpenedBy:     defaultOwner,
		URL:          row.URL,
		Title:        row.Title,
		HostKind:     HostKind(row.HostKind),
		IsPinned:     row.IsPinned != 0,
		ControlOwner: ControlOwnerAgent,
		ControlEpoch: 0,
		LastActiveAt: row.LastActiveAt,
		CreatedAt:    row.CreatedAt,
	})
}

func (s *Service) broadcastTabUpdated(ctx context.Context, op string, view TabView, status string) {
	if s.realtime == nil {
		return
	}
	s.realtime.PublishBrowserTabUpdated(ctx, op, TabUpdatedEvent{
		BrowserTabID: view.BrowserTabID,
		SessionID:    ports.CloneStrPtr(view.SessionID),
		ProjectID:    ports.CloneStrPtr(view.ProjectID),
		ProfileID:    view.ProfileID,
		URL:          view.URL,
		Title:        view.Title,
		HostKind:     view.HostKind,
		IsPinned:     view.IsPinned,
		ControlOwner: view.ControlOwner,
		ControlEpoch: view.ControlEpoch,
		Status:       status,
	})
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

func profileRowToView(row *model.BrowserProfile) ProfileView {
	return ProfileView{
		ID:           row.ID,
		Name:         row.Name,
		ScopeKind:    ProfileScope(row.ScopeKind),
		OwnerID:      ports.CloneStrPtr(row.OwnerID),
		PartitionKey: row.PartitionKey,
		CreatedAt:    row.CreatedAt,
	}
}

func tabRowToView(row *model.BrowserTab, entry *PageLedgerEntry) TabView {
	view := TabView{
		BrowserTabID: row.ID,
		SessionID:    ports.CloneStrPtr(row.SessionID),
		ProjectID:    ports.CloneStrPtr(row.ProjectID),
		ProfileID:    row.ProfileID,
		URL:          row.URL,
		Title:        row.Title,
		HostKind:     HostKind(row.HostKind),
		IsPinned:     row.IsPinned != 0,
		OpenedBy:     "user",
		ControlOwner: ControlOwnerAgent,
		ControlEpoch: 0,
		LastActiveAt: row.LastActiveAt,
		CreatedAt:    row.CreatedAt,
	}
	if entry != nil {
		view.OpenedBy = entry.OpenedBy
		view.HandoffActive = entry.HandoffActive
		view.HandoffInboxItemID = ports.CloneStrPtr(entry.HandoffInboxItemID)
		view.ControlOwner = entry.ControlOwner
		view.ControlEpoch = entry.ControlEpoch
	}
	return view
}

func annotationRowToView(row *model.PageAnnotation) PageAnnotationView {
	return PageAnnotationView{
		ID:           row.ID,
		SessionID:    row.SessionID,
		BrowserTabID: ports.CloneStrPtr(row.BrowserTabID),
		Intent:       row.Intent,
		Priority:     row.Priority,
		Payload:      json.RawMessage(row.PayloadJSON),
		Status:       row.Status,
		Revision:     row.Revision,
		CreatedAt:    row.CreatedAt,
		UpdatedAt:    row.UpdatedAt,
	}
}

func boolToInt64(v bool) int64 {
	if v {
		return 1
	}
	return 0
}
