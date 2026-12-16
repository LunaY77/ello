package session

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"gorm.io/gen/field"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/journal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	"github.com/LunaY77/ello/server/pkg/errno"
)

type sideChatMergedNoticeMeta struct {
	SideChatSessionID string `json:"side_chat_session_id"`
	Mode              string `json:"mode"`
	TurnsMerged       int    `json:"turns_merged"`
}

type storedHandoffNoticeEnvelope struct {
	Code     string `json:"code"`
	Metadata struct {
		SourceSessionID string `json:"source_session_id"`
	} `json:"metadata"`
}

// PromoteSession losslessly promotes a btw/ephemeral side-chat to a standalone
// project session.
func (s *Service) PromoteSession(ctx context.Context, sessionID string, req PromoteSessionRequest) (*Response, error) {
	existing, err := s.requireSession(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	if existing.SessionKind != string(KindBtw) && existing.Ephemeral == 0 {
		return nil, errno.Conflict.WithMessage(fmt.Sprintf("Session %q is already a standalone session.", sessionID))
	}
	expectedRev := existing.Revision
	if req.ExpectedRevision != nil {
		expectedRev = *req.ExpectedRevision
	}
	now := s.db.NowISO()
	err = s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		live, lErr := tx.Session.WithContext(ctx).Where(tx.Session.ID.Eq(sessionID)).First()
		if lErr != nil {
			return nil, fmt.Errorf("reload session %q for promote: %w", sessionID, lErr)
		}
		if live.Revision != expectedRev {
			return nil, errno.RevisionConflict.WithMessage(fmt.Sprintf("Session %q revision mismatch.", sessionID))
		}
		rev := live.Revision + 1
		assigns := []field.AssignExpr{
			tx.Session.SessionKind.Value(string(KindProject)),
			tx.Session.Ephemeral.Value(0),
			tx.Session.Revision.Value(rev),
			tx.Session.UpdatedAt.Value(now),
		}
		if req.Title != nil {
			assigns = append(assigns, tx.Session.Title.Value(strings.TrimSpace(*req.Title)))
		}
		if _, uErr := tx.Session.WithContext(ctx).Where(tx.Session.ID.Eq(sessionID)).UpdateSimple(assigns...); uErr != nil {
			return nil, fmt.Errorf("promote session %q: %w", sessionID, uErr)
		}
		return []dal.OutboxEvent{{
			Entity:   "session",
			Action:   dal.ChangeActionUpdated,
			EntityID: sessionID,
			Scope:    map[string]string{"bot_id": live.BotID, "session_id": sessionID},
			Revision: &rev,
			Patch:    sessionPromotedPatch{SessionKind: string(KindProject), Ephemeral: false},
		}}, nil
	})
	if err != nil {
		return nil, err
	}
	return s.GetSession(ctx, sessionID)
}

// MergeSideChat appends a structured summary (or verbatim tail) from a btw
// side-chat to the tail of its parent session (preserving parent KV cache)
// and archives the side-chat.
func (s *Service) MergeSideChat(
	ctx context.Context,
	mainSessionID, sideChatID string,
	req MergeSideChatRequest,
) (*MergeSideChatResponse, error) {
	mainRow, err := s.requireSession(ctx, mainSessionID)
	if err != nil {
		return nil, err
	}
	sideRow, err := s.requireSession(ctx, sideChatID)
	if err != nil {
		return nil, err
	}
	if sideRow.ForkedFromSessionID == nil || *sideRow.ForkedFromSessionID != mainRow.ID || sideRow.SessionKind != string(KindBtw) {
		return nil, errno.InvalidRequest.WithMessage(
			fmt.Sprintf("Session %q is not a btw side-chat forked from %q.", sideChatID, mainSessionID),
		)
	}

	mode := req.Mode
	if mode == "" {
		mode = SideChatMergeSummary
	}
	_, sideRecs, err := s.journal.ReadActiveRecords(ctx, sideRow.ID)
	if err != nil {
		return nil, err
	}
	prefixCount := s.resolveSideChatPrefixCount(ctx, mainRow, sideRow, sideRecs)
	summary, turnsMerged := CompileSideChatMerge(sideRecs, sideRow.ID, prefixCount, mode, req.Conclusion)

	mergedNode, err := s.journal.AppendNotice(ctx, mainRow.ID, "side_chat.merged", summary, sideChatMergedNoticeMeta{
		SideChatSessionID: sideRow.ID,
		Mode:              string(mode),
		TurnsMerged:       turnsMerged,
	}, nil)
	if err != nil {
		return nil, err
	}

	now := s.db.NowISO()
	_ = s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		live, lErr := tx.Session.WithContext(ctx).Where(tx.Session.ID.Eq(sideRow.ID)).First()
		if lErr != nil || live.ArchivedAt != nil {
			return nil, nil
		}
		rev := live.Revision + 1
		if _, uErr := tx.Session.WithContext(ctx).Where(tx.Session.ID.Eq(sideRow.ID)).UpdateSimple(
			tx.Session.ArchivedAt.Value(now),
			tx.Session.Revision.Value(rev),
			tx.Session.UpdatedAt.Value(now),
		); uErr != nil {
			return nil, uErr
		}
		return []dal.OutboxEvent{{
			Entity:   "session",
			Action:   dal.ChangeActionUpdated,
			EntityID: sideRow.ID,
			Scope:    map[string]string{"bot_id": live.BotID, "session_id": sideRow.ID},
			Revision: &rev,
			Patch:    sessionArchivedPatch{ArchivedAt: now},
		}}, nil
	})

	return &MergeSideChatResponse{
		MainSessionID:    mainRow.ID,
		SideChatID:       sideRow.ID,
		MergedNodeID:     mergedNode.NodeID,
		MergedSeq:        mergedNode.Seq,
		Summary:          summary,
		TurnsMerged:      turnsMerged,
		KVCachePreserved: true,
	}, nil
}

func (s *Service) resolveSideChatPrefixCount(
	ctx context.Context,
	mainRow, sideRow *model.Session,
	sideRecs []*journal.Record,
) int {
	for i, rec := range sideRecs {
		if rec != nil && rec.Kind == journal.KindSystemNotice && isHandoffPackFrom(rec.Data, mainRow.ID) {
			return i + 1
		}
	}
	if sideRow.ForkedAtNodeID == nil || *sideRow.ForkedAtNodeID == "" {
		return 0
	}
	chain, _, err := s.journal.ReadChainToNode(ctx, mainRow.ID, sideRow.ForkedAtNodeID)
	if err != nil {
		return 0
	}
	return len(chain)
}

func isHandoffPackFrom(raw json.RawMessage, mainSessionID string) bool {
	var notice storedHandoffNoticeEnvelope
	if err := json.Unmarshal(raw, &notice); err != nil {
		return false
	}
	if notice.Code != "handoff.pack" && notice.Code != "handoff.received" {
		return false
	}
	return notice.Metadata.SourceSessionID == mainSessionID
}
