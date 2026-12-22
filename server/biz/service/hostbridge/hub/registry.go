package hub

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/LunaY77/ello/server/biz/service/hostbridge/protocol"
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
	HostID       string                 `json:"host_id"`
	DisplayName  string                 `json:"display_name,omitempty"`
	DeviceID     string                 `json:"device_id,omitempty"`
	ConnectionID string                 `json:"connection_id"`
	Capabilities []protocol.Capability  `json:"capabilities"`
	NodeKind     protocol.NodeKind      `json:"node_kind"`
	OS           string                 `json:"os,omitempty"`
	Arch         string                 `json:"arch,omitempty"`
	Transport    protocol.TransportKind `json:"transport"`
	ActiveJobs   int                    `json:"active_jobs"`
	LeaseEpoch   int64                  `json:"lease_epoch"`
	HasCDPWSURL  bool                   `json:"has_cdp_ws_url"`
	Healthy      bool                   `json:"healthy"`
}

// ToolDeltaEvent carries a redacted streaming execution chunk for session SSE.
type ToolDeltaEvent struct {
	SessionID  string                  `json:"session_id"`
	RunID      string                  `json:"run_id,omitempty"`
	Harness    string                  `json:"harness,omitempty"`
	CallID     string                  `json:"call_id"`
	HostID     string                  `json:"host_id"`
	LeaseEpoch int64                   `json:"lease_epoch"`
	Capability protocol.Capability     `json:"capability"`
	Action     string                  `json:"action"`
	Seq        int                     `json:"seq"`
	Stream     protocol.ExecStreamKind `json:"stream"`
	Data       string                  `json:"data"`
}

// EventPublisher receives lifecycle and streaming events emitted by HostBridge.
type EventPublisher interface {
	PublishHostDelta(op string, info protocol.HostInfo, payload HostEventPayload)
	PublishToolDelta(ev ToolDeltaEvent)
}

type hostEntry struct {
	info            protocol.HostInfo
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
//
// Concurrency invariant: mu protects entries, connToHost, and hostEpochs;
// EventPublisher callbacks are always invoked strictly after releasing mu.
type Registry struct {
	cfg       protocol.Config
	publisher EventPublisher
	nowFunc   func() time.Time

	mu         sync.Mutex
	entries    map[string]*hostEntry
	connToHost map[string]string
	hostEpochs map[string]int64
}

// NewRegistry constructs a Registry with the given configuration and optional publisher.
func NewRegistry(cfg protocol.Config, publisher EventPublisher, opts ...RegistryOption) *Registry {
	r := &Registry{
		cfg:        cfg.Normalized(),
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
func (r *Registry) Config() protocol.Config {
	return r.cfg
}

type registerOutcome struct {
	staleRemoved []protocol.HostInfo
	switchedOld  *protocol.HostInfo
	replacedPrev *protocol.HostInfo
	registered   protocol.HostInfo
	lifecycleOp  string
}

// Register registers or refreshes a host under conn, assigning a strictly
// monotonic lease_epoch. It returns the new HostInfo and any replaced prior
// HostInfo for the same host_id so callers can fail superseded in-flight work.
func (r *Registry) Register(params protocol.RegisterParams, conn PeerConn) (protocol.HostInfo, *protocol.HostInfo, error) {
	if conn == nil {
		return protocol.HostInfo{}, nil, errors.New("peer connection is required")
	}
	if err := params.Validate(); err != nil {
		return protocol.HostInfo{}, nil, err
	}
	if err := validateBoundHostOwnership(params.HostID, conn); err != nil {
		return protocol.HostInfo{}, nil, err
	}

	r.mu.Lock()
	outcome, regErr := r.registerLocked(params, conn, r.nowFunc())
	r.mu.Unlock()

	for _, removed := range outcome.staleRemoved {
		r.publishHostEvent("deleted", removed)
	}
	if regErr != nil {
		return protocol.HostInfo{}, nil, regErr
	}
	if outcome.switchedOld != nil {
		r.publishHostEvent("deleted", *outcome.switchedOld)
	}
	r.publishHostEvent(outcome.lifecycleOp, outcome.registered)
	return protocol.CloneHostInfo(outcome.registered), outcome.replacedPrev, nil
}

func (r *Registry) registerLocked(params protocol.RegisterParams, conn PeerConn, now time.Time) (registerOutcome, error) {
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
		prevCopy := protocol.CloneHostInfo(existing.info)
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
			offline := protocol.CloneHostInfo(prevEntry.info)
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
func (r *Registry) Heartbeat(params protocol.HeartbeatParams, connID string) (protocol.HostInfo, bool, error) {
	if err := params.Validate(); err != nil {
		return protocol.HostInfo{}, false, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()

	entry, ok := r.entries[params.HostID]
	if !ok {
		return protocol.HostInfo{}, false, errno.ResourceNotFound.WithMessage("Host not found.")
	}
	if connID != "" && entry.conn.ID() != connID {
		return protocol.HostInfo{}, false, nil
	}
	if params.LeaseEpoch != nil && *params.LeaseEpoch != entry.info.LeaseEpoch {
		return protocol.HostInfo{}, false, nil
	}

	now := r.nowFunc()
	if len(params.Capabilities) > 0 {
		entry.info.Capabilities = protocol.DedupCapabilities(params.Capabilities)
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
	entry.info.LastHeartbeatAt = protocol.FormatUTCISO(now)
	entry.info.Healthy = !entry.conn.IsClosed()
	entry.lastHeartbeatAt = now
	return protocol.CloneHostInfo(entry.info), true, nil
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
func (r *Registry) Unregister(hostID string, leaseEpoch *int64, connID string) (protocol.HostInfo, bool) {
	r.mu.Lock()
	entry, ok := r.entries[hostID]
	if !ok {
		r.mu.Unlock()
		return protocol.HostInfo{}, false
	}
	if connID != "" && entry.conn.ID() != connID {
		r.mu.Unlock()
		return protocol.HostInfo{}, false
	}
	if leaseEpoch != nil && *leaseEpoch != entry.info.LeaseEpoch {
		r.mu.Unlock()
		return protocol.HostInfo{}, false
	}
	delete(r.entries, hostID)
	if r.connToHost[entry.conn.ID()] == hostID {
		delete(r.connToHost, entry.conn.ID())
	}
	offline := protocol.CloneHostInfo(entry.info)
	offline.Healthy = false
	r.mu.Unlock()

	r.publishHostEvent("deleted", offline)
	return offline, true
}

// UnregisterByConnection removes the host currently owned by connID, if any.
func (r *Registry) UnregisterByConnection(connID string) (protocol.HostInfo, bool) {
	r.mu.Lock()
	hostID, ok := r.connToHost[connID]
	if ok {
		delete(r.connToHost, connID)
	}
	r.mu.Unlock()
	if !ok {
		return protocol.HostInfo{}, false
	}
	return r.Unregister(hostID, nil, connID)
}

// PruneStale removes all closed or heartbeat-expired hosts and emits deletion events.
func (r *Registry) PruneStale() []protocol.HostInfo {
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

// HostCount returns the number of currently alive registered hosts.
func (r *Registry) HostCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	now := r.nowFunc()
	count := 0
	for _, entry := range r.entries {
		if r.entryIsAliveLocked(entry, now) {
			count++
		}
	}
	return count
}

// CurrentLeaseEpoch returns the active lease_epoch for hostID, or (0, false) if offline.
func (r *Registry) CurrentLeaseEpoch(hostID string) (int64, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	entry, ok := r.entries[hostID]
	if !ok || !r.entryIsAliveLocked(entry, r.nowFunc()) {
		return 0, false
	}
	return entry.info.LeaseEpoch, true
}

// IsCurrentLease verifies that hostID is currently alive and bound to the
// expected leaseEpoch (when > 0) and connID (when non-empty).
func (r *Registry) IsCurrentLease(hostID string, leaseEpoch int64, connID string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	entry, ok := r.entries[hostID]
	if !ok || !r.entryIsAliveLocked(entry, r.nowFunc()) {
		return false
	}
	if connID != "" && entry.conn.ID() != connID {
		return false
	}
	if leaseEpoch > 0 && entry.info.LeaseEpoch != leaseEpoch {
		return false
	}
	return true
}

// IsConnectionStale reports whether the host bound to connID has exceeded its
// heartbeat timeout or closed its transport.
func (r *Registry) IsConnectionStale(connID string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	hostID, ok := r.connToHost[connID]
	if !ok {
		return false
	}
	entry, exists := r.entries[hostID]
	if !exists || entry.conn.ID() != connID {
		return false
	}
	return !r.entryIsAliveLocked(entry, r.nowFunc())
}

// Get returns a snapshot of hostID. When includeStale is false, expired or
// closed entries are omitted.
func (r *Registry) Get(hostID string, includeStale bool) (protocol.HostInfo, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	entry, ok := r.entries[hostID]
	if !ok {
		return protocol.HostInfo{}, false
	}
	alive := r.entryIsAliveLocked(entry, r.nowFunc())
	if !alive && !includeStale {
		return protocol.HostInfo{}, false
	}
	out := protocol.CloneHostInfo(entry.info)
	out.Healthy = alive
	return out, true
}

// GetConnection returns the live PeerConn for hostID when alive, plus its HostInfo.
func (r *Registry) GetConnection(hostID string) (protocol.HostInfo, PeerConn, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	entry, ok := r.entries[hostID]
	if !ok || !r.entryIsAliveLocked(entry, r.nowFunc()) {
		return protocol.HostInfo{}, nil, false
	}
	return protocol.CloneHostInfo(entry.info), entry.conn, true
}

// GetEntryIncludingStale returns the raw entry info and PeerConn even if stale,
// allowing atomic disconnect cleanup on call failure.
func (r *Registry) GetEntryIncludingStale(hostID string) (protocol.HostInfo, PeerConn, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	entry, ok := r.entries[hostID]
	if !ok {
		return protocol.HostInfo{}, nil, false
	}
	return protocol.CloneHostInfo(entry.info), entry.conn, true
}

// ListHosts returns registered hosts sorted by most recent heartbeat descending.
func (r *Registry) ListHosts(capability protocol.Capability, onlyAlive bool) []protocol.HostInfo {
	type timedHost struct {
		hb   time.Time
		info protocol.HostInfo
	}
	r.mu.Lock()
	now := r.nowFunc()
	items := make([]timedHost, 0, len(r.entries))
	for _, entry := range r.entries {
		alive := r.entryIsAliveLocked(entry, now)
		if onlyAlive && !alive {
			continue
		}
		info := protocol.CloneHostInfo(entry.info)
		info.Healthy = alive
		if capability != "" && !info.HasCapability(capability) {
			continue
		}
		items = append(items, timedHost{hb: entry.lastHeartbeatAt, info: info})
	}
	r.mu.Unlock()

	sort.Slice(items, func(i, j int) bool {
		if items[i].hb.Equal(items[j].hb) {
			return items[i].info.HostID < items[j].info.HostID
		}
		return items[i].hb.After(items[j].hb)
	})
	out := make([]protocol.HostInfo, len(items))
	for i := range items {
		out[i] = items[i].info
	}
	return out
}

// FindCapableHost selects a live host advertising capability. When
// strictPreferred is true and preferredHostID is non-empty, it never falls back
// to another host.
func (r *Registry) FindCapableHost(capability protocol.Capability, preferredHostID string, strictPreferred bool) (protocol.HostInfo, PeerConn, bool) {
	return r.FindCapableHostAny([]protocol.Capability{capability}, preferredHostID, strictPreferred)
}

// FindCapableHostAny selects a live host advertising at least one capability in
// capabilities. When strictPreferred is true and preferredHostID is non-empty,
// it never falls back to another host.
func (r *Registry) FindCapableHostAny(capabilities []protocol.Capability, preferredHostID string, strictPreferred bool) (protocol.HostInfo, PeerConn, bool) {
	if len(capabilities) == 0 {
		return protocol.HostInfo{}, nil, false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	now := r.nowFunc()
	if preferredHostID != "" {
		if entry, ok := r.entries[preferredHostID]; ok && r.entryIsAliveLocked(entry, now) && hasAnyCapability(entry.info, capabilities) {
			return protocol.CloneHostInfo(entry.info), entry.conn, true
		}
		if strictPreferred {
			return protocol.HostInfo{}, nil, false
		}
	}
	var best *hostEntry
	for _, entry := range r.entries {
		if !r.entryIsAliveLocked(entry, now) || !hasAnyCapability(entry.info, capabilities) {
			continue
		}
		if best == nil || entry.lastHeartbeatAt.After(best.lastHeartbeatAt) {
			best = entry
		}
	}
	if best == nil {
		return protocol.HostInfo{}, nil, false
	}
	return protocol.CloneHostInfo(best.info), best.conn, true
}

func hasAnyCapability(info protocol.HostInfo, capabilities []protocol.Capability) bool {
	for _, c := range capabilities {
		if info.HasCapability(c) {
			return true
		}
	}
	return false
}

func (r *Registry) entryIsAliveLocked(entry *hostEntry, now time.Time) bool {
	if entry == nil || entry.conn == nil || entry.conn.IsClosed() {
		return false
	}
	return now.Sub(entry.lastHeartbeatAt) <= r.cfg.HeartbeatTimeout
}

func (r *Registry) pruneStaleLocked(now time.Time) []protocol.HostInfo {
	var removed []protocol.HostInfo
	for hostID, entry := range r.entries {
		if r.entryIsAliveLocked(entry, now) {
			continue
		}
		delete(r.entries, hostID)
		if r.connToHost[entry.conn.ID()] == hostID {
			delete(r.connToHost, entry.conn.ID())
		}
		offline := protocol.CloneHostInfo(entry.info)
		offline.Healthy = false
		removed = append(removed, offline)
	}
	return removed
}

func (r *Registry) publishHostEvent(op string, info protocol.HostInfo) {
	if r.publisher == nil {
		return
	}
	r.publisher.PublishHostDelta(op, info, HostEventPayload{
		HostID:       info.HostID,
		DisplayName:  info.DisplayName,
		DeviceID:     info.DeviceID,
		ConnectionID: info.ConnectionID,
		Capabilities: append([]protocol.Capability(nil), info.Capabilities...),
		NodeKind:     info.NodeKind,
		OS:           info.OS,
		Arch:         info.Arch,
		Transport:    info.Transport,
		ActiveJobs:   info.ActiveJobs,
		LeaseEpoch:   info.LeaseEpoch,
		HasCDPWSURL:  info.CDPWSURL != "",
		Healthy:      info.Healthy,
	})
}

func isExecutionNodeRole(role string) bool {
	norm := strings.ToLower(strings.TrimSpace(role))
	return norm == "execution_node" || norm == "remote_node"
}

func validateBoundHostOwnership(hostID string, conn PeerConn) error {
	if isExecutionNodeRole(conn.Role()) && conn.BoundHostID() != "" && hostID != conn.BoundHostID() {
		return fmt.Errorf("execution node is bound to host_id %q and cannot register %q", conn.BoundHostID(), hostID)
	}
	return nil
}

// verifyHostTakeoverAllowed prevents a remote execution_node from hijacking an
// online local_admin host (device_id == "") or another paired device's host_id.
func verifyHostTakeoverAllowed(existing *hostEntry, incoming PeerConn) error {
	if existing.info.DeviceID != incoming.DeviceID() {
		return fmt.Errorf("host %q is already owned by another active device", existing.info.HostID)
	}
	if isExecutionNodeRole(incoming.Role()) && !isExecutionNodeRole(existing.conn.Role()) {
		return fmt.Errorf("execution node cannot hijack host %q owned by %s", existing.info.HostID, existing.conn.Role())
	}
	return nil
}

func buildHostInfo(params protocol.RegisterParams, conn PeerConn, leaseEpoch int64, now time.Time) protocol.HostInfo {
	nowISO := protocol.FormatUTCISO(now)
	displayName := params.DisplayName
	if displayName == "" {
		displayName = params.HostID
	}
	nodeKind := params.NodeKind
	if nodeKind == "" {
		nodeKind = protocol.NodeKindDesktop
	}
	transport := params.Transport
	if transport == "" {
		transport = protocol.TransportDirect
	}
	return protocol.HostInfo{
		HostID:          params.HostID,
		ConnectionID:    conn.ID(),
		Capabilities:    protocol.DedupCapabilities(params.Capabilities),
		CDPWSURL:        params.EffectiveCDPWSURL(),
		Lease:           params.Lease,
		ConnectedAt:     nowISO,
		LastHeartbeatAt: nowISO,
		Healthy:         true,
		DisplayName:     displayName,
		DeviceID:        conn.DeviceID(),
		NodeKind:        nodeKind,
		OS:              params.EffectiveOS(),
		Arch:            params.Arch,
		Transport:       transport,
		ActiveJobs:      0,
		LeaseEpoch:      leaseEpoch,
	}
}
