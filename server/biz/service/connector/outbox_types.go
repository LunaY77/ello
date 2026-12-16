package connector

import (
	"fmt"
	"strings"
	"time"

	"github.com/LunaY77/ello/server/pkg/errno"
)

// DeliveryOutcome classifies an adapter outbound failure for retry decisions.
type DeliveryOutcome string

// Supported outbound delivery failure outcomes.
const (
	DeliveryOutcomeRejected DeliveryOutcome = "rejected"
	DeliveryOutcomeUnknown  DeliveryOutcome = "unknown"
)

// DeliveryError carries structured retry semantics for outbound send failures.
type DeliveryError struct {
	Outcome   DeliveryOutcome
	Retryable bool
	ErrorCode string
	Message   string
	Cause     error
}

// Error implements error.
func (e *DeliveryError) Error() string {
	if e.Cause != nil {
		return fmt.Sprintf("[%s] %s: %v", e.ErrorCode, e.Message, e.Cause)
	}
	return fmt.Sprintf("[%s] %s", e.ErrorCode, e.Message)
}

// Unwrap exposes the underlying cause error.
func (e *DeliveryError) Unwrap() error { return e.Cause }

// ToErrNo converts a DeliveryError into canonical errno.DeliveryFailed.
func (e *DeliveryError) ToErrNo() errno.ErrNo {
	out := errno.DeliveryFailed.WithMessage(e.Message)
	out.Retryable = e.Retryable
	if e.ErrorCode != "" {
		out = out.WithDetails(map[string]string{
			"outcome":    string(e.Outcome),
			"error_code": e.ErrorCode,
		})
	}
	return out
}

// OutboxConfig configures retry attempts, backoff delays, and chunk limits.
type OutboxConfig struct {
	MaxAttempts       int
	BackoffDurations  []time.Duration
	DefaultChunkLimit int
}

// OutboxEnqueueInput specifies parameters to enqueue an outbound message.
type OutboxEnqueueInput struct {
	ConnectorID string
	PeerID      string
	Text        string
	IdemKey     string
	Kind        OutboxKind
	ReplyTo     *string
	SessionID   *string
	RunID       *string
	Metadata    map[string]string
}

// OutboxDeliveryResult summarizes the state of an outbox item after a delivery attempt.
type OutboxDeliveryResult struct {
	OutboxID    string       `json:"outbox_id"`
	ConnectorID string       `json:"connector_id"`
	PeerID      string       `json:"peer_id"`
	Status      OutboxStatus `json:"status"`
	Attempts    int64        `json:"attempts"`
	SentChunks  int          `json:"sent_chunks"`
	TotalChunks int          `json:"total_chunks"`
	ExternalIDs []string     `json:"external_ids"`
	LastError   *string      `json:"last_error,omitempty"`
}

// OutboxAdapterLookup resolves an active Adapter by connectorID.
type OutboxAdapterLookup interface {
	GetAdapter(connectorID string) Adapter
}

// SplitParagraphs splits text into chunks of at most limit runes while keeping
// line boundaries where possible and always returning at least one chunk.
func SplitParagraphs(text string, limit int) []string {
	if limit < 1 {
		limit = 1
	}
	if text == "" {
		return []string{""}
	}
	var parts []string
	var cur strings.Builder
	curRunes := 0
	lines := strings.SplitAfter(text, "\n")
	for _, line := range lines {
		lineRunes := []rune(line)
		if curRunes > 0 && curRunes+len(lineRunes) > limit {
			parts = append(parts, cur.String())
			cur.Reset()
			curRunes = 0
		}
		for len(lineRunes) > 0 {
			take := min(limit-curRunes, len(lineRunes))
			cur.WriteString(string(lineRunes[:take]))
			curRunes += take
			lineRunes = lineRunes[take:]
			if curRunes >= limit {
				parts = append(parts, cur.String())
				cur.Reset()
				curRunes = 0
			}
		}
	}
	if curRunes > 0 || len(parts) == 0 {
		parts = append(parts, cur.String())
	}
	return parts
}
