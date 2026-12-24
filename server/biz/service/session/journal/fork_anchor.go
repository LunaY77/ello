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

	parentIDSet := make(map[string]struct{})
	needFallbackSides := make([]*model.Session, 0)
	directByParent := make(map[string][]*model.SessionNode)
	seenDirect := make(map[string]struct{})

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
			if _, dup := seenDirect[anchorNode.NodeID]; !dup {
				seenDirect[anchorNode.NodeID] = struct{}{}
				directByParent[parentID] = append(directByParent[parentID], anchorNode)
			}
		} else {
			parentIDSet[parentID] = struct{}{}
			needFallbackSides = append(needFallbackSides, side)
		}
	}

	if jCoord == nil || jCoord.Store() == nil {
		return out
	}

	snippetByNodeID := readDialogueSnippetsByParent(ctx, jCoord, directByParent)

	// For non-dialogue anchors (e.g. run.ended), batch-load dialogue nodes across
	// referenced parent sessions once, then pick the latest dialogue node with
	// seq <= anchor.seq for each side chat.
	fallbackNodesByParent := make(map[string][]*model.SessionNode)
	if len(parentIDSet) > 0 {
		parentIDs := make([]string, 0, len(parentIDSet))
		for pid := range parentIDSet {
			parentIDs = append(parentIDs, pid)
		}
		dialogueNodes, dErr := sn.WithContext(ctx).
			Where(
				sn.SessionID.In(parentIDs...),
				sn.Kind.Eq(daljournal.KindItem),
				sn.Role.In("user", "assistant"),
			).
			Order(sn.SessionID.Asc(), sn.Seq.Desc()).
			Find()
		if dErr == nil {
			for _, n := range dialogueNodes {
				if n != nil {
					fallbackNodesByParent[n.SessionID] = append(fallbackNodesByParent[n.SessionID], n)
				}
			}
		}
	}

	// Pick up to 4 candidate dialogue nodes at or before each non-dialogue anchor
	// so tool-only assistant items skip cleanly to the nearest visible message.
	fallbackToReadByParent := make(map[string][]*model.SessionNode)
	fallbackCandidatesBySide := make(map[string][]*model.SessionNode, len(needFallbackSides))
	seenFallbackNode := make(map[string]struct{})
	for _, side := range needFallbackSides {
		parentID := strings.TrimSpace(*side.ForkedFromSessionID)
		anchorNode := nodeByID[strings.TrimSpace(*side.ForkedAtNodeID)]
		if anchorNode == nil {
			continue
		}
		candidates := make([]*model.SessionNode, 0, 4)
		for _, dn := range fallbackNodesByParent[parentID] {
			if dn.Seq <= anchorNode.Seq {
				candidates = append(candidates, dn)
				if _, already := snippetByNodeID[dn.NodeID]; !already {
					if _, queued := seenFallbackNode[dn.NodeID]; !queued {
						seenFallbackNode[dn.NodeID] = struct{}{}
						fallbackToReadByParent[parentID] = append(fallbackToReadByParent[parentID], dn)
					}
				}
				if len(candidates) >= 4 {
					break
				}
			}
		}
		fallbackCandidatesBySide[side.ID] = candidates
	}
	for nid, snip := range readDialogueSnippetsByParent(ctx, jCoord, fallbackToReadByParent) {
		snippetByNodeID[nid] = snip
	}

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
