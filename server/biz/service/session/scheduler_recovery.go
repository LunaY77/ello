package session

import (
	"context"
	"fmt"

	"github.com/bytedance/gopkg/util/gopool"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/query"
)

type staleRunSnap struct {
	runID      string
	sessionID  string
	harnessID  string
	prevStatus string
}

// RecoverOnStartup atomically marks leftover incomplete runs (queued, running,
// waiting_for_user, waiting_for_peer) as interrupted, publishes run.state
// events, optionally auto-resumes eligible sessions, recovers eligible swarm
// dispatches, and drains idle queued sessions.
func (s *RunScheduler) RecoverOnStartup(ctx context.Context) (StartupRecoveryReport, error) {
	staleRuns, err := s.interruptIncompleteRuns(ctx)
	if err != nil {
		return StartupRecoveryReport{}, err
	}
	continueAfterRestart := s.readBoolSetting(ctx, settingContinueThreadsAfterStart, false)
	interruptedRunIDs, interruptedSessionIDs, waitingSessions := s.publishInterruptedRuns(staleRuns)

	recoveredDispatches, dispatchSessions, err := s.scanRecoverableDispatches(ctx)
	if err != nil {
		return StartupRecoveryReport{}, err
	}
	resumed, autoResumed := s.autoResumeRecoveredSessions(ctx, continueAfterRestart, interruptedSessionIDs, waitingSessions, dispatchSessions)
	drained, err := s.drainIdleQueuedSessions(ctx, resumed)
	if err != nil {
		return StartupRecoveryReport{}, err
	}
	return StartupRecoveryReport{
		InterruptedRunIDs:           interruptedRunIDs,
		InterruptedSessionIDs:       interruptedSessionIDs,
		AutoResumedSessionIDs:       autoResumed,
		ContinueThreadsAfterRestart: continueAfterRestart,
		RecoveredDispatchIDs:        recoveredDispatches,
		DrainedQueueSessionIDs:      drained,
	}, nil
}

func (s *RunScheduler) publishInterruptedRuns(staleRuns []staleRunSnap) ([]string, []string, map[string]struct{}) {
	runIDs := make([]string, 0, len(staleRuns))
	sessionIDs := make([]string, 0, len(staleRuns))
	seen := make(map[string]struct{}, len(staleRuns))
	waiting := make(map[string]struct{})
	for _, snap := range staleRuns {
		runIDs = append(runIDs, snap.runID)
		if _, dup := seen[snap.sessionID]; !dup {
			seen[snap.sessionID] = struct{}{}
			sessionIDs = append(sessionIDs, snap.sessionID)
		}
		if snap.prevStatus == string(RunStatusWaitingForUser) || snap.prevStatus == string(RunStatusWaitingForPeer) {
			waiting[snap.sessionID] = struct{}{}
		}
		s.publishRunState(snap.sessionID, NormalizeHarnessID(snap.harnessID), snap.runID, RunStatusInterrupted)
	}
	return runIDs, sessionIDs, waiting
}

func (s *RunScheduler) autoResumeRecoveredSessions(
	ctx context.Context,
	continueAfterRestart bool,
	interruptedSessions []string,
	waitingSessions map[string]struct{},
	dispatchSessions []string,
) (map[string]struct{}, []string) {
	resumed := make(map[string]struct{})
	autoResumed := make([]string, 0)
	tryResume := func(sid string) {
		if _, already := resumed[sid]; already {
			return
		}
		if _, err := s.ResumeSession(ctx, sid, ResumeSessionRequest{}); err == nil {
			resumed[sid] = struct{}{}
			autoResumed = append(autoResumed, sid)
		}
	}
	if continueAfterRestart {
		for _, sid := range interruptedSessions {
			if _, waiting := waitingSessions[sid]; !waiting {
				tryResume(sid)
			}
		}
	}
	for _, sid := range dispatchSessions {
		tryResume(sid)
	}
	return resumed, autoResumed
}

func (s *RunScheduler) interruptIncompleteRuns(ctx context.Context) ([]staleRunSnap, error) {
	now := s.db.NowISO()
	var snaps []staleRunSnap
	err := s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		r := tx.Run
		rows, err := r.WithContext(ctx).
			Where(r.Status.In(
				string(RunStatusQueued),
				string(RunStatusRunning),
				string(RunStatusWaitingForUser),
				string(RunStatusWaitingForPeer),
			)).
			Order(r.CreatedAt.Asc()).
			Find()
		if err != nil {
			return nil, fmt.Errorf("scan incomplete runs on startup: %w", err)
		}
		if len(rows) == 0 {
			return nil, nil
		}
		events := make([]dal.OutboxEvent, 0, len(rows))
		snaps = make([]staleRunSnap, 0, len(rows))
		for _, row := range rows {
			snaps = append(snaps, staleRunSnap{
				runID:      row.ID,
				sessionID:  row.SessionID,
				harnessID:  row.HarnessID,
				prevStatus: row.Status,
			})
			if _, uErr := r.WithContext(ctx).
				Where(r.ID.Eq(row.ID)).
				UpdateSimple(
					r.Status.Value(string(RunStatusInterrupted)),
					r.EndedAt.Value(now),
				); uErr != nil {
				return nil, fmt.Errorf("mark run %q interrupted: %w", row.ID, uErr)
			}
			events = append(events, dal.OutboxEvent{
				Entity:   "run",
				Action:   dal.ChangeActionStateChanged,
				EntityID: row.ID,
				Scope:    map[string]string{"bot_id": row.BotID, "session_id": row.SessionID, "run_id": row.ID},
				Patch:    runStatusPatch{Status: string(RunStatusInterrupted), PreviousStatus: row.Status},
			})
		}
		return events, nil
	})
	return snaps, err
}

func (s *RunScheduler) scanRecoverableDispatches(ctx context.Context) ([]string, []string, error) {
	var dispatchIDs []string
	var sessionIDs []string
	seenSess := make(map[string]struct{})
	err := s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		sd := tx.SwarmDispatch
		st := tx.SwarmTask
		rows, err := sd.WithContext(ctx).
			Join(st, sd.TaskID.EqCol(st.ID)).
			Where(
				sd.Status.Eq("running"),
				st.Status.In("ready", "running"),
				sd.InfraRetryCount.Lt(maxInfraRecoveryRetries),
			).
			Find()
		if err != nil {
			return nil, fmt.Errorf("scan recoverable swarm dispatches: %w", err)
		}
		for _, row := range rows {
			if _, uErr := sd.WithContext(ctx).
				Where(sd.ID.Eq(row.ID)).
				Update(sd.InfraRetryCount, row.InfraRetryCount+1); uErr != nil {
				return nil, fmt.Errorf("increment dispatch %q retry count: %w", row.ID, uErr)
			}
			dispatchIDs = append(dispatchIDs, row.ID)
			if _, dup := seenSess[row.SessionID]; !dup {
				seenSess[row.SessionID] = struct{}{}
				sessionIDs = append(sessionIDs, row.SessionID)
			}
		}
		return nil, nil
	})
	return dispatchIDs, sessionIDs, err
}

func (s *RunScheduler) drainIdleQueuedSessions(ctx context.Context, alreadyResumed map[string]struct{}) ([]string, error) {
	now := s.db.NowISO()
	rq := s.db.ReaderQuery.RunQueueItem
	qRows, err := rq.WithContext(ctx).
		Where(rq.Status.Eq(string(QueueStatusQueued))).
		Order(rq.Position.Asc(), rq.CreatedAt.Asc()).
		Find()
	if err != nil {
		return nil, fmt.Errorf("scan queued run_queue_items for startup drain: %w", err)
	}
	if len(qRows) == 0 {
		return []string{}, nil
	}

	r := s.db.ReaderQuery.Run
	activeRows, err := r.WithContext(ctx).
		Where(r.Status.In(
			string(RunStatusQueued),
			string(RunStatusRunning),
			string(RunStatusWaitingForUser),
			string(RunStatusWaitingForPeer),
		)).
		Find()
	if err != nil {
		return nil, fmt.Errorf("scan active runs for startup drain: %w", err)
	}
	busy := make(map[string]struct{}, len(alreadyResumed)+len(activeRows))
	for sid := range alreadyResumed {
		busy[sid] = struct{}{}
	}
	for _, row := range activeRows {
		busy[row.SessionID] = struct{}{}
	}

	drained := make([]string, 0)
	for _, item := range qRows {
		if item.NotBeforeAt != nil && *item.NotBeforeAt > now {
			continue
		}
		if _, skip := busy[item.SessionID]; skip {
			continue
		}
		busy[item.SessionID] = struct{}{}
		s.scheduleQueueDrain(ctx, item.SessionID)
		drained = append(drained, item.SessionID)
	}
	return drained, nil
}

func (s *RunScheduler) scheduleQueueDrain(ctx context.Context, sessionID string) {
	drainCtx := context.WithoutCancel(ctx)
	gopool.CtxGo(drainCtx, func() {
		s.drainNextQueuedItem(drainCtx, sessionID)
	})
}
