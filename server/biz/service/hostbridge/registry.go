package hostbridge

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/LunaY77/ello/server/pkg/errno"
)

// PeerConn represents a single connected host WebSocket session seen by the
// registry and bridge.
type PeerConn interface {
	ID() string
	DeviceID() string
	Role() string
	BoundHostID() string
	IsClosed() bool
	SendJSON(ctx context.Context, payload any) error
	Close(code int, reason string) error
}

// HostEventPayload carries structured metadata emitted on host_bridge lifecycle
// delta events (created, updated, deleted).
type HostEventPayload struct {
	HostID       string        `json:"host_id"`
	DisplayName  string        `json:"display_name,omitempty"`
	DeviceID     string        `json:"device_id,omitempty"`
	ConnectionID string        `json:"connection_id"`
	Capabilities []Capability  `json:"capabilities"`
	NodeKind     NodeKind      `json:"node_kind"`
	OS           string        `json:"os,omitempty"`
	Arch         string        `json:"arch,omitempty"`
	Transport    TransportKind `json:"transport"`
	ActiveJobs   int           `json:"active_jobs"`
	LeaseEpoch   int64         `json:"lease_epoch"`
	HasCDPWSURL  bool          `json:"has_cdp_ws_url"`
	Healthy      bool          `json:"healthy"`
}

// ToolDeltaEvent carries a redacted streaming execution chunk for session SSE.
type ToolDeltaEvent struct {
	SessionID  string         `json:"session_id"`
	RunID      string         `json:"run_id,omitempty"`
	Harness    string         `json:"harness,omitempty"`
	CallID     string         `json:"call_id"`
	HostID     string         `json:"host_id"`
	LeaseEpoch int64          `json:"lease_epoch"`
	Capability Capability     `json:"capability"`
	Action     string         `json:"action"`
	Seq        int            `json:"seq"`
	Stream     ExecStreamKind `json:"stream"`
	Data       string         `json:"data"`
}

// EventPublisher receives lifecycle and streaming events emitted by HostBridge.
type EventPublisher interface {
	PublishHostDelta(op string, info HostInfo, payload HostEventPayload)
	PublishToolDelta(ev ToolDeltaEvent)
}

type hostEntry struct {
	info            HostInfo
	conn            PeerConn
	lastHeartbeatAt time.Time
}

// RegistryOption customizes Registry construction.
type RegistryOption func(*Registry)

// WithRegistryClock overrides the clock used for heartbeat TTL and timestamps.
func WithRegistryClock(nowFn func() time.Time) RegistryOption {
	return func(r *Registry) {
		if nowFn != nil {
			r.nowFunc = nowFn
		}
	}
}

// Registry tracks active execution hosts, enforces host ownership and
// role/host_id binding, issues strictly monotonic lease_epoch values, and
// evaluates heartbeat liveness.
type Registry struct {
	cfg       Config
	publisher EventPublisher
	nowFunc   func() time.Time

	mu         sync.Mutex
	entries    map[string]*hostEntry
	connToHost map[string]string
	hostEpochs map[string]int64
}

// NewRegistry constructs a Registry with the given configuration and optional publisher.
func NewRegistry(cfg Config, publisher EventPublisher, opts ...RegistryOption) *Registry {
	r := &Registry{
		cfg:        cfg.normalized(),
		publisher:  publisher,
		nowFunc:    func() time.Time { return time.Now().UTC() },
		entries:    make(map[string]*hostEntry),
		connToHost: make(map[string]string),
		hostEpochs: make(map[string]int64),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(r)
		}
	}
	return r
}

// Config returns the normalized bridge configuration.
func (r *Registry) Config() Config {
	return r.cfg
}

type registerOutcome struct {
	staleRemoved []HostInfo
	switchedOld  *HostInfo
	replacedPrev *HostInfo
	registered   HostInfo
	lifecycleOp  string
}

// Register registers or refreshes a host under conn, assigning a strictly
// monotonic lease_epoch. It returns the new HostInfo and any replaced prior
// HostInfo for the same host_id so callers can fail superseded in-flight work.
func (r *Registry) Register(params RegisterParams, conn PeerConn) (HostInfo, *HostInfo, error) {
	if conn == nil {
		return HostInfo{}, nil, errors.New("peer connection is required")
	}
	if err := params.Validate(); err != nil {
		return HostInfo{}, nil, err
	}
	if err := validateBoundHostOwnership(params.HostID, conn); err != nil {
		return HostInfo{}, nil, err
	}

	r.mu.Lock()
	outcome, regErr := r.registerLocked(params, conn, r.nowFunc())
	r.mu.Unlock()

	for _, removed := range outcome.staleRemoved {
		r.publishHostEvent("deleted", removed)
	}
	if regErr != nil {
		return HostInfo{}, nil, regErr
	}
	if outcome.switchedOld != nil {
		r.publishHostEvent("deleted", *outcome.switchedOld)
	}
	r.publishHostEvent(outcome.lifecycleOp, outcome.registered)
	return cloneHostInfo(outcome.registered), outcome.replacedPrev, nil
}

func (r *Registry) registerLocked(params RegisterParams, conn PeerConn, now time.Time) (registerOutcome, error) {
	outcome := registerOutcome{
		staleRemoved: r.pruneStaleLocked(now),
	}
	existing := r.entries[params.HostID]
	if existing == nil && len(r.entries) >= r.cfg.MaxHosts {
		return outcome, fmt.Errorf("host registry capacity reached (%d)", r.cfg.MaxHosts)
	}
	if existing != nil && r.entryIsAliveLocked(existing, now) && existing.conn.ID() != conn.ID() {
		if err := verifyHostTakeoverAllowed(existing, conn); err != nil {
			return outcome, err
		}
	}

	if existing != nil {
		prevCopy := cloneHostInfo(existing.info)
		outcome.replacedPrev = &prevCopy
		if r.connToHost[existing.conn.ID()] == params.HostID {
			delete(r.connToHost, existing.conn.ID())
		}
	}

	// When the same connection switches to a new host_id, remove the previous
	// host entry and emit host_bridge.deleted for prev_host_id.
	if prevHostID, hadPrev := r.connToHost[conn.ID()]; hadPrev && prevHostID != params.HostID {
		if prevEntry, ok := r.entries[prevHostID]; ok && prevEntry.conn.ID() == conn.ID() {
			delete(r.entries, prevHostID)
			offline := cloneHostInfo(prevEntry.info)
			offline.Healthy = false
			outcome.switchedOld = &offline
		}
	}

	nextEpoch := r.hostEpochs[params.HostID] + 1
	r.hostEpochs[params.HostID] = nextEpoch

	registered := buildHostInfo(params, conn, nextEpoch, now)
	r.entries[params.HostID] = &hostEntry{
		info:            registered,
		conn:            conn,
		lastHeartbeatAt: now,
	}
	r.connToHost[conn.ID()] = params.HostID
	outcome.registered = registered
	outcome.lifecycleOp = "created"
	if existing != nil {
		outcome.lifecycleOp = "updated"
	}
	return outcome, nil
}

// Heartbeat updates liveness and optional metadata for an active host.
// Stale lease_epoch or superseded connection heartbeats are ignored without error.
func (r *Registry) Heartbeat(params HeartbeatParams, connID string) (HostInfo, bool, error) {
	if err := params.Validate(); err != nil {
		return HostInfo{}, false, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()

	entry, ok := r.entries[params.HostID]
	if !ok {
		return HostInfo{}, false, errno.ResourceNotFound.WithMessage("Host not found.")
	}
	if connID != "" && entry.conn.ID() != connID {
		return HostInfo{}, false, nil
	}
	if params.LeaseEpoch != nil && *params.LeaseEpoch != entry.info.LeaseEpoch {
		return HostInfo{}, false, nil
	}

	now := r.nowFunc()
	if len(params.Capabilities) > 0 {
		entry.info.Capabilities = dedupCapabilities(params.Capabilities)
	}
	if params.Lease != nil {
		entry.info.Lease = *params.Lease
	}
	if params.CDPWSURL != "" {
		entry.info.CDPWSURL = params.CDPWSURL
	} else if params.Lease != nil && params.Lease.CDPWSURL != "" {
		entry.info.CDPWSURL = params.Lease.CDPWSURL
	}
	if params.ActiveJobs != nil {
		entry.info.ActiveJobs = *params.ActiveJobs
	}
	entry.info.LastHeartbeatAt = formatUTCISO(now)
	entry.info.Healthy = !entry.conn.IsClosed()
	entry.lastHeartbeatAt = now
	return cloneHostInfo(entry.info), true, nil
}

// AdjustActiveJobs adds delta to active_jobs for hostID when leaseEpoch matches.
func (r *Registry) AdjustActiveJobs(hostID string, delta int, leaseEpoch int64) (int, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	entry, ok := r.entries[hostID]
	if !ok {
		return 0, false
	}
	if leaseEpoch > 0 && entry.info.LeaseEpoch != leaseEpoch {
		return 0, false
	}
	next := entry.info.ActiveJobs + delta
	if next < 0 {
		next = 0
	}
	entry.info.ActiveJobs = next
	return next, true
}

// Unregister removes hostID if connID and leaseEpoch (when specified) match the
// active entry, preventing stale connections from evicting a newer lease.
func (r *Registry) Unregister(hostID string, leaseEpoch *int64, connID string) (HostInfo, bool) {
	r.mu.Lock()
	entry, ok := r.entries[hostID]
	if !ok {
		r.mu.Unlock()
		return HostInfo{}, false
	}
	if connID != "" && entry.conn.ID() != connID {
		r.mu.Unlock()
		return HostInfo{}, false
	}
	if leaseEpoch != nil && *leaseEpoch != entry.info.LeaseEpoch {
		r.mu.Unlock()
		return HostInfo{}, false
	}
	delete(r.entries, hostID)
	if r.connToHost[entry.conn.ID()] == hostID {
		delete(r.connToHost, entry.conn.ID())
	}
	offline := cloneHostInfo(entry.info)
	offline.Healthy = false
	r.mu.Unlock()

	r.publishHostEvent("deleted", offline)
	return offline, true
}

// UnregisterByConnection removes the host currently owned by connID, if any.
func (r *Registry) UnregisterByConnection(connID string) (HostInfo, bool) {
	r.mu.Lock()
	hostID, ok := r.connToHost[connID]
	if ok {
		delete(r.connToHost, connID)
	}
	r.mu.Unlock()
	if !ok {
		return HostInfo{}, false
	}
	return r.Unregister(hostID, nil, connID)
}

// PruneStale removes all closed or heartbeat-expired hosts and emits deletion events.
func (r *Registry) PruneStale() []HostInfo {
	r.mu.Lock()
	removed := r.pruneStaleLocked(r.nowFunc())
	r.mu.Unlock()
	for _, info := range removed {
		r.publishHostEvent("deleted", info)
	}
	return removed
}

// Clear removes all active host entries during shutdown.
func (r *Registry) Clear() {
	r.mu.Lock()
	clear(r.entries)
	clear(r.connToHost)
	r.mu.Unlock()
}
