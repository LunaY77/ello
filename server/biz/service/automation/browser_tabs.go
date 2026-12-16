package automation

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"gorm.io/gen/field"
	"gorm.io/gorm"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	"github.com/LunaY77/ello/server/pkg/constants"
	"github.com/LunaY77/ello/server/pkg/errno"
)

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
func (s *BrowserService) ListTabs(ctx context.Context, sessionID, projectID *string) ([]BrowserTabView, error) {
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
	out := make([]BrowserTabView, len(rows))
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
func (s *BrowserService) GetTab(ctx context.Context, browserTabID string) (BrowserTabView, error) {
	validID, err := ValidateBrowserTabID(browserTabID)
	if err != nil {
		return BrowserTabView{}, err
	}
	row, err := s.db.ReaderQuery.BrowserTab.WithContext(ctx).
		Where(s.db.ReaderQuery.BrowserTab.ID.Eq(validID)).First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return BrowserTabView{}, errno.ResourceNotFound.WithMessage(fmt.Sprintf("Browser tab %q was not found.", validID))
		}
		return BrowserTabView{}, fmt.Errorf("get browser tab: %w", err)
	}
	entry, err := s.ensureLedgerEntry(row, "user")
	if err != nil {
		return BrowserTabView{}, err
	}
	return tabRowToView(row, &entry), nil
}

// CreateTab validates profile/URL/owner, resolves desktop vs headless routing,
// persists the browser_tabs row, updates PageLedger, and emits browser.tab_updated.
func (s *BrowserService) CreateTab(ctx context.Context, in CreateTabInput) (BrowserTabView, error) {
	profileID, validOwner, safeURL, tabID, err := s.prepareCreateTabInputs(in)
	if err != nil {
		return BrowserTabView{}, err
	}
	route := ResolveBrowserRoute(s.dispatcher, derefStr(in.ComputerTarget), in.IsBackgroundWorkflow, derefStr(in.PreferredHostID))
	hostKind := BrowserHostKind(route.Target)
	now := s.db.NowISO()
	pinned := boolToInt64(in.IsPinned)

	row := &model.BrowserTab{
		ID:           tabID,
		SessionID:    cloneStrPtr(in.SessionID),
		ProjectID:    cloneStrPtr(in.ProjectID),
		ProfileID:    profileID,
		URL:          safeURL,
		Title:        in.Title,
		HostKind:     string(hostKind),
		IsPinned:     pinned,
		LastActiveAt: now,
		CreatedAt:    now,
	}

	if err := s.insertBrowserTabRow(ctx, row); err != nil {
		return BrowserTabView{}, err
	}
	entry, err := s.ledger.RecordOpen(PageLedgerEntry{
		BrowserTabID: tabID,
		ProfileID:    profileID,
		SessionID:    cloneStrPtr(row.SessionID),
		ProjectID:    cloneStrPtr(row.ProjectID),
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
		return BrowserTabView{}, err
	}
	view := tabRowToView(row, &entry)
	s.broadcastTabUpdated(ctx, dal.ChangeActionCreated, view, "")
	return view, nil
}

func (s *BrowserService) prepareCreateTabInputs(in CreateTabInput) (profileID, validOwner, safeURL, tabID string, err error) {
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
	if err = ValidateNavigationURL(rawURL, s.allowedFileRoots, true); err != nil {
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

func (s *BrowserService) insertBrowserTabRow(ctx context.Context, row *model.BrowserTab) error {
	return s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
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
}

// UpdateTab applies partial metadata updates via GORM Gen UpdateSimple (using
// col.Null() for explicit SQL NULL clearing of nullable columns) and emits
// browser Outbox + browser.tab_updated events.
func (s *BrowserService) UpdateTab(ctx context.Context, browserTabID string, in UpdateTabInput) (BrowserTabView, error) {
	validID, err := ValidateBrowserTabID(browserTabID)
	if err != nil {
		return BrowserTabView{}, err
	}
	var safeURL *string
	if in.URL != nil {
		if err := ValidateNavigationURL(*in.URL, s.allowedFileRoots, true); err != nil {
			return BrowserTabView{}, err
		}
		redacted := RedactURL(s.redactor, *in.URL)
		safeURL = &redacted
	}
	if in.HostKind != nil {
		if err := ValidateHostKind(*in.HostKind); err != nil {
			return BrowserTabView{}, err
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
		return BrowserTabView{}, err
	}

	if _, err := s.ensureLedgerEntry(updatedRow, "user"); err != nil {
		return BrowserTabView{}, err
	}
	hk := BrowserHostKind(updatedRow.HostKind)
	pinned := updatedRow.IsPinned != 0
	entry, _, err := s.ledger.UpdateMetadata(
		validID, &updatedRow.URL, &updatedRow.Title, &hk, &pinned,
		updatedRow.SessionID, in.ClearSessionID,
		updatedRow.ProjectID, in.ClearProjectID,
		updatedRow.LastActiveAt,
	)
	if err != nil {
		return BrowserTabView{}, err
	}
	view := tabRowToView(updatedRow, &entry)
	s.broadcastTabUpdated(ctx, dal.ChangeActionUpdated, view, "")
	return view, nil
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
// row, clears snapshot baselines, and broadcasts browser.tab_updated (closed).
func (s *BrowserService) CloseTab(ctx context.Context, browserTabID, actor string, force bool) error {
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

	closedEntry, err := s.ledger.RecordClose(validID, actor, force)
	if err != nil {
		return err
	}
	s.snapshots.Clear(validID)
	s.broadcastTabUpdated(ctx, dal.ChangeActionDeleted, closedEntry.ToTabView(), "closed")
	return nil
}

func (s *BrowserService) ensureLedgerEntry(row *model.BrowserTab, defaultOwner string) (PageLedgerEntry, error) {
	if existing, ok := s.ledger.Get(row.ID); ok {
		return existing, nil
	}
	return s.ledger.RecordOpen(PageLedgerEntry{
		BrowserTabID: row.ID,
		ProfileID:    row.ProfileID,
		SessionID:    cloneStrPtr(row.SessionID),
		ProjectID:    cloneStrPtr(row.ProjectID),
		OpenedBy:     defaultOwner,
		URL:          row.URL,
		Title:        row.Title,
		HostKind:     BrowserHostKind(row.HostKind),
		IsPinned:     row.IsPinned != 0,
		ControlOwner: ControlOwnerAgent,
		ControlEpoch: 0,
		LastActiveAt: row.LastActiveAt,
		CreatedAt:    row.CreatedAt,
	})
}

func (s *BrowserService) broadcastTabUpdated(ctx context.Context, op string, view BrowserTabView, status string) {
	if s.realtime == nil {
		return
	}
	s.realtime.PublishBrowserTabUpdated(ctx, op, BrowserTabUpdatedEvent{
		BrowserTabID: view.BrowserTabID,
		SessionID:    cloneStrPtr(view.SessionID),
		ProjectID:    cloneStrPtr(view.ProjectID),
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

func tabRowToView(row *model.BrowserTab, entry *PageLedgerEntry) BrowserTabView {
	view := BrowserTabView{
		BrowserTabID: row.ID,
		SessionID:    cloneStrPtr(row.SessionID),
		ProjectID:    cloneStrPtr(row.ProjectID),
		ProfileID:    row.ProfileID,
		URL:          row.URL,
		Title:        row.Title,
		HostKind:     BrowserHostKind(row.HostKind),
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
		view.HandoffInboxItemID = cloneStrPtr(entry.HandoffInboxItemID)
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
