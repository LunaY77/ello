package browser

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"

	"github.com/LunaY77/ello/server/biz/service/automation/ports"
	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/safefs"
)

// PageLedgerEntry records runtime ownership and human-handoff state for one
// browser tab identified by browser_tab_id.
type PageLedgerEntry struct {
	BrowserTabID       string            `json:"browser_tab_id"`
	ProfileID          string            `json:"profile_id"`
	SessionID          *string           `json:"session_id,omitempty"`
	ProjectID          *string           `json:"project_id,omitempty"`
	OpenedBy           string            `json:"opened_by"`
	URL                string            `json:"url"`
	Title              string            `json:"title"`
	HostKind           HostKind          `json:"host_kind"`
	IsPinned           bool              `json:"is_pinned"`
	HandoffActive      bool              `json:"handoff_active"`
	HandoffInboxItemID *string           `json:"handoff_inbox_item_id,omitempty"`
	HandoffDetection   *HandoffDetection `json:"handoff_detection,omitempty"`
	ControlOwner       ControlOwner      `json:"control_owner"`
	ControlEpoch       int64             `json:"control_epoch"`
	LastActiveAt       string            `json:"last_active_at"`
	CreatedAt          string            `json:"created_at"`
}

// ToTabView converts a PageLedgerEntry into a public TabView.
func (e PageLedgerEntry) ToTabView() TabView {
	return TabView{
		BrowserTabID:       e.BrowserTabID,
		SessionID:          ports.CloneStrPtr(e.SessionID),
		ProjectID:          ports.CloneStrPtr(e.ProjectID),
		ProfileID:          e.ProfileID,
		URL:                e.URL,
		Title:              e.Title,
		HostKind:           e.HostKind,
		IsPinned:           e.IsPinned,
		OpenedBy:           e.OpenedBy,
		HandoffActive:      e.HandoffActive,
		HandoffInboxItemID: ports.CloneStrPtr(e.HandoffInboxItemID),
		HandoffDetection:   CloneHandoffDetection(e.HandoffDetection),
		ControlOwner:       e.ControlOwner,
		ControlEpoch:       e.ControlEpoch,
		LastActiveAt:       e.LastActiveAt,
		CreatedAt:          e.CreatedAt,
	}
}

type persistedLedger struct {
	Version int64                      `json:"version"`
	Entries map[string]PageLedgerEntry `json:"entries"`
}

// PageLedger tracks tab ownership (opened_by), human-handoff state, and
// monotonic control_epoch transitions across active browser tabs.
//
// Concurrency & Persistence Invariants:
//   - mu protects entries and version; flushMu serializes atomic disk writes
//     so concurrent updates never overwrite a newer version with an older one.
//   - Load rejects symlinks and Windows NTFS junctions via safefs before
//     reading persistPath; flush writes atomically via ports.WriteJSONAtomic
//     (safefs.ReplaceFileAtomic with fail-closed owner-only permissions).
type PageLedger struct {
	mu          sync.RWMutex
	flushMu     sync.Mutex
	persistPath string
	version     int64
	entries     map[string]PageLedgerEntry

	lockMu   sync.Mutex
	tabLocks map[string]*sync.Mutex
}

// NewPageLedger constructs an in-memory PageLedger with optional atomic JSON
// persistence at persistPath.
func NewPageLedger(persistPath string) *PageLedger {
	return &PageLedger{
		persistPath: strings.TrimSpace(persistPath),
		entries:     make(map[string]PageLedgerEntry),
		tabLocks:    make(map[string]*sync.Mutex),
	}
}

// TabMutex returns a per-tab mutex serializing control ownership transitions
// and actions on browserTabID.
func (l *PageLedger) TabMutex(browserTabID string) *sync.Mutex {
	l.lockMu.Lock()
	defer l.lockMu.Unlock()
	m, ok := l.tabLocks[browserTabID]
	if !ok {
		m = &sync.Mutex{}
		l.tabLocks[browserTabID] = m
	}
	return m
}

// EntryCount returns the number of tabs tracked in the ledger.
func (l *PageLedger) EntryCount() int {
	l.mu.RLock()
	defer l.mu.RUnlock()
	return len(l.entries)
}

// Load restores previously persisted ledger entries if persistPath exists.
// Symlinks and Windows NTFS junctions are rejected fail-closed.
func (l *PageLedger) Load() (int, error) {
	if l.persistPath == "" {
		return 0, nil
	}
	isLink, err := safefs.IsSymlinkOrReparsePoint(l.persistPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return 0, nil
		}
		return 0, err
	}
	if isLink {
		return 0, errno.SymlinkNotAllowed.WithMessage("PageLedger file must not be a symlink or junction.")
	}
	raw, err := os.ReadFile(l.persistPath)
	if err != nil {
		return 0, err
	}
	var snap persistedLedger
	if err := json.Unmarshal(raw, &snap); err != nil {
		return 0, fmt.Errorf("parse page ledger: %w", err)
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	loaded := 0
	for tabID, entry := range snap.Entries {
		if _, vErr := ValidateBrowserTabID(tabID); vErr != nil {
			continue
		}
		if _, oErr := ValidateOpenedBy(entry.OpenedBy); oErr != nil {
			continue
		}
		if entry.ControlOwner == "" {
			entry.ControlOwner = ControlOwnerAgent
		}
		l.entries[tabID] = entry
		loaded++
	}
	if snap.Version > l.version {
		l.version = snap.Version
	}
	return loaded, nil
}

// RecordOpen registers a newly created tab with its opening actor.
func (l *PageLedger) RecordOpen(entry PageLedgerEntry) (PageLedgerEntry, error) {
	validID, err := ValidateBrowserTabID(entry.BrowserTabID)
	if err != nil {
		return PageLedgerEntry{}, err
	}
	validOwner, err := ValidateOpenedBy(entry.OpenedBy)
	if err != nil {
		return PageLedgerEntry{}, err
	}
	entry.BrowserTabID = validID
	entry.OpenedBy = validOwner
	if entry.ControlOwner == "" {
		entry.ControlOwner = ControlOwnerAgent
	}
	if entry.HostKind == "" {
		entry.HostKind = HostKindDesktop
	}

	l.mu.Lock()
	l.entries[validID] = entry
	l.mu.Unlock()
	if err := l.flush(); err != nil {
		return PageLedgerEntry{}, err
	}
	return entry, nil
}

// Get returns a snapshot of the ledger entry for browserTabID, if tracked.
func (l *PageLedger) Get(browserTabID string) (PageLedgerEntry, bool) {
	l.mu.RLock()
	defer l.mu.RUnlock()
	e, ok := l.entries[browserTabID]
	return e, ok
}

// ListEntries filters tracked tabs by optional session, project, or opener and
// sorts them newest-active first.
func (l *PageLedger) ListEntries(sessionID, projectID, openedBy *string) []PageLedgerEntry {
	l.mu.RLock()
	out := make([]PageLedgerEntry, 0, len(l.entries))
	for _, entry := range l.entries {
		if sessionID != nil && (entry.SessionID == nil || *entry.SessionID != *sessionID) {
			continue
		}
		if projectID != nil && (entry.ProjectID == nil || *entry.ProjectID != *projectID) {
			continue
		}
		if openedBy != nil && entry.OpenedBy != *openedBy {
			continue
		}
		out = append(out, entry)
	}
	l.mu.RUnlock()

	slices.SortFunc(out, func(a, b PageLedgerEntry) int {
		if c := strings.Compare(b.LastActiveAt, a.LastActiveAt); c != 0 {
			return c
		}
		return strings.Compare(b.BrowserTabID, a.BrowserTabID)
	})
	return out
}

// UpdateMetadata updates mutable tab metadata while preserving opened_by and
// handoff ownership fields.
func (l *PageLedger) UpdateMetadata(
	browserTabID string,
	url, title *string,
	hostKind *HostKind,
	isPinned *bool,
	sessionID *string,
	clearSessionID bool,
	projectID *string,
	clearProjectID bool,
	lastActiveAt string,
) (PageLedgerEntry, bool, error) {
	l.mu.Lock()
	entry, ok := l.entries[browserTabID]
	if !ok {
		l.mu.Unlock()
		return PageLedgerEntry{}, false, nil
	}
	if url != nil {
		entry.URL = *url
	}
	if title != nil {
		entry.Title = *title
	}
	if hostKind != nil {
		entry.HostKind = *hostKind
	}
	if isPinned != nil {
		entry.IsPinned = *isPinned
	}
	if clearSessionID {
		entry.SessionID = nil
	} else if sessionID != nil {
		entry.SessionID = ports.CloneStrPtr(sessionID)
	}
	if clearProjectID {
		entry.ProjectID = nil
	} else if projectID != nil {
		entry.ProjectID = ports.CloneStrPtr(projectID)
	}
	if lastActiveAt != "" {
		entry.LastActiveAt = lastActiveAt
	}
	l.entries[browserTabID] = entry
	l.mu.Unlock()
	if err := l.flush(); err != nil {
		return PageLedgerEntry{}, true, err
	}
	return entry, true, nil
}

// SetHandoffState transitions handoff_active, control_owner, and increments
// control_epoch atomically.
func (l *PageLedger) SetHandoffState(browserTabID string, active bool, inboxItemID *string) (PageLedgerEntry, bool, error) {
	return l.SetHandoffStateWithDetection(browserTabID, active, inboxItemID, nil)
}

// SetHandoffStateWithDetection transitions handoff_active, control_owner,
// stores or clears the active HandoffDetection attribution metadata, and
// increments control_epoch atomically.
func (l *PageLedger) SetHandoffStateWithDetection(
	browserTabID string,
	active bool,
	inboxItemID *string,
	detection *HandoffDetection,
) (PageLedgerEntry, bool, error) {
	l.mu.Lock()
	entry, ok := l.entries[browserTabID]
	if !ok {
		l.mu.Unlock()
		return PageLedgerEntry{}, false, nil
	}
	entry.HandoffActive = active
	if active {
		entry.ControlOwner = ControlOwnerHuman
		entry.HandoffInboxItemID = ports.CloneStrPtr(inboxItemID)
		entry.HandoffDetection = CloneHandoffDetection(detection)
	} else {
		entry.ControlOwner = ControlOwnerAgent
		entry.HandoffInboxItemID = nil
		entry.HandoffDetection = nil
	}
	entry.ControlEpoch++
	l.entries[browserTabID] = entry
	l.mu.Unlock()
	if err := l.flush(); err != nil {
		return PageLedgerEntry{}, true, err
	}
	return entry, true, nil
}

// SetHumanTakeover atomically switches control_owner to human, activates
// handoff_active, and increments control_epoch.
func (l *PageLedger) SetHumanTakeover(browserTabID string) (PageLedgerEntry, bool, error) {
	return l.SetHumanTakeoverWithDetection(browserTabID, nil)
}

// SetHumanTakeoverWithDetection atomically switches control_owner to human,
// activates handoff_active, records attribution detection metadata, and
// increments control_epoch.
func (l *PageLedger) SetHumanTakeoverWithDetection(browserTabID string, detection *HandoffDetection) (PageLedgerEntry, bool, error) {
	l.mu.Lock()
	entry, ok := l.entries[browserTabID]
	if !ok {
		l.mu.Unlock()
		return PageLedgerEntry{}, false, nil
	}
	entry.HandoffActive = true
	entry.ControlOwner = ControlOwnerHuman
	if detection != nil {
		entry.HandoffDetection = CloneHandoffDetection(detection)
	}
	entry.ControlEpoch++
	l.entries[browserTabID] = entry
	l.mu.Unlock()
	if err := l.flush(); err != nil {
		return PageLedgerEntry{}, true, err
	}
	return entry, true, nil
}

// AssertCanClose enforces tab ownership isolation: user may close any tab,
// while a bot may only close tabs it opened (and pinned tabs require force).
func (l *PageLedger) AssertCanClose(browserTabID, actor string, force bool) (PageLedgerEntry, error) {
	validActor, err := ValidateOpenedBy(actor)
	if err != nil {
		return PageLedgerEntry{}, err
	}
	l.mu.RLock()
	entry, ok := l.entries[browserTabID]
	l.mu.RUnlock()
	if !ok {
		return PageLedgerEntry{}, errno.ResourceNotFound.WithMessage(fmt.Sprintf("Browser tab %q was not found.", browserTabID))
	}
	if validActor == "user" {
		return entry, nil
	}
	if entry.OpenedBy != validActor {
		return PageLedgerEntry{}, errno.TabOwnershipForbidden.
			WithMessage(fmt.Sprintf("Actor %q cannot close tab %q opened by %q.", validActor, browserTabID, entry.OpenedBy)).
			WithDetails(map[string]string{
				"browser_tab_id": browserTabID,
				"actor":          validActor,
				"opened_by":      entry.OpenedBy,
			})
	}
	if entry.IsPinned && !force {
		return PageLedgerEntry{}, errno.TabOwnershipForbidden.
			WithMessage(fmt.Sprintf("Actor %q cannot close pinned tab %q without force.", validActor, browserTabID)).
			WithDetails(map[string]string{
				"browser_tab_id": browserTabID,
				"actor":          validActor,
				"is_pinned":      "true",
			})
	}
	return entry, nil
}

// RecordClose verifies ownership and removes browserTabID from the ledger.
func (l *PageLedger) RecordClose(browserTabID, actor string, force bool) (PageLedgerEntry, error) {
	entry, err := l.AssertCanClose(browserTabID, actor, force)
	if err != nil {
		return PageLedgerEntry{}, err
	}
	l.mu.Lock()
	delete(l.entries, browserTabID)
	l.mu.Unlock()
	l.lockMu.Lock()
	delete(l.tabLocks, browserTabID)
	l.lockMu.Unlock()
	if err := l.flush(); err != nil {
		return PageLedgerEntry{}, err
	}
	return entry, nil
}

// ClosableTabsForBot returns all non-pinned tab IDs opened by botID excluding keepSet.
func (l *PageLedger) ClosableTabsForBot(botID string, keepSet map[string]struct{}) ([]string, error) {
	owner := botID
	if !strings.HasPrefix(owner, "bot:") {
		owner = "bot:" + owner
	}
	validOwner, err := ValidateOpenedBy(owner)
	if err != nil {
		return nil, err
	}
	l.mu.RLock()
	defer l.mu.RUnlock()
	out := make([]string, 0)
	for _, entry := range l.entries {
		if entry.OpenedBy != validOwner || entry.IsPinned {
			continue
		}
		if _, keep := keepSet[entry.BrowserTabID]; keep {
			continue
		}
		out = append(out, entry.BrowserTabID)
	}
	return out, nil
}

func (l *PageLedger) flush() error {
	if l.persistPath == "" {
		return nil
	}
	l.flushMu.Lock()
	defer l.flushMu.Unlock()

	l.mu.Lock()
	l.version++
	snap := persistedLedger{
		Version: l.version,
		Entries: make(map[string]PageLedgerEntry, len(l.entries)),
	}
	for k, v := range l.entries {
		snap.Entries[k] = v
	}
	l.mu.Unlock()

	return ports.WriteJSONAtomic(l.persistPath, snap)
}
