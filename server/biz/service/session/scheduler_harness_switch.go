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
)

type harnessSwitchEpochMeta struct {
	FromHarness     string `json:"from_harness"`
	ToHarness       string `json:"to_harness"`
	SyncMode        string `json:"sync_mode"`
	ReusedNativeRef bool   `json:"reused_native_ref"`
}

func (s *RunScheduler) applyPendingHarnessSwitch(
	ctx context.Context,
	sessRow *model.Session,
	currentRunID string,
) (*model.Session, string, error) {
	live, err := s.requireSession(ctx, sessRow.ID)
	if err != nil {
		return sessRow, "", err
	}
	if live.PendingHarnessSwitch == nil || strings.TrimSpace(*live.PendingHarnessSwitch) == "" {
		return live, "", nil
	}
	prevHarness := live.HarnessID
	targetHarness := strings.TrimSpace(*live.PendingHarnessSwitch)
	if targetHarness == prevHarness {
		updated, cErr := s.clearNoopPendingSwitch(ctx, live)
		return updated, "", cErr
	}

	preNodes, preRecs := s.loadPreTurnActiveRecords(ctx, live.ID, currentRunID)
	headNodeID := live.ActiveHeadNodeID
	if len(preNodes) > 0 {
		nid := preNodes[len(preNodes)-1].NodeID
		headNodeID = &nid
	}
	targetRef, handoffMD, syncMode := s.buildHarnessSwitchPlan(ctx, live, prevHarness, targetHarness, preNodes, preRecs, headNodeID)

	updated, err := s.commitPendingHarnessSwitchTx(ctx, live.ID, prevHarness, targetHarness, targetRef, headNodeID)
	if err != nil {
		return live, "", err
	}
	if s.journal != nil {
		_, _ = s.journal.AppendNotice(ctx, live.ID, "harness.epoch",
			fmt.Sprintf("Switched harness from %s to %s for new turn.", prevHarness, targetHarness),
			harnessSwitchEpochMeta{
				FromHarness:     prevHarness,
				ToHarness:       targetHarness,
				SyncMode:        syncMode,
				ReusedNativeRef: targetRef != nil,
			}, nil)
	}
	return updated, handoffMD, nil
}

func (s *RunScheduler) clearNoopPendingSwitch(ctx context.Context, live *model.Session) (*model.Session, error) {
	now := s.db.NowISO()
	err := s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		cur, lErr := tx.Session.WithContext(ctx).Where(tx.Session.ID.Eq(live.ID)).First()
		if lErr != nil {
			return nil, lErr
		}
		newRev := cur.Revision + 1
		if _, uErr := tx.Session.WithContext(ctx).Where(tx.Session.ID.Eq(live.ID)).UpdateSimple(
			tx.Session.PendingHarnessSwitch.Null(),
			tx.Session.Revision.Value(newRev),
			tx.Session.UpdatedAt.Value(now),
		); uErr != nil {
			return nil, uErr
		}
		return []dal.OutboxEvent{{
			Entity:   "session",
			Action:   dal.ChangeActionUpdated,
			EntityID: cur.ID,
			Scope:    map[string]string{"bot_id": cur.BotID, "session_id": cur.ID},
			Revision: &newRev,
			Patch:    sessionPendingSwitchClearedPatch{PendingHarnessSwitch: nil},
		}}, nil
	})
	if err != nil {
		return live, err
	}
	return s.requireSession(ctx, live.ID)
}

func (s *RunScheduler) loadPreTurnActiveRecords(
	ctx context.Context,
	sessionID string,
	currentRunID string,
) ([]*model.SessionNode, []*journal.Record) {
	if s.journal == nil {
		return nil, nil
	}
	nodes, recs, err := s.journal.ReadActiveRecords(ctx, sessionID)
	if err != nil || len(nodes) == 0 {
		return nil, nil
	}
	end := len(nodes)
	for end > 0 && currentRunID != "" && nodes[end-1].RunID != nil && *nodes[end-1].RunID == currentRunID {
		end--
	}
	if end < len(recs) {
		return nodes[:end], recs[:end]
	}
	return nodes[:end], recs
}

func (s *RunScheduler) buildHarnessSwitchPlan(
	ctx context.Context,
	live *model.Session,
	prevHarness, targetHarness string,
	preNodes []*model.SessionNode,
	preRecs []*journal.Record,
	headNodeID *string,
) (nativeRef *string, handoffMD, syncMode string) {
	sht := s.db.ReaderQuery.SessionHarnessThread
	targetThread, err := sht.WithContext(ctx).
		Where(sht.SessionID.Eq(live.ID), sht.HarnessID.Eq(targetHarness)).
		First()
	if err == nil && targetThread != nil && strings.TrimSpace(targetThread.NativeRef) != "" && targetThread.SyncedUpToNodeID != nil {
		anchor := *targetThread.SyncedUpToNodeID
		for i, n := range preNodes {
			if n.NodeID == anchor {
				deltaRecs := []*journal.Record{}
				if i+1 < len(preRecs) {
					deltaRecs = preRecs[i+1:]
				}
				ref := strings.TrimSpace(targetThread.NativeRef)
				md := CompileHandoffPack(HandoffPackInput{
					Strategy:        HandoffRecentTurns,
					SourceSessionID: live.ID,
					ForkedAtNodeID:  headNodeID,
					Note:            fmt.Sprintf("Harness switched from %s to %s (delta sync).", prevHarness, targetHarness),
					Records:         deltaRecs,
				})
				return &ref, md, "delta"
			}
		}
	}
	md := CompileHandoffPack(HandoffPackInput{
		Strategy:        HandoffRecentTurns,
		SourceSessionID: live.ID,
		ForkedAtNodeID:  headNodeID,
		Note:            fmt.Sprintf("Harness switched from %s to %s.", prevHarness, targetHarness),
		Records:         preRecs,
	})
	return nil, md, "full_new"
}

func (s *RunScheduler) commitPendingHarnessSwitchTx(
	ctx context.Context,
	sessionID, prevHarness, targetHarness string,
	targetRef, headNodeID *string,
) (*model.Session, error) {
	now := s.db.NowISO()
	err := s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		live, lErr := tx.Session.WithContext(ctx).Where(tx.Session.ID.Eq(sessionID)).First()
		if lErr != nil {
			return nil, lErr
		}
		if live.PendingHarnessSwitch == nil || strings.TrimSpace(*live.PendingHarnessSwitch) != targetHarness {
			return nil, nil
		}
		if live.HarnessRef != nil && strings.TrimSpace(*live.HarnessRef) != "" && live.HarnessRefStale == 0 {
			if uErr := upsertSessionHarnessThreadTx(ctx, tx, live.ID, prevHarness, strings.TrimSpace(*live.HarnessRef), headNodeID, now); uErr != nil {
				return nil, uErr
			}
		}
		newRev := live.Revision + 1
		if _, uErr := tx.Session.WithContext(ctx).Where(tx.Session.ID.Eq(sessionID)).UpdateSimple(
			tx.Session.HarnessID.Value(targetHarness),
			nullableStringAssign(tx.Session.HarnessRef, targetRef),
			tx.Session.HarnessRefStale.Value(0),
			tx.Session.PendingHarnessSwitch.Null(),
			tx.Session.Revision.Value(newRev),
			tx.Session.UpdatedAt.Value(now),
		); uErr != nil {
			return nil, fmt.Errorf("commit harness switch for session %q: %w", sessionID, uErr)
		}
		return []dal.OutboxEvent{{
			Entity:   "session",
			Action:   dal.ChangeActionUpdated,
			EntityID: live.ID,
			Scope:    map[string]string{"bot_id": live.BotID, "session_id": live.ID},
			Revision: &newRev,
			Patch: sessionHarnessSwitchPatch{
				HarnessID:            targetHarness,
				HarnessRef:           targetRef,
				PendingHarnessSwitch: nil,
			},
		}}, nil
	})
	if err != nil {
		return nil, err
	}
	return s.requireSession(ctx, sessionID)
}

func upsertSessionHarnessThreadTx(
	ctx context.Context,
	tx *query.Query,
	sessionID, harnessID, nativeRef string,
	syncedUpTo *string,
	now string,
) error {
	sht := tx.SessionHarnessThread
	existing, err := sht.WithContext(ctx).
		Where(sht.SessionID.Eq(sessionID), sht.HarnessID.Eq(harnessID)).
		First()
	if err == nil && existing != nil {
		_, uErr := sht.WithContext(ctx).
			Where(sht.SessionID.Eq(sessionID), sht.HarnessID.Eq(harnessID)).
			UpdateSimple(
				sht.NativeRef.Value(nativeRef),
				nullableStringAssign(sht.SyncedUpToNodeID, syncedUpTo),
				sht.UpdatedAt.Value(now),
			)
		return uErr
	}
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}
	return sht.WithContext(ctx).Create(&model.SessionHarnessThread{
		SessionID:        sessionID,
		HarnessID:        harnessID,
		NativeRef:        nativeRef,
		SyncedUpToNodeID: cloneStringPtr(syncedUpTo),
		UpdatedAt:        now,
	})
}
