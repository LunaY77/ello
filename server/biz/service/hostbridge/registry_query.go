package hostbridge

import (
	"fmt"
	"sort"
	"strings"
	"time"
)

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
func (r *Registry) Get(hostID string, includeStale bool) (HostInfo, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	entry, ok := r.entries[hostID]
	if !ok {
		return HostInfo{}, false
	}
	alive := r.entryIsAliveLocked(entry, r.nowFunc())
	if !alive && !includeStale {
		return HostInfo{}, false
	}
	out := cloneHostInfo(entry.info)
	out.Healthy = alive
	return out, true
}

// GetConnection returns the live PeerConn for hostID when alive, plus its HostInfo.
func (r *Registry) GetConnection(hostID string) (HostInfo, PeerConn, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	entry, ok := r.entries[hostID]
	if !ok || !r.entryIsAliveLocked(entry, r.nowFunc()) {
		return HostInfo{}, nil, false
	}
	return cloneHostInfo(entry.info), entry.conn, true
}

// GetEntryIncludingStale returns the raw entry info and PeerConn even if stale,
// allowing atomic disconnect cleanup on call failure.
func (r *Registry) GetEntryIncludingStale(hostID string) (HostInfo, PeerConn, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	entry, ok := r.entries[hostID]
	if !ok {
		return HostInfo{}, nil, false
	}
	return cloneHostInfo(entry.info), entry.conn, true
}

// ListHosts returns registered hosts sorted by most recent heartbeat descending.
func (r *Registry) ListHosts(capability Capability, onlyAlive bool) []HostInfo {
	type timedHost struct {
		hb   time.Time
		info HostInfo
	}
	r.mu.Lock()
	now := r.nowFunc()
	items := make([]timedHost, 0, len(r.entries))
	for _, entry := range r.entries {
		alive := r.entryIsAliveLocked(entry, now)
		if onlyAlive && !alive {
			continue
		}
		info := cloneHostInfo(entry.info)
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
	out := make([]HostInfo, len(items))
	for i := range items {
		out[i] = items[i].info
	}
	return out
}

// FindCapableHost selects a live host advertising capability. When
// strictPreferred is true and preferredHostID is non-empty, it never falls back
// to another host.
func (r *Registry) FindCapableHost(capability Capability, preferredHostID string, strictPreferred bool) (HostInfo, PeerConn, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	now := r.nowFunc()
	if preferredHostID != "" {
		if entry, ok := r.entries[preferredHostID]; ok && r.entryIsAliveLocked(entry, now) && entry.info.HasCapability(capability) {
			return cloneHostInfo(entry.info), entry.conn, true
		}
		if strictPreferred {
			return HostInfo{}, nil, false
		}
	}
	var best *hostEntry
	for _, entry := range r.entries {
		if !r.entryIsAliveLocked(entry, now) || !entry.info.HasCapability(capability) {
			continue
		}
		if best == nil || entry.lastHeartbeatAt.After(best.lastHeartbeatAt) {
			best = entry
		}
	}
	if best == nil {
		return HostInfo{}, nil, false
	}
	return cloneHostInfo(best.info), best.conn, true
}

func (r *Registry) entryIsAliveLocked(entry *hostEntry, now time.Time) bool {
	if entry == nil || entry.conn == nil || entry.conn.IsClosed() {
		return false
	}
	return now.Sub(entry.lastHeartbeatAt) <= r.cfg.HeartbeatTimeout
}

func (r *Registry) pruneStaleLocked(now time.Time) []HostInfo {
	var removed []HostInfo
	for hostID, entry := range r.entries {
		if r.entryIsAliveLocked(entry, now) {
			continue
		}
		delete(r.entries, hostID)
		if r.connToHost[entry.conn.ID()] == hostID {
			delete(r.connToHost, entry.conn.ID())
		}
		offline := cloneHostInfo(entry.info)
		offline.Healthy = false
		removed = append(removed, offline)
	}
	return removed
}

func (r *Registry) publishHostEvent(op string, info HostInfo) {
	if r.publisher == nil {
		return
	}
	r.publisher.PublishHostDelta(op, info, HostEventPayload{
		HostID:       info.HostID,
		DisplayName:  info.DisplayName,
		DeviceID:     info.DeviceID,
		ConnectionID: info.ConnectionID,
		Capabilities: append([]Capability(nil), info.Capabilities...),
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

func buildHostInfo(params RegisterParams, conn PeerConn, leaseEpoch int64, now time.Time) HostInfo {
	nowISO := formatUTCISO(now)
	displayName := params.DisplayName
	if displayName == "" {
		displayName = params.HostID
	}
	nodeKind := params.NodeKind
	if nodeKind == "" {
		nodeKind = NodeKindDesktop
	}
	transport := params.Transport
	if transport == "" {
		transport = TransportDirect
	}
	return HostInfo{
		HostID:          params.HostID,
		ConnectionID:    conn.ID(),
		Capabilities:    dedupCapabilities(params.Capabilities),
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

func dedupCapabilities(caps []Capability) []Capability {
	seen := make(map[Capability]struct{}, len(caps))
	out := make([]Capability, 0, len(caps))
	for _, c := range caps {
		if _, ok := seen[c]; ok {
			continue
		}
		seen[c] = struct{}{}
		out = append(out, c)
	}
	return out
}

func cloneHostInfo(in HostInfo) HostInfo {
	out := in
	if in.Capabilities != nil {
		out.Capabilities = append([]Capability(nil), in.Capabilities...)
	}
	return out
}

func formatUTCISO(t time.Time) string {
	return t.UTC().Format("2006-01-02T15:04:05.000Z")
}
