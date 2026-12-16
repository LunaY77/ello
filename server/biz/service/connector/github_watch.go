package connector

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"gorm.io/gorm"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	"github.com/LunaY77/ello/server/pkg/constants"
	"github.com/LunaY77/ello/server/pkg/errno"
)

// DefaultWatchPRTimeoutSeconds is the default 2-hour watch-pr deadline.
const DefaultWatchPRTimeoutSeconds = 7200

const (
	minWatchPRTimeoutSeconds = 30
	maxWatchPRTimeoutSeconds = 7 * 86400
)

var watchPREventTypes = []string{
	"github.ci_passed",
	"github.ci_failed",
	"github.ci_finished",
	"github.pr_conflicted",
	"github.pr_merged",
	"github.pr_closed",
	"github.pr_review_submitted",
	"github.pr_review_comment",
	"github.issue_comment",
}

type watchOutboxPatch struct {
	WaitID     string  `json:"wait_id"`
	State      string  `json:"state"`
	EventType  string  `json:"event_type"`
	WorkItemID *string `json:"work_item_id,omitempty"`
}

func validateWatchPRInput(in WatchPRInput) (ParsedGitHubRef, string, int, error) {
	parsed, err := ParseGitHubRef(in.Subject, in.Host, "pr")
	if err != nil {
		return ParsedGitHubRef{}, "", 0, err
	}
	botID := strings.TrimSpace(in.BotID)
	if botID == "" {
		return ParsedGitHubRef{}, "", 0, errno.GitHubValidationError.WithMessage("watch-pr owner bot_id is required.")
	}
	timeoutSec := in.TimeoutSeconds
	if timeoutSec == 0 {
		timeoutSec = DefaultWatchPRTimeoutSeconds
	}
	if timeoutSec < minWatchPRTimeoutSeconds || timeoutSec > maxWatchPRTimeoutSeconds {
		return ParsedGitHubRef{}, "", 0, errno.GitHubValidationError.WithMessage("timeout_seconds must be between 30 and 604800.")
	}
	if in.MaxFix < 0 || in.MaxFix > 10 || in.FixAttempt < 1 || in.FixAttempt > 10 {
		return ParsedGitHubRef{}, "", 0, errno.GitHubValidationError.WithMessage("Invalid max_fix or fix_attempt range.")
	}
	return parsed, botID, timeoutSec, nil
}

func ensureWatchPRRefsTx(ctx context.Context, tx *query.Query, botID string, workItemID *string) error {
	if _, err := tx.Bot.WithContext(ctx).Where(tx.Bot.ID.Eq(botID)).First(); err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return errno.ResourceNotFound.WithMessage(fmt.Sprintf("Bot %q was not found.", botID))
		}
		return err
	}
	if workItemID == nil {
		return nil
	}
	if _, err := tx.WorkItem.WithContext(ctx).Where(tx.WorkItem.ID.Eq(*workItemID)).First(); err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return errno.ResourceNotFound.WithMessage(fmt.Sprintf("Work item %q was not found.", *workItemID))
		}
		return err
	}
	return nil
}

// WatchPR registers a one-shot once_waits entry for a GitHub PR and optionally
// attaches a github_pr link on the specified work item.
func (s *GitHubService) WatchPR(ctx context.Context, in WatchPRInput) (WatchPRView, error) {
	parsed, botID, timeoutSec, err := validateWatchPRInput(in)
	if err != nil {
		return WatchPRView{}, err
	}

	canonicalSubject := fmt.Sprintf("%s/%s#%d", parsed.Owner, parsed.Repo, parsed.Number)
	deadlineISO := dal.FormatISO(s.db.Now().Add(time.Duration(timeoutSec) * time.Second))
	promptText := buildWatchPRPrompt(canonicalSubject, in.FixAttempt, in.MaxFix, in.Prompt)
	filterBytes, err := json.Marshal(struct {
		Host    string   `json:"host"`
		Subject string   `json:"subject"`
		Events  []string `json:"events"`
	}{
		Host:    parsed.Host,
		Subject: canonicalSubject,
		Events:  watchPREventTypes,
	})
	if err != nil {
		return WatchPRView{}, err
	}

	wid, err := constants.NewPrefixedID(constants.PrefixOnceWait)
	if err != nil {
		return WatchPRView{}, err
	}
	now := s.db.NowISO()
	row := &model.OnceWait{
		ID:              wid,
		OwnerBotID:      botID,
		OwnerSessionID:  cleanOptionalStr(in.SessionID),
		WorkItemID:      cleanOptionalStr(in.WorkItemID),
		EventType:       "github.*",
		EventFilterJSON: string(filterBytes),
		Prompt:          promptText,
		DeadlineAt:      deadlineISO,
		State:           "armed",
		CreatedAt:       now,
	}

	if err := s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		if refErr := ensureWatchPRRefsTx(ctx, tx, botID, row.WorkItemID); refErr != nil {
			return nil, refErr
		}
		if createErr := tx.OnceWait.WithContext(ctx).Create(row); createErr != nil {
			return nil, fmt.Errorf("create watch-pr once_wait: %w", createErr)
		}
		if row.WorkItemID != nil {
			if linkErr := ensureWorkItemPRLinkTx(ctx, tx, *row.WorkItemID, canonicalSubject, parsed.Number, now); linkErr != nil {
				return nil, linkErr
			}
		}
		return []dal.OutboxEvent{{
			Entity:   "once_wait",
			Action:   dal.ChangeActionCreated,
			EntityID: wid,
			Scope:    map[string]string{"bot_id": botID},
			Patch:    watchOutboxPatch{WaitID: wid, State: "armed", EventType: row.EventType, WorkItemID: row.WorkItemID},
		}}, nil
	}); err != nil {
		return WatchPRView{}, err
	}

	return WatchPRView{
		WaitID:         wid,
		Host:           parsed.Host,
		Repo:           parsed.Owner + "/" + parsed.Repo,
		Number:         parsed.Number,
		Subject:        canonicalSubject,
		OwnerBotID:     row.OwnerBotID,
		OwnerSessionID: row.OwnerSessionID,
		WorkItemID:     row.WorkItemID,
		Events:         append([]string(nil), watchPREventTypes...),
		DeadlineAt:     row.DeadlineAt,
		FixAttempt:     in.FixAttempt,
		MaxFix:         in.MaxFix,
		State:          row.State,
	}, nil
}

// CancelWatchPR cancels waitID after strictly verifying callerBotID owns the wait.
func (s *GitHubService) CancelWatchPR(ctx context.Context, waitID, callerBotID string) (CancelWatchResult, error) {
	cleanID := strings.TrimSpace(waitID)
	if cleanID == "" {
		return CancelWatchResult{}, errno.GitHubValidationError.WithMessage("wait_id is required.")
	}
	tbl := s.db.ReaderQuery.OnceWait
	existing, err := tbl.WithContext(ctx).Where(tbl.ID.Eq(cleanID)).First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return CancelWatchResult{}, errno.ResourceNotFound.WithMessage(fmt.Sprintf("Watch %q was not found.", cleanID))
		}
		return CancelWatchResult{}, err
	}
	cleanCaller := strings.TrimSpace(callerBotID)
	if cleanCaller == "" || existing.OwnerBotID != cleanCaller {
		return CancelWatchResult{}, errno.GitHubForbiddenOperation.
			WithMessage(fmt.Sprintf("Caller bot %q does not own watch %q.", cleanCaller, cleanID)).
			WithDetails(map[string]string{"wait_id": cleanID, "owner_bot_id": existing.OwnerBotID})
	}

	now := s.db.NowISO()
	outcomeJSON := `{"reason":"cancelled"}`
	var finalRow *model.OnceWait
	if err := s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		w := tx.OnceWait
		res, updErr := w.WithContext(ctx).
			Where(w.ID.Eq(cleanID), w.State.Eq("armed")).
			UpdateSimple(
				w.State.Value("cancelled"),
				w.OutcomeJSON.Value(outcomeJSON),
				w.ConsumedAt.Value(now),
			)
		if updErr != nil {
			return nil, updErr
		}
		cur, getErr := w.WithContext(ctx).Where(w.ID.Eq(cleanID)).First()
		if getErr != nil {
			return nil, getErr
		}
		finalRow = cur
		if res.RowsAffected == 0 {
			return nil, nil
		}
		return []dal.OutboxEvent{{
			Entity:   "once_wait",
			Action:   dal.ChangeActionStateChanged,
			EntityID: cur.ID,
			Scope:    map[string]string{"bot_id": cur.OwnerBotID},
			Patch:    watchOutboxPatch{WaitID: cur.ID, State: "cancelled", EventType: cur.EventType, WorkItemID: cur.WorkItemID},
		}}, nil
	}); err != nil {
		return CancelWatchResult{}, err
	}
	return CancelWatchResult{
		ID:             finalRow.ID,
		OwnerBotID:     finalRow.OwnerBotID,
		OwnerSessionID: finalRow.OwnerSessionID,
		WorkItemID:     finalRow.WorkItemID,
		EventType:      finalRow.EventType,
		EventFilter:    json.RawMessage(finalRow.EventFilterJSON),
		DeadlineAt:     finalRow.DeadlineAt,
		State:          finalRow.State,
		ConsumedAt:     finalRow.ConsumedAt,
	}, nil
}
