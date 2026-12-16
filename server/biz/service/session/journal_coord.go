package session

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"gorm.io/gen/field"
	"gorm.io/gorm"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/journal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	"github.com/LunaY77/ello/server/pkg/constants"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// JournalCoordinator synchronizes append-only JSONL v4 journal files with
// SQLite session_nodes byte-offset indexes and session head pointers.
type JournalCoordinator struct {
	db    *dal.DBPair
	store *journal.Store
}

// NewJournalCoordinator constructs a JournalCoordinator backed by db and store.
func NewJournalCoordinator(db *dal.DBPair, store *journal.Store) *JournalCoordinator {
	return &JournalCoordinator{db: db, store: store}
}

// Store returns the underlying append-only JSONL v4 journal Store.
func (j *JournalCoordinator) Store() *journal.Store {
	return j.store
}

type sessionCreatedRecordData struct {
	CWD              string `json:"cwd"`
	Agent            string `json:"agent"`
	Model            string `json:"model"`
	ParentSessionID  string `json:"parent_session_id,omitempty"`
	ForkedFromNodeID string `json:"forked_from_node_id,omitempty"`
}

type journalItemBody struct {
	Type    string `json:"type"`
	Role    string `json:"role"`
	Content any    `json:"content"`
}

type journalItemMeta struct {
	Metadata any    `json:"metadata,omitempty"`
	RunID    string `json:"run_id,omitempty"`
}

type journalItemRecordData struct {
	Item journalItemBody `json:"item"`
	Meta journalItemMeta `json:"meta"`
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

// InitSession appends the initial seq=0 session.created record to disk and
// indexes it in session_nodes.
func (j *JournalCoordinator) InitSession(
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
	rec := journal.Record{
		V:         journal.FormatVersionV4,
		NodeID:    nodeID,
		Seq:       0,
		Kind:      journal.KindSessionCreated,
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
		Kind:             journal.KindSessionCreated,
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

// AppendItemParams specifies fields for appending a dialogue item record.
type AppendItemParams struct {
	SessionID         string
	Role              string
	Content           any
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

// AppendItem appends a records_v4 KindItem record to the session journal and
// atomically updates session_nodes and sessions head/seq pointers.
func (j *JournalCoordinator) AppendItem(ctx context.Context, p AppendItemParams) (*model.SessionNode, error) {
	itemType := "message"
	switch p.Role {
	case "user":
		itemType = "user_message"
	case "assistant":
		itemType = "assistant_message"
	}
	meta := journalItemMeta{Metadata: p.Metadata}
	if p.RunID != nil {
		meta.RunID = *p.RunID
	}
	nested := journalItemRecordData{
		Item: journalItemBody{
			Type:    itemType,
			Role:    p.Role,
			Content: p.Content,
		},
		Meta: meta,
	}
	raw, err := json.Marshal(nested)
	if err != nil {
		return nil, fmt.Errorf("marshal item record data: %w", err)
	}
	role := p.Role
	tokEst := int64((len(raw) + 3) / 4)
	return j.appendRecord(ctx, appendRecordParams{
		SessionID:         p.SessionID,
		Kind:              journal.KindItem,
		Role:              &role,
		ReplyToNodeID:     p.ReplyToNodeID,
		RunID:             p.RunID,
		InputID:           p.InputID,
		SourceKind:        p.SourceKind,
		SourceConnectorID: p.SourceConnectorID,
		GitCheckpointRef:  p.GitCheckpointRef,
		HasFileChanges:    p.HasFileChanges,
		HasImages:         p.HasImages,
		TokenEstimate:     tokEst,
		OnActiveBranch:    true,
		AdvanceHead:       true,
		Data:              raw,
	})
}

// AppendNotice appends a KindSystemNotice record on the active branch.
func (j *JournalCoordinator) AppendNotice(
	ctx context.Context,
	sessionID, code, text string,
	metadata any,
	runID *string,
) (*model.SessionNode, error) {
	raw, err := json.Marshal(journalNoticeRecordData{
		Code:     code,
		Text:     text,
		Metadata: metadata,
	})
	if err != nil {
		return nil, fmt.Errorf("marshal system.notice payload: %w", err)
	}
	return j.appendRecord(ctx, appendRecordParams{
		SessionID:      sessionID,
		Kind:           journal.KindSystemNotice,
		RunID:          runID,
		TokenEstimate:  int64((len(text) + 3) / 4),
		OnActiveBranch: true,
		AdvanceHead:    true,
		Data:           raw,
	})
}

// AppendCompaction appends a KindCompaction checkpoint record on the active branch.
func (j *JournalCoordinator) AppendCompaction(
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
		Kind:           journal.KindCompaction,
		TokenEstimate:  int64((len(summary) + 3) / 4),
		OnActiveBranch: true,
		AdvanceHead:    true,
		Data:           raw,
	})
}

// AppendControlRecord appends a non-branch control record (e.g. rewind.applied,
// rewind.restored, run.started, run.ended) to the journal and returns the
// prepared SessionNode without modifying active_head_node_id.
func (j *JournalCoordinator) AppendControlRecord(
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
	Data              json.RawMessage
}

func (j *JournalCoordinator) appendRecord(ctx context.Context, p appendRecordParams) (*model.SessionNode, error) {
	sessRow, err := j.db.ReaderQuery.Session.WithContext(ctx).
		Where(j.db.ReaderQuery.Session.ID.Eq(p.SessionID)).
		First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, errno.ResourceNotFound.WithMessage(fmt.Sprintf("Session %q not found.", p.SessionID))
		}
		return nil, fmt.Errorf("load session %q for journal append: %w", p.SessionID, err)
	}

	nextSeq, err := j.nextSeqForSession(ctx, p.SessionID, sessRow.LatestSeq)
	if err != nil {
		return nil, err
	}
	now := j.db.NowISO()
	nodeID := constants.MustNewPrefixedID(constants.PrefixSessionNode)
	parentID := cloneStringPtr(sessRow.ActiveHeadNodeID)

	rec := journal.Record{
		V:                 journal.FormatVersionV4,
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

func (j *JournalCoordinator) nextSeqForSession(ctx context.Context, sessionID string, latestSeq int64) (int64, error) {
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
