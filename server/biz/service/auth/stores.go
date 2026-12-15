package auth

import (
	"context"
	"sort"
	"strconv"
	"sync"

	authmodel "github.com/LunaY77/ello/server/biz/model/public/auth"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// DeviceRecord is the persistence model passed across the narrow DeviceStore seam.
type DeviceRecord struct {
	ID          string
	Name        string
	Role        string
	Scopes      []string
	TokenHash   string
	TokenPrefix string
	Platform    string
	PublicKey   *string
	HostID      *string
	CreatedAt   string
	LastSeenAt  *string
	RevokedAt   *string
	LastIP      *string
}

// Clone returns a deep copy of DeviceRecord.
func (d *DeviceRecord) Clone() *DeviceRecord {
	if d == nil {
		return nil
	}
	cp := *d
	if d.Scopes != nil {
		cp.Scopes = append([]string(nil), d.Scopes...)
	}
	cp.PublicKey = cloneStringPtr(d.PublicKey)
	cp.HostID = cloneStringPtr(d.HostID)
	cp.LastSeenAt = cloneStringPtr(d.LastSeenAt)
	cp.RevokedAt = cloneStringPtr(d.RevokedAt)
	cp.LastIP = cloneStringPtr(d.LastIP)
	return &cp
}

// PairingSessionRecord is the persistence model for one-time pairing sessions.
type PairingSessionRecord struct {
	ID                 string
	CodeHash           string
	Role               string
	Label              *string
	Scopes             []string
	TransportHint      string
	ExpiresAt          string
	ConsumedAt         *string
	ConsumedByDeviceID *string
	CreatedAt          string
}

// Clone returns a deep copy of PairingSessionRecord.
func (p *PairingSessionRecord) Clone() *PairingSessionRecord {
	if p == nil {
		return nil
	}
	cp := *p
	if p.Scopes != nil {
		cp.Scopes = append([]string(nil), p.Scopes...)
	}
	cp.Label = cloneStringPtr(p.Label)
	cp.ConsumedAt = cloneStringPtr(p.ConsumedAt)
	cp.ConsumedByDeviceID = cloneStringPtr(p.ConsumedByDeviceID)
	return &cp
}

// DeviceStore is the narrow persistence interface for paired devices and
// atomic pairing-session consumption, decoupling service/auth from biz/dal.
type DeviceStore interface {
	CreateDeviceAndConsumePairing(ctx context.Context, device *DeviceRecord, pairID string, consumedAt string) (consumed bool, err error)
	GetDevice(ctx context.Context, deviceID string) (*DeviceRecord, bool, error)
	ListDevices(ctx context.Context, includeRevoked bool) ([]*DeviceRecord, error)
	UpdateDeviceName(ctx context.Context, deviceID, name string) (*DeviceRecord, bool, error)
	RevokeDevice(ctx context.Context, deviceID, revokedAt string) (*DeviceRecord, bool, error)
	TouchDeviceLastSeen(ctx context.Context, deviceID, lastSeenAt, clientIP string) error
}

// PairingStore is the narrow persistence interface for one-time pairing codes.
type PairingStore interface {
	CreatePairingSession(ctx context.Context, session *PairingSessionRecord) error
	GetPairingSessionByCodeHash(ctx context.Context, codeHash string) (*PairingSessionRecord, bool, error)
	RevokePairingSession(ctx context.Context, pairID, consumedAt string) (found bool, err error)
}

// AppSettingsSnapshot captures the persisted global settings state and optimistic revision.
type AppSettingsSnapshot struct {
	ContinueThreadsAfterRestart       bool
	GhostSuggestionsEnabled           bool
	SuppressNotificationsWhileFocused bool
	DefaultDeliveryMode               string
	NoiseReductionMode                string
	KeepAwake                         bool
	QuitHold                          bool
	StripAgentCoauthors               bool
	FallbackModel                     *string
	DefaultPermissionMode             string
	MaxGlobalRuns                     int32
	MaxRunsPerBot                     int32
	MaxBackgroundRuns                 int32
	Revision                          int32
	UpdatedAt                         *string
}

// DefaultAppSettingsSnapshot returns the canonical default global settings snapshot.
func DefaultAppSettingsSnapshot() *AppSettingsSnapshot {
	return &AppSettingsSnapshot{
		ContinueThreadsAfterRestart:       false,
		GhostSuggestionsEnabled:           true,
		SuppressNotificationsWhileFocused: true,
		DefaultDeliveryMode:               "steer",
		NoiseReductionMode:                "balanced",
		KeepAwake:                         false,
		QuitHold:                          false,
		StripAgentCoauthors:               true,
		FallbackModel:                     nil,
		DefaultPermissionMode:             "accept_edits",
		MaxGlobalRuns:                     6,
		MaxRunsPerBot:                     3,
		MaxBackgroundRuns:                 2,
		Revision:                          1,
		UpdatedAt:                         nil,
	}
}

// Clone returns a deep copy of AppSettingsSnapshot.
func (s *AppSettingsSnapshot) Clone() *AppSettingsSnapshot {
	if s == nil {
		return DefaultAppSettingsSnapshot()
	}
	cp := *s
	cp.FallbackModel = cloneStringPtr(s.FallbackModel)
	cp.UpdatedAt = cloneStringPtr(s.UpdatedAt)
	return &cp
}

// SettingsStore is the narrow persistence seam for global settings with optimistic locking.
type SettingsStore interface {
	GetSettings(ctx context.Context) (*AppSettingsSnapshot, error)
	PatchSettings(ctx context.Context, expectedRevision int32, patch SettingsPatch, updatedAt string) (*AppSettingsSnapshot, error)
}

// SettingsPatch carries validated partial updates for PATCH /v1/settings.
type SettingsPatch struct {
	ContinueThreadsAfterRestart       *bool
	GhostSuggestionsEnabled           *bool
	SuppressNotificationsWhileFocused *bool
	DefaultDeliveryMode               *string
	NoiseReductionMode                *string
	KeepAwake                         *bool
	QuitHold                          *bool
	StripAgentCoauthors               *bool
	HasFallbackModel                  bool
	FallbackModel                     *string
	DefaultPermissionMode             *string
	MaxGlobalRuns                     *int32
	MaxRunsPerBot                     *int32
	MaxBackgroundRuns                 *int32
}

// ChangeEventRecord represents a persisted row in change_events.
type ChangeEventRecord struct {
	Seq       int32
	Entity    string
	Action    string
	EntityID  string
	Scope     map[string]string
	Revision  *int32
	Patch     map[string]string
	CreatedAt string
}

// ChangeEventStore is the narrow persistence seam for change_events polling and outbox writes.
type ChangeEventStore interface {
	ListChangesAfter(ctx context.Context, after int32, limit int32) (items []ChangeEventRecord, earliestSeq *int32, latestSeq int32, hasMore bool, err error)
	AppendChangeEvent(ctx context.Context, entity, action, entityID string, revision *int32, scope, patch map[string]string, createdAt string) (ChangeEventRecord, error)
}

// RevocationNotifier disconnects active realtime channels (WebSocket with 4401
// and active Global SSE subscriptions) when a device is revoked.
type RevocationNotifier interface {
	KickDevice(deviceID string, closeCode int, reason string) int
	HasDeviceConnections(deviceID string) bool
}

// OnlineHostInfo summarizes an online execution node for GET /v1/devices.
type OnlineHostInfo struct {
	HostID       string
	DeviceID     string
	Capabilities []string
}

// OnlineHostProvider exposes live execution host summaries for device listing.
type OnlineHostProvider interface {
	ListOnlineHosts() []OnlineHostInfo
}

// HealthProbe carries subsystem health metrics for GET /v1/health.
type HealthProbe struct {
	DBOK                bool
	ActiveRuns          int32
	ConnectorsConnected int32
	DesktopHostOnline   bool
}

// BootstrapEntities carries lightweight first-screen summaries for GET /v1/bootstrap.
type BootstrapEntities struct {
	LatestChangeSeq   int32
	Bots              []*authmodel.BootstrapBotSummary
	BotFolders        []*authmodel.BotFolderView
	Projects          []*authmodel.BootstrapProjectSummary
	InboxPendingCount int32
	Harnesses         []*authmodel.BootstrapHarnessSummary
	Observability     *authmodel.BootstrapObservabilitySummary
}

// BootstrapProvider supplies read-only aggregates for GET /v1/health and GET /v1/bootstrap.
type BootstrapProvider interface {
	ProbeHealth(ctx context.Context) HealthProbe
	LoadBootstrapEntities(ctx context.Context) (BootstrapEntities, error)
}

// MemoryStore provides a concurrency-safe in-memory implementation of
// DeviceStore, PairingStore, SettingsStore, and ChangeEventStore for tests and
// standalone wiring before M1-A DAL integration.
type MemoryStore struct {
	mu          sync.RWMutex
	devices     map[string]*DeviceRecord
	pairings    map[string]*PairingSessionRecord
	pairingHash map[string]string
	settings    *AppSettingsSnapshot
	events      []ChangeEventRecord
	nextSeq     int32
	earliestSeq int32
}

// NewMemoryStore creates an initialized MemoryStore.
func NewMemoryStore() *MemoryStore {
	return &MemoryStore{
		devices:     make(map[string]*DeviceRecord),
		pairings:    make(map[string]*PairingSessionRecord),
		pairingHash: make(map[string]string),
		settings:    DefaultAppSettingsSnapshot(),
	}
}

// CreatePairingSession persists a new one-time pairing session.
func (m *MemoryStore) CreatePairingSession(_ context.Context, session *PairingSessionRecord) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.pairings[session.ID] = session.Clone()
	m.pairingHash[session.CodeHash] = session.ID
	return nil
}

// GetPairingSessionByCodeHash looks up a pairing session by SHA-256 hex digest.
func (m *MemoryStore) GetPairingSessionByCodeHash(_ context.Context, codeHash string) (*PairingSessionRecord, bool, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	id, ok := m.pairingHash[codeHash]
	if !ok {
		return nil, false, nil
	}
	rec, ok := m.pairings[id]
	if !ok {
		return nil, false, nil
	}
	return rec.Clone(), true, nil
}

// RevokePairingSession marks an unconsumed pairing session as consumed/revoked.
func (m *MemoryStore) RevokePairingSession(_ context.Context, pairID, consumedAt string) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	rec, ok := m.pairings[pairID]
	if !ok {
		return false, nil
	}
	if rec.ConsumedAt == nil {
		ts := consumedAt
		rec.ConsumedAt = &ts
	}
	return true, nil
}

// CreateDeviceAndConsumePairing atomically consumes pairID (only if still
// unconsumed) and inserts device under a single write lock.
func (m *MemoryStore) CreateDeviceAndConsumePairing(_ context.Context, device *DeviceRecord, pairID, consumedAt string) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	session, ok := m.pairings[pairID]
	if !ok || session.ConsumedAt != nil {
		return false, nil
	}
	ts := consumedAt
	devID := device.ID
	session.ConsumedAt = &ts
	session.ConsumedByDeviceID = &devID
	m.devices[device.ID] = device.Clone()
	return true, nil
}

// GetDevice returns a device record by ID.
func (m *MemoryStore) GetDevice(_ context.Context, deviceID string) (*DeviceRecord, bool, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	rec, ok := m.devices[deviceID]
	if !ok {
		return nil, false, nil
	}
	return rec.Clone(), true, nil
}

// ListDevices returns paired devices ordered by CreatedAt descending.
func (m *MemoryStore) ListDevices(_ context.Context, includeRevoked bool) ([]*DeviceRecord, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]*DeviceRecord, 0, len(m.devices))
	for _, rec := range m.devices {
		if !includeRevoked && rec.RevokedAt != nil {
			continue
		}
		out = append(out, rec.Clone())
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].CreatedAt == out[j].CreatedAt {
			return out[i].ID > out[j].ID
		}
		return out[i].CreatedAt > out[j].CreatedAt
	})
	return out, nil
}

// UpdateDeviceName renames an existing device.
func (m *MemoryStore) UpdateDeviceName(_ context.Context, deviceID, name string) (*DeviceRecord, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	rec, ok := m.devices[deviceID]
	if !ok {
		return nil, false, nil
	}
	rec.Name = name
	return rec.Clone(), true, nil
}

// RevokeDevice marks an existing device revoked with revokedAt.
func (m *MemoryStore) RevokeDevice(_ context.Context, deviceID, revokedAt string) (*DeviceRecord, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	rec, ok := m.devices[deviceID]
	if !ok {
		return nil, false, nil
	}
	if rec.RevokedAt == nil {
		ts := revokedAt
		rec.RevokedAt = &ts
	}
	return rec.Clone(), true, nil
}

// TouchDeviceLastSeen updates last_seen_at and optional last_ip for an active device.
func (m *MemoryStore) TouchDeviceLastSeen(_ context.Context, deviceID, lastSeenAt, clientIP string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	rec, ok := m.devices[deviceID]
	if !ok || rec.RevokedAt != nil {
		return nil
	}
	ts := lastSeenAt
	rec.LastSeenAt = &ts
	if clientIP != "" {
		ip := clientIP
		rec.LastIP = &ip
	}
	return nil
}

// GetSettings returns the current global settings snapshot.
func (m *MemoryStore) GetSettings(_ context.Context) (*AppSettingsSnapshot, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.settings.Clone(), nil
}

// PatchSettings atomically applies patch when expectedRevision matches current revision.
func (m *MemoryStore) PatchSettings(_ context.Context, expectedRevision int32, patch SettingsPatch, updatedAt string) (*AppSettingsSnapshot, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if expectedRevision != m.settings.Revision {
		return nil, errno.RevisionConflict.
			WithMessage("app_settings 'global' revision conflict.").
			WithDetails(map[string]string{
				"entity":            "app_settings",
				"entity_id":         "global",
				"expected_revision": strconv.FormatInt(int64(expectedRevision), 10),
				"current_revision":  strconv.FormatInt(int64(m.settings.Revision), 10),
			})
	}

	applySettingsPatch(m.settings, patch, updatedAt)
	return m.settings.Clone(), nil
}

func applySettingsPatch(s *AppSettingsSnapshot, patch SettingsPatch, updatedAt string) {
	if patch.ContinueThreadsAfterRestart != nil {
		s.ContinueThreadsAfterRestart = *patch.ContinueThreadsAfterRestart
	}
	if patch.GhostSuggestionsEnabled != nil {
		s.GhostSuggestionsEnabled = *patch.GhostSuggestionsEnabled
	}
	if patch.SuppressNotificationsWhileFocused != nil {
		s.SuppressNotificationsWhileFocused = *patch.SuppressNotificationsWhileFocused
	}
	if patch.DefaultDeliveryMode != nil {
		s.DefaultDeliveryMode = *patch.DefaultDeliveryMode
	}
	if patch.NoiseReductionMode != nil {
		s.NoiseReductionMode = *patch.NoiseReductionMode
	}
	if patch.KeepAwake != nil {
		s.KeepAwake = *patch.KeepAwake
	}
	if patch.QuitHold != nil {
		s.QuitHold = *patch.QuitHold
	}
	if patch.StripAgentCoauthors != nil {
		s.StripAgentCoauthors = *patch.StripAgentCoauthors
	}
	if patch.HasFallbackModel {
		s.FallbackModel = cloneStringPtr(patch.FallbackModel)
	}
	if patch.DefaultPermissionMode != nil {
		s.DefaultPermissionMode = *patch.DefaultPermissionMode
	}
	if patch.MaxGlobalRuns != nil {
		s.MaxGlobalRuns = *patch.MaxGlobalRuns
	}
	if patch.MaxRunsPerBot != nil {
		s.MaxRunsPerBot = *patch.MaxRunsPerBot
	}
	if patch.MaxBackgroundRuns != nil {
		s.MaxBackgroundRuns = *patch.MaxBackgroundRuns
	}
	s.Revision++
	ts := updatedAt
	s.UpdatedAt = &ts
}

// AppendChangeEvent appends a monotonic change event and returns the assigned record.
func (m *MemoryStore) AppendChangeEvent(_ context.Context, entity, action, entityID string, revision *int32, scope, patch map[string]string, createdAt string) (ChangeEventRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.nextSeq++
	rec := ChangeEventRecord{
		Seq:       m.nextSeq,
		Entity:    entity,
		Action:    action,
		EntityID:  entityID,
		Scope:     cloneStringMap(scope),
		Revision:  cloneInt32Ptr(revision),
		Patch:     cloneStringMap(patch),
		CreatedAt: createdAt,
	}
	m.events = append(m.events, rec)
	if m.earliestSeq == 0 {
		m.earliestSeq = rec.Seq
	}
	return rec, nil
}

// PruneChangesUpTo removes change events with seq <= maxSeq to simulate window
// eviction in tests.
func (m *MemoryStore) PruneChangesUpTo(maxSeq int32) {
	m.mu.Lock()
	defer m.mu.Unlock()
	kept := make([]ChangeEventRecord, 0, len(m.events))
	for _, ev := range m.events {
		if ev.Seq > maxSeq {
			kept = append(kept, ev)
		}
	}
	m.events = kept
	if len(kept) > 0 {
		m.earliestSeq = kept[0].Seq
	} else {
		m.earliestSeq = 0
	}
}

// ListChangesAfter queries incremental change events with seq > after.
func (m *MemoryStore) ListChangesAfter(_ context.Context, after int32, limit int32) ([]ChangeEventRecord, *int32, int32, bool, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	var earliest *int32
	if len(m.events) > 0 {
		v := m.events[0].Seq
		earliest = &v
	}
	items := make([]ChangeEventRecord, 0, limit)
	hasMore := false
	for _, ev := range m.events {
		if ev.Seq <= after {
			continue
		}
		if int32(len(items)) >= limit {
			hasMore = true
			break
		}
		items = append(items, ev)
	}
	return items, earliest, m.nextSeq, hasMore, nil
}

func cloneStringPtr(p *string) *string {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

func cloneInt32Ptr(p *int32) *int32 {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

func cloneStringMap(m map[string]string) map[string]string {
	if m == nil {
		return nil
	}
	out := make(map[string]string, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}
