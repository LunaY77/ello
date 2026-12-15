package session

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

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

// Store returns the underlying M1-A1 JSONL v4 journal Store.
func (j *JournalCoordinator) Store() *journal.Store {
	return j.store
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
	payload := map[string]any{
		"cwd":   cwd,
		"agent": agent,
		"model": modelName,
	}
	if parentSessionID != nil && *parentSessionID != "" {
		payload["parent_session_id"] = *parentSessionID
	}
	if forkedFromNodeID != nil && *forkedFromNodeID != "" {
		payload["forked_from_node_id"] = *forkedFromNodeID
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
			Updates(map[string]any{
				"active_head_node_id": nodeID,
				"latest_seq":          0,
				"updated_at":          now,
			}); uErr != nil {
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
	Metadata          map[string]any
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
	meta := map[string]any{}
	if p.Metadata != nil {
		meta["metadata"] = p.Metadata
	}
	if p.RunID != nil {
		meta["run_id"] = *p.RunID
	}
	nested := map[string]any{
		"item": map[string]any{
			"type":    itemType,
			"role":    p.Role,
			"content": p.Content,
		},
		"meta": meta,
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
	metadata map[string]any,
	runID *string,
) (*model.SessionNode, error) {
	payload := map[string]any{
		"code": code,
		"text": text,
	}
	if metadata != nil {
		payload["metadata"] = metadata
	}
	raw, err := json.Marshal(payload)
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
	raw, err := json.Marshal(map[string]any{
		"summary":            summary,
		"first_kept_node_id": firstKeptNodeID,
		"tokens_before":      tokensBefore,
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
	data map[string]any,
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
		updates := map[string]any{
			"latest_seq": nextSeq,
			"updated_at": now,
		}
		if p.AdvanceHead {
			updates["active_head_node_id"] = nodeID
		}
		if _, uErr := tx.Session.WithContext(ctx).
			Where(tx.Session.ID.Eq(p.SessionID)).
			Updates(updates); uErr != nil {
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

// ReadNodesPage queries paginated session_nodes rows and reads ONLY their exact
// byte slices via journal.Store.ReadNodes ((*os.File).ReadAt).
func (j *JournalCoordinator) ReadNodesPage(
	ctx context.Context,
	sessionID string,
	activeOnly bool,
	afterSeq, beforeSeq *int64,
	limit int,
) (nodes []*model.SessionNode, records []*journal.Record, maxChangedSeq *int64, hasMore bool, err error) {
	sn := j.db.ReaderQuery.SessionNode
	q := sn.WithContext(ctx).Where(sn.SessionID.Eq(sessionID))
	if activeOnly {
		q = q.Where(sn.IsOnActiveBranch.Eq(1), sn.Kind.Neq(string(journal.KindSessionCreated)))
	}
	if afterSeq != nil {
		q = q.Where(sn.Seq.Gt(*afterSeq))
	}
	if beforeSeq != nil {
		q = q.Where(sn.Seq.Lt(*beforeSeq))
	}
	rows, err := q.Order(sn.Seq.Asc()).Limit(limit + 1).Find()
	if err != nil {
		return nil, nil, nil, false, fmt.Errorf("list session_nodes for %q: %w", sessionID, err)
	}
	hasMore = len(rows) > limit
	if hasMore {
		rows = rows[:limit]
	}

	maxChangedSeq, err = j.maxChangedActiveSeq(ctx, sessionID)
	if err != nil {
		return nil, nil, nil, false, err
	}
	if len(rows) == 0 {
		return rows, []*journal.Record{}, maxChangedSeq, hasMore, nil
	}
	recs, err := j.store.ReadNodes(ctx, sessionID, rows)
	if err != nil {
		return nil, nil, nil, false, fmt.Errorf("pread journal records for %q: %w", sessionID, err)
	}
	return rows, recs, maxChangedSeq, hasMore, nil
}

// ReadActiveRecords reads all active-branch records for sessionID using indexed
// ReadAt lookups (never scanning inactive branches).
func (j *JournalCoordinator) ReadActiveRecords(ctx context.Context, sessionID string) ([]*model.SessionNode, []*journal.Record, error) {
	sn := j.db.ReaderQuery.SessionNode
	nodes, err := sn.WithContext(ctx).
		Where(sn.SessionID.Eq(sessionID), sn.IsOnActiveBranch.Eq(1)).
		Order(sn.Seq.Asc()).
		Find()
	if err != nil {
		return nil, nil, fmt.Errorf("list active nodes for %q: %w", sessionID, err)
	}
	if len(nodes) == 0 {
		return nodes, []*journal.Record{}, nil
	}
	recs, err := j.store.ReadNodes(ctx, sessionID, nodes)
	if err != nil {
		return nil, nil, fmt.Errorf("read active journal records for %q: %w", sessionID, err)
	}
	return nodes, recs, nil
}

// ReadChainToNode loads the lineage chain from root up to upToNodeID (or the
// current active branch if upToNodeID is nil).
func (j *JournalCoordinator) ReadChainToNode(
	ctx context.Context,
	sessionID string,
	upToNodeID *string,
) ([]*model.SessionNode, []*journal.Record, error) {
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
		return nil, nil, errno.ResourceNotFound.WithMessage(fmt.Sprintf("Session node %q not found.", *upToNodeID))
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
// newSessionID's JSONL v4 journal and bulk-indexes its session_nodes.
func (j *JournalCoordinator) ForkJournal(
	ctx context.Context,
	sourceSessionID, newSessionID string,
	upToNodeID *string,
	cwd, agent, modelName string,
) (copiedCount int, headNodeID *string, err error) {
	srcNodes, srcRecs, err := j.ReadChainToNode(ctx, sourceSessionID, upToNodeID)
	if err != nil {
		return 0, nil, err
	}
	if len(srcNodes) == 0 {
		initNode, initErr := j.InitSession(ctx, newSessionID, cwd, agent, modelName, &sourceSessionID, upToNodeID)
		if initErr != nil {
			return 0, nil, initErr
		}
		return 0, &initNode.NodeID, nil
	}

	now := j.db.NowISO()
	newRecords := make([]journal.Record, 0, len(srcNodes))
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
		rec.V = journal.FormatVersionV4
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
			Role:              cloneStringPtr(src.Role),
			ReplyToNodeID:     cloneStringPtr(src.ReplyToNodeID),
			RunID:             cloneStringPtr(src.RunID),
			InputID:           cloneStringPtr(src.InputID),
			SourceKind:        cloneStringPtr(src.SourceKind),
			SourceConnectorID: cloneStringPtr(src.SourceConnectorID),
			GitCheckpointRef:  cloneStringPtr(src.GitCheckpointRef),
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
	err = j.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		if cErr := tx.SessionNode.WithContext(ctx).CreateInBatches(dbNodes, 100); cErr != nil {
			return nil, fmt.Errorf("bulk insert forked session_nodes: %w", cErr)
		}
		if _, uErr := tx.Session.WithContext(ctx).
			Where(tx.Session.ID.Eq(newSessionID)).
			Updates(map[string]any{
				"active_head_node_id": head,
				"latest_seq":          lastNode.Seq,
				"updated_at":          now,
			}); uErr != nil {
			return nil, fmt.Errorf("update forked session head: %w", uErr)
		}
		return nil, nil
	})
	if err != nil {
		return 0, nil, err
	}
	return len(dbNodes), &head, nil
}

func (j *JournalCoordinator) maxChangedActiveSeq(ctx context.Context, sessionID string) (*int64, error) {
	sn := j.db.ReaderQuery.SessionNode
	row, err := sn.WithContext(ctx).
		Where(sn.SessionID.Eq(sessionID), sn.IsOnActiveBranch.Eq(1), sn.HasFileChanges.Eq(1)).
		Order(sn.Seq.Desc()).
		First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, fmt.Errorf("query max changed seq for %q: %w", sessionID, err)
	}
	v := row.Seq
	return &v, nil
}

func boolToInt64(v bool) int64 {
	if v {
		return 1
	}
	return 0
}
