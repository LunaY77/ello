package browser

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"time"

	"gorm.io/gen/field"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	"github.com/LunaY77/ello/server/biz/service/automation/ports"
	botinbox "github.com/LunaY77/ello/server/biz/service/bot/inbox"
	"github.com/LunaY77/ello/server/biz/service/hostbridge/protocol"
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
	Waiters              *botinbox.AskWaiterRegistry
	SessionBus           *sse.EventBus
	Realtime             RealtimePublisher
	SessionWaker         ports.HandoffSessionWaker
	SecretResolver       ports.SecretResolver
	Redactor             *eventbus.SecretRedactor
	Ledger               *PageLedger
	Snapshots            *SnapshotDeltaTracker
	HandoffDetector      *HandoffDetector
	AllowedFileRoots     []string
	AllowedRootsProvider func(ctx context.Context) []string
	Clock                func() time.Time
	Logger               *slog.Logger
}

// Service orchestrates browser profiles, tabs, ownership ledger,
// single/batch actions, incremental snapshots, 18-category human handoff,
// and headless fallback.
type Service struct {
	db                   *dal.DBPair
	dispatcher           ports.HostBridgeDispatcher
	driver               *HeadlessDriver
	headlessPool         *HeadlessBrowserPool
	permissions          ports.PermissionEvaluator
	inbox                ports.InboxStore
	waiters              *botinbox.AskWaiterRegistry
	approvals            *ports.ApprovalCoordinator
	sessionBus           *sse.EventBus
	realtime             RealtimePublisher
	sessionWaker         ports.HandoffSessionWaker
	secretResolver       ports.SecretResolver
	redactor             *eventbus.SecretRedactor
	ledger               *PageLedger
	snapshots            *SnapshotDeltaTracker
	handoffDetector      *HandoffDetector
	allowedFileRoots     []string
	allowedRootsProvider func(ctx context.Context) []string
	logger               *slog.Logger

	// initialNavMu guards pendingInitialNav, which tracks tabs opened with a
	// non-blank URL that have not yet executed an action or navigation on the
	// underlying browser session.
	initialNavMu      sync.Mutex
	pendingInitialNav map[string]string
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
		waiters:              cfg.Waiters,
		approvals:            ports.NewApprovalCoordinator(cfg.Clock),
		sessionBus:           cfg.SessionBus,
		realtime:             cfg.Realtime,
		sessionWaker:         cfg.SessionWaker,
		secretResolver:       cfg.SecretResolver,
		redactor:             redactor,
		ledger:               ledger,
		snapshots:            snaps,
		handoffDetector:      detector,
		allowedFileRoots:     roots,
		allowedRootsProvider: cfg.AllowedRootsProvider,
		logger:               logger,
		pendingInitialNav:    make(map[string]string),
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
	BotID     *string `json:"bot_id,omitempty"`
	SessionID *string `json:"session_id,omitempty"`
	ProjectID *string `json:"project_id,omitempty"`
}

type browserTabCreateRPCParams struct {
	BrowserTabID string `json:"browser_tab_id"`
	ProfileID    string `json:"profile_id"`
	URL          string `json:"url,omitempty"`
}

type browserTabCloseRPCParams struct {
	BrowserTabID string `json:"browser_tab_id"`
}

const desktopTabLifecycleRPCTimeout = 5 * time.Second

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

// ResolveLatestOpenTabForSession returns the browser_tab_id of the most
// recently active open managed tab belonging to sessionID. When sessionID has
// no open managed tabs, it returns errno.InvalidRequest with an actionable
// `ello browser open --url ...` usage_hint.
func (s *Service) ResolveLatestOpenTabForSession(ctx context.Context, sessionID string) (string, error) {
	const openTabHint = "ello browser open --url 'https://...' --json"
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return "", errno.InvalidRequest.WithMessage(
			"browser_tab_id is required when no session_id is present; open a tab first or pass --tab-id.",
		).WithDetails(map[string]string{
			"reason":     "NO_OPEN_BROWSER_TAB",
			"usage_hint": openTabHint,
		})
	}
	bt := s.db.ReaderQuery.BrowserTab
	row, err := bt.WithContext(ctx).
		Where(bt.SessionID.Eq(sid)).
		Order(bt.LastActiveAt.Desc(), bt.CreatedAt.Desc(), bt.ID.Desc()).
		First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return "", errno.InvalidRequest.WithMessage(
				"No open managed browser tab found for the current session; open one first with 'ello browser open --url ...' or pass --tab-id.",
			).WithDetails(map[string]string{
				"reason":     "NO_OPEN_BROWSER_TAB",
				"session_id": sid,
				"usage_hint": openTabHint,
			})
		}
		return "", fmt.Errorf("resolve latest open browser tab for session %q: %w", sid, err)
	}
	return row.ID, nil
}

// CreateTab validates profile/URL/owner, resolves desktop vs headless routing,
// persists the browser_tabs row, updates PageLedger, and emits browser.tab_updated.
func (s *Service) CreateTab(ctx context.Context, in CreateTabInput) (TabView, error) {
	profileID, validOwner, safeURL, tabID, err := s.prepareCreateTabInputs(ctx, in)
	if err != nil {
		return TabView{}, err
	}
	route := ports.ResolveBrowserRoute(s.dispatcher, ports.DerefStr(in.ComputerTarget), in.IsBackgroundAutomation, ports.DerefStr(in.PreferredHostID))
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

	botIDPtr := s.resolveTabBotID(ctx, validOwner, row.SessionID)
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
			Scope:    browserTabOutboxScope{BotID: botIDPtr, SessionID: row.SessionID, ProjectID: row.ProjectID},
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
	if !isBlankPageURL(safeURL) {
		s.markPendingInitialNav(tabID, safeURL)
	}
	if route.Target == protocol.BrowserTargetDesktop && route.HostID != "" && route.CDPWSURL == "" {
		s.notifyDesktopTabCreate(ctx, route.HostID, tabID, profileID, safeURL)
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
	existingOwner := ""
	if le, ok := s.ledger.Get(validID); ok {
		existingOwner = le.OpenedBy
	}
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
		botIDPtr := resolveTabBotIDWithQuery(ctx, tx, existingOwner, reloaded.SessionID)
		return []dal.OutboxEvent{{
			Entity:   "browser",
			Action:   dal.ChangeActionUpdated,
			EntityID: validID,
			Scope:    browserTabOutboxScope{BotID: botIDPtr, SessionID: reloaded.SessionID, ProjectID: reloaded.ProjectID},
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
	closeEntry, err := s.ledger.AssertCanClose(validID, actor, force)
	if err != nil {
		return err
	}
	botIDPtr := s.resolveTabBotID(ctx, closeEntry.OpenedBy, row.SessionID)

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
			Scope:    browserTabOutboxScope{BotID: botIDPtr, SessionID: row.SessionID, ProjectID: row.ProjectID},
		}}, nil
	})
	if err != nil {
		return err
	}
	if _, err := s.ledger.RecordClose(validID, actor, force); err != nil {
		return err
	}
	s.clearPendingInitialNav(validID)
	s.snapshots.Clear(validID)
	if route := ports.ResolveBrowserRoute(s.dispatcher, "", false, ""); route.Target == protocol.BrowserTargetDesktop && route.HostID != "" && route.CDPWSURL == "" {
		s.notifyDesktopTabClose(ctx, route.HostID, validID)
	}
	return nil
}

// --- Handoff Lifecycle & Host Events ---

// TakeoverHandoff atomically switches tab control_owner to human, enables
// handoff_active, increments control_epoch (after validating optional
// expectedControlEpoch), and broadcasts browser.tab_updated.
func (s *Service) TakeoverHandoff(
	ctx context.Context,
	browserTabID string,
	reason, note *string,
	expectedControlEpoch *int64,
) (TabView, error) {
	validID, err := ValidateBrowserTabID(browserTabID)
	if err != nil {
		return TabView{}, err
	}
	if err := validateExpectedControlEpoch(expectedControlEpoch); err != nil {
		return TabView{}, err
	}
	mu := s.ledger.TabMutex(validID)
	mu.Lock()
	tab, err := s.GetTab(ctx, validID)
	if err != nil {
		mu.Unlock()
		return TabView{}, err
	}
	if err := checkControlEpochMatch(validID, tab.ControlEpoch, expectedControlEpoch); err != nil {
		mu.Unlock()
		return TabView{}, err
	}
	takeoverReason := strings.TrimSpace(ports.DerefStr(reason))
	if takeoverReason == "" {
		takeoverReason = "other"
	}
	botID := strings.TrimPrefix(tab.OpenedBy, "bot:")
	if botID == tab.OpenedBy {
		botID = ""
	}
	takeoverDet := &HandoffDetection{
		Category:           HandoffManualTakeover,
		Reason:             takeoverReason,
		ReasonLabel:        ReasonLabelForCategory(HandoffManualTakeover),
		InboxReason:        "other",
		RealtimeReason:     RealtimeReasonOther,
		Origin:             ExtractOrigin(tab.URL),
		Domain:             ExtractDomain(tab.URL),
		TriggerAction:      "takeover",
		MatchedRule:        "manual:takeover",
		MatchedSignal:      "manual:takeover",
		InitiatedByBotID:   botID,
		InitiatedByBotName: s.lookupBotName(ctx, botID),
		Instruction:        fmt.Sprintf("Human control is active on %s; finish your edits and click Resume when ready.", ExtractOrigin(tab.URL)),
	}
	if _, _, err := s.ledger.SetHumanTakeoverWithDetection(validID, takeoverDet); err != nil {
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

// ResumeHandoff validates optional expectedControlEpoch (returning HTTP 409 on
// mismatch), resolves any pending browser_handoff Inbox item linked to the tab,
// restores agent ownership, increments control_epoch, broadcasts
// browser.tab_updated, and automatically wakes the linked session when idle so
// the Bot resumes its browser session.
func (s *Service) ResumeHandoff(
	ctx context.Context,
	browserTabID string,
	action string,
	note *string,
	expectedArgsHash *string,
	decidedVia string,
	expectedControlEpoch *int64,
) (HandoffResumeResponse, error) {
	validID, err := ValidateBrowserTabID(browserTabID)
	if err != nil {
		return HandoffResumeResponse{}, err
	}
	normAction, err := normalizeHandoffResumeAction(action)
	if err != nil {
		return HandoffResumeResponse{}, err
	}
	if err := validateExpectedControlEpoch(expectedControlEpoch); err != nil {
		return HandoffResumeResponse{}, err
	}
	if strings.TrimSpace(decidedVia) == "" {
		decidedVia = "app"
	}

	mu := s.ledger.TabMutex(validID)
	mu.Lock()
	tab, err := s.GetTab(ctx, validID)
	if err != nil {
		mu.Unlock()
		return HandoffResumeResponse{}, err
	}
	if !tab.HandoffActive && tab.ControlOwner == ControlOwnerAgent {
		mu.Unlock()
		return HandoffResumeResponse{}, ErrNoActiveHandoff.
			WithMessage(fmt.Sprintf("Browser tab %q does not have an active human handoff.", validID)).
			WithDetails(map[string]string{
				"browser_tab_id": validID,
				"control_owner":  string(tab.ControlOwner),
				"control_epoch":  strconv.FormatInt(tab.ControlEpoch, 10),
			})
	}
	if err := checkControlEpochMatch(validID, tab.ControlEpoch, expectedControlEpoch); err != nil {
		mu.Unlock()
		return HandoffResumeResponse{}, err
	}
	resolvedID, hasResolved, err := s.resolvePendingHandoffInbox(ctx, tab, normAction, note, expectedArgsHash, decidedVia)
	if err != nil {
		mu.Unlock()
		return HandoffResumeResponse{}, err
	}
	if _, _, err := s.ledger.SetHandoffState(validID, false, nil); err != nil {
		mu.Unlock()
		return HandoffResumeResponse{}, err
	}
	refreshed, err := s.GetTab(ctx, validID)
	mu.Unlock()
	if err != nil {
		return HandoffResumeResponse{}, err
	}

	s.broadcastTabUpdated(ctx, dal.ChangeActionUpdated, refreshed, "resumed")

	var resolvedPtr *string
	if hasResolved {
		resolvedPtr = &resolvedID
	}

	woken := false
	var wakeRunID *string
	if normAction == "completed" && s.sessionWaker != nil && refreshed.SessionID != nil && strings.TrimSpace(*refreshed.SessionID) != "" {
		didWake, runID, wakeErr := s.sessionWaker.WakeIfIdle(ctx, ports.HandoffResumeWakeRequest{
			SessionID:       strings.TrimSpace(*refreshed.SessionID),
			BrowserTabID:    refreshed.BrowserTabID,
			URL:             refreshed.URL,
			Title:           refreshed.Title,
			Action:          normAction,
			Note:            note,
			ControlEpoch:    refreshed.ControlEpoch,
			ResolvedInboxID: resolvedPtr,
		})
		if wakeErr != nil {
			s.logger.WarnContext(ctx, "browser handoff resume failed to wake idle session",
				"browser_tab_id", refreshed.BrowserTabID,
				"session_id", *refreshed.SessionID,
				"error", wakeErr,
			)
		} else {
			woken = didWake
			wakeRunID = runID
		}
	}

	return HandoffResumeResponse{
		Tab:                 refreshed,
		ResolvedInboxItemID: resolvedPtr,
		SessionWoken:        &woken,
		WakeRunID:           wakeRunID,
	}, nil
}

func validateExpectedControlEpoch(expected *int64) error {
	if expected != nil && *expected < 0 {
		return errno.ValidationError.WithMessage("expected_control_epoch must be >= 0.")
	}
	return nil
}

func checkControlEpochMatch(tabID string, current int64, expected *int64) error {
	if expected == nil || current == *expected {
		return nil
	}
	return errno.RevisionConflict.WithMessage(
		fmt.Sprintf("Browser tab %q control_epoch mismatch: expected %d, current %d.", tabID, *expected, current),
	).WithDetails(map[string]string{
		"browser_tab_id":         tabID,
		"expected_control_epoch": strconv.FormatInt(*expected, 10),
		"current_control_epoch":  strconv.FormatInt(current, 10),
	})
}

func (s *Service) resolvePendingHandoffInbox(
	ctx context.Context,
	tab TabView,
	action string,
	note *string,
	expectedArgsHash *string,
	decidedVia string,
) (string, bool, error) {
	id := ""
	if tab.HandoffInboxItemID != nil {
		id = strings.TrimSpace(*tab.HandoffInboxItemID)
	}
	if id == "" {
		id = s.findPendingHandoffInboxID(ctx, tab.BrowserTabID, tab.SessionID)
	}
	if id == "" {
		return "", false, nil
	}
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

// findPendingHandoffInboxID scans pending browser_handoff inbox items for the
// tab's session as a fallback when the ledger entry has no cached inbox ID.
func (s *Service) findPendingHandoffInboxID(ctx context.Context, browserTabID string, sessionID *string) string {
	if s.db == nil || sessionID == nil || strings.TrimSpace(*sessionID) == "" {
		return ""
	}
	ib := s.db.ReaderQuery.InboxItem
	rows, err := ib.WithContext(ctx).
		Where(
			ib.Kind.Eq(string(botinbox.KindBrowserHandoff)),
			ib.State.Eq(string(botinbox.StatePending)),
			ib.SessionID.Eq(strings.TrimSpace(*sessionID)),
		).
		Order(ib.CreatedAt.Desc()).
		Find()
	if err != nil {
		return ""
	}
	for _, row := range rows {
		var payload struct {
			BrowserTabID string `json:"browser_tab_id"`
		}
		if json.Unmarshal([]byte(row.PayloadJSON), &payload) == nil && payload.BrowserTabID == browserTabID {
			return row.ID
		}
	}
	return ""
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
		_, err := s.TakeoverHandoff(ctx, ev.BrowserTabID, ev.Reason, nil, nil)
		return err
	default:
		return nil
	}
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
		BotID:        s.resolveTabBotID(ctx, view.OpenedBy, view.SessionID),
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

// resolveTabBotID derives the owning Bot ID for Global SSE workbench routing
// from opened_by ("bot:<id>") or the linked Session row so ChangeSyncBridge
// always mounts and closes managed browser tabs inside the exact Bot Space.
func (s *Service) resolveTabBotID(ctx context.Context, openedBy string, sessionID *string) *string {
	var q *query.Query
	if s != nil && s.db != nil {
		q = s.db.ReaderQuery
	}
	return resolveTabBotIDWithQuery(ctx, q, openedBy, sessionID)
}

func resolveTabBotIDWithQuery(ctx context.Context, q *query.Query, openedBy string, sessionID *string) *string {
	if strings.HasPrefix(openedBy, "bot:") {
		if id := strings.TrimSpace(strings.TrimPrefix(openedBy, "bot:")); id != "" {
			return &id
		}
	}
	if q != nil && sessionID != nil && strings.TrimSpace(*sessionID) != "" {
		row, err := q.Session.WithContext(ctx).
			Select(q.Session.BotID).
			Where(q.Session.ID.Eq(strings.TrimSpace(*sessionID))).
			First()
		if err == nil && row != nil && strings.TrimSpace(row.BotID) != "" {
			id := strings.TrimSpace(row.BotID)
			return &id
		}
	}
	return nil
}

// notifyDesktopTabCreate best-effort materializes a newly opened managed tab
// on the online desktop HostBridge so co-screen actions and the workbench
// BrowserTab bind to the same live WebContentsView immediately.
func (s *Service) notifyDesktopTabCreate(ctx context.Context, hostID, tabID, profileID, safeURL string) {
	if s == nil || s.dispatcher == nil || strings.TrimSpace(hostID) == "" {
		return
	}
	params := browserTabCreateRPCParams{
		BrowserTabID: tabID,
		ProfileID:    profileID,
	}
	if !isBlankPageURL(safeURL) {
		params.URL = safeURL
	}
	if _, err := s.dispatcher.CallHost(ctx, hostID, "browser.tabs.create", params, desktopTabLifecycleRPCTimeout); err != nil {
		s.logger.WarnContext(ctx, "desktop host browser.tabs.create notification failed",
			"event_name", "browser_desktop_tab_create_warn",
			"browser_tab_id", tabID,
			"host_id", hostID,
			"err", err,
		)
	}
}

// notifyDesktopTabClose best-effort tears down a closed managed tab on the
// online desktop HostBridge so its WebContentsView and CDP proxy detach cleanly.
func (s *Service) notifyDesktopTabClose(ctx context.Context, hostID, tabID string) {
	if s == nil || s.dispatcher == nil || strings.TrimSpace(hostID) == "" {
		return
	}
	params := browserTabCloseRPCParams{BrowserTabID: tabID}
	if _, err := s.dispatcher.CallHost(ctx, hostID, "browser.tabs.close", params, desktopTabLifecycleRPCTimeout); err != nil {
		s.logger.WarnContext(ctx, "desktop host browser.tabs.close notification failed",
			"event_name", "browser_desktop_tab_close_warn",
			"browser_tab_id", tabID,
			"host_id", hostID,
			"err", err,
		)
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
		return "persist:ello-profile-" + profileID, nil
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

func (s *Service) lookupBotName(ctx context.Context, botID string) string {
	trimmed := strings.TrimSpace(botID)
	if trimmed == "" || s == nil || s.db == nil {
		return ""
	}
	row, err := s.db.ReaderQuery.Bot.WithContext(ctx).
		Where(s.db.ReaderQuery.Bot.ID.Eq(trimmed)).First()
	if err != nil || row == nil {
		return ""
	}
	return strings.TrimPrefix(strings.TrimSpace(row.Name), "@")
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
		view.HandoffDetection = CloneHandoffDetection(entry.HandoffDetection)
		view.ControlOwner = entry.ControlOwner
		view.ControlEpoch = entry.ControlEpoch
	}
	return view
}

func boolToInt64(v bool) int64 {
	if v {
		return 1
	}
	return 0
}

func isBlankPageURL(raw string) bool {
	trimmed := strings.TrimSpace(raw)
	return trimmed == "" || strings.EqualFold(trimmed, "about:blank")
}

func (s *Service) markPendingInitialNav(tabID, targetURL string) {
	if s == nil || tabID == "" || isBlankPageURL(targetURL) {
		return
	}
	s.initialNavMu.Lock()
	if s.pendingInitialNav == nil {
		s.pendingInitialNav = make(map[string]string)
	}
	s.pendingInitialNav[tabID] = targetURL
	s.initialNavMu.Unlock()
}

func (s *Service) clearPendingInitialNav(tabID string) {
	if s == nil || tabID == "" {
		return
	}
	s.initialNavMu.Lock()
	delete(s.pendingInitialNav, tabID)
	s.initialNavMu.Unlock()
}

// initialNavForTab builds the validated headless initial-navigation hint for
// tab. If tab was just created with a non-blank URL, force is true so even a
// profile with an existing headless session navigates to the newly opened tab
// URL before running the first non-goto action or snapshot.
func (s *Service) initialNavForTab(ctx context.Context, tab TabView) headlessInitialNav {
	targetURL := strings.TrimSpace(tab.URL)
	force := false
	if s != nil {
		s.initialNavMu.Lock()
		if pendingURL, ok := s.pendingInitialNav[tab.BrowserTabID]; ok {
			force = true
			if isBlankPageURL(targetURL) {
				targetURL = strings.TrimSpace(pendingURL)
			}
		}
		s.initialNavMu.Unlock()
	}
	if isBlankPageURL(targetURL) {
		return headlessInitialNav{}
	}
	// Defense in depth: re-verify URL scheme and file:// root containment
	// before triggering any automatic headless navigation.
	if err := ValidateNavigationURL(targetURL, s.effectiveAllowedRoots(ctx), false); err != nil {
		return headlessInitialNav{}
	}
	return headlessInitialNav{
		url:   targetURL,
		force: force,
	}
}
