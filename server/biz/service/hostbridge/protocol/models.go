// Package protocol defines the shared wire contracts, JSON-RPC 2.0 envelopes,
// capability constants, strict JSON decoders, path safety wrappers, and
// bidirectional execution policies shared by the control-plane hostbridge/hub
// and the stateless execution runtime hostbridge/node.
//
// This package must remain free of database, HTTP server, and control-plane
// state dependencies so cmd/ello-node stays strictly stateless.
package protocol

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"mime"
	"strconv"
	"strings"
	"time"

	"github.com/LunaY77/ello/server/pkg/errno"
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

// ComputerUseCapabilities returns the ordered desktop computer-use capabilities
// supported across platforms.
func ComputerUseCapabilities() []Capability {
	return []Capability{
		CapabilityMacOSComputerUse,
		CapabilityWindowsComputerUse,
	}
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

// DedupCapabilities preserves first-seen order while removing duplicate entries.
func DedupCapabilities(caps []Capability) []Capability {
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

// FormatUTCISO formats t using millisecond UTC RFC 3339 precision for wire frames.
func FormatUTCISO(t time.Time) string {
	return t.UTC().Format("2006-01-02T15:04:05.000Z")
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

// Normalized returns a copy of c with zero or negative fields populated with safe defaults.
func (c Config) Normalized() Config {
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
		if err := ValidateOptionalMetadataObject(m.Metadata); err != nil {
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

// CloneHostInfo returns a shallow copy of in with an isolated Capabilities slice.
func CloneHostInfo(in HostInfo) HostInfo {
	out := in
	if in.Capabilities != nil {
		out.Capabilities = append([]Capability(nil), in.Capabilities...)
	}
	return out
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

// ExecStreamKind classifies a streaming output chunk from a remote execution.
type ExecStreamKind string

// Supported remote execution output stream kinds.
const (
	ExecStreamStdout   ExecStreamKind = "stdout"
	ExecStreamStderr   ExecStreamKind = "stderr"
	ExecStreamProgress ExecStreamKind = "progress"
)

// ExecStatus represents the terminal outcome of a remote execution call.
type ExecStatus string

// Supported terminal remote execution statuses.
const (
	ExecStatusOK        ExecStatus = "ok"
	ExecStatusError     ExecStatus = "error"
	ExecStatusCancelled ExecStatus = "cancelled"
	ExecStatusTimeout   ExecStatus = "timeout"
)

// ExecCancelStatus reports the outcome of an idempotent cancel request.
type ExecCancelStatus string

// Supported remote execution cancellation statuses.
const (
	ExecCancelCancelling ExecCancelStatus = "cancelling"
	ExecCancelOK         ExecCancelStatus = "ok"
	ExecCancelError      ExecCancelStatus = "error"
	ExecCancelCancelled  ExecCancelStatus = "cancelled"
	ExecCancelTimeout    ExecCancelStatus = "timeout"
	ExecCancelNotFound   ExecCancelStatus = "not_found"
)

// ExecArtifactRef represents an artifact produced by a remote execution.
// Small artifacts (<= 256 KiB) may be inlined via Base64; larger artifacts
// must be uploaded over HTTP and referenced by ArtifactID.
type ExecArtifactRef struct {
	Name         string `json:"name"`
	MimeType     string `json:"mime_type"`
	SizeBytes    int64  `json:"size_bytes"`
	ArtifactID   string `json:"artifact_id,omitempty"`
	InlineBase64 string `json:"inline_base64,omitempty"`
	SHA256       string `json:"sha256,omitempty"`
}

// Validate enforces the 256 KiB inline ceiling and strict Base64 integrity.
func (r ExecArtifactRef) Validate() error {
	if strings.TrimSpace(r.Name) == "" || len(r.Name) > 255 {
		return errors.New("artifact name must be 1..255 characters")
	}
	if r.SizeBytes < 0 {
		return errors.New("artifact size_bytes must be >= 0")
	}
	if r.ArtifactID == "" && r.InlineBase64 == "" {
		return errors.New("artifact ref requires either artifact_id or inline_base64")
	}
	if r.SHA256 != "" && len(r.SHA256) != 64 {
		return errors.New("artifact sha256 must be 64 hex characters")
	}
	if r.InlineBase64 != "" {
		if r.SizeBytes > DefaultMaxInlineArtifactBytes {
			return fmt.Errorf("artifact exceeds inline limit (%d bytes); upload via HTTP instead", DefaultMaxInlineArtifactBytes)
		}
		decoded, err := base64.StdEncoding.DecodeString(r.InlineBase64)
		if err != nil {
			return errors.New("inline_base64 must be valid Base64")
		}
		if len(decoded) > DefaultMaxInlineArtifactBytes {
			return fmt.Errorf("decoded inline_base64 exceeds inline limit (%d bytes)", DefaultMaxInlineArtifactBytes)
		}
	}
	return nil
}

// NormalizeArtifactMimeType parses Content-Type using stdlib mime.ParseMediaType
// and falls back to application/octet-stream when empty, malformed, or missing
// a type/subtype slash separator.
func NormalizeArtifactMimeType(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "application/octet-stream"
	}
	mediaType, _, err := mime.ParseMediaType(trimmed)
	if err != nil || mediaType == "" || len(mediaType) > 129 {
		return "application/octet-stream"
	}
	typePart, subPart, ok := strings.Cut(mediaType, "/")
	if !ok || typePart == "" || subPart == "" || len(typePart) > 64 || len(subPart) > 64 {
		return "application/octet-stream"
	}
	return mediaType
}

// ShouldInlineArtifact reports whether an artifact of sizeBytes fits within the
// inline JSON-RPC ceiling.
func ShouldInlineArtifact(sizeBytes, maxInlineBytes int) (bool, error) {
	if sizeBytes < 0 {
		return false, errors.New("size_bytes must be non-negative")
	}
	if maxInlineBytes < 0 {
		return false, errors.New("max_inline_bytes must be non-negative")
	}
	return sizeBytes <= maxInlineBytes, nil
}

// BuildInlineArtifactRef encodes a small artifact (<= maxInlineBytes) into a
// SHA-256-verified ExecArtifactRef.
func BuildInlineArtifactRef(name string, data []byte, mimeType string, maxInlineBytes int) (ExecArtifactRef, error) {
	if maxInlineBytes > DefaultMaxInlineArtifactBytes {
		maxInlineBytes = DefaultMaxInlineArtifactBytes
	}
	ok, err := ShouldInlineArtifact(len(data), maxInlineBytes)
	if err != nil {
		return ExecArtifactRef{}, err
	}
	if !ok {
		return ExecArtifactRef{}, fmt.Errorf(
			"artifact %q (%d bytes) exceeds inline limit (%d bytes); upload via HTTP instead",
			name,
			len(data),
			maxInlineBytes,
		)
	}
	sum := sha256.Sum256(data)
	return ExecArtifactRef{
		Name:         name,
		MimeType:     NormalizeArtifactMimeType(mimeType),
		SizeBytes:    int64(len(data)),
		InlineBase64: base64.StdEncoding.EncodeToString(data),
		SHA256:       hex.EncodeToString(sum[:]),
	}, nil
}

// ExecArgs holds strongly-typed execution arguments for host.exec.start.
type ExecArgs struct {
	Argv      []string `json:"argv,omitempty"`
	ExtraArgs []string `json:"extra_args,omitempty"`
	Command   string   `json:"command,omitempty"`
	Path      string   `json:"path,omitempty"`
	MimeType  string   `json:"mime_type,omitempty"`
}

// ExecStartParams is the server-to-node host.exec.start JSON-RPC payload.
type ExecStartParams struct {
	CallID         string            `json:"call_id"`
	IdempotencyKey string            `json:"idempotency_key"`
	Capability     Capability        `json:"capability"`
	Action         string            `json:"action"`
	Args           ExecArgs          `json:"args"`
	Cwd            string            `json:"cwd,omitempty"`
	EnvOverrides   map[string]string `json:"env_overrides,omitempty"`
	TimeoutSec     float64           `json:"timeout_sec,omitempty"`
	Stream         *bool             `json:"stream,omitempty"`
	MaxInlineBytes *int              `json:"max_inline_bytes,omitempty"`
}

// ShouldStream reports whether streaming chunks are enabled (default true).
func (p ExecStartParams) ShouldStream() bool {
	if p.Stream == nil {
		return true
	}
	return *p.Stream
}

// EffectiveMaxInlineBytes returns the clamped inline artifact ceiling.
func (p ExecStartParams) EffectiveMaxInlineBytes() int {
	if p.MaxInlineBytes == nil {
		return DefaultMaxInlineArtifactBytes
	}
	if *p.MaxInlineBytes < 0 {
		return 0
	}
	if *p.MaxInlineBytes > DefaultMaxInlineArtifactBytes {
		return DefaultMaxInlineArtifactBytes
	}
	return *p.MaxInlineBytes
}

// EffectiveTimeout returns the bounded execution timeout duration.
func (p ExecStartParams) EffectiveTimeout() time.Duration {
	if p.TimeoutSec <= 0 {
		return 60 * time.Second
	}
	return time.Duration(p.TimeoutSec * float64(time.Second))
}

// Validate checks basic ExecStartParams bounds.
func (p ExecStartParams) Validate() error {
	if strings.TrimSpace(p.CallID) == "" || len(p.CallID) > 128 {
		return errors.New("call_id must be 1..128 characters")
	}
	if strings.TrimSpace(p.IdempotencyKey) == "" || len(p.IdempotencyKey) > 128 {
		return errors.New("idempotency_key must be 1..128 characters")
	}
	if !IsValidCapability(p.Capability) {
		return fmt.Errorf("unsupported capability %q", p.Capability)
	}
	if strings.TrimSpace(p.Action) == "" || len(p.Action) > 128 {
		return errors.New("action must be 1..128 characters")
	}
	if p.TimeoutSec < 0 || p.TimeoutSec > 3600 {
		return errors.New("timeout_sec must be in (0, 3600]")
	}
	if p.MaxInlineBytes != nil && (*p.MaxInlineBytes < 0 || *p.MaxInlineBytes > DefaultMaxInlineArtifactBytes) {
		return fmt.Errorf("max_inline_bytes must be in [0, %d]", DefaultMaxInlineArtifactBytes)
	}
	return nil
}

// ExecStartResult is returned by the node on host.exec.start.
type ExecStartResult struct {
	Accepted     bool `json:"accepted"`
	PIDGroup     *int `json:"pid_group,omitempty"`
	Deduplicated bool `json:"deduplicated"`
}

// ExecChunkParams is the node-to-server streaming output notification payload.
type ExecChunkParams struct {
	CallID     string         `json:"call_id"`
	LeaseEpoch int64          `json:"lease_epoch"`
	Seq        int            `json:"seq"`
	Stream     ExecStreamKind `json:"stream"`
	Data       string         `json:"data"`
}

// Validate checks chunk notification fields.
func (p ExecChunkParams) Validate() error {
	if strings.TrimSpace(p.CallID) == "" || len(p.CallID) > 128 {
		return errors.New("call_id must be 1..128 characters")
	}
	if p.LeaseEpoch < 1 || p.Seq < 1 {
		return errors.New("lease_epoch and seq must be >= 1")
	}
	switch p.Stream {
	case ExecStreamStdout, ExecStreamStderr, ExecStreamProgress:
		return nil
	default:
		return fmt.Errorf("unsupported stream kind %q", p.Stream)
	}
}

// ExecFinishParams is the node-to-server terminal completion notification payload.
type ExecFinishParams struct {
	CallID     string            `json:"call_id"`
	LeaseEpoch int64             `json:"lease_epoch"`
	Status     ExecStatus        `json:"status"`
	ExitCode   *int              `json:"exit_code,omitempty"`
	Result     json.RawMessage   `json:"result,omitempty"`
	Artifacts  []ExecArtifactRef `json:"artifacts,omitempty"`
	DurationMs int64             `json:"duration_ms"`
}

// Validate checks finish notification fields and embedded artifact references.
func (p ExecFinishParams) Validate() error {
	if strings.TrimSpace(p.CallID) == "" || len(p.CallID) > 128 {
		return errors.New("call_id must be 1..128 characters")
	}
	if p.LeaseEpoch < 1 || p.DurationMs < 0 {
		return errors.New("lease_epoch must be >= 1 and duration_ms >= 0")
	}
	switch p.Status {
	case ExecStatusOK, ExecStatusError, ExecStatusCancelled, ExecStatusTimeout:
	default:
		return fmt.Errorf("unsupported exec status %q", p.Status)
	}
	for i := range p.Artifacts {
		if err := p.Artifacts[i].Validate(); err != nil {
			return fmt.Errorf("artifact[%d]: %w", i, err)
		}
	}
	return nil
}

// ExecCancelParams is the server-to-node idempotent cancellation payload.
type ExecCancelParams struct {
	CallID string `json:"call_id"`
	Reason string `json:"reason,omitempty"`
}

// Validate checks cancel parameters.
func (p ExecCancelParams) Validate() error {
	if strings.TrimSpace(p.CallID) == "" || len(p.CallID) > 128 {
		return errors.New("call_id must be 1..128 characters")
	}
	if len(p.Reason) > 256 {
		return errors.New("reason exceeds 256 characters")
	}
	return nil
}

// ExecCancelResult is returned by the node on host.exec.cancel.
type ExecCancelResult struct {
	CallID          string           `json:"call_id"`
	Status          ExecCancelStatus `json:"status"`
	AlreadyFinished bool             `json:"already_finished"`
	ExitCode        *int             `json:"exit_code,omitempty"`
}

// ExecOutcome aggregates the final redacted output of Bridge.ExecOnHost.
type ExecOutcome struct {
	CallID          string            `json:"call_id"`
	HostID          string            `json:"host_id"`
	LeaseEpoch      int64             `json:"lease_epoch"`
	Status          ExecStatus        `json:"status"`
	ExitCode        *int              `json:"exit_code,omitempty"`
	Result          json.RawMessage   `json:"result,omitempty"`
	Artifacts       []ExecArtifactRef `json:"artifacts,omitempty"`
	DurationMs      int64             `json:"duration_ms"`
	Chunks          []ExecChunkParams `json:"chunks,omitempty"`
	Stdout          string            `json:"stdout"`
	Stderr          string            `json:"stderr"`
	OutputTruncated bool              `json:"output_truncated,omitempty"`
	TruncatedBytes  int64             `json:"truncated_bytes,omitempty"`
}

// BrowserEventParams represents an inbound browser.event notification payload.
type BrowserEventParams struct {
	Event   string          `json:"event"`
	Payload json.RawMessage `json:"payload,omitempty"`
}

// RPCError carries a JSON-RPC 2.0 error object.
type RPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// Error implements the error interface.
func (e *RPCError) Error() string {
	return fmt.Sprintf("json-rpc error %d: %s", e.Code, e.Message)
}

// RPCFrame is the wire-level JSON envelope exchanged over /v1/hosts/bridge.
type RPCFrame struct {
	Type    string          `json:"type,omitempty"`
	JSONRPC string          `json:"jsonrpc,omitempty"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *RPCError       `json:"error,omitempty"`
}

// RPCCallOutcome delivers a resolved JSON-RPC response payload or error to a waiting caller.
type RPCCallOutcome struct {
	Result json.RawMessage
	Err    error
}

// HasRPCID reports whether raw contains a valid non-null string or integer JSON-RPC ID.
func HasRPCID(raw json.RawMessage) bool {
	_, ok := DecodeRPCIDKey(raw)
	return ok
}

// DecodeRPCIDKey canonicalizes a JSON-RPC ID into a collision-free map key
// ("s:<str>" for string IDs, "n:<int64>" for numeric IDs).
func DecodeRPCIDKey(raw json.RawMessage) (string, bool) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return "", false
	}
	var strID string
	if err := json.Unmarshal([]byte(trimmed), &strID); err == nil {
		return "s:" + strID, true
	}
	var numID int64
	if err := json.Unmarshal([]byte(trimmed), &numID); err == nil {
		return "n:" + strconv.FormatInt(numID, 10), true
	}
	return "", false
}

// HostDisconnectedError is returned when an execution host disconnects while
// an RPC or streaming execution is in flight, preserving partial redacted output.
type HostDisconnectedError struct {
	Message          string
	HostID           string
	CallID           string
	Method           string
	PartialChunks    []ExecChunkParams
	PartialStdout    string
	PartialStderr    string
	PartialTruncated bool
}

// Error implements error.
func (e *HostDisconnectedError) Error() string {
	if e.Message != "" {
		return e.Message
	}
	return "Execution host disconnected while operation was in flight."
}

// ErrNo converts HostDisconnectedError into an HTTP 503 structured *errno.Error.
func (e *HostDisconnectedError) ErrNo() *errno.Error {
	return errno.HostUnavailable.
		WithMessage(e.Error()).
		WithDetails(map[string]string{"reason": "host_disconnected"}).
		WithDiagnosis(errno.CategoryUpstream, errno.StageConnectorIO, "host_disconnected")
}

// Unwrap allows errors.Is matching against errno.HostUnavailable.
func (e *HostDisconnectedError) Unwrap() error {
	return errno.HostUnavailable
}

func isWSURL(raw string) bool {
	return strings.HasPrefix(raw, "ws://") || strings.HasPrefix(raw, "wss://")
}
