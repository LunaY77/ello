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
	"github.com/LunaY77/ello/server/pkg/constants"
)

// SendMessage accepts user segments[]/parts[], validates reply_to_node_id,
// enforces Idempotency-Key replay, and submits to RunScheduler (POST /v1/sessions/{sid}/messages).
func (s *Service) SendMessage(
	ctx context.Context,
	sessionID string,
	req MessageIngressRequest,
	idempotencyKey string,
) (*MessageIngressResponse, error) {
	route := "/v1/sessions/" + sessionID + "/messages"
	if strings.TrimSpace(idempotencyKey) != "" {
		hash, err := hashRequestPayload(req)
		if err != nil {
			return nil, err
		}
		if existing, found, err := s.db.Idempotency().Lookup(ctx, idempotencyKey, "POST", route, hash); err != nil {
			return nil, err
		} else if found && existing != nil {
			var cached MessageIngressResponse
			if uErr := json.Unmarshal([]byte(existing.ResponseJSON), &cached); uErr == nil {
				cached.Replayed = true
				return &cached, nil
			}
		}
		resp, err := s.sendMessageInner(ctx, sessionID, req)
		if err != nil {
			return nil, err
		}
		if raw, mErr := json.Marshal(resp); mErr == nil {
			_, _ = s.db.Idempotency().Save(ctx, &model.IdempotencyKey{
				IdemKey:      idempotencyKey,
				Method:       "POST",
				Route:        route,
				RequestHash:  hash,
				StatusCode:   202,
				ResponseJSON: string(raw),
			}, dal.DefaultIdempotencyTTL)
		}
		return resp, nil
	}
	return s.sendMessageInner(ctx, sessionID, req)
}

func (s *Service) sendMessageInner(ctx context.Context, sessionID string, req MessageIngressRequest) (*MessageIngressResponse, error) {
	sessRow, err := s.requireSession(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	if req.ReplyToNodeID != nil && strings.TrimSpace(*req.ReplyToNodeID) != "" {
		if err := s.verifyNodeBelongsToSession(ctx, sessionID, *req.ReplyToNodeID); err != nil {
			return nil, err
		}
	}
	compiled, err := CompileMessagePayload(ctx, s.db, sessRow, req.Segments, req.Parts)
	if err != nil {
		return nil, err
	}
	inputID := constants.MustNewPrefixedID("inp_")
	botIDs := make([]string, 0, len(compiled.MentionedBots))
	for _, m := range compiled.MentionedBots {
		botIDs = append(botIDs, m.BotID)
	}
	runInput := RunInputItem{
		InputID:         inputID,
		Text:            compiled.FullText,
		Parts:           compiled.Parts,
		Segments:        compiled.SerializedSegments,
		MentionedBotIDs: botIDs,
		ReplyToNodeID:   cloneStringPtr(req.ReplyToNodeID),
		SourceKind:      "app",
	}
	mode := req.DeliveryMode
	if mode == "" {
		mode = DeliveryAuto
	}
	sub, err := s.scheduler.SubmitMessage(ctx, sessionID, runInput, mode, "user", nil)
	if err != nil {
		return nil, err
	}
	return &MessageIngressResponse{
		SessionID:     sessionID,
		Disposition:   sub.Disposition,
		DeliveryMode:  sub.DeliveryMode,
		InputID:       inputID,
		RunID:         sub.RunID,
		NodeID:        sub.NodeID,
		QueueItemID:   sub.QueueItemID,
		RenderedText:  compiled.RenderedText,
		MentionedBots: compiled.MentionedBots,
		FileMentions:  compiled.FileMentions,
		ChatMentions:  compiled.ChatMentions,
		Commands:      compiled.Commands,
		Skills:        compiled.Skills,
		Replayed:      false,
	}, nil
}

// ListQueue lists pending Steer/Queue entries (GET /v1/sessions/{sid}/queue).
func (s *Service) ListQueue(ctx context.Context, sessionID string) (*QueueListResponse, error) {
	rows, err := s.scheduler.ListQueue(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	items := make([]QueueItemResponse, 0, len(rows))
	for _, r := range rows {
		items = append(items, FormatQueueItemResponse(r))
	}
	return &QueueListResponse{Items: items}, nil
}

// PatchQueueItem edits a queued item's content or delivery mode (PATCH /v1/sessions/{sid}/queue/{qid}).
func (s *Service) PatchQueueItem(ctx context.Context, sessionID, queueItemID string, req QueueItemPatchRequest) (*QueueItemResponse, error) {
	sessRow, err := s.requireSession(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	var compiledInput *RunInputItem
	if len(req.Segments) > 0 || len(req.Parts) > 0 {
		compiled, cErr := CompileMessagePayload(ctx, s.db, sessRow, req.Segments, req.Parts)
		if cErr != nil {
			return nil, cErr
		}
		botIDs := make([]string, 0, len(compiled.MentionedBots))
		for _, m := range compiled.MentionedBots {
			botIDs = append(botIDs, m.BotID)
		}
		compiledInput = &RunInputItem{
			InputID:         constants.MustNewPrefixedID("inp_"),
			Text:            compiled.FullText,
			Parts:           compiled.Parts,
			Segments:        compiled.SerializedSegments,
			MentionedBotIDs: botIDs,
			SourceKind:      "app",
		}
	}
	updated, err := s.scheduler.UpdateQueueItem(ctx, sessionID, queueItemID, compiledInput, req.DeliveryMode)
	if err != nil {
		return nil, err
	}
	resp := FormatQueueItemResponse(updated)
	return &resp, nil
}

// DeleteQueueItem cancels a queued message (DELETE /v1/sessions/{sid}/queue/{qid}).
func (s *Service) DeleteQueueItem(ctx context.Context, sessionID, queueItemID string) error {
	_, err := s.scheduler.DeleteQueueItem(ctx, sessionID, queueItemID)
	return err
}

// PromoteQueueItem promotes a queued item to front and tries live steer / immediate run
// (POST /v1/sessions/{sid}/queue/{qid}/promote).
func (s *Service) PromoteQueueItem(ctx context.Context, sessionID, queueItemID string) (*QueueItemResponse, error) {
	promoted, err := s.scheduler.PromoteQueueItem(ctx, sessionID, queueItemID)
	if err != nil {
		return nil, err
	}
	resp := FormatQueueItemResponse(promoted)
	return &resp, nil
}

// StopSession stops the session's active run (POST /v1/sessions/{sid}/stop).
func (s *Service) StopSession(ctx context.Context, sessionID string) (*StopSessionResponse, error) {
	runRow, stopped, err := s.scheduler.StopSession(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	if !stopped || runRow == nil {
		return &StopSessionResponse{SessionID: sessionID, Stopped: false}, nil
	}
	st := RunStatus(runRow.Status)
	return &StopSessionResponse{
		SessionID: sessionID,
		RunID:     &runRow.ID,
		Status:    &st,
		Stopped:   true,
	}, nil
}

// CancelSession aliases StopSession (POST /v1/sessions/{sid}/cancel).
func (s *Service) CancelSession(ctx context.Context, sessionID string) (*StopSessionResponse, error) {
	return s.StopSession(ctx, sessionID)
}

// ResumeSession resumes an interrupted session (POST /v1/sessions/{sid}/resume).
func (s *Service) ResumeSession(ctx context.Context, sessionID string, req ResumeSessionRequest) (*ResumeSessionResponse, error) {
	runRow, err := s.scheduler.ResumeSession(ctx, sessionID, req)
	if err != nil {
		return nil, err
	}
	updated, err := s.requireSession(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	return &ResumeSessionResponse{
		SessionID:     sessionID,
		RunID:         runRow.ID,
		Status:        RunStatus(runRow.Status),
		ModelOverride: cloneStringPtr(updated.ModelOverride),
	}, nil
}

// CompactSession writes a DAG v4 compaction checkpoint and updates context token
// watermarks (POST /v1/sessions/{sid}/compact).
func (s *Service) CompactSession(ctx context.Context, sessionID string, req CompactSessionRequest) (*CompactSessionResponse, error) {
	mu := s.scheduler.SessionLock(sessionID)
	mu.Lock()
	defer mu.Unlock()

	sessRow, err := s.requireSession(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	if err := s.scheduler.assertNoActiveRun(ctx, sessionID); err != nil {
		return nil, err
	}
	harnessID := NormalizeHarnessID(sessRow.HarnessID)
	itemRecs, estTokens, err := s.loadActiveItemRecords(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	tokensBefore := max(sessRow.ContextTokens, estTokens)
	if len(itemRecs) == 0 {
		return &CompactSessionResponse{
			SessionID:    sessionID,
			HarnessID:    harnessID,
			Compacted:    false,
			TokensBefore: tokensBefore,
			TokensAfter:  tokensBefore,
			Revision:     sessRow.Revision,
		}, nil
	}

	summary := buildCompactionSummaryText(sessionID, itemRecs, req.Instructions)
	lastItem := itemRecs[len(itemRecs)-1]
	cpNode, err := s.journal.AppendCompaction(ctx, sessionID, summary, lastItem.NodeID, tokensBefore)
	if err != nil {
		return nil, err
	}
	tokensAfter := min(tokensBefore, max(int64(1), int64((len(summary)+3)/4))+int64((len(lastItem.Data)+3)/4))
	breakdown := buildCompactedContextBreakdown(sessRow, tokensAfter)
	newRev, err := s.commitCompactionTx(ctx, sessionID, cpNode.NodeID, tokensBefore, tokensAfter, breakdown)
	if err != nil {
		return nil, err
	}
	if s.bus != nil && !s.bus.IsClosed() {
		prev := tokensBefore
		_, _ = s.bus.Publish(sessionID, EventContextUpdated, harnessID, nil, ContextUpdatedEventPayload{
			Tokens:        tokensAfter,
			PrevTokens:    &prev,
			Window:        sessRow.ContextWindow,
			ContextTokens: tokensAfter,
			ContextWindow: sessRow.ContextWindow,
			Breakdown:     breakdown,
			Kind:          "context_compacted",
			TokensBefore:  tokensBefore,
			TokensAfter:   tokensAfter,
		})
	}
	return &CompactSessionResponse{
		SessionID:        sessionID,
		HarnessID:        harnessID,
		Compacted:        true,
		TokensBefore:     tokensBefore,
		TokensAfter:      tokensAfter,
		SavedTokens:      max(int64(0), tokensBefore-tokensAfter),
		CheckpointNodeID: &cpNode.NodeID,
		SummaryPreview:   truncateRunes(summary, 280),
		Revision:         newRev,
	}, nil
}

func (s *Service) loadActiveItemRecords(ctx context.Context, sessionID string) ([]*journal.Record, int64, error) {
	_, recs, err := s.journal.ReadActiveRecords(ctx, sessionID)
	if err != nil {
		return nil, 0, err
	}
	itemRecs := make([]*journal.Record, 0, len(recs))
	var estTokens int64
	for _, r := range recs {
		if r != nil && r.Kind == journal.KindItem {
			itemRecs = append(itemRecs, r)
			estTokens += int64((len(r.Data) + 3) / 4)
		}
	}
	return itemRecs, estTokens, nil
}

func buildCompactionSummaryText(sessionID string, itemRecs []*journal.Record, instructions *string) string {
	summary := CompileHandoffPack(HandoffPackInput{
		Strategy:        HandoffLatestStatus,
		SourceSessionID: sessionID,
		Records:         itemRecs,
	})
	if instructions != nil && strings.TrimSpace(*instructions) != "" {
		return fmt.Sprintf("Compaction focus: %s\n\n%s", strings.TrimSpace(*instructions), summary)
	}
	return summary
}

const defaultCompactionBufferTokens int64 = 20000

func buildCompactedContextBreakdown(sessRow *model.Session, tokensAfter int64) *ContextBreakdown {
	existing := parseContextBreakdown(sessRow.ContextBreakdownJSON)
	buffer := defaultCompactionBufferTokens
	var sysPrompt, sysTools, skills, memFiles int64
	if existing != nil {
		if existing.AutocompactBuffer > 0 {
			buffer = existing.AutocompactBuffer
		}
		fixedOverhead := existing.SystemPrompt + existing.SystemTools + existing.Skills + existing.MemoryFiles
		if fixedOverhead > 0 && fixedOverhead <= tokensAfter {
			sysPrompt = existing.SystemPrompt
			sysTools = existing.SystemTools
			skills = existing.Skills
			memFiles = existing.MemoryFiles
		}
	}
	messages := max(int64(0), tokensAfter-sysPrompt-sysTools-skills-memFiles)
	freeSpace := max(int64(0), sessRow.ContextWindow-tokensAfter-buffer)
	return &ContextBreakdown{
		Precision:         "estimated",
		SystemPrompt:      sysPrompt,
		SystemTools:       sysTools,
		Skills:            skills,
		MemoryFiles:       memFiles,
		Messages:          messages,
		AutocompactBuffer: buffer,
		FreeSpace:         freeSpace,
	}
}

func (s *Service) commitCompactionTx(
	ctx context.Context,
	sessionID, checkpointNodeID string,
	tokensBefore, tokensAfter int64,
	breakdown *ContextBreakdown,
) (int64, error) {
	now := s.db.NowISO()
	var newRev int64
	err := s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		live, lErr := tx.Session.WithContext(ctx).Where(tx.Session.ID.Eq(sessionID)).First()
		if lErr != nil {
			return nil, fmt.Errorf("reload session %q for compaction: %w", sessionID, lErr)
		}
		newRev = live.Revision + 1
		assigns := []field.AssignExpr{
			tx.Session.ContextPrevTokens.Value(tokensBefore),
			tx.Session.ContextTokens.Value(tokensAfter),
			tx.Session.Revision.Value(newRev),
			tx.Session.UpdatedAt.Value(now),
		}
		if breakdown != nil {
			if raw, mErr := json.Marshal(breakdown); mErr == nil {
				assigns = append(assigns, tx.Session.ContextBreakdownJSON.Value(string(raw)))
			}
		}
		if _, uErr := tx.Session.WithContext(ctx).Where(tx.Session.ID.Eq(sessionID)).UpdateSimple(assigns...); uErr != nil {
			return nil, fmt.Errorf("update session %q context after compaction: %w", sessionID, uErr)
		}
		return []dal.OutboxEvent{{
			Entity:   "session",
			Action:   dal.ChangeActionUpdated,
			EntityID: sessionID,
			Scope:    map[string]string{"bot_id": live.BotID, "session_id": sessionID},
			Revision: &newRev,
			Patch: sessionCompactionPatch{
				ContextTokens:     tokensAfter,
				ContextPrevTokens: tokensBefore,
				CheckpointNodeID:  checkpointNodeID,
			},
		}}, nil
	})
	return newRev, err
}
