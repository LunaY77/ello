// Package journal coordinates append-only JSONL v4 session journals with
// SQLite session_nodes byte-offset indexes, O(k) ReadAt pagination, branch
// lineage traversal, cross-harness handoff compilation, and offline BPE token
// estimation via pkg/agent/compaction.
//
// Concurrency invariant: Coordinator.sessionLocks (reference-counted
// pkg/keylock.Map keyed by sessionID) serializes sequence allocation, JSONL
// append, and SQLite session_nodes/session head updates across InitSession,
// ForkJournal (target session), and appendRecord per session without blocking
// writes to unrelated sessions.
package journal

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"

	"gorm.io/gen/field"
	"gorm.io/gorm"

	"github.com/LunaY77/ello/server/biz/dal"
	daljournal "github.com/LunaY77/ello/server/biz/dal/journal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	"github.com/LunaY77/ello/server/biz/service/session/sse"
	"github.com/LunaY77/ello/server/pkg/agent/compaction"
	"github.com/LunaY77/ello/server/pkg/constants"
	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/eventbus"
	"github.com/LunaY77/ello/server/pkg/keylock"
	"github.com/LunaY77/ello/server/pkg/safefs"
)

const (
	maxEmptyPreviewCacheEntries       = 2048
	estimatedTokensPerImage     int64 = 256
)

// Coordinator synchronizes append-only JSONL v4 journal files with SQLite
// session_nodes byte-offset indexes, session head pointers, and optional live
// session.activity SSE broadcasts.
type Coordinator struct {
	db           *dal.DBPair
	store        *daljournal.Store
	sessionLocks keylock.Map[string]

	busMu          sync.RWMutex
	bus            *sse.EventBus
	redactorMu     sync.RWMutex
	redactor       *eventbus.SecretRedactor
	emptyPreviewMu sync.RWMutex
	emptyPreview   map[string]int64
}

// NewCoordinator constructs a Coordinator backed by db and store.
func NewCoordinator(db *dal.DBPair, store *daljournal.Store) *Coordinator {
	return &Coordinator{
		db:           db,
		store:        store,
		emptyPreview: make(map[string]int64),
	}
}

// HasNoPreviewAtSeq reports whether sessionID was already scanned at latestSeq
// and confirmed to have no visible user/assistant dialogue text, allowing
// backfillMissingPreviewsBatch to short-circuit repeated disk scans.
func (j *Coordinator) HasNoPreviewAtSeq(sessionID string, latestSeq int64) bool {
	if j == nil || sessionID == "" || latestSeq <= 0 {
		return false
	}
	j.emptyPreviewMu.RLock()
	cachedSeq, ok := j.emptyPreview[sessionID]
	j.emptyPreviewMu.RUnlock()
	return ok && cachedSeq == latestSeq
}

// MarkNoPreviewAtSeq caches that sessionID had no visible user/assistant
// dialogue text at latestSeq. Map growth is strictly bounded to
// maxEmptyPreviewCacheEntries entries.
func (j *Coordinator) MarkNoPreviewAtSeq(sessionID string, latestSeq int64) {
	if j == nil || sessionID == "" || latestSeq <= 0 {
		return
	}
	j.emptyPreviewMu.Lock()
	if j.emptyPreview == nil {
		j.emptyPreview = make(map[string]int64)
	}
	if _, exists := j.emptyPreview[sessionID]; !exists && len(j.emptyPreview) >= maxEmptyPreviewCacheEntries {
		clear(j.emptyPreview)
	}
	j.emptyPreview[sessionID] = latestSeq
	j.emptyPreviewMu.Unlock()
}

// InvalidateNoPreviewCache removes any cached empty-preview marker for
// sessionID (called after dialogue appends, rewinds, restores, or deletion).
func (j *Coordinator) InvalidateNoPreviewCache(sessionID string) {
	if j == nil || sessionID == "" {
		return
	}
	j.emptyPreviewMu.Lock()
	delete(j.emptyPreview, sessionID)
	j.emptyPreviewMu.Unlock()
}

// SetRedactor attaches or replaces the SecretRedactor used when computing
// persisted last_message_preview snapshots.
func (j *Coordinator) SetRedactor(r *eventbus.SecretRedactor) {
	if j == nil {
		return
	}
	j.redactorMu.Lock()
	j.redactor = r
	j.redactorMu.Unlock()
}

// Redactor returns the configured SecretRedactor, falling back to a default
// SecretRedactor so preview generation always scrubs static secrets.
func (j *Coordinator) Redactor() *eventbus.SecretRedactor {
	if j != nil {
		j.redactorMu.RLock()
		r := j.redactor
		j.redactorMu.RUnlock()
		if r != nil {
			return r
		}
	}
	return eventbus.NewSecretRedactor()
}

// SetEventBus attaches or replaces the session SSE EventBus used by
// PublishActivity to broadcast newly appended session.activity notices in real time.
func (j *Coordinator) SetEventBus(bus *sse.EventBus) {
	if j == nil {
		return
	}
	j.busMu.Lock()
	j.bus = bus
	j.busMu.Unlock()
}

func (j *Coordinator) eventBus() *sse.EventBus {
	if j == nil {
		return nil
	}
	j.busMu.RLock()
	bus := j.bus
	j.busMu.RUnlock()
	return bus
}

// Store returns the underlying append-only JSONL v4 journal Store.
func (j *Coordinator) Store() *daljournal.Store {
	return j.store
}

// EstimateTokenCount estimates BPE token count using pkg/agent/compaction
// (offline cl100k_base tokenizer with deterministic ASCII/CJK fallback).
func EstimateTokenCount(text string) int64 {
	if text == "" {
		return 0
	}
	return int64(compaction.EstimateText(text))
}

// DeleteSessionJournal removes the on-disk JSONL v4 journal file for sessionID
// if it exists, refusing to follow symlinks or NTFS reparse points.
func (j *Coordinator) DeleteSessionJournal(sessionID string) error {
	if j == nil || j.store == nil {
		return nil
	}
	path, err := j.store.SessionPath(sessionID)
	if err != nil {
		return fmt.Errorf("resolve session journal path %q: %w", sessionID, err)
	}
	isLink, lErr := safefs.IsSymlinkOrReparsePoint(path)
	if lErr != nil {
		if errors.Is(lErr, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("inspect session journal %q: %w", path, lErr)
	}
	if isLink {
		return errno.WorkspacePathForbidden.WithMessage("Refused to delete symlink or reparse-point session journal.")
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove session journal %q: %w", path, err)
	}
	j.InvalidateNoPreviewCache(sessionID)
	return nil
}

// ItemUsage records per-item token counts persisted in Records v4 item metadata.
type ItemUsage struct {
	InputTokens     int64 `json:"input_tokens,omitempty"`
	OutputTokens    int64 `json:"output_tokens,omitempty"`
	CachedTokens    int64 `json:"cached_tokens,omitempty"`
	ReasoningTokens int64 `json:"reasoning_tokens,omitempty"`
}

// OutputContentPart represents one structured content fragment inside an
// assistant message item ("output_text" or "refusal").
type OutputContentPart struct {
	Type    string `json:"type"`
	Text    string `json:"text,omitempty"`
	Refusal string `json:"refusal,omitempty"`
}

// AppendItemParams specifies fields for appending a dialogue message item record.
type AppendItemParams struct {
	SessionID         string
	Role              string
	ItemID            string
	Content           any
	Refusal           string
	Event             json.RawMessage
	ResponseID        string
	Model             string
	Usage             *ItemUsage
	Metadata          any
	ReplyToNodeID     *string
	RunID             *string
	InputID           *string
	SourceKind        *string
	SourceConnectorID *string
	GitCheckpointRef  *string
	HasFileChanges    bool
	HasImages         bool
}

// AppendReasoningParams specifies fields for appending a reasoning summary item.
type AppendReasoningParams struct {
	SessionID        string
	ItemID           string
	SummaryText      string
	EncryptedContent *string
	RunID            *string
	ResponseID       string
	Model            string
	Metadata         any
}

// AppendFunctionCallParams specifies fields for appending a function_call item.
type AppendFunctionCallParams struct {
	SessionID  string
	CallID     string
	Name       string
	Arguments  string
	RunID      *string
	ResponseID string
	Model      string
	Metadata   any
}

// AppendFunctionCallOutputParams specifies fields for appending a function_call_output item.
type AppendFunctionCallOutputParams struct {
	SessionID      string
	CallID         string
	Output         any
	Outcome        string
	RunID          *string
	ResponseID     string
	Metadata       any
	HasFileChanges bool
}

type sessionCreatedRecordData struct {
	CWD              string `json:"cwd"`
	Agent            string `json:"agent"`
	Model            string `json:"model"`
	ParentSessionID  string `json:"parent_session_id,omitempty"`
	ForkedFromNodeID string `json:"forked_from_node_id,omitempty"`
}

type journalNoticeRecordData struct {
	Code     string `json:"code"`
	Text     string `json:"text"`
	Metadata any    `json:"metadata,omitempty"`
}

type journalCompactionRecordData struct {
	Summary         string `json:"summary"`
	FirstKeptNodeID string `json:"first_kept_node_id"`
	TokensBefore    int64  `json:"tokens_before"`
}

type inputTextContentPart struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type reasoningSummaryPart struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type messageJournalItem struct {
	Type    string `json:"type"`
	Role    string `json:"role"`
	ID      string `json:"id,omitempty"`
	Content any    `json:"content"`
}

type reasoningJournalItem struct {
	Type             string                 `json:"type"`
	ID               string                 `json:"id,omitempty"`
	Summary          []reasoningSummaryPart `json:"summary"`
	EncryptedContent *string                `json:"encrypted_content,omitempty"`
}

type functionCallJournalItem struct {
	Type      string `json:"type"`
	CallID    string `json:"call_id"`
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

type functionCallOutputJournalItem struct {
	Type   string `json:"type"`
	CallID string `json:"call_id"`
	Output any    `json:"output"`
}

type journalItemMeta struct {
	At         string          `json:"at"`
	RunID      string          `json:"run_id,omitempty"`
	InputID    string          `json:"input_id,omitempty"`
	Event      json.RawMessage `json:"event,omitempty"`
	ResponseID string          `json:"response_id,omitempty"`
	Model      string          `json:"model,omitempty"`
	Usage      *ItemUsage      `json:"usage,omitempty"`
	Outcome    string          `json:"outcome,omitempty"`
	Metadata   any             `json:"metadata,omitempty"`
}

type journalItemRecordData struct {
	Item any             `json:"item"`
	Meta journalItemMeta `json:"meta"`
}

type appendRecordParams struct {
	SessionID         string
	Kind              string
	Role              *string
	ReplyToNodeID     *string
	RunID             *string
	InputID           *string
	SourceKind        *string
	SourceConnectorID *string
	GitCheckpointRef  *string
	HasFileChanges    bool
	HasImages         bool
	TokenEstimate     int64
	OnActiveBranch    bool
	AdvanceHead       bool
	MessagePreview    *string
	CreatedAt         string
	Data              json.RawMessage
}

// InitSession appends the initial seq=0 session.created record to disk and
// indexes it in session_nodes under the per-session journal lock.
func (j *Coordinator) InitSession(
	ctx context.Context,
	sessionID, cwd, agent, modelName string,
	parentSessionID, forkedFromNodeID *string,
) (*model.SessionNode, error) {
	unlock := j.sessionLocks.Lock(sessionID)
	defer unlock()
	return j.initSessionLocked(ctx, sessionID, cwd, agent, modelName, parentSessionID, forkedFromNodeID)
}

func (j *Coordinator) initSessionLocked(
	ctx context.Context,
	sessionID, cwd, agent, modelName string,
	parentSessionID, forkedFromNodeID *string,
) (*model.SessionNode, error) {
	now := j.db.NowISO()
	nodeID := constants.MustNewPrefixedID(constants.PrefixSessionNode)
	payload := sessionCreatedRecordData{
		CWD:   cwd,
		Agent: agent,
		Model: modelName,
	}
	if parentSessionID != nil && *parentSessionID != "" {
		payload.ParentSessionID = *parentSessionID
	}
	if forkedFromNodeID != nil && *forkedFromNodeID != "" {
		payload.ForkedFromNodeID = *forkedFromNodeID
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("marshal session.created payload: %w", err)
	}
	rec := daljournal.Record{
		V:         daljournal.FormatVersionV4,
		NodeID:    nodeID,
		Seq:       0,
		Kind:      daljournal.KindSessionCreated,
		CreatedAt: now,
		Data:      raw,
	}
	loc, err := j.store.Append(ctx, sessionID, rec)
	if err != nil {
		return nil, fmt.Errorf("append session.created journal record: %w", err)
	}

	node := &model.SessionNode{
		NodeID:           nodeID,
		SessionID:        sessionID,
		Seq:              0,
		Kind:             daljournal.KindSessionCreated,
		ByteOffset:       loc.ByteOffset,
		ByteLength:       loc.ByteLength,
		IsOnActiveBranch: 1,
		CreatedAt:        now,
	}
	err = j.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		if cErr := tx.SessionNode.WithContext(ctx).Create(node); cErr != nil {
			return nil, fmt.Errorf("insert session.created node: %w", cErr)
		}
		if _, uErr := tx.Session.WithContext(ctx).
			Where(tx.Session.ID.Eq(sessionID)).
			UpdateSimple(
				tx.Session.ActiveHeadNodeID.Value(nodeID),
				tx.Session.LatestSeq.Value(0),
				tx.Session.UpdatedAt.Value(now),
			); uErr != nil {
			return nil, fmt.Errorf("update session initial head: %w", uErr)
		}
		return nil, nil
	})
	if err != nil {
		return nil, err
	}
	return node, nil
}

// AppendNotice appends a KindSystemNotice record on the active branch.
func (j *Coordinator) AppendNotice(
	ctx context.Context,
	sessionID, code, text string,
	metadata any,
	runID *string,
) (*model.SessionNode, error) {
	raw, err := sse.MarshalCanonicalJSONBytes(journalNoticeRecordData{
		Code:     code,
		Text:     text,
		Metadata: metadata,
	})
	if err != nil {
		return nil, fmt.Errorf("marshal system.notice payload: %w", err)
	}
	return j.appendRecord(ctx, appendRecordParams{
		SessionID:      sessionID,
		Kind:           daljournal.KindSystemNotice,
		RunID:          runID,
		TokenEstimate:  EstimateTokenCount(text),
		OnActiveBranch: true,
		AdvanceHead:    true,
		Data:           json.RawMessage(raw),
	})
}

// AppendCompaction appends a KindCompaction checkpoint record on the active branch.
func (j *Coordinator) AppendCompaction(
	ctx context.Context,
	sessionID, summary, firstKeptNodeID string,
	tokensBefore int64,
) (*model.SessionNode, error) {
	raw, err := json.Marshal(journalCompactionRecordData{
		Summary:         summary,
		FirstKeptNodeID: firstKeptNodeID,
		TokensBefore:    tokensBefore,
	})
	if err != nil {
		return nil, fmt.Errorf("marshal compaction payload: %w", err)
	}
	return j.appendRecord(ctx, appendRecordParams{
		SessionID:      sessionID,
		Kind:           daljournal.KindCompaction,
		TokenEstimate:  EstimateTokenCount(summary),
		OnActiveBranch: true,
		AdvanceHead:    true,
		Data:           raw,
	})
}

// AppendControlRecord appends an off-branch audit control record (such as
// `rewind.applied` or `rewind.restored`) to the journal and returns the
// prepared SessionNode without modifying active_head_node_id.
func (j *Coordinator) AppendControlRecord(
	ctx context.Context,
	sessionID, kind string,
	runID *string,
	data any,
) (*model.SessionNode, error) {
	raw, err := json.Marshal(data)
	if err != nil {
		return nil, fmt.Errorf("marshal control record %q: %w", kind, err)
	}
	return j.appendRecord(ctx, appendRecordParams{
		SessionID:      sessionID,
		Kind:           kind,
		RunID:          runID,
		OnActiveBranch: false,
		AdvanceHead:    false,
		Data:           raw,
	})
}

// AppendRunLifecycleRecord appends a run lifecycle record (`run.started` or
// `run.ended`) onto the active branch and advances `active_head_node_id`.
//
// Active-branch DAG invariant: threading run lifecycle records into the
// `ParentNodeID` chain ensures default `branch=active` queries return the full
// `user -> run.started -> steps -> assistant -> run.ended` timeline,
// `RewindSession` discards them atomically with the rewound turn, and
// `RestoreSession` / `ForkJournal` reconstruct them cleanly without polluting
// LLM context readers (which filter strictly on `KindItem`).
func (j *Coordinator) AppendRunLifecycleRecord(
	ctx context.Context,
	sessionID, kind string,
	runID *string,
	data any,
) (*model.SessionNode, error) {
	raw, err := json.Marshal(data)
	if err != nil {
		return nil, fmt.Errorf("marshal run lifecycle record %q: %w", kind, err)
	}
	return j.appendRecord(ctx, appendRecordParams{
		SessionID:      sessionID,
		Kind:           kind,
		RunID:          runID,
		OnActiveBranch: true,
		AdvanceHead:    true,
		Data:           raw,
	})
}

// AppendItem appends a Records v4 KindItem dialogue message record to the
// session journal and atomically updates session_nodes and session head/seq.
// Both user and assistant messages always persist with item.type = "message"
// and structured content arrays matching the transcript replay protocol.
func (j *Coordinator) AppendItem(ctx context.Context, p AppendItemParams) (*model.SessionNode, error) {
	now := j.db.NowISO()
	meta := buildJournalItemMeta(now, p.RunID, p.InputID, p.Event, p.ResponseID, p.Model, p.Usage, "", p.Metadata)

	var content any
	switch p.Role {
	case "user":
		content = normalizeUserItemContent(p.Content)
	case "assistant":
		content = normalizeAssistantItemContent(p.Content, p.Refusal)
	default:
		content = p.Content
	}

	nested := journalItemRecordData{
		Item: messageJournalItem{
			Type:    "message",
			Role:    p.Role,
			ID:      p.ItemID,
			Content: content,
		},
		Meta: meta,
	}
	raw, err := sse.MarshalCanonicalJSONBytes(nested)
	if err != nil {
		return nil, fmt.Errorf("marshal item record data: %w", err)
	}
	role := p.Role
	var previewPtr *string
	if text, ok := ExtractVisibleDialogueText(role, json.RawMessage(raw)); ok {
		if preview := FormatMessagePreview(text, j.Redactor()); preview != "" {
			previewPtr = &preview
		}
	}
	node, err := j.appendRecord(ctx, appendRecordParams{
		SessionID:         p.SessionID,
		Kind:              daljournal.KindItem,
		Role:              &role,
		ReplyToNodeID:     p.ReplyToNodeID,
		RunID:             p.RunID,
		InputID:           p.InputID,
		SourceKind:        p.SourceKind,
		SourceConnectorID: p.SourceConnectorID,
		GitCheckpointRef:  p.GitCheckpointRef,
		HasFileChanges:    p.HasFileChanges,
		HasImages:         p.HasImages,
		TokenEstimate:     estimateItemTokenCount(content, raw, p.HasImages),
		OnActiveBranch:    true,
		AdvanceHead:       true,
		MessagePreview:    previewPtr,
		CreatedAt:         now,
		Data:              json.RawMessage(raw),
	})
	if err == nil && previewPtr != nil {
		j.InvalidateNoPreviewCache(p.SessionID)
	}
	return node, err
}

// AppendReasoning appends a Records v4 reasoning summary item on the active branch.
func (j *Coordinator) AppendReasoning(ctx context.Context, p AppendReasoningParams) (*model.SessionNode, error) {
	now := j.db.NowISO()
	summary := make([]reasoningSummaryPart, 0, 1)
	if strings.TrimSpace(p.SummaryText) != "" {
		summary = append(summary, reasoningSummaryPart{
			Type: "summary_text",
			Text: p.SummaryText,
		})
	}
	nested := journalItemRecordData{
		Item: reasoningJournalItem{
			Type:             "reasoning",
			ID:               p.ItemID,
			Summary:          summary,
			EncryptedContent: p.EncryptedContent,
		},
		Meta: buildJournalItemMeta(now, p.RunID, nil, nil, p.ResponseID, p.Model, nil, "", p.Metadata),
	}
	raw, err := sse.MarshalCanonicalJSONBytes(nested)
	if err != nil {
		return nil, fmt.Errorf("marshal reasoning record data: %w", err)
	}
	role := "assistant"
	return j.appendRecord(ctx, appendRecordParams{
		SessionID:      p.SessionID,
		Kind:           daljournal.KindItem,
		Role:           &role,
		RunID:          p.RunID,
		TokenEstimate:  EstimateTokenCount(string(raw)),
		OnActiveBranch: true,
		AdvanceHead:    true,
		CreatedAt:      now,
		Data:           json.RawMessage(raw),
	})
}

// AppendFunctionCall appends a Records v4 function_call item on the active branch.
func (j *Coordinator) AppendFunctionCall(ctx context.Context, p AppendFunctionCallParams) (*model.SessionNode, error) {
	now := j.db.NowISO()
	args := p.Arguments
	if strings.TrimSpace(args) == "" {
		args = "{}"
	}
	nested := journalItemRecordData{
		Item: functionCallJournalItem{
			Type:      "function_call",
			CallID:    p.CallID,
			Name:      p.Name,
			Arguments: args,
		},
		Meta: buildJournalItemMeta(now, p.RunID, nil, nil, p.ResponseID, p.Model, nil, "", p.Metadata),
	}
	raw, err := sse.MarshalCanonicalJSONBytes(nested)
	if err != nil {
		return nil, fmt.Errorf("marshal function_call record data: %w", err)
	}
	role := "assistant"
	return j.appendRecord(ctx, appendRecordParams{
		SessionID:      p.SessionID,
		Kind:           daljournal.KindItem,
		Role:           &role,
		RunID:          p.RunID,
		TokenEstimate:  EstimateTokenCount(string(raw)),
		OnActiveBranch: true,
		AdvanceHead:    true,
		CreatedAt:      now,
		Data:           json.RawMessage(raw),
	})
}

// AppendFunctionCallOutput appends a Records v4 function_call_output item on the
// active branch, indexing it in session_nodes with monotonic seq.
func (j *Coordinator) AppendFunctionCallOutput(ctx context.Context, p AppendFunctionCallOutputParams) (*model.SessionNode, error) {
	now := j.db.NowISO()
	outVal := p.Output
	if outVal == nil {
		outVal = ""
	}
	outcome := normalizeJournalToolOutcome(p.Outcome)
	nested := journalItemRecordData{
		Item: functionCallOutputJournalItem{
			Type:   "function_call_output",
			CallID: p.CallID,
			Output: outVal,
		},
		Meta: buildJournalItemMeta(now, p.RunID, nil, nil, p.ResponseID, "", nil, outcome, p.Metadata),
	}
	raw, err := sse.MarshalCanonicalJSONBytes(nested)
	if err != nil {
		return nil, fmt.Errorf("marshal function_call_output record data: %w", err)
	}
	role := "tool"
	return j.appendRecord(ctx, appendRecordParams{
		SessionID:      p.SessionID,
		Kind:           daljournal.KindItem,
		Role:           &role,
		RunID:          p.RunID,
		HasFileChanges: p.HasFileChanges,
		TokenEstimate:  EstimateTokenCount(string(raw)),
		OnActiveBranch: true,
		AdvanceHead:    true,
		CreatedAt:      now,
		Data:           json.RawMessage(raw),
	})
}

// ReadNodesPage queries paginated session_nodes rows and reads only their exact
// byte slices via journal.Store.ReadNodes ((*os.File).ReadAt).
//
// Pagination ordering invariant: when beforeSeq is provided without afterSeq
// (backward scroll-up pagination), rows are queried in descending seq order so
// the page immediately preceding beforeSeq is selected and hasMore accurately
// indicates whether older records exist, then reversed back to ascending seq
// order before reading journal bytes.
func (j *Coordinator) ReadNodesPage(
	ctx context.Context,
	sessionID string,
	activeOnly bool,
	afterSeq, beforeSeq *int64,
	limit int,
) (nodes []*model.SessionNode, records []*daljournal.Record, maxChangedSeq *int64, hasMore bool, err error) {
	sn := j.db.ReaderQuery.SessionNode
	q := sn.WithContext(ctx).Where(sn.SessionID.Eq(sessionID))
	if activeOnly {
		q = q.Where(sn.IsOnActiveBranch.Eq(1), sn.Kind.Neq(string(daljournal.KindSessionCreated)))
	}
	if afterSeq != nil {
		q = q.Where(sn.Seq.Gt(*afterSeq))
	}
	if beforeSeq != nil {
		q = q.Where(sn.Seq.Lt(*beforeSeq))
	}

	backwardOnly := beforeSeq != nil && afterSeq == nil
	var rows []*model.SessionNode
	if backwardOnly {
		rows, err = q.Order(sn.Seq.Desc()).Limit(limit + 1).Find()
	} else {
		rows, err = q.Order(sn.Seq.Asc()).Limit(limit + 1).Find()
	}
	if err != nil {
		return nil, nil, nil, false, fmt.Errorf("list session_nodes for %q: %w", sessionID, err)
	}
	hasMore = len(rows) > limit
	if hasMore {
		rows = rows[:limit]
	}
	if backwardOnly && len(rows) > 1 {
		slices.Reverse(rows)
	}

	maxSeq, hasChanged, err := j.maxChangedActiveSeq(ctx, sessionID)
	if err != nil {
		return nil, nil, nil, false, err
	}
	if hasChanged {
		maxChangedSeq = &maxSeq
	}
	if len(rows) == 0 {
		return rows, []*daljournal.Record{}, maxChangedSeq, hasMore, nil
	}
	recs, err := j.store.ReadNodes(ctx, sessionID, rows)
	if err != nil {
		return nil, nil, nil, false, fmt.Errorf("pread journal records for %q: %w", sessionID, err)
	}
	return rows, recs, maxChangedSeq, hasMore, nil
}

// ReadNodesAroundSeq loads a contiguous ascending slice centered on aroundSeq:
// up to beforeLimit records strictly before aroundSeq, the aroundSeq record
// itself (when present in the filtered set), and up to afterLimit records
// strictly after aroundSeq, along with exact hasMoreBefore / hasMoreAfter flags.
func (j *Coordinator) ReadNodesAroundSeq(
	ctx context.Context,
	sessionID string,
	activeOnly bool,
	aroundSeq int64,
	beforeLimit, afterLimit int,
) (nodes []*model.SessionNode, records []*daljournal.Record, maxChangedSeq *int64, hasMoreBefore, hasMoreAfter bool, err error) {
	sn := j.db.ReaderQuery.SessionNode
	newBase := func() query.ISessionNodeDo {
		q := sn.WithContext(ctx).Where(sn.SessionID.Eq(sessionID))
		if activeOnly {
			q = q.Where(sn.IsOnActiveBranch.Eq(1), sn.Kind.Neq(string(daljournal.KindSessionCreated)))
		}
		return q
	}

	beforeRows, err := newBase().Where(sn.Seq.Lt(aroundSeq)).Order(sn.Seq.Desc()).Limit(beforeLimit + 1).Find()
	if err != nil {
		return nil, nil, nil, false, false, fmt.Errorf("list session_nodes before seq %d for %q: %w", aroundSeq, sessionID, err)
	}
	hasMoreBefore = len(beforeRows) > beforeLimit
	if hasMoreBefore {
		beforeRows = beforeRows[:beforeLimit]
	}
	if len(beforeRows) > 1 {
		slices.Reverse(beforeRows)
	}

	targetRows, err := newBase().Where(sn.Seq.Eq(aroundSeq)).Limit(1).Find()
	if err != nil {
		return nil, nil, nil, false, false, fmt.Errorf("load session_node seq %d for %q: %w", aroundSeq, sessionID, err)
	}

	afterRows, err := newBase().Where(sn.Seq.Gt(aroundSeq)).Order(sn.Seq.Asc()).Limit(afterLimit + 1).Find()
	if err != nil {
		return nil, nil, nil, false, false, fmt.Errorf("list session_nodes after seq %d for %q: %w", aroundSeq, sessionID, err)
	}
	hasMoreAfter = len(afterRows) > afterLimit
	if hasMoreAfter {
		afterRows = afterRows[:afterLimit]
	}

	rows := make([]*model.SessionNode, 0, len(beforeRows)+len(targetRows)+len(afterRows))
	rows = append(rows, beforeRows...)
	rows = append(rows, targetRows...)
	rows = append(rows, afterRows...)

	maxSeq, hasChanged, err := j.maxChangedActiveSeq(ctx, sessionID)
	if err != nil {
		return nil, nil, nil, false, false, err
	}
	if hasChanged {
		maxChangedSeq = &maxSeq
	}
	if len(rows) == 0 {
		return rows, []*daljournal.Record{}, maxChangedSeq, hasMoreBefore, hasMoreAfter, nil
	}
	recs, err := j.store.ReadNodes(ctx, sessionID, rows)
	if err != nil {
		return nil, nil, nil, false, false, fmt.Errorf("pread around_seq journal records for %q: %w", sessionID, err)
	}
	return rows, recs, maxChangedSeq, hasMoreBefore, hasMoreAfter, nil
}

// ReadActiveRecords reads all active-branch records for sessionID using indexed
// ReadAt lookups (never scanning inactive branches).
func (j *Coordinator) ReadActiveRecords(ctx context.Context, sessionID string) ([]*model.SessionNode, []*daljournal.Record, error) {
	sn := j.db.ReaderQuery.SessionNode
	nodes, err := sn.WithContext(ctx).
		Where(sn.SessionID.Eq(sessionID), sn.IsOnActiveBranch.Eq(1)).
		Order(sn.Seq.Asc()).
		Find()
	if err != nil {
		return nil, nil, fmt.Errorf("list active nodes for %q: %w", sessionID, err)
	}
	if len(nodes) == 0 {
		return nodes, []*daljournal.Record{}, nil
	}
	recs, err := j.store.ReadNodes(ctx, sessionID, nodes)
	if err != nil {
		return nil, nil, fmt.Errorf("read active journal records for %q: %w", sessionID, err)
	}
	return nodes, recs, nil
}

// ReadChainToNode loads the lineage chain from root up to upToNodeID (or the
// current active branch if upToNodeID is nil).
func (j *Coordinator) ReadChainToNode(
	ctx context.Context,
	sessionID string,
	upToNodeID *string,
) ([]*model.SessionNode, []*daljournal.Record, error) {
	if upToNodeID == nil || strings.TrimSpace(*upToNodeID) == "" {
		return j.ReadActiveRecords(ctx, sessionID)
	}
	sn := j.db.ReaderQuery.SessionNode
	allNodes, err := sn.WithContext(ctx).
		Where(sn.SessionID.Eq(sessionID)).
		Order(sn.Seq.Asc()).
		Find()
	if err != nil {
		return nil, nil, fmt.Errorf("load session nodes for chain %q: %w", sessionID, err)
	}
	byID := make(map[string]*model.SessionNode, len(allNodes))
	for _, n := range allNodes {
		byID[n.NodeID] = n
	}
	cur, ok := byID[*upToNodeID]
	if !ok {
		return nil, nil, errno.NotFound.WithMessage(fmt.Sprintf("Session node %q not found.", *upToNodeID))
	}
	var rev []*model.SessionNode
	visited := make(map[string]struct{}, 16)
	for cur != nil {
		if _, dup := visited[cur.NodeID]; dup {
			break
		}
		visited[cur.NodeID] = struct{}{}
		rev = append(rev, cur)
		if cur.ParentNodeID == nil {
			break
		}
		cur = byID[*cur.ParentNodeID]
	}
	chain := make([]*model.SessionNode, len(rev))
	for i := range rev {
		chain[len(rev)-1-i] = rev[i]
	}
	recs, err := j.store.ReadNodes(ctx, sessionID, chain)
	if err != nil {
		return nil, nil, fmt.Errorf("read chain journal records for %q: %w", sessionID, err)
	}
	return chain, recs, nil
}

// ForkJournal copies the chain up to upToNodeID from sourceSessionID into
// newSessionID's JSONL v4 journal and bulk-indexes its session_nodes under the
// target session's journal lock.
func (j *Coordinator) ForkJournal(
	ctx context.Context,
	sourceSessionID, newSessionID string,
	upToNodeID *string,
	cwd, agent, modelName string,
) (copiedCount int, headNodeID *string, err error) {
	srcNodes, srcRecs, err := j.ReadChainToNode(ctx, sourceSessionID, upToNodeID)
	if err != nil {
		return 0, nil, err
	}
	unlock := j.sessionLocks.Lock(newSessionID)
	defer unlock()

	if len(srcNodes) == 0 {
		initNode, initErr := j.initSessionLocked(ctx, newSessionID, cwd, agent, modelName, &sourceSessionID, upToNodeID)
		if initErr != nil {
			return 0, nil, initErr
		}
		return 0, &initNode.NodeID, nil
	}

	now := j.db.NowISO()
	newRecords := make([]daljournal.Record, 0, len(srcNodes))
	idMap := make(map[string]string, len(srcNodes))
	for _, n := range srcNodes {
		idMap[n.NodeID] = constants.MustNewPrefixedID(constants.PrefixSessionNode)
	}
	for i, src := range srcNodes {
		var newParent *string
		if src.ParentNodeID != nil {
			if mapped, ok := idMap[*src.ParentNodeID]; ok {
				p := mapped
				newParent = &p
			}
		}
		rec := *srcRecs[i]
		rec.V = daljournal.FormatVersionV4
		rec.NodeID = idMap[src.NodeID]
		rec.ParentNodeID = newParent
		rec.Seq = int64(i)
		newRecords = append(newRecords, rec)
	}

	locs, err := j.store.AppendBatch(ctx, newSessionID, newRecords)
	if err != nil {
		return 0, nil, fmt.Errorf("append forked journal batch for %q: %w", newSessionID, err)
	}

	dbNodes := make([]*model.SessionNode, 0, len(srcNodes))
	for i, src := range srcNodes {
		rec := newRecords[i]
		dbNodes = append(dbNodes, &model.SessionNode{
			NodeID:            rec.NodeID,
			SessionID:         newSessionID,
			ParentNodeID:      rec.ParentNodeID,
			Seq:               rec.Seq,
			Kind:              rec.Kind,
			Role:              sse.CloneStringPtr(src.Role),
			ReplyToNodeID:     sse.CloneStringPtr(src.ReplyToNodeID),
			RunID:             sse.CloneStringPtr(src.RunID),
			InputID:           sse.CloneStringPtr(src.InputID),
			SourceKind:        sse.CloneStringPtr(src.SourceKind),
			SourceConnectorID: sse.CloneStringPtr(src.SourceConnectorID),
			GitCheckpointRef:  sse.CloneStringPtr(src.GitCheckpointRef),
			HasFileChanges:    src.HasFileChanges,
			ByteOffset:        locs[i].ByteOffset,
			ByteLength:        locs[i].ByteLength,
			HasImages:         src.HasImages,
			TokenEstimate:     src.TokenEstimate,
			IsOnActiveBranch:  1,
			CreatedAt:         src.CreatedAt,
		})
	}
	lastNode := dbNodes[len(dbNodes)-1]
	head := lastNode.NodeID
	forkedRecPtrs := make([]*daljournal.Record, len(newRecords))
	for i := range newRecords {
		forkedRecPtrs[i] = &newRecords[i]
	}
	forkedPreview := ComputeLatestPreview(dbNodes, forkedRecPtrs, j.Redactor())
	err = j.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		if cErr := tx.SessionNode.WithContext(ctx).CreateInBatches(dbNodes, 100); cErr != nil {
			return nil, fmt.Errorf("bulk insert forked session_nodes: %w", cErr)
		}
		if _, uErr := tx.Session.WithContext(ctx).
			Where(tx.Session.ID.Eq(newSessionID)).
			UpdateSimple(
				tx.Session.ActiveHeadNodeID.Value(head),
				tx.Session.LatestSeq.Value(lastNode.Seq),
				tx.Session.LastMessagePreview.Value(forkedPreview),
				tx.Session.UpdatedAt.Value(now),
			); uErr != nil {
			return nil, fmt.Errorf("update forked session head: %w", uErr)
		}
		return nil, nil
	})
	if err != nil {
		return 0, nil, err
	}
	return len(dbNodes), &head, nil
}

func (j *Coordinator) appendRecord(ctx context.Context, p appendRecordParams) (*model.SessionNode, error) {
	unlock := j.sessionLocks.Lock(p.SessionID)
	defer unlock()

	sessRow, err := j.db.ReaderQuery.Session.WithContext(ctx).
		Where(j.db.ReaderQuery.Session.ID.Eq(p.SessionID)).
		First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, errno.NotFound.WithMessage(fmt.Sprintf("Session %q not found.", p.SessionID))
		}
		return nil, fmt.Errorf("load session %q for journal append: %w", p.SessionID, err)
	}

	nextSeq, err := j.nextSeqForSession(ctx, p.SessionID, sessRow.LatestSeq)
	if err != nil {
		return nil, err
	}
	now := p.CreatedAt
	if now == "" {
		now = j.db.NowISO()
	}
	nodeID := constants.MustNewPrefixedID(constants.PrefixSessionNode)
	parentID := sse.CloneStringPtr(sessRow.ActiveHeadNodeID)

	rec := daljournal.Record{
		V:                 daljournal.FormatVersionV4,
		NodeID:            nodeID,
		ParentNodeID:      parentID,
		Seq:               nextSeq,
		Kind:              p.Kind,
		CreatedAt:         now,
		RunID:             p.RunID,
		ReplyToNodeID:     p.ReplyToNodeID,
		GitCheckpointRef:  p.GitCheckpointRef,
		HasFileChanges:    p.HasFileChanges,
		InputID:           p.InputID,
		SourceKind:        p.SourceKind,
		SourceConnectorID: p.SourceConnectorID,
		Data:              p.Data,
	}
	loc, err := j.store.Append(ctx, p.SessionID, rec)
	if err != nil {
		return nil, fmt.Errorf("append journal record for session %q: %w", p.SessionID, err)
	}

	node := &model.SessionNode{
		NodeID:            nodeID,
		SessionID:         p.SessionID,
		ParentNodeID:      parentID,
		Seq:               nextSeq,
		Kind:              p.Kind,
		Role:              p.Role,
		ReplyToNodeID:     p.ReplyToNodeID,
		RunID:             p.RunID,
		InputID:           p.InputID,
		SourceKind:        p.SourceKind,
		SourceConnectorID: p.SourceConnectorID,
		GitCheckpointRef:  p.GitCheckpointRef,
		HasFileChanges:    boolToInt64(p.HasFileChanges),
		ByteOffset:        loc.ByteOffset,
		ByteLength:        loc.ByteLength,
		HasImages:         boolToInt64(p.HasImages),
		TokenEstimate:     p.TokenEstimate,
		IsOnActiveBranch:  boolToInt64(p.OnActiveBranch),
		CreatedAt:         now,
	}

	err = j.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		if cErr := tx.SessionNode.WithContext(ctx).Create(node); cErr != nil {
			return nil, fmt.Errorf("insert session_node %q: %w", nodeID, cErr)
		}
		assigns := []field.AssignExpr{
			tx.Session.LatestSeq.Value(nextSeq),
			tx.Session.UpdatedAt.Value(now),
		}
		if p.AdvanceHead {
			assigns = append(assigns, tx.Session.ActiveHeadNodeID.Value(nodeID))
		}
		if p.MessagePreview != nil {
			assigns = append(assigns, tx.Session.LastMessagePreview.Value(*p.MessagePreview))
		}
		if _, uErr := tx.Session.WithContext(ctx).
			Where(tx.Session.ID.Eq(p.SessionID)).
			UpdateSimple(assigns...); uErr != nil {
			return nil, fmt.Errorf("update session seq for %q: %w", p.SessionID, uErr)
		}
		return nil, nil
	})
	if err != nil {
		return nil, err
	}
	return node, nil
}

func (j *Coordinator) nextSeqForSession(ctx context.Context, sessionID string, latestSeq int64) (int64, error) {
	sn := j.db.ReaderQuery.SessionNode
	last, err := sn.WithContext(ctx).
		Where(sn.SessionID.Eq(sessionID)).
		Order(sn.Seq.Desc()).
		First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return max(latestSeq+1, 1), nil
		}
		return 0, fmt.Errorf("query max seq for session %q: %w", sessionID, err)
	}
	return max(last.Seq, latestSeq) + 1, nil
}

func (j *Coordinator) maxChangedActiveSeq(ctx context.Context, sessionID string) (int64, bool, error) {
	sn := j.db.ReaderQuery.SessionNode
	row, err := sn.WithContext(ctx).
		Where(sn.SessionID.Eq(sessionID), sn.IsOnActiveBranch.Eq(1), sn.HasFileChanges.Eq(1)).
		Order(sn.Seq.Desc()).
		First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return 0, false, nil
		}
		return 0, false, fmt.Errorf("query max changed seq for %q: %w", sessionID, err)
	}
	return row.Seq, true, nil
}

func buildJournalItemMeta(
	at string,
	runID, inputID *string,
	event json.RawMessage,
	responseID, modelName string,
	usage *ItemUsage,
	outcome string,
	metadata any,
) journalItemMeta {
	meta := journalItemMeta{
		At:         at,
		ResponseID: responseID,
		Model:      modelName,
		Usage:      usage,
		Outcome:    outcome,
		Metadata:   metadata,
	}
	if runID != nil && *runID != "" {
		meta.RunID = *runID
	}
	if inputID != nil && *inputID != "" {
		meta.InputID = *inputID
	}
	if len(event) > 0 && json.Valid(event) {
		meta.Event = sse.CloneRawJSON(event)
	}
	return meta
}

func normalizeUserItemContent(content any) any {
	switch v := content.(type) {
	case nil:
		return []inputTextContentPart{}
	case string:
		if v == "" {
			return []inputTextContentPart{}
		}
		return []inputTextContentPart{{Type: "input_text", Text: v}}
	case []json.RawMessage:
		if len(v) == 0 {
			return []inputTextContentPart{}
		}
		return v
	case []inputTextContentPart:
		if len(v) == 0 {
			return []inputTextContentPart{}
		}
		return v
	default:
		return content
	}
}

func normalizeAssistantItemContent(content any, refusal string) []OutputContentPart {
	if strings.TrimSpace(refusal) != "" {
		return []OutputContentPart{{Type: "refusal", Refusal: refusal}}
	}
	switch v := content.(type) {
	case nil:
		return []OutputContentPart{}
	case []OutputContentPart:
		if v == nil {
			return []OutputContentPart{}
		}
		return v
	case string:
		if v == "" {
			return []OutputContentPart{}
		}
		return []OutputContentPart{{Type: "output_text", Text: v}}
	default:
		if raw, err := json.Marshal(v); err == nil {
			var parts []OutputContentPart
			if err := json.Unmarshal(raw, &parts); err == nil && len(parts) > 0 {
				return parts
			}
			var s string
			if err := json.Unmarshal(raw, &s); err == nil && s != "" {
				return []OutputContentPart{{Type: "output_text", Text: s}}
			}
		}
		return []OutputContentPart{}
	}
}

func normalizeJournalToolOutcome(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "failed", "error", "denied", "cancelled", "canceled":
		return "failed"
	case "retry":
		return "retry"
	default:
		return "success"
	}
}

// estimateItemTokenCount estimates BPE tokens for a dialogue item while
// skipping multi-megabyte Base64 input_image payloads so image attachments
// neither stall BPE tokenization nor inflate session_nodes.token_estimate.
func estimateItemTokenCount(content any, raw []byte, hasImages bool) int64 {
	if !hasImages && !bytes.Contains(raw, []byte(`"input_image"`)) {
		return EstimateTokenCount(string(raw))
	}
	var parts []json.RawMessage
	switch v := content.(type) {
	case []json.RawMessage:
		parts = v
	default:
		if encoded, err := json.Marshal(content); err == nil {
			_ = json.Unmarshal(encoded, &parts)
		}
	}
	if len(parts) == 0 {
		if hasImages {
			return estimatedTokensPerImage
		}
		return EstimateTokenCount(string(raw))
	}
	var tokens int64
	for _, part := range parts {
		if isInputImagePart(part) {
			tokens += estimatedTokensPerImage
			continue
		}
		tokens += EstimateTokenCount(string(part))
	}
	return tokens
}

func isInputImagePart(part []byte) bool {
	if len(part) == 0 {
		return false
	}
	// Fast check avoids unmarshaling multi-megabyte Base64 image payloads.
	if bytes.Contains(part, []byte(`"type":"input_image"`)) || bytes.Contains(part, []byte(`"type": "input_image"`)) {
		return true
	}
	if !bytes.Contains(part, []byte(`"input_image"`)) {
		return false
	}
	var hdr struct {
		Type string `json:"type"`
	}
	return json.Unmarshal(part, &hdr) == nil && hdr.Type == "input_image"
}

func boolToInt64(v bool) int64 {
	if v {
		return 1
	}
	return 0
}
