package session

import (
	"context"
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

// ReadNodesPage queries paginated session_nodes rows and reads only their exact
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

	maxSeq, hasChanged, err := j.maxChangedActiveSeq(ctx, sessionID)
	if err != nil {
		return nil, nil, nil, false, err
	}
	if hasChanged {
		maxChangedSeq = &maxSeq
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
			UpdateSimple(
				tx.Session.ActiveHeadNodeID.Value(head),
				tx.Session.LatestSeq.Value(lastNode.Seq),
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

func (j *JournalCoordinator) maxChangedActiveSeq(ctx context.Context, sessionID string) (int64, bool, error) {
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

func boolToInt64(v bool) int64 {
	if v {
		return 1
	}
	return 0
}
