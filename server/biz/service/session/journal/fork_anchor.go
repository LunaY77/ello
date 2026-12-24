package journal

import (
	"context"
	"strings"

	"github.com/LunaY77/ello/server/biz/dal"
	daljournal "github.com/LunaY77/ello/server/biz/dal/journal"
	"github.com/LunaY77/ello/server/biz/dal/model"
)

// ForkAnchorMeta holds the resolved parent-session sequence number and clean
// single-line origin message snippet derived from a forked_at_node_id anchor.
type ForkAnchorMeta struct {
	AnchorSeq     *int64
	OriginSnippet *string
}

// ResolveForkAnchorMeta resolves the sequence number and clean origin snippet
// for a single (parentSessionID, forkedAtNodeID) anchor pair. Missing nodes or
// unreadable journal payloads degrade cleanly to zero fields.
func (j *Coordinator) ResolveForkAnchorMeta(
	ctx context.Context,
	parentSessionID string,
	forkedAtNodeID *string,
) ForkAnchorMeta {
	if j == nil || j.db == nil || strings.TrimSpace(parentSessionID) == "" ||
		forkedAtNodeID == nil || strings.TrimSpace(*forkedAtNodeID) == "" {
		return ForkAnchorMeta{}
	}
	nodeID := strings.TrimSpace(*forkedAtNodeID)
	fakeSide := &model.Session{
		ID:                  "single",
		ForkedFromSessionID: &parentSessionID,
		ForkedAtNodeID:      &nodeID,
	}
	byID := j.BatchResolveForkAnchorMeta(ctx, []*model.Session{fakeSide})
	return byID["single"]
}

// BatchResolveForkAnchorMeta resolves fork_anchor_seq and origin_snippet for a
// batch of side-chat session rows with bounded SQL queries and O(k) ReadAt
// journal reads (zero N+1 per side chat).
//
// Resolution rule:
//   - fork_anchor_seq always reflects the exact seq of forked_at_node_id in its
//     parent session's session_nodes table.
//   - origin_snippet prefers the visible user/assistant dialogue text on
//     forked_at_node_id itself; when forked_at_node_id points to a non-dialogue
//     node (such as run.ended or tool output), it walks backward to the latest
//     visible user/assistant dialogue node at or before anchor.seq in that parent.
func (j *Coordinator) BatchResolveForkAnchorMeta(
	ctx context.Context,
	sideRows []*model.Session,
) map[string]ForkAnchorMeta {
	if j == nil || j.db == nil || len(sideRows) == 0 {
		return map[string]ForkAnchorMeta{}
	}
	return batchResolveForkAnchors(ctx, j.db, j, sideRows)
}

// BatchResolveForkAnchorSeqOnly resolves fork_anchor_seq from SQLite alone
// when callers hydrate sessions without a journal Coordinator.
func BatchResolveForkAnchorSeqOnly(
	ctx context.Context,
	db *dal.DBPair,
	sideRows []*model.Session,
) map[string]ForkAnchorMeta {
	if db == nil || len(sideRows) == 0 {
		return map[string]ForkAnchorMeta{}
	}
	return batchResolveForkAnchors(ctx, db, nil, sideRows)
}

const (
	// fallbackMaxSQLRowsPerParent caps candidate dialogue-role rows fetched per
	// parent session when resolving origin snippets past reasoning/tool items.
	fallbackMaxSQLRowsPerParent = 128
	// fallbackCandidateScanLimit caps the number of journal ReadAt candidates
	// inspected per side chat so long tool-call chains resolve without unbounded I/O.
	fallbackCandidateScanLimit = 64
	// fallbackReadBatchSize reads fallback candidates in small descending batches
	// so common 1-2 hop fallbacks avoid reading unnecessary records from disk.
	fallbackReadBatchSize = 8
)

func batchResolveForkAnchors(
	ctx context.Context,
	db *dal.DBPair,
	jCoord *Coordinator,
	sideRows []*model.Session,
) map[string]ForkAnchorMeta {
	out := make(map[string]ForkAnchorMeta, len(sideRows))
	anchorNodeIDs := make([]string, 0, len(sideRows))
	seenNodeID := make(map[string]struct{}, len(sideRows))
	for _, side := range sideRows {
		if side == nil || side.ForkedFromSessionID == nil || side.ForkedAtNodeID == nil {
			continue
		}
		nid := strings.TrimSpace(*side.ForkedAtNodeID)
		if nid == "" {
			continue
		}
		if _, dup := seenNodeID[nid]; !dup {
			seenNodeID[nid] = struct{}{}
			anchorNodeIDs = append(anchorNodeIDs, nid)
		}
	}
	if len(anchorNodeIDs) == 0 {
		return out
	}

	sn := db.ReaderQuery.SessionNode
	anchorNodes, err := sn.WithContext(ctx).
		Where(sn.NodeID.In(anchorNodeIDs...)).
		Find()
	if err != nil || len(anchorNodes) == 0 {
		return out
	}

	nodeByID := make(map[string]*model.SessionNode, len(anchorNodes))
	for _, n := range anchorNodes {
		if n != nil {
			nodeByID[n.NodeID] = n
		}
	}

	maxAnchorSeqByParent := make(map[string]int64)
	needFallbackSides := make([]*model.Session, 0)
	directSides := make([]*model.Session, 0, len(sideRows))
	directByParent := make(map[string][]*model.SessionNode)
	seenDirect := make(map[string]struct{})
	enqueueFallback := func(side *model.Session, parentID string, anchorSeq int64) {
		needFallbackSides = append(needFallbackSides, side)
		if prev, ok := maxAnchorSeqByParent[parentID]; !ok || anchorSeq > prev {
			maxAnchorSeqByParent[parentID] = anchorSeq
		}
	}

	for _, side := range sideRows {
		if side == nil || side.ForkedFromSessionID == nil || side.ForkedAtNodeID == nil {
			continue
		}
		parentID := strings.TrimSpace(*side.ForkedFromSessionID)
		nid := strings.TrimSpace(*side.ForkedAtNodeID)
		anchorNode := nodeByID[nid]
		if anchorNode == nil || anchorNode.SessionID != parentID {
			continue
		}
		seqCopy := anchorNode.Seq
		out[side.ID] = ForkAnchorMeta{AnchorSeq: &seqCopy}

		if jCoord == nil || jCoord.Store() == nil {
			continue
		}
		if isVisibleDialogueNode(anchorNode) {
			directSides = append(directSides, side)
			if _, dup := seenDirect[anchorNode.NodeID]; !dup {
				seenDirect[anchorNode.NodeID] = struct{}{}
				directByParent[parentID] = append(directByParent[parentID], anchorNode)
			}
		} else {
			enqueueFallback(side, parentID, anchorNode.Seq)
		}
	}

	if jCoord == nil || jCoord.Store() == nil {
		return out
	}

	checkedNodes := make(map[string]struct{}, len(seenDirect))
	snippetByNodeID := readDialogueSnippetsByParent(ctx, jCoord, directByParent, checkedNodes)

	// Assistant reasoning and function_call records share Kind="item" and
	// Role="assistant" but yield no visible dialogue text. Enqueue any direct
	// anchor that produced an empty snippet so it falls back to the nearest
	// preceding visible user/assistant message.
	for _, side := range directSides {
		parentID := strings.TrimSpace(*side.ForkedFromSessionID)
		nid := strings.TrimSpace(*side.ForkedAtNodeID)
		if snippetByNodeID[nid] != "" {
			continue
		}
		if anchorNode := nodeByID[nid]; anchorNode != nil {
			enqueueFallback(side, parentID, anchorNode.Seq)
		}
	}

	fallbackCandidatesBySide := loadFallbackCandidates(
		ctx,
		db,
		needFallbackSides,
		nodeByID,
		maxAnchorSeqByParent,
		checkedNodes,
		snippetByNodeID,
	)
	resolveFallbackSnippetsInBatches(
		ctx,
		jCoord,
		needFallbackSides,
		fallbackCandidatesBySide,
		snippetByNodeID,
		checkedNodes,
	)

	for _, side := range sideRows {
		if side == nil || side.ForkedAtNodeID == nil {
			continue
		}
		meta, exists := out[side.ID]
		if !exists {
			continue
		}
		nid := strings.TrimSpace(*side.ForkedAtNodeID)
		if snip := snippetByNodeID[nid]; snip != "" {
			s := snip
			meta.OriginSnippet = &s
			out[side.ID] = meta
			continue
		}
		for _, cand := range fallbackCandidatesBySide[side.ID] {
			if snip := snippetByNodeID[cand.NodeID]; snip != "" {
				s := snip
				meta.OriginSnippet = &s
				out[side.ID] = meta
				break
			}
		}
	}
	return out
}

func loadFallbackCandidates(
	ctx context.Context,
	db *dal.DBPair,
	needFallbackSides []*model.Session,
	nodeByID map[string]*model.SessionNode,
	maxAnchorSeqByParent map[string]int64,
	checkedNodes map[string]struct{},
	snippetByNodeID map[string]string,
) map[string][]*model.SessionNode {
	fallbackCandidatesBySide := make(map[string][]*model.SessionNode, len(needFallbackSides))
	if len(needFallbackSides) == 0 || len(maxAnchorSeqByParent) == 0 {
		return fallbackCandidatesBySide
	}

	sn := db.ReaderQuery.SessionNode
	fallbackNodesByParent := make(map[string][]*model.SessionNode, len(maxAnchorSeqByParent))
	for parentID, maxAnchorSeq := range maxAnchorSeqByParent {
		dialogueNodes, err := sn.WithContext(ctx).
			Where(
				sn.SessionID.Eq(parentID),
				sn.Kind.Eq(daljournal.KindItem),
				sn.Role.In("user", "assistant"),
				sn.Seq.Lte(maxAnchorSeq),
			).
			Order(sn.Seq.Desc()).
			Limit(fallbackMaxSQLRowsPerParent).
			Find()
		if err == nil {
			fallbackNodesByParent[parentID] = dialogueNodes
		}
	}

	for _, side := range needFallbackSides {
		parentID := strings.TrimSpace(*side.ForkedFromSessionID)
		anchorNode := nodeByID[strings.TrimSpace(*side.ForkedAtNodeID)]
		if anchorNode == nil {
			continue
		}
		parentNodes := fallbackNodesByParent[parentID]
		candidates := collectFallbackCandidates(parentNodes, anchorNode.Seq, checkedNodes, snippetByNodeID)
		// If a parent had more than fallbackMaxSQLRowsPerParent items above an
		// older anchor, fetch a targeted bounded window for that anchor seq.
		if len(candidates) == 0 && len(parentNodes) == fallbackMaxSQLRowsPerParent {
			oldest := parentNodes[len(parentNodes)-1]
			if oldest != nil && anchorNode.Seq < oldest.Seq {
				extraNodes, err := sn.WithContext(ctx).
					Where(
						sn.SessionID.Eq(parentID),
						sn.Kind.Eq(daljournal.KindItem),
						sn.Role.In("user", "assistant"),
						sn.Seq.Lte(anchorNode.Seq),
					).
					Order(sn.Seq.Desc()).
					Limit(fallbackCandidateScanLimit).
					Find()
				if err == nil {
					candidates = collectFallbackCandidates(extraNodes, anchorNode.Seq, checkedNodes, snippetByNodeID)
				}
			}
		}
		fallbackCandidatesBySide[side.ID] = candidates
	}
	return fallbackCandidatesBySide
}

func collectFallbackCandidates(
	parentNodes []*model.SessionNode,
	anchorSeq int64,
	checkedNodes map[string]struct{},
	snippetByNodeID map[string]string,
) []*model.SessionNode {
	candidates := make([]*model.SessionNode, 0, min(len(parentNodes), fallbackCandidateScanLimit))
	for _, dn := range parentNodes {
		if dn == nil || dn.Seq > anchorSeq {
			continue
		}
		// Skip nodes already confirmed to have no visible dialogue text (e.g.
		// reasoning/function_call items), while retaining already-read dialogue
		// nodes with cached non-empty snippets so sibling side chats anchored
		// after them still resolve to that nearest dialogue node.
		if _, checked := checkedNodes[dn.NodeID]; checked && snippetByNodeID[dn.NodeID] == "" {
			continue
		}
		candidates = append(candidates, dn)
		if len(candidates) >= fallbackCandidateScanLimit {
			break
		}
	}
	return candidates
}

// resolveFallbackSnippetsInBatches reads candidate dialogue nodes in small
// descending batches so common short fallbacks perform minimal disk I/O while
// long contiguous tool/reasoning runs still resolve to the nearest visible text.
func resolveFallbackSnippetsInBatches(
	ctx context.Context,
	jCoord *Coordinator,
	needFallbackSides []*model.Session,
	fallbackCandidatesBySide map[string][]*model.SessionNode,
	snippetByNodeID map[string]string,
	checkedNodes map[string]struct{},
) {
	if len(needFallbackSides) == 0 {
		return
	}
	resolvedSides := make(map[string]struct{}, len(needFallbackSides))
	for offset := 0; offset < fallbackCandidateScanLimit; offset += fallbackReadBatchSize {
		toReadByParent := make(map[string][]*model.SessionNode)
		queued := make(map[string]struct{})
		pendingCount := 0

		for _, side := range needFallbackSides {
			if _, done := resolvedSides[side.ID]; done {
				continue
			}
			candidates := fallbackCandidatesBySide[side.ID]
			found := false
			for _, cand := range candidates {
				if snippetByNodeID[cand.NodeID] != "" {
					found = true
					break
				}
				if _, checked := checkedNodes[cand.NodeID]; !checked {
					// Stop at the first unread newer candidate so an older cached
					// snippet deeper in the list cannot short-circuit ahead of it.
					break
				}
			}
			if found || offset >= len(candidates) {
				resolvedSides[side.ID] = struct{}{}
				continue
			}
			pendingCount++
			parentID := strings.TrimSpace(*side.ForkedFromSessionID)
			end := min(len(candidates), offset+fallbackReadBatchSize)
			for _, cand := range candidates[offset:end] {
				if _, seen := checkedNodes[cand.NodeID]; seen {
					continue
				}
				if _, dup := queued[cand.NodeID]; dup {
					continue
				}
				queued[cand.NodeID] = struct{}{}
				toReadByParent[parentID] = append(toReadByParent[parentID], cand)
			}
		}

		if pendingCount == 0 {
			break
		}
		if len(toReadByParent) == 0 {
			continue
		}
		for nid, snip := range readDialogueSnippetsByParent(ctx, jCoord, toReadByParent, checkedNodes) {
			snippetByNodeID[nid] = snip
		}
	}
}

func isVisibleDialogueNode(n *model.SessionNode) bool {
	if n == nil || n.Kind != daljournal.KindItem || n.Role == nil {
		return false
	}
	return *n.Role == "user" || *n.Role == "assistant"
}

func readDialogueSnippetsByParent(
	ctx context.Context,
	jCoord *Coordinator,
	byParent map[string][]*model.SessionNode,
	checkedNodes map[string]struct{},
) map[string]string {
	out := make(map[string]string)
	if len(byParent) == 0 || jCoord == nil || jCoord.Store() == nil {
		return out
	}
	redactor := jCoord.Redactor()
	for parentID, nodes := range byParent {
		if len(nodes) == 0 {
			continue
		}
		recs, err := jCoord.Store().ReadNodes(ctx, parentID, nodes)
		if err != nil {
			continue
		}
		for i, n := range nodes {
			if n != nil && checkedNodes != nil {
				checkedNodes[n.NodeID] = struct{}{}
			}
			if i >= len(recs) || recs[i] == nil || n == nil || n.Role == nil {
				continue
			}
			if text, ok := ExtractVisibleDialogueText(*n.Role, recs[i].Data); ok {
				if snip := FormatOriginSnippet(text, redactor); snip != "" {
					out[n.NodeID] = snip
				}
			}
		}
	}
	return out
}
