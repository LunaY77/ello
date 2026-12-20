// Package journal implements cross-platform append-only DAG JSONL v4 storage
// with O(k) random-offset batch reads backed by (*os.File).ReadAt.
package journal

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/LunaY77/ello/server/biz/dal/model"
)

// FormatVersionV4 is the canonical DAG JSONL v4 envelope version.
const FormatVersionV4 = 4

// DefaultMaxRecordBytes caps a single JSONL v4 record read/write to 32 MiB to
// defend against corrupted offset/length metadata causing unbounded allocation.
const DefaultMaxRecordBytes int64 = 32 << 20

// Canonical DAG JSONL v4 record kinds.
const (
	KindSessionCreated = "session.created"
	KindItem           = "item"
	KindRunStarted     = "run.started"
	KindRunEnded       = "run.ended"
	KindCompaction     = "compaction"
	KindPrune          = "prune"
	KindSessionUpdated = "session.updated"
	KindRewindApplied  = "rewind.applied"
	KindRewindRestored = "rewind.restored"
	KindSystemNotice   = "system.notice"
)

var (
	// ErrInvalidSessionID indicates a session ID that fails safe filename validation.
	ErrInvalidSessionID = errors.New("invalid journal session id")
	// ErrInvalidBounds indicates negative offset, non-positive length, overflow,
	// or a length exceeding the maximum record size limit.
	ErrInvalidBounds = errors.New("invalid journal read bounds")
	// ErrShortRead indicates an offset/length extending past EOF or an incomplete ReadAt.
	ErrShortRead = errors.New("short journal read past end of file")
	// ErrCorruptRecord indicates malformed JSON, embedded newlines, or an invalid v4 envelope.
	ErrCorruptRecord = errors.New("corrupt journal v4 record")
)

// Record represents one JSON line in a `<session_id>.v4.jsonl` DAG journal file.
type Record struct {
	V                 int             `json:"v"`
	NodeID            string          `json:"node_id"`
	ParentNodeID      *string         `json:"parent_node_id,omitempty"`
	Seq               int64           `json:"seq"`
	Kind              string          `json:"kind"`
	CreatedAt         string          `json:"created_at"`
	RunID             *string         `json:"run_id,omitempty"`
	ReplyToNodeID     *string         `json:"reply_to_node_id,omitempty"`
	GitCheckpointRef  *string         `json:"git_checkpoint_ref,omitempty"`
	HasFileChanges    bool            `json:"has_file_changes,omitempty"`
	InputID           *string         `json:"input_id,omitempty"`
	SourceKind        *string         `json:"source_kind,omitempty"`
	SourceConnectorID *string         `json:"source_connector_id,omitempty"`
	Data              json.RawMessage `json:"data"`
}

// Location identifies the exact byte slice of a single JSONL v4 record in a
// journal file, matching SQLite session_nodes.(byte_offset, byte_length).
type Location struct {
	NodeID     string
	ByteOffset int64
	ByteLength int64
}

// LocationFromNode converts a persisted SessionNode index row into a Location.
func LocationFromNode(node *model.SessionNode) Location {
	if node == nil {
		return Location{}
	}
	return Location{
		NodeID:     node.NodeID,
		ByteOffset: node.ByteOffset,
		ByteLength: node.ByteLength,
	}
}

// Validate checks that a Record satisfies the DAG JSONL v4 envelope contract.
func (r *Record) Validate() error {
	if r == nil {
		return fmt.Errorf("%w: nil record", ErrCorruptRecord)
	}
	if r.V != FormatVersionV4 {
		return fmt.Errorf("%w: expected v=%d, got %d", ErrCorruptRecord, FormatVersionV4, r.V)
	}
	if r.NodeID == "" {
		return fmt.Errorf("%w: missing node_id", ErrCorruptRecord)
	}
	if r.Seq < 0 {
		return fmt.Errorf("%w: negative seq %d", ErrCorruptRecord, r.Seq)
	}
	if r.Kind == "" {
		return fmt.Errorf("%w: missing kind", ErrCorruptRecord)
	}
	if !isValidKind(r.Kind) {
		return fmt.Errorf("%w: unsupported kind %q", ErrCorruptRecord, r.Kind)
	}
	if strings.TrimSpace(r.CreatedAt) == "" {
		return fmt.Errorf("%w: missing created_at", ErrCorruptRecord)
	}
	if len(bytes.TrimSpace(r.Data)) == 0 || !json.Valid(r.Data) {
		return fmt.Errorf("%w: invalid or empty data json", ErrCorruptRecord)
	}
	return nil
}

func isValidKind(kind string) bool {
	switch kind {
	case KindSessionCreated,
		KindItem,
		KindRunStarted,
		KindRunEnded,
		KindCompaction,
		KindPrune,
		KindSessionUpdated,
		KindRewindApplied,
		KindRewindRestored,
		KindSystemNotice:
		return true
	default:
		return false
	}
}

// EncodeLine serializes r into a single LF-terminated JSONL byte slice.
func EncodeLine(r Record) ([]byte, error) {
	if r.V == 0 {
		r.V = FormatVersionV4
	}
	if err := r.Validate(); err != nil {
		return nil, err
	}
	// Compact r.Data so pretty-printed caller JSON never introduces raw newlines.
	var compactData bytes.Buffer
	if err := json.Compact(&compactData, r.Data); err != nil {
		return nil, fmt.Errorf("%w: compact data json: %w", ErrCorruptRecord, err)
	}
	r.Data = compactData.Bytes()

	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(r); err != nil {
		return nil, fmt.Errorf("marshal journal v4 record: %w", err)
	}
	return NormalizeLine(buf.Bytes())
}

// NormalizeLine trims trailing CR/LF characters, rejects embedded newlines,
// validates JSON syntax, and appends a single canonical LF terminator.
func NormalizeLine(raw []byte) ([]byte, error) {
	trimmed := bytes.TrimRight(raw, "\r\n")
	if len(trimmed) == 0 {
		return nil, fmt.Errorf("%w: empty jsonl line", ErrCorruptRecord)
	}
	if bytes.IndexByte(trimmed, '\n') >= 0 || bytes.IndexByte(trimmed, '\r') >= 0 {
		return nil, fmt.Errorf("%w: embedded newline in jsonl record", ErrCorruptRecord)
	}
	if !json.Valid(trimmed) {
		return nil, fmt.Errorf("%w: invalid json syntax", ErrCorruptRecord)
	}
	out := make([]byte, len(trimmed)+1)
	copy(out, trimmed)
	out[len(trimmed)] = '\n'
	return out, nil
}

// DecodeLine validates and parses a single JSONL v4 record slice.
func DecodeLine(raw []byte) (*Record, error) {
	trimmed := bytes.TrimRight(raw, "\r\n")
	if len(trimmed) == 0 {
		return nil, fmt.Errorf("%w: empty jsonl record", ErrCorruptRecord)
	}
	if bytes.IndexByte(trimmed, '\n') >= 0 || bytes.IndexByte(trimmed, '\r') >= 0 {
		return nil, fmt.Errorf("%w: record spans multiple lines", ErrCorruptRecord)
	}
	if !json.Valid(trimmed) {
		return nil, fmt.Errorf("%w: malformed json", ErrCorruptRecord)
	}
	var rec Record
	if err := json.Unmarshal(trimmed, &rec); err != nil {
		return nil, fmt.Errorf("%w: unmarshal v4 record: %w", ErrCorruptRecord, err)
	}
	if err := rec.Validate(); err != nil {
		return nil, err
	}
	return &rec, nil
}
