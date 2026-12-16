package hostbridge

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/LunaY77/ello/server/pkg/errno"
)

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
	CallID     string            `json:"call_id"`
	HostID     string            `json:"host_id"`
	LeaseEpoch int64             `json:"lease_epoch"`
	Status     ExecStatus        `json:"status"`
	ExitCode   *int              `json:"exit_code,omitempty"`
	Result     json.RawMessage   `json:"result,omitempty"`
	Artifacts  []ExecArtifactRef `json:"artifacts,omitempty"`
	DurationMs int64             `json:"duration_ms"`
	Chunks     []ExecChunkParams `json:"chunks,omitempty"`
	Stdout     string            `json:"stdout"`
	Stderr     string            `json:"stderr"`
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

// HostDisconnectedError is returned when an execution host disconnects while
// an RPC or streaming execution is in flight, preserving partial redacted output.
type HostDisconnectedError struct {
	Message       string
	HostID        string
	CallID        string
	Method        string
	PartialChunks []ExecChunkParams
	PartialStdout string
	PartialStderr string
}

// Error implements error.
func (e *HostDisconnectedError) Error() string {
	if e.Message != "" {
		return e.Message
	}
	return "Execution host disconnected while operation was in flight."
}

// ErrNo converts HostDisconnectedError into an HTTP 503 structured errno.ErrNo.
func (e *HostDisconnectedError) ErrNo() errno.ErrNo {
	return errno.New(
		50305,
		HostDisconnectedErrorCode,
		http.StatusServiceUnavailable,
		true,
		e.Error(),
	)
}

// Unwrap allows errors.Is matching against errno.DesktopHostUnavailable.
func (e *HostDisconnectedError) Unwrap() error {
	return errno.DesktopHostUnavailable
}
