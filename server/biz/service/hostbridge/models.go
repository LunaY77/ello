// Package hostbridge implements multi-host federation, bidirectional JSON-RPC 2.0
// bridging, streaming remote execution, artifact storage, and the stateless
// execution node runtime.
package hostbridge

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Protocol, timeout, capacity, and artifact size defaults.
const (
	DefaultHeartbeatInterval      = 15 * time.Second
	DefaultHeartbeatTimeout       = 45 * time.Second
	DefaultRPCTimeout             = 30 * time.Second
	DefaultMaxInlineArtifactBytes = 256 * 1024
	DefaultMaxUploadArtifactBytes = 50 * 1024 * 1024
	DefaultMaxHosts               = 16
	DefaultChannel                = "host_bridge"
	LocalFSReadMaxBytes           = 50 * 1024 * 1024
	HostDisconnectedErrorCode     = "HOST_DISCONNECTED"

	// JSON-RPC 2.0 standard error codes.
	JSONRPCInvalidRequest = -32600
	JSONRPCMethodNotFound = -32601
	JSONRPCInvalidParams  = -32602
	JSONRPCInternalError  = -32603
)

// Capability identifies an execution capability advertised by a connected host.
type Capability string

// Supported host execution capabilities.
const (
	CapabilityWebviewBrowser     Capability = "webview_browser"
	CapabilityDesignMode         Capability = "design_mode"
	CapabilityMacOSComputerUse   Capability = "macos_computer_use"
	CapabilityLinuxShell         Capability = "linux_shell"
	CapabilityDockerOps          Capability = "docker_ops"
	CapabilityLocalGit           Capability = "local_git"
	CapabilityLocalFS            Capability = "local_fs"
	CapabilityWindowsComputerUse Capability = "windows_computer_use"
)

var knownCapabilities = map[Capability]struct{}{
	CapabilityWebviewBrowser:     {},
	CapabilityDesignMode:         {},
	CapabilityMacOSComputerUse:   {},
	CapabilityLinuxShell:         {},
	CapabilityDockerOps:          {},
	CapabilityLocalGit:           {},
	CapabilityLocalFS:            {},
	CapabilityWindowsComputerUse: {},
}

// IsValidCapability reports whether c is a recognized host capability.
func IsValidCapability(c Capability) bool {
	_, ok := knownCapabilities[c]
	return ok
}

// KnownCapabilities returns all supported capabilities in deterministic order.
func KnownCapabilities() []Capability {
	return []Capability{
		CapabilityDesignMode,
		CapabilityDockerOps,
		CapabilityLinuxShell,
		CapabilityLocalFS,
		CapabilityLocalGit,
		CapabilityMacOSComputerUse,
		CapabilityWebviewBrowser,
		CapabilityWindowsComputerUse,
	}
}

// NodeKind distinguishes desktop hosts from headless execution nodes.
type NodeKind string

// Supported host node kinds.
const (
	NodeKindDesktop      NodeKind = "desktop"
	NodeKindHeadlessNode NodeKind = "headless_node"
)

// TransportKind identifies the underlying bridge transport mode.
type TransportKind string

// Supported bridge transport modes.
const (
	TransportDirect TransportKind = "direct"
	TransportRelay  TransportKind = "relay"
)

// BrowserRouteTarget identifies where a browser action will execute.
type BrowserRouteTarget string

// Supported browser execution route targets.
const (
	BrowserTargetDesktop  BrowserRouteTarget = "desktop"
	BrowserTargetHeadless BrowserRouteTarget = "headless"
)

// Config configures the host registry and bridge runtime.
type Config struct {
	HeartbeatTimeout time.Duration
	RPCTimeout       time.Duration
	MaxHosts         int
	Channel          string
	MaxArtifactBytes int64
}

// DefaultConfig returns a Config populated with production defaults.
func DefaultConfig() Config {
	return Config{
		HeartbeatTimeout: DefaultHeartbeatTimeout,
		RPCTimeout:       DefaultRPCTimeout,
		MaxHosts:         DefaultMaxHosts,
		Channel:          DefaultChannel,
		MaxArtifactBytes: DefaultMaxUploadArtifactBytes,
	}
}

func (c Config) normalized() Config {
	out := c
	if out.HeartbeatTimeout <= 0 {
		out.HeartbeatTimeout = DefaultHeartbeatTimeout
	}
	if out.RPCTimeout <= 0 {
		out.RPCTimeout = DefaultRPCTimeout
	}
	if out.MaxHosts < 1 {
		out.MaxHosts = DefaultMaxHosts
	}
	if strings.TrimSpace(out.Channel) == "" {
		out.Channel = DefaultChannel
	}
	if out.MaxArtifactBytes < 1 {
		out.MaxArtifactBytes = DefaultMaxUploadArtifactBytes
	}
	return out
}

// LeaseMetadata holds desktop CDP lease details and host runtime metadata.
type LeaseMetadata struct {
	LeaseID         string          `json:"lease_id,omitempty"`
	CDPWSURL        string          `json:"cdp_ws_url,omitempty"`
	CDPTokenHeader  string          `json:"cdp_token_header,omitempty"`
	ElectronVersion string          `json:"electron_version,omitempty"`
	Platform        string          `json:"platform,omitempty"`
	AppVersion      string          `json:"app_version,omitempty"`
	Metadata        json.RawMessage `json:"metadata,omitempty"`
}

// Validate checks CDP URL syntax and rejects forbidden metadata keys.
func (m LeaseMetadata) Validate() error {
	if m.CDPWSURL != "" && !isWSURL(m.CDPWSURL) {
		return errors.New("lease.cdp_ws_url must start with 'ws://' or 'wss://'")
	}
	if len(m.Metadata) > 0 {
		if err := validateOptionalMetadataObject(m.Metadata); err != nil {
			return err
		}
	}
	return nil
}

// RegisterParams is the JSON-RPC payload sent by hosts on host.register.
type RegisterParams struct {
	HostID       string        `json:"host_id"`
	Capabilities []Capability  `json:"capabilities"`
	CDPWSURL     string        `json:"cdp_ws_url,omitempty"`
	Lease        LeaseMetadata `json:"lease,omitempty"`
	Platform     string        `json:"platform,omitempty"`
	ShellVersion string        `json:"shell_version,omitempty"`
	DisplayName  string        `json:"display_name,omitempty"`
	NodeKind     NodeKind      `json:"node_kind,omitempty"`
	OS           string        `json:"os,omitempty"`
	Arch         string        `json:"arch,omitempty"`
	Transport    TransportKind `json:"transport,omitempty"`
}

// Validate validates host registration fields and capability names.
func (p RegisterParams) Validate() error {
	if _, err := ValidateSafeHostID(p.HostID); err != nil {
		return err
	}
	if len(p.Capabilities) == 0 {
		return errors.New("capabilities must contain at least one capability")
	}
	for _, capName := range p.Capabilities {
		if !IsValidCapability(capName) {
			return fmt.Errorf("unsupported host capability %q", capName)
		}
	}
	if p.CDPWSURL != "" && !isWSURL(p.CDPWSURL) {
		return errors.New("cdp_ws_url must start with 'ws://' or 'wss://'")
	}
	if err := p.Lease.Validate(); err != nil {
		return err
	}
	if p.NodeKind != "" && p.NodeKind != NodeKindDesktop && p.NodeKind != NodeKindHeadlessNode {
		return fmt.Errorf("unsupported node_kind %q", p.NodeKind)
	}
	if p.Transport != "" && p.Transport != TransportDirect && p.Transport != TransportRelay {
		return fmt.Errorf("unsupported transport %q", p.Transport)
	}
	if len(p.DisplayName) > 128 || len(p.Platform) > 64 || len(p.ShellVersion) > 64 || len(p.OS) > 64 || len(p.Arch) > 64 {
		return errors.New("host registration metadata field exceeds maximum length")
	}
	return nil
}

// EffectiveCDPWSURL returns the active CDP WebSocket URL, preferring the top-level field.
func (p RegisterParams) EffectiveCDPWSURL() string {
	if p.CDPWSURL != "" {
		return p.CDPWSURL
	}
	return p.Lease.CDPWSURL
}

// EffectiveOS returns the normalized OS label from explicit OS or platform fallbacks.
func (p RegisterParams) EffectiveOS() string {
	if p.OS != "" {
		return p.OS
	}
	if p.Platform != "" {
		return p.Platform
	}
	return p.Lease.Platform
}

// RegisterResult is returned to the host after successful host.register.
type RegisterResult struct {
	HostID       string        `json:"host_id"`
	ConnectionID string        `json:"connection_id"`
	Capabilities []Capability  `json:"capabilities"`
	Status       string        `json:"status"`
	ConnectedAt  string        `json:"connected_at"`
	LeaseEpoch   int64         `json:"lease_epoch"`
	NodeKind     NodeKind      `json:"node_kind"`
	Transport    TransportKind `json:"transport"`
}

// HeartbeatParams is the JSON-RPC payload sent on host.heartbeat.
type HeartbeatParams struct {
	HostID         string         `json:"host_id"`
	LeaseEpoch     *int64         `json:"lease_epoch,omitempty"`
	Capabilities   []Capability   `json:"capabilities,omitempty"`
	CDPWSURL       string         `json:"cdp_ws_url,omitempty"`
	Lease          *LeaseMetadata `json:"lease,omitempty"`
	ActiveTabCount *int           `json:"active_tab_count,omitempty"`
	ActiveJobs     *int           `json:"active_jobs,omitempty"`
	At             string         `json:"at,omitempty"`
}

// Validate checks host.heartbeat parameter bounds and capability values.
func (p HeartbeatParams) Validate() error {
	if _, err := ValidateSafeHostID(p.HostID); err != nil {
		return err
	}
	if p.LeaseEpoch != nil && *p.LeaseEpoch < 1 {
		return errors.New("lease_epoch must be >= 1")
	}
	for _, capName := range p.Capabilities {
		if !IsValidCapability(capName) {
			return fmt.Errorf("unsupported host capability %q", capName)
		}
	}
	if p.CDPWSURL != "" && !isWSURL(p.CDPWSURL) {
		return errors.New("cdp_ws_url must start with 'ws://' or 'wss://'")
	}
	if p.Lease != nil {
		if err := p.Lease.Validate(); err != nil {
			return err
		}
	}
	if p.ActiveTabCount != nil && *p.ActiveTabCount < 0 {
		return errors.New("active_tab_count must be >= 0")
	}
	if p.ActiveJobs != nil && *p.ActiveJobs < 0 {
		return errors.New("active_jobs must be >= 0")
	}
	return nil
}

// HeartbeatResult is returned by host.heartbeat.
type HeartbeatResult struct {
	OK              bool   `json:"ok"`
	Ignored         bool   `json:"ignored,omitempty"`
	Reason          string `json:"reason,omitempty"`
	HostID          string `json:"host_id"`
	LeaseEpoch      int64  `json:"lease_epoch,omitempty"`
	LastHeartbeatAt string `json:"last_heartbeat_at,omitempty"`
}

// UnregisterParams is the JSON-RPC payload sent on host.unregister.
type UnregisterParams struct {
	HostID     string `json:"host_id"`
	LeaseEpoch *int64 `json:"lease_epoch,omitempty"`
	Reason     string `json:"reason,omitempty"`
}

// Validate checks host.unregister parameters.
func (p UnregisterParams) Validate() error {
	if _, err := ValidateSafeHostID(p.HostID); err != nil {
		return err
	}
	if p.LeaseEpoch != nil && *p.LeaseEpoch < 1 {
		return errors.New("lease_epoch must be >= 1")
	}
	return nil
}

// UnregisterResult is returned by host.unregister.
type UnregisterResult struct {
	OK         bool   `json:"ok"`
	Ignored    bool   `json:"ignored,omitempty"`
	Reason     string `json:"reason,omitempty"`
	HostID     string `json:"host_id"`
	LeaseEpoch int64  `json:"lease_epoch,omitempty"`
}

// HostInfo is an immutable snapshot of a registered execution host.
type HostInfo struct {
	HostID          string        `json:"host_id"`
	ConnectionID    string        `json:"connection_id"`
	Capabilities    []Capability  `json:"capabilities"`
	CDPWSURL        string        `json:"cdp_ws_url,omitempty"`
	Lease           LeaseMetadata `json:"lease"`
	ConnectedAt     string        `json:"connected_at"`
	LastHeartbeatAt string        `json:"last_heartbeat_at"`
	Healthy         bool          `json:"healthy"`
	DisplayName     string        `json:"display_name,omitempty"`
	DeviceID        string        `json:"device_id,omitempty"`
	NodeKind        NodeKind      `json:"node_kind"`
	OS              string        `json:"os,omitempty"`
	Arch            string        `json:"arch,omitempty"`
	Transport       TransportKind `json:"transport"`
	ActiveJobs      int           `json:"active_jobs"`
	LeaseEpoch      int64         `json:"lease_epoch"`
}

// HasCapability reports whether h advertises capability c.
func (h HostInfo) HasCapability(c Capability) bool {
	for _, item := range h.Capabilities {
		if item == c {
			return true
		}
	}
	return false
}

// HostListResponse is the HTTP payload returned by GET /v1/hosts.
type HostListResponse struct {
	Items []HostInfo `json:"items"`
}

// ArtifactUploadResponse is the HTTP 201 payload returned by POST /v1/hosts/:host_id/artifacts.
type ArtifactUploadResponse struct {
	ArtifactID string `json:"artifact_id"`
	SHA256     string `json:"sha256"`
	SizeBytes  int64  `json:"size_bytes"`
	MimeType   string `json:"mime_type"`
}

// ArtifactUploadPathParams binds the host_id path parameter for artifact uploads.
type ArtifactUploadPathParams struct {
	HostID string `path:"host_id"`
}

// RouteDecision describes where a browser request will be dispatched.
type RouteDecision struct {
	Target   BrowserRouteTarget `json:"target"`
	HostID   string             `json:"host_id,omitempty"`
	CDPWSURL string             `json:"cdp_ws_url,omitempty"`
	Reason   string             `json:"reason"`
}

func isWSURL(raw string) bool {
	return strings.HasPrefix(raw, "ws://") || strings.HasPrefix(raw, "wss://")
}
