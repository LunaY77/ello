package workitem

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"
	"unicode/utf8"

	"gorm.io/gorm"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/dalfield"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	"github.com/LunaY77/ello/server/biz/service/bot/inbox"
	"github.com/LunaY77/ello/server/pkg/constants"
	"github.com/LunaY77/ello/server/pkg/errno"
)

var errUnlinkedChoiceInbox = errors.New("choice inbox item has no linked work item ask")

func parseAskJSON(raw *string, commentID, createdAt string) *AskPayload {
	if raw == nil || strings.TrimSpace(*raw) == "" {
		return nil
	}
	var payload AskPayload
	if err := json.Unmarshal([]byte(*raw), &payload); err != nil {
		slog.Warn("workitem: failed to decode comment ask_json", "comment_id", commentID, "error", err)
		return nil
	}
	if payload.CommentID == "" {
		payload.CommentID = commentID
	}
	if payload.Options == nil {
		payload.Options = []AskOption{}
	}
	if payload.State == "" {
		payload.State = AskStateOpen
	}
	if payload.CreatedAt == "" {
		payload.CreatedAt = createdAt
	}
	return &payload
}

func parseProgressJSON(raw *string, commentID string) *ProgressPayload {
	if raw == nil || strings.TrimSpace(*raw) == "" {
		return nil
	}
	var payload ProgressPayload
	if err := json.Unmarshal([]byte(*raw), &payload); err != nil {
		slog.Warn("workitem: failed to decode comment progress_json", "comment_id", commentID, "error", err)
		return nil
	}
	return &payload
}

func rowToCommentView(c *model.WorkItemComment) CommentView {
	kind := CommentKind(c.Kind)
	if kind == "" {
		kind = CommentKindComment
	}
	return CommentView{
		ID:               c.ID,
		ItemID:           c.ItemID,
		AuthorKind:       CommentAuthorKind(c.AuthorKind),
		AuthorBotID:      c.AuthorBotID,
		Kind:             kind,
		Body:             c.Body,
		Attachments:      parseStringSliceJSON(c.AttachmentsJSON, c.ID),
		Ask:              parseAskJSON(c.AskJSON, c.ID, c.CreatedAt),
		Progress:         parseProgressJSON(c.ProgressJSON, c.ID),
		ReplyToCommentID: c.ReplyToCommentID,
		ReplyToQuestion:  c.ReplyToQuestion,
		CreatedAt:        c.CreatedAt,
	}
}

func askOptionsToInboxOptions(opts []AskOption) []inbox.ChoiceOption {
	if len(opts) == 0 {
		return []inbox.ChoiceOption{}
	}
	out := make([]inbox.ChoiceOption, len(opts))
	for i, o := range opts {
		out[i] = inbox.ChoiceOption{
			ID:          o.ID,
			Label:       o.Label,
			Description: o.Description,
			Recommended: o.Recommended,
		}
	}
	return out
}

func inboxOptionsToAskOptions(opts []inbox.ChoiceOption) []AskOption {
	if len(opts) == 0 {
		return []AskOption{}
	}
	out := make([]AskOption, len(opts))
	for i, o := range opts {
		out[i] = AskOption{
			ID:          o.ID,
			Label:       o.Label,
			Description: o.Description,
			Recommended: o.Recommended,
		}
	}
	return out
}

func truncateAskRunes(s string, maxLen int) string {
	r := []rune(s)
	if len(r) <= maxLen {
		return s
	}
	return string(r[:maxLen])
}

// askPersistParams configures the shared transactional ask + choice inbox card
// persistence helper used by both AskOnWorkItem and AskNeedsYou.
type askPersistParams struct {
	itemRow                *model.WorkItem
	isNewItem              bool
	newItemEv              dal.OutboxEvent
	inboxID                string
	commentID              string
	linkID                 string
	question               string
	commentBody            string
	contextNote            *string
	options                []AskOption
	recommended            *string
	multiSelect            bool
	allowNote              *bool
	authorBotID            string
	inboxBotID             string
	inboxSessID            *string
	inboxRunID             *string
	inboxTitle             string
	inboxSumm              string
	replaceInboxItemID     *string
	enforceCallerBotID     string
	preserveTerminalStatus bool
}

type askPersistResult struct {
	comment             *model.WorkItemComment
	inboxItem           *model.InboxItem
	link                *model.WorkItemLink
	supersededIDs       []string
	replacedInboxItemID *string
}

func resolveAskRecommended(explicit *string, opts []AskOption) *string {
	if explicit != nil && strings.TrimSpace(*explicit) != "" {
		rec := strings.TrimSpace(*explicit)
		return &rec
	}
	for _, opt := range opts {
		if opt.Recommended {
			lbl := opt.Label
			return &lbl
		}
	}
	return nil
}

// persistAskAndChoiceCardInTx atomically creates the kind="ask" comment,
// canonical choice inbox card, and work_item_links binding, returning matching
// Outbox events. Multiple asks on the same work item coexist in the pending
// queue by default; an existing pending ask is superseded only when
// p.replaceInboxItemID is explicitly specified. When p.preserveTerminalStatus
// is true (nested child ask on an already terminal parent work item), the
// parent work item's terminal status and closed_at are never overwritten.
func persistAskAndChoiceCardInTx(
	ctx context.Context,
	tx *query.Query,
	p askPersistParams,
	now string,
) (askPersistResult, []dal.OutboxEvent, error) {
	var (
		res    askPersistResult
		events []dal.OutboxEvent
	)
	if p.replaceInboxItemID != nil && strings.TrimSpace(*p.replaceInboxItemID) != "" {
		if p.isNewItem {
			return res, nil, errno.ValidationError.WithMessage(
				"item_id is required when replace_inbox_item_id is provided.",
			)
		}
		repEvs, repID, sErr := supersedeSpecificAskInTx(
			ctx, tx, p.itemRow.ID, strings.TrimSpace(*p.replaceInboxItemID), p.enforceCallerBotID, now,
		)
		if sErr != nil {
			return res, nil, sErr
		}
		events = append(events, repEvs...)
		res.supersededIDs = []string{repID}
		res.replacedInboxItemID = &repID
	}

	opts := p.options
	if opts == nil {
		opts = []AskOption{}
	}
	recommended := resolveAskRecommended(p.recommended, opts)

	askPayload := AskPayload{
		CommentID:   p.commentID,
		InboxItemID: p.inboxID,
		Question:    p.question,
		Options:     opts,
		Recommended: recommended,
		State:       AskStateOpen,
		MultiSelect: p.multiSelect,
		CreatedAt:   now,
	}
	askBytes, err := inbox.EncodeJSONNoEscape(askPayload)
	if err != nil {
		return res, nil, err
	}
	askStr := string(askBytes)
	authorBot := p.authorBotID
	cmtRow := &model.WorkItemComment{
		ID:              p.commentID,
		ItemID:          p.itemRow.ID,
		AuthorKind:      string(CommentAuthorBot),
		AuthorBotID:     &authorBot,
		Kind:            string(CommentKindAsk),
		Body:            p.commentBody,
		AttachmentsJSON: "[]",
		AskJSON:         &askStr,
		CreatedAt:       now,
	}
	if err := tx.WorkItemComment.WithContext(ctx).Create(cmtRow); err != nil {
		return res, nil, err
	}

	itemIDCopy := p.itemRow.ID
	commentIDCopy := p.commentID
	rawInboxPayload, err := inbox.MarshalCanonicalJSON(struct {
		ItemID      *string              `json:"item_id,omitempty"`
		WorkItemID  *string              `json:"work_item_id,omitempty"`
		CommentID   *string              `json:"comment_id,omitempty"`
		Question    string               `json:"question"`
		Context     *string              `json:"context,omitempty"`
		Recommended *string              `json:"recommended,omitempty"`
		MultiSelect bool                 `json:"multi_select"`
		Options     []inbox.ChoiceOption `json:"options"`
		AllowNote   *bool                `json:"allow_note,omitempty"`
	}{
		ItemID:      &itemIDCopy,
		WorkItemID:  &itemIDCopy,
		CommentID:   &commentIDCopy,
		Question:    p.question,
		Context:     p.contextNote,
		Recommended: recommended,
		MultiSelect: p.multiSelect,
		Options:     askOptionsToInboxOptions(opts),
		AllowNote:   p.allowNote,
	})
	if err != nil {
		return res, nil, err
	}
	normPayload, err := inbox.ValidatePayload(inbox.KindChoice, json.RawMessage(rawInboxPayload))
	if err != nil {
		return res, nil, err
	}
	digest, err := inbox.ComputeArgsHash(inbox.KindChoice, normPayload)
	if err != nil {
		return res, nil, err
	}

	inbRow := &model.InboxItem{
		ID:          p.inboxID,
		Kind:        string(inbox.KindChoice),
		State:       string(inbox.StatePending),
		BotID:       p.inboxBotID,
		SessionID:   p.inboxSessID,
		RunID:       p.inboxRunID,
		Title:       p.inboxTitle,
		Summary:     p.inboxSumm,
		PayloadJSON: string(normPayload),
		ArgsHash:    &digest,
		Revision:    1,
		CreatedAt:   now,
	}
	if err := tx.InboxItem.WithContext(ctx).Create(inbRow); err != nil {
		return res, nil, err
	}

	inboxIDCopy := p.inboxID
	linkRow := &model.WorkItemLink{
		ID:          p.linkID,
		ItemID:      p.itemRow.ID,
		LinkKind:    string(LinkKindInboxItem),
		TargetRef:   p.inboxID,
		InboxItemID: &inboxIDCopy,
		Label:       p.question,
		CreatedAt:   now,
	}
	if err := tx.WorkItemLink.WithContext(ctx).Create(linkRow); err != nil {
		return res, nil, err
	}

	itemEvent := p.newItemEv
	if !p.isNewItem {
		if p.preserveTerminalStatus {
			p.itemRow.Revision++
			p.itemRow.UpdatedAt = now
			if _, err := tx.WorkItem.WithContext(ctx).
				Where(tx.WorkItem.ID.Eq(p.itemRow.ID)).
				UpdateSimple(
					tx.WorkItem.Revision.Value(p.itemRow.Revision),
					tx.WorkItem.UpdatedAt.Value(now),
				); err != nil {
				return res, nil, err
			}
			rev := p.itemRow.Revision
			itemEvent = dal.OutboxEvent{
				Entity:   "work_item",
				Action:   dal.ChangeActionUpdated,
				EntityID: p.itemRow.ID,
				Scope:    workItemScope(p.itemRow),
				Revision: &rev,
				Patch:    workItemTouchedPatch{UpdatedAt: now},
			}
		} else {
			if Status(p.itemRow.Status) == StatusWaiting {
				p.itemRow.WaitingNote = nil
			}
			p.itemRow.Status = string(StatusNeedsYou)
			p.itemRow.ClosedAt = nil
			p.itemRow.Revision++
			p.itemRow.UpdatedAt = now
			if _, err := tx.WorkItem.WithContext(ctx).
				Where(tx.WorkItem.ID.Eq(p.itemRow.ID)).
				UpdateSimple(
					tx.WorkItem.Status.Value(p.itemRow.Status),
					dalfield.NullableString(tx.WorkItem.WaitingNote, p.itemRow.WaitingNote),
					tx.WorkItem.ClosedAt.Null(),
					tx.WorkItem.Revision.Value(p.itemRow.Revision),
					tx.WorkItem.UpdatedAt.Value(now),
				); err != nil {
				return res, nil, err
			}
			rev := p.itemRow.Revision
			itemEvent = dal.OutboxEvent{
				Entity:   "work_item",
				Action:   dal.ChangeActionStateChanged,
				EntityID: p.itemRow.ID,
				Scope:    workItemScope(p.itemRow),
				Revision: &rev,
				Patch:    workItemNeedsYouPatch{Status: StatusNeedsYou, InboxItemID: p.inboxID},
			}
		}
	}

	inbRev := int64(1)
	inbScope := map[string]string{"bot_id": p.inboxBotID}
	if p.inboxSessID != nil {
		inbScope["session_id"] = *p.inboxSessID
	}
	events = append(events,
		dal.OutboxEvent{
			Entity:   "inbox",
			Action:   dal.ChangeActionCreated,
			EntityID: p.inboxID,
			Scope:    inbScope,
			Revision: &inbRev,
			Patch:    inbox.CreatedPatch{Kind: inbox.KindChoice, State: inbox.StatePending, Title: inbRow.Title},
		},
		itemEvent,
	)

	res.comment = cmtRow
	res.inboxItem = inbRow
	res.link = linkRow
	return res, events, nil
}

// AskOnWorkItem executes the unified Needs you ask transaction:
//   - When in.ItemID is provided, it asserts caller write scope (Bot ownership,
//     explicit work_item_shares, or Swarm ownership) and attaches the question
//     to that work item.
//   - When in.ItemID is omitted, it atomically creates a new work item bound to
//     the caller's Bot and Session in the same write transaction.
//   - Multiple pending asks on the same work item coexist in the queue by
//     default; an existing pending ask is superseded only when
//     in.ReplaceInboxItemID is explicitly specified and owned by caller.BotID.
//   - A kind="ask" comment, choice inbox_items row, and work_item_links row are
//     persisted together with work_items.status="needs_you" and Outbox events.
func (s *Service) AskOnWorkItem(
	ctx context.Context,
	caller InternalCallerScope,
	in AskOnWorkItemInput,
	waiters *inbox.AskWaiterRegistry,
) (*AskOnWorkItemResult, error) {
	question := strings.TrimSpace(in.Question)
	if question == "" || utf8.RuneCountInString(question) > 4000 {
		return nil, errno.ValidationError.WithMessage("question length must be between 1 and 4000 characters.")
	}
	if len(in.Options) > 16 {
		return nil, errno.ValidationError.WithMessage("options must have at most 16 entries.")
	}
	if in.MultiSelect && len(in.Options) < 2 {
		return nil, errno.ValidationError.WithMessage("multi_select requires at least 2 options.")
	}
	opts := in.Options
	if opts == nil {
		opts = []AskOption{}
	}
	for i := range opts {
		if strings.TrimSpace(opts[i].ID) == "" {
			opts[i].ID = fmt.Sprintf("opt_%d", i+1)
		}
	}
	recommended := resolveAskRecommended(in.Recommended, opts)

	var targetID string
	if in.ItemID != nil && strings.TrimSpace(*in.ItemID) != "" {
		targetID = strings.TrimSpace(*in.ItemID)
	}
	if targetID == "" && in.ReplaceInboxItemID != nil && strings.TrimSpace(*in.ReplaceInboxItemID) != "" {
		resolvedID, rErr := s.resolveReplaceTargetWorkItem(ctx, strings.TrimSpace(*in.ReplaceInboxItemID), caller.BotID)
		if rErr != nil {
			return nil, rErr
		}
		targetID = resolvedID
	}
	if targetID != "" {
		existing, err := s.loadReadRow(ctx, targetID)
		if err != nil {
			return nil, err
		}
		if err := s.assertInternalScope(ctx, existing, caller, false); err != nil {
			return nil, err
		}
	}

	inboxID := strings.TrimSpace(in.PreInboxItemID)
	if inboxID == "" {
		var err error
		inboxID, err = constants.NewPrefixedID(constants.PrefixInboxItem)
		if err != nil {
			return nil, err
		}
	}
	commentID, err := constants.NewPrefixedID(constants.PrefixWorkItemComment)
	if err != nil {
		return nil, err
	}
	linkID, err := constants.NewPrefixedID(constants.PrefixWorkItemLink)
	if err != nil {
		return nil, err
	}

	noteBody := ""
	if in.Note != nil {
		noteBody = strings.TrimSpace(*in.Note)
	}
	now := s.db.NowISO()

	var (
		persistedItem       *model.WorkItem
		persistedComment    *model.WorkItemComment
		persistedInbox      *model.InboxItem
		persistedLink       *model.WorkItemLink
		supersededIDs       []string
		replacedInboxItemID *string
	)

	err = s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		if _, bErr := tx.Bot.WithContext(ctx).Where(tx.Bot.ID.Eq(caller.BotID)).First(); bErr != nil {
			return nil, mapNotFoundRef(bErr, "Bot", caller.BotID)
		}

		var (
			itemRow          *model.WorkItem
			itemEvent        dal.OutboxEvent
			preserveTerminal bool
		)
		if targetID != "" {
			loaded, lErr := loadWorkItemOr404InTx(ctx, tx, targetID)
			if lErr != nil {
				return nil, lErr
			}
			if isTerminalStatus(Status(loaded.Status)) && isChildSessionAskOnWorkItemInTx(ctx, tx, caller.SessionID, loaded) {
				// Hard invariant: a nested child session (depth >= 2 or child
				// delegation session) asking against an already-terminal parent
				// work item creates its own pending choice inbox card without
				// reverting the parent work item back to needs_you.
				preserveTerminal = true
			} else if err := assertLegalTransition(loaded, StatusNeedsYou, false, false); err != nil {
				return nil, err
			}
			itemRow = loaded
		} else {
			newItemID, idErr := constants.NewPrefixedID(constants.PrefixWorkItem)
			if idErr != nil {
				return nil, idErr
			}
			var validSessID, projID, wtID *string
			projID = caller.ProjectID
			if strings.TrimSpace(caller.SessionID) != "" {
				if sess, sErr := tx.Session.WithContext(ctx).
					Where(tx.Session.ID.Eq(strings.TrimSpace(caller.SessionID))).First(); sErr == nil && sess != nil {
					sid := sess.ID
					validSessID = &sid
					if sess.ProjectID != nil {
						projID = sess.ProjectID
					}
					wtID = sess.WorktreeID
				}
			}
			if projID != nil {
				if _, pErr := tx.Project.WithContext(ctx).Where(tx.Project.ID.Eq(*projID)).First(); pErr != nil {
					projID = nil
				}
			}
			originBot := caller.BotID
			itemRow = &model.WorkItem{
				ID:          newItemID,
				OwnerBotID:  caller.BotID,
				OriginBotID: &originBot,
				ProjectID:   projID,
				WorktreeID:  wtID,
				SessionID:   validSessID,
				Title:       truncateAskRunes(question, 240),
				Description: noteBody,
				DoneMeans:   "",
				Status:      string(StatusNeedsYou),
				Priority:    string(PriorityP2),
				Revision:    1,
				CreatedAt:   now,
				UpdatedAt:   now,
			}
			if err := tx.WorkItem.WithContext(ctx).Create(itemRow); err != nil {
				return nil, err
			}
			rev := int64(1)
			itemEvent = dal.OutboxEvent{
				Entity:   "work_item",
				Action:   dal.ChangeActionCreated,
				EntityID: itemRow.ID,
				Scope:    workItemScope(itemRow),
				Revision: &rev,
				Patch:    workItemPatch{Status: itemRow.Status, Title: itemRow.Title, OwnerBotID: itemRow.OwnerBotID},
			}
		}

		var inbSessID *string
		if strings.TrimSpace(caller.SessionID) != "" {
			if _, sErr := tx.Session.WithContext(ctx).Where(tx.Session.ID.Eq(strings.TrimSpace(caller.SessionID))).First(); sErr == nil {
				sid := strings.TrimSpace(caller.SessionID)
				inbSessID = &sid
			}
		}
		if inbSessID == nil {
			inbSessID = itemRow.SessionID
		}
		var inbRunID *string
		if strings.TrimSpace(caller.RunID) != "" {
			if _, rErr := tx.Run.WithContext(ctx).Where(tx.Run.ID.Eq(strings.TrimSpace(caller.RunID))).First(); rErr == nil {
				rid := strings.TrimSpace(caller.RunID)
				inbRunID = &rid
			}
		}
		var ctxPtr *string
		if noteBody != "" {
			ctxPtr = &noteBody
		}
		allowNote := true
		summary := truncateAskRunes(question, 200)
		if noteBody != "" {
			summary = noteBody
		}
		res, events, pErr := persistAskAndChoiceCardInTx(ctx, tx, askPersistParams{
			itemRow:                itemRow,
			isNewItem:              targetID == "",
			newItemEv:              itemEvent,
			inboxID:                inboxID,
			commentID:              commentID,
			linkID:                 linkID,
			question:               question,
			commentBody:            noteBody,
			contextNote:            ctxPtr,
			options:                opts,
			recommended:            recommended,
			multiSelect:            in.MultiSelect,
			allowNote:              &allowNote,
			authorBotID:            caller.BotID,
			inboxBotID:             caller.BotID,
			inboxSessID:            inbSessID,
			inboxRunID:             inbRunID,
			inboxTitle:             inbox.FormatChoiceTitle(question),
			inboxSumm:              summary,
			replaceInboxItemID:     in.ReplaceInboxItemID,
			enforceCallerBotID:     caller.BotID,
			preserveTerminalStatus: preserveTerminal,
		}, now)
		if pErr != nil {
			return nil, pErr
		}
		persistedItem = itemRow
		persistedComment = res.comment
		persistedInbox = res.inboxItem
		persistedLink = res.link
		supersededIDs = res.supersededIDs
		replacedInboxItemID = res.replacedInboxItemID
		return events, nil
	})
	if err != nil {
		return nil, err
	}

	s.notifyDismissedWaiters(waiters, supersededIDs)

	views, err := s.hydrateWorkItems(ctx, []*model.WorkItem{persistedItem})
	if err != nil {
		return nil, err
	}
	itemView := views[0]
	cmtView := rowToCommentView(persistedComment)
	if targetSID := resolveActivitySessionID(caller.SessionID, itemView.SessionID); targetSID != "" {
		runIDPtr := optionalNonEmptyPtr(caller.RunID)
		if node := s.emitWorkItemActivity(
			ctx,
			targetSID,
			runIDPtr,
			itemView.ID,
			itemView.Title,
			itemView.Status,
			strings.TrimSpace(question),
		); node != nil {
			if targetID == "" {
				if s.backfillItemAndCommentSource(ctx, itemView.ID, persistedComment.ID, node.SessionID, node.NodeID, runIDPtr) {
					src := sourceViewFromNode(node, runIDPtr)
					itemView.Source = src
					cmtView.Source = src
				}
			} else if s.backfillCommentSource(ctx, itemView.ID, persistedComment.ID, node.SessionID, node.NodeID, runIDPtr) {
				cmtView.Source = sourceViewFromNode(node, runIDPtr)
			}
		}
	}
	s.filterInternalSources(ctx, caller, "", []*View{&itemView}, []*CommentView{&cmtView})
	return &AskOnWorkItemResult{
		Item:      itemView,
		Comment:   cmtView,
		InboxItem: inbox.RowToView(persistedInbox),
		Link: LinkView{
			ID:          persistedLink.ID,
			ItemID:      persistedLink.ItemID,
			LinkKind:    LinkKindInboxItem,
			TargetRef:   persistedLink.TargetRef,
			InboxItemID: persistedLink.InboxItemID,
			Label:       persistedLink.Label,
			CreatedAt:   persistedLink.CreatedAt,
		},
		ReplacedInboxItemID: replacedInboxItemID,
	}, nil
}

// CancelAsk atomically cancels a pending choice Inbox ask card created by
// caller.BotID, marking the inbox card as cancelled, voiding its work_item ask
// comment, transitioning the bound work item back to in_progress when no other
// pending inbox items remain, and waking any blocked inline waiters.
func (s *Service) CancelAsk(
	ctx context.Context,
	caller InternalCallerScope,
	inboxItemID string,
	reason *string,
	waiters *inbox.AskWaiterRegistry,
) (*CancelAskResult, error) {
	cleanID := strings.TrimSpace(inboxItemID)
	if cleanID == "" {
		return nil, errno.ValidationError.WithMessage("inbox_item_id is required.")
	}
	cleanReason := "cancelled_by_bot"
	var reasonOut *string
	if reason != nil && strings.TrimSpace(*reason) != "" {
		cleanReason = strings.TrimSpace(*reason)
		r := cleanReason
		reasonOut = &r
	}
	resBytes, err := inbox.MarshalCanonicalJSON(inbox.SystemDismissedResolution{
		Outcome: inbox.OutcomeDismissed,
		Reason:  cleanReason,
	})
	if err != nil {
		return nil, err
	}
	resStr := string(resBytes)
	now := s.db.NowISO()

	var (
		workItemID        *string
		updatedRow        *model.InboxItem
		movedToInProgress bool
		resumedItemTitle  string
		resumedItemSID    *string
		statusCommentID   string
	)
	if err := s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		row, rErr := tx.InboxItem.WithContext(ctx).Where(tx.InboxItem.ID.Eq(cleanID)).First()
		if rErr != nil {
			if errors.Is(rErr, gorm.ErrRecordNotFound) {
				return nil, errno.NotFound.WithMessage(fmt.Sprintf("Ask inbox item %q was not found.", cleanID))
			}
			return nil, rErr
		}
		if row.Kind != string(inbox.KindChoice) {
			return nil, errno.ValidationError.WithMessage(fmt.Sprintf("Inbox item %q is not a choice ask.", cleanID))
		}
		if row.BotID != caller.BotID {
			return nil, errno.AuthForbidden.WithMessage(
				fmt.Sprintf("Bot %q cannot cancel ask %q belonging to another bot.", caller.BotID, cleanID),
			)
		}
		if row.State != string(inbox.StatePending) {
			return nil, errno.CollabAlreadyResolved.WithMessage(
				fmt.Sprintf("Ask %q is already in terminal state %q.", cleanID, row.State),
			)
		}

		nextRev := row.Revision + 1
		upd, uErr := tx.InboxItem.WithContext(ctx).
			Where(
				tx.InboxItem.ID.Eq(cleanID),
				tx.InboxItem.State.Eq(string(inbox.StatePending)),
				tx.InboxItem.Revision.Eq(row.Revision),
			).
			UpdateSimple(
				tx.InboxItem.State.Value(string(inbox.StateCancelled)),
				tx.InboxItem.ResolutionJSON.Value(resStr),
				tx.InboxItem.DecidedVia.Value("agent_cli"),
				tx.InboxItem.ResolvedAt.Value(now),
				tx.InboxItem.Revision.Value(nextRev),
			)
		if uErr != nil {
			return nil, uErr
		}
		if upd.RowsAffected == 0 {
			return nil, errno.CollabAlreadyResolved.WithMessage(
				fmt.Sprintf("Concurrent modification on ask %q.", cleanID),
			)
		}
		via := "agent_cli"
		row.State = string(inbox.StateCancelled)
		row.ResolutionJSON = &resStr
		row.DecidedVia = &via
		row.ResolvedAt = &now
		row.Revision = nextRev
		updatedRow = row

		scope := map[string]string{"bot_id": row.BotID}
		if row.SessionID != nil {
			scope["session_id"] = *row.SessionID
		}
		events := []dal.OutboxEvent{{
			Entity:   "inbox",
			Action:   dal.ChangeActionStateChanged,
			EntityID: cleanID,
			Scope:    scope,
			Revision: &nextRev,
			Patch:    inbox.StatePatch{State: inbox.StateCancelled, Outcome: inbox.OutcomeDismissed, DecidedVia: "agent_cli", Reason: cleanReason},
		}}

		// Sync bound work item ask comment & status if linked.
		var linkedWI string
		var payloadMeta struct {
			WorkItemID string `json:"work_item_id"`
			ItemID     string `json:"item_id"`
		}
		_ = json.Unmarshal([]byte(row.PayloadJSON), &payloadMeta)
		if payloadMeta.WorkItemID != "" {
			linkedWI = payloadMeta.WorkItemID
		} else if payloadMeta.ItemID != "" {
			linkedWI = payloadMeta.ItemID
		} else if lnk, lErr := tx.WorkItemLink.WithContext(ctx).
			Where(tx.WorkItemLink.InboxItemID.Eq(cleanID)).First(); lErr == nil && lnk != nil {
			linkedWI = lnk.ItemID
		}
		if linkedWI != "" {
			wiCopy := linkedWI
			workItemID = &wiCopy
			askCmts, _ := tx.WorkItemComment.WithContext(ctx).
				Where(tx.WorkItemComment.ItemID.Eq(linkedWI), tx.WorkItemComment.Kind.Eq(string(CommentKindAsk))).
				Find()
			for _, cmt := range askCmts {
				ask := parseAskJSON(cmt.AskJSON, cmt.ID, cmt.CreatedAt)
				if ask != nil && ask.InboxItemID == cleanID && ask.State == AskStateOpen {
					ask.State = AskStateVoided
					if b, mErr := inbox.EncodeJSONNoEscape(ask); mErr == nil {
						sVal := string(b)
						_, _ = tx.WorkItemComment.WithContext(ctx).
							Where(tx.WorkItemComment.ID.Eq(cmt.ID)).
							Update(tx.WorkItemComment.AskJSON, sVal)
					}
				}
			}
			if wi, wiErr := tx.WorkItem.WithContext(ctx).Where(tx.WorkItem.ID.Eq(linkedWI)).First(); wiErr == nil && wi.Status == string(StatusNeedsYou) {
				otherLinks, _ := tx.WorkItemLink.WithContext(ctx).
					Where(tx.WorkItemLink.ItemID.Eq(linkedWI), tx.WorkItemLink.InboxItemID.IsNotNull()).
					Find()
				otherPending := false
				for _, l := range otherLinks {
					if l.InboxItemID != nil && *l.InboxItemID != cleanID {
						if cnt, cErr := tx.InboxItem.WithContext(ctx).
							Where(tx.InboxItem.ID.Eq(*l.InboxItemID), tx.InboxItem.State.Eq(string(inbox.StatePending))).
							Count(); cErr == nil && cnt > 0 {
							otherPending = true
							break
						}
					}
				}
				if !otherPending {
					stCmtID, _ := appendSystemEventWithIDInTx(ctx, tx, linkedWI, FormatAskCancelledEvent(cleanReason), now)
					statusCommentID = stCmtID
					wiRev := wi.Revision + 1
					if _, uErr := tx.WorkItem.WithContext(ctx).
						Where(tx.WorkItem.ID.Eq(linkedWI)).
						UpdateSimple(
							tx.WorkItem.Status.Value(string(StatusInProgress)),
							tx.WorkItem.ClosedAt.Null(),
							tx.WorkItem.Revision.Value(wiRev),
							tx.WorkItem.UpdatedAt.Value(now),
						); uErr != nil {
						return nil, uErr
					}
					movedToInProgress = true
					resumedItemTitle = wi.Title
					resumedItemSID = wi.SessionID
					events = append(events, dal.OutboxEvent{
						Entity:   "work_item",
						Action:   dal.ChangeActionStateChanged,
						EntityID: linkedWI,
						Scope:    workItemScope(wi),
						Revision: &wiRev,
						Patch:    workItemPatch{Status: string(StatusInProgress), Title: wi.Title, OwnerBotID: wi.OwnerBotID},
					})
				}
			}
		}
		return events, nil
	}); err != nil {
		return nil, err
	}

	if waiters != nil && updatedRow != nil {
		waiters.Notify(cleanID, &inbox.ResolutionResult{
			Item:       inbox.RowToView(updatedRow),
			Outcome:    inbox.OutcomeDismissed,
			Resolution: json.RawMessage(resBytes),
		})
	}
	if movedToInProgress && workItemID != nil {
		if targetSID := resolveActivitySessionID(caller.SessionID, resumedItemSID); targetSID != "" {
			runIDPtr := optionalNonEmptyPtr(caller.RunID)
			if node := s.emitWorkItemActivity(
				ctx,
				targetSID,
				runIDPtr,
				*workItemID,
				resumedItemTitle,
				StatusInProgress,
				fmt.Sprintf("Ask cancelled (%s)", cleanReason),
			); node != nil && statusCommentID != "" {
				s.backfillCommentSource(ctx, *workItemID, statusCommentID, node.SessionID, node.NodeID, runIDPtr)
			}
		}
	}
	return &CancelAskResult{
		InboxItemID: cleanID,
		State:       string(inbox.StateCancelled),
		WorkItemID:  workItemID,
		Reason:      reasonOut,
		ResolvedAt:  &now,
	}, nil
}

func (s *Service) resolveReplaceTargetWorkItem(ctx context.Context, replaceInboxItemID, callerBotID string) (string, error) {
	inb, err := s.db.ReaderQuery.InboxItem.WithContext(ctx).
		Where(s.db.ReaderQuery.InboxItem.ID.Eq(replaceInboxItemID)).
		First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return "", errno.NotFound.WithMessage(
				fmt.Sprintf("Target replace_inbox_item_id %q was not found.", replaceInboxItemID),
			).WithDetails(map[string]string{"entity": "inbox_item", "entity_id": replaceInboxItemID})
		}
		return "", err
	}
	if inb.Kind != string(inbox.KindChoice) {
		return "", errno.ValidationError.WithMessage(
			fmt.Sprintf("replace_inbox_item_id %q has kind %q, expected %q.", replaceInboxItemID, inb.Kind, inbox.KindChoice),
		)
	}
	if callerBotID != "" && inb.BotID != callerBotID {
		return "", errno.AuthForbidden.WithMessage(
			fmt.Sprintf("replace_inbox_item_id %q belongs to another bot and cannot be superseded by %q.", replaceInboxItemID, callerBotID),
		)
	}
	boundItemID := strings.TrimSpace(inbox.ExtractChoiceWorkItemID(parseRawJSONObject(inb.PayloadJSON)))
	if boundItemID == "" {
		link, lErr := s.db.ReaderQuery.WorkItemLink.WithContext(ctx).
			Where(s.db.ReaderQuery.WorkItemLink.InboxItemID.Eq(replaceInboxItemID)).
			First()
		if lErr == nil && link != nil {
			boundItemID = strings.TrimSpace(link.ItemID)
		}
	}
	if boundItemID == "" {
		return "", errno.ValidationError.WithMessage(
			fmt.Sprintf("item_id is required because replace_inbox_item_id %q is not linked to a work item.", replaceInboxItemID),
		)
	}
	return boundItemID, nil
}

func supersedeSpecificAskInTx(
	ctx context.Context,
	tx *query.Query,
	itemID, replaceInboxItemID, enforceCallerBotID, now string,
) ([]dal.OutboxEvent, string, error) {
	inb, err := tx.InboxItem.WithContext(ctx).
		Where(tx.InboxItem.ID.Eq(replaceInboxItemID)).
		First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, "", errno.NotFound.WithMessage(
				fmt.Sprintf("Target replace_inbox_item_id %q was not found.", replaceInboxItemID),
			).WithDetails(map[string]string{"entity": "inbox_item", "entity_id": replaceInboxItemID})
		}
		return nil, "", err
	}
	if inb.Kind != string(inbox.KindChoice) {
		return nil, "", errno.ValidationError.WithMessage(
			fmt.Sprintf("replace_inbox_item_id %q has kind %q, expected %q.", replaceInboxItemID, inb.Kind, inbox.KindChoice),
		)
	}
	if enforceCallerBotID != "" && inb.BotID != enforceCallerBotID {
		return nil, "", errno.AuthForbidden.WithMessage(
			fmt.Sprintf("replace_inbox_item_id %q belongs to another bot and cannot be superseded by %q.", replaceInboxItemID, enforceCallerBotID),
		)
	}
	boundItemID := inbox.ExtractChoiceWorkItemID(parseRawJSONObject(inb.PayloadJSON))
	if boundItemID != itemID {
		cnt, lErr := tx.WorkItemLink.WithContext(ctx).
			Where(tx.WorkItemLink.ItemID.Eq(itemID), tx.WorkItemLink.InboxItemID.Eq(replaceInboxItemID)).
			Count()
		if lErr != nil {
			return nil, "", lErr
		}
		if cnt == 0 {
			return nil, "", errno.NotFound.WithMessage(
				fmt.Sprintf("Target replace_inbox_item_id %q is not linked to work item %q.", replaceInboxItemID, itemID),
			).WithDetails(map[string]string{"entity": "inbox_item", "entity_id": replaceInboxItemID})
		}
	}
	if inb.State != string(inbox.StatePending) {
		return nil, "", errno.CollabAlreadyResolved.WithMessage(
			fmt.Sprintf("Target replace_inbox_item_id %q is already in terminal state %q.", replaceInboxItemID, inb.State),
		)
	}

	askRows, err := tx.WorkItemComment.WithContext(ctx).
		Where(tx.WorkItemComment.ItemID.Eq(itemID), tx.WorkItemComment.Kind.Eq(string(CommentKindAsk))).
		Find()
	if err != nil {
		return nil, "", err
	}
	for _, cmt := range askRows {
		ask := parseAskJSON(cmt.AskJSON, cmt.ID, cmt.CreatedAt)
		if ask == nil || ask.InboxItemID != replaceInboxItemID || ask.State != AskStateOpen {
			continue
		}
		ask.State = AskStateSuperseded
		updatedBytes, mErr := inbox.EncodeJSONNoEscape(ask)
		if mErr != nil {
			return nil, "", mErr
		}
		if _, uErr := tx.WorkItemComment.WithContext(ctx).
			Where(tx.WorkItemComment.ID.Eq(cmt.ID)).
			Update(tx.WorkItemComment.AskJSON, string(updatedBytes)); uErr != nil {
			return nil, "", uErr
		}
	}

	resBytes, err := inbox.MarshalCanonicalJSON(inbox.SystemDismissedResolution{
		Outcome: inbox.OutcomeDismissed,
		Reason:  "superseded_by_new_ask",
	})
	if err != nil {
		return nil, "", err
	}
	nextRev := inb.Revision + 1
	upd, err := tx.InboxItem.WithContext(ctx).
		Where(tx.InboxItem.ID.Eq(inb.ID), tx.InboxItem.State.Eq(string(inbox.StatePending))).
		UpdateSimple(
			tx.InboxItem.State.Value(string(inbox.StateSuperseded)),
			tx.InboxItem.ResolutionJSON.Value(string(resBytes)),
			tx.InboxItem.DecidedVia.Value("system"),
			tx.InboxItem.ResolvedAt.Value(now),
			tx.InboxItem.Revision.Value(nextRev),
		)
	if err != nil {
		return nil, "", err
	}
	if upd.RowsAffected == 0 {
		return nil, "", errno.CollabAlreadyResolved.WithMessage(
			fmt.Sprintf("Target replace_inbox_item_id %q was resolved concurrently.", replaceInboxItemID),
		)
	}
	scope := map[string]string{"bot_id": inb.BotID}
	if inb.SessionID != nil {
		scope["session_id"] = *inb.SessionID
	}
	return []dal.OutboxEvent{{
		Entity:   "inbox",
		Action:   dal.ChangeActionStateChanged,
		EntityID: inb.ID,
		Scope:    scope,
		Revision: &nextRev,
		Patch:    inbox.StatePatch{State: inbox.StateSuperseded, Reason: "superseded_by_new_ask"},
	}}, inb.ID, nil
}

// isChildSessionAskOnWorkItemInTx reports whether callerSessionID represents a
// nested child session (depth >= 2 delegation or descendant of the work item's
// bound session / delegation) whose ask must not revert a terminal work item.
func isChildSessionAskOnWorkItemInTx(
	ctx context.Context,
	tx *query.Query,
	callerSessionID string,
	item *model.WorkItem,
) bool {
	sid := strings.TrimSpace(callerSessionID)
	if sid == "" || item == nil {
		return false
	}
	// 1. Delegation task depth >= 2 assigned to callerSessionID.
	tasks, err := tx.DelegationTask.WithContext(ctx).
		Select(tx.DelegationTask.Depth, tx.DelegationTask.CoordinatorSessionID).
		Where(tx.DelegationTask.AssignedSessionID.Eq(sid)).
		Find()
	if err == nil {
		for _, t := range tasks {
			if t.Depth >= 2 {
				return true
			}
		}
	}
	// 2. Walk session parent chain up to depth 8: depth >= 2 ancestor chain OR
	//    direct/indirect descendant of item.SessionID (with sid != item.SessionID).
	itemSID := ""
	if item.SessionID != nil {
		itemSID = strings.TrimSpace(*item.SessionID)
	}
	cur := sid
	visited := map[string]struct{}{sid: {}}
	hops := 0
	for range 8 {
		sess, sErr := tx.Session.WithContext(ctx).
			Select(tx.Session.ID, tx.Session.ParentSessionID).
			Where(tx.Session.ID.Eq(cur)).
			First()
		if sErr != nil || sess == nil || sess.ParentSessionID == nil {
			break
		}
		parent := strings.TrimSpace(*sess.ParentSessionID)
		if parent == "" {
			break
		}
		hops++
		if itemSID != "" && parent == itemSID && sid != itemSID {
			return true
		}
		if hops >= 2 {
			return true
		}
		if _, seen := visited[parent]; seen {
			break
		}
		visited[parent] = struct{}{}
		cur = parent
	}
	return false
}

func supersedeOrVoidOpenAsksInTx(
	ctx context.Context,
	tx *query.Query,
	itemID string,
	targetAskState AskState,
	reason, now string,
) ([]dal.OutboxEvent, []string, error) {
	askRows, err := tx.WorkItemComment.WithContext(ctx).
		Where(tx.WorkItemComment.ItemID.Eq(itemID), tx.WorkItemComment.Kind.Eq(string(CommentKindAsk))).
		Find()
	if err != nil {
		return nil, nil, err
	}
	inboxIDSet := make(map[string]struct{})
	for _, cmt := range askRows {
		ask := parseAskJSON(cmt.AskJSON, cmt.ID, cmt.CreatedAt)
		if ask == nil || ask.State != AskStateOpen {
			continue
		}
		if ask.InboxItemID != "" {
			inboxIDSet[ask.InboxItemID] = struct{}{}
		}
		ask.State = targetAskState
		updatedBytes, mErr := inbox.EncodeJSONNoEscape(ask)
		if mErr != nil {
			return nil, nil, mErr
		}
		updatedStr := string(updatedBytes)
		if _, uErr := tx.WorkItemComment.WithContext(ctx).
			Where(tx.WorkItemComment.ID.Eq(cmt.ID)).
			Update(tx.WorkItemComment.AskJSON, updatedStr); uErr != nil {
			return nil, nil, uErr
		}
	}

	links, err := tx.WorkItemLink.WithContext(ctx).
		Where(tx.WorkItemLink.ItemID.Eq(itemID), tx.WorkItemLink.InboxItemID.IsNotNull()).
		Find()
	if err != nil {
		return nil, nil, err
	}
	for _, l := range links {
		if l.InboxItemID != nil && strings.TrimSpace(*l.InboxItemID) != "" {
			inboxIDSet[*l.InboxItemID] = struct{}{}
		}
	}
	if len(inboxIDSet) == 0 {
		return nil, nil, nil
	}

	pendingInb, err := tx.InboxItem.WithContext(ctx).
		Where(
			tx.InboxItem.ID.In(mapKeys(inboxIDSet)...),
			tx.InboxItem.Kind.Eq(string(inbox.KindChoice)),
			tx.InboxItem.State.Eq(string(inbox.StatePending)),
		).
		Find()
	if err != nil || len(pendingInb) == 0 {
		return nil, nil, err
	}

	resBytes, err := inbox.MarshalCanonicalJSON(inbox.SystemDismissedResolution{
		Outcome: inbox.OutcomeDismissed,
		Reason:  reason,
	})
	if err != nil {
		return nil, nil, err
	}
	resStr := string(resBytes)

	targetInboxState := inbox.StateIgnored
	if targetAskState == AskStateSuperseded {
		targetInboxState = inbox.StateSuperseded
	}

	events := make([]dal.OutboxEvent, 0, len(pendingInb))
	dismissedIDs := make([]string, 0, len(pendingInb))
	for _, inb := range pendingInb {
		nextRev := inb.Revision + 1
		if _, err := tx.InboxItem.WithContext(ctx).
			Where(tx.InboxItem.ID.Eq(inb.ID), tx.InboxItem.State.Eq(string(inbox.StatePending))).
			UpdateSimple(
				tx.InboxItem.State.Value(string(targetInboxState)),
				tx.InboxItem.ResolutionJSON.Value(resStr),
				tx.InboxItem.DecidedVia.Value("system"),
				tx.InboxItem.ResolvedAt.Value(now),
				tx.InboxItem.Revision.Value(nextRev),
			); err != nil {
			return nil, nil, err
		}
		dismissedIDs = append(dismissedIDs, inb.ID)
		scope := map[string]string{"bot_id": inb.BotID}
		if inb.SessionID != nil {
			scope["session_id"] = *inb.SessionID
		}
		events = append(events, dal.OutboxEvent{
			Entity:   "inbox",
			Action:   dal.ChangeActionStateChanged,
			EntityID: inb.ID,
			Scope:    scope,
			Revision: &nextRev,
			Patch:    inbox.StatePatch{State: targetInboxState, Reason: reason},
		})
	}
	return events, dismissedIDs, nil
}

func (s *Service) notifyDismissedWaiters(waiters *inbox.AskWaiterRegistry, inboxIDs []string) {
	eff := waiters
	if eff == nil {
		eff = s.waiters
	}
	if eff == nil {
		return
	}
	for _, id := range inboxIDs {
		eff.Notify(id, nil)
	}
}

type askAnswerExecution struct {
	commentView      *CommentView
	resolutionRes    *inbox.ResolutionResult
	inboxID          string
	itemSnapshot     *model.WorkItem
	askRowSnapshot   *model.WorkItemComment
	inbRowSnapshot   *model.InboxItem
	statusCommentID  string
	prevStatus       Status
	question         string
	multiSelect      bool
	selectedCount    int
	selectedLabel    string
	replyText        string
	attachments      []string
	plainNotes       []string
	plainAttachments []string
	isDismissed      bool
}

func (s *Service) answerAskFromComment(
	ctx context.Context,
	itemID string,
	in CreateCommentInput,
) (*CommentView, error) {
	replyToID := strings.TrimSpace(*in.ReplyToAskID)
	var selectedIDs []string
	if in.SelectedOptionID != nil && strings.TrimSpace(*in.SelectedOptionID) != "" {
		selectedIDs = []string{strings.TrimSpace(*in.SelectedOptionID)}
	}
	attachments := in.Attachments
	if attachments == nil {
		attachments = []string{}
	}
	var notePtr *string
	if trimmed := strings.TrimSpace(in.Body); trimmed != "" {
		notePtr = &trimmed
	}
	decidedVia := strings.TrimSpace(in.DecidedVia)
	if decidedVia == "" {
		decidedVia = "app"
	}

	execRes, err := s.executeAskAnswer(
		ctx,
		itemID,
		replyToID,
		"",
		inbox.ResolveInput{
			Decision: inbox.ChoiceResolutionDecision{
				Kind:              string(inbox.KindChoice),
				SelectedOptionIDs: selectedIDs,
				Attachments:       attachments,
			},
			Note:       notePtr,
			DecidedVia: decidedVia,
		},
		attachments,
	)
	if err != nil {
		return nil, err
	}
	s.dispatchAskAnswerWakeup(ctx, execRes, in.Waiters)
	return execRes.commentView, nil
}

// ResolveChoiceInbox resolves a choice Inbox card via the unified Needs you
// domain transaction when linked to a work item ask comment, falling back to
// standalone inboxSvc.Resolve when no linked work item ask exists.
func (s *Service) ResolveChoiceInbox(
	ctx context.Context,
	inboxSvc *inbox.Service,
	inboxItemID string,
	in inbox.ResolveInput,
	waiters *inbox.AskWaiterRegistry,
) (*inbox.ResolveView, error) {
	execRes, err := s.executeAskAnswer(ctx, "", "", inboxItemID, in, nil)
	if errors.Is(err, errUnlinkedChoiceInbox) {
		res, rErr := inboxSvc.Resolve(ctx, inboxItemID, in)
		if rErr != nil {
			return nil, rErr
		}
		resumedVia := "none"
		eff := waiters
		if eff == nil {
			eff = s.waiters
		}
		if eff != nil && eff.Notify(inboxItemID, res) {
			resumedVia = "inline"
		}
		return &inbox.ResolveView{
			ResolutionResult: *res,
			ResumedVia:       resumedVia,
		}, nil
	}
	if err != nil {
		return nil, err
	}
	resumedVia := s.dispatchAskAnswerWakeup(ctx, execRes, waiters)
	return &inbox.ResolveView{
		ResolutionResult: *execRes.resolutionRes,
		ResumedVia:       resumedVia,
	}, nil
}

func (s *Service) dispatchAskAnswerWakeup(
	ctx context.Context,
	execRes *askAnswerExecution,
	waiters *inbox.AskWaiterRegistry,
) string {
	eff := waiters
	if eff == nil {
		eff = s.waiters
	}
	if execRes.inboxID != "" && eff != nil && eff.Notify(execRes.inboxID, execRes.resolutionRes) {
		s.backfillInlineAskAnswerSource(ctx, execRes)
		return "inline"
	}
	if !execRes.isDismissed && s.commentWake != nil && execRes.itemSnapshot != nil && execRes.commentView != nil {
		wakeAttachments := make([]string, 0, len(execRes.attachments)+len(execRes.plainAttachments))
		wakeAttachments = append(wakeAttachments, execRes.attachments...)
		wakeAttachments = append(wakeAttachments, execRes.plainAttachments...)
		if src := s.wakeSessionForAskAnswer(
			ctx,
			execRes.itemSnapshot,
			execRes.inbRowSnapshot,
			execRes.commentView.ID,
			execRes.question,
			execRes.multiSelect,
			execRes.selectedCount,
			execRes.selectedLabel,
			execRes.replyText,
			wakeAttachments,
			execRes.plainNotes,
		); src != nil {
			execRes.commentView.Source = src
		}
		return "durable_resume"
	}
	return "none"
}

func (s *Service) executeAskAnswer(
	ctx context.Context,
	itemID, askCommentID, inboxItemID string,
	in inbox.ResolveInput,
	explicitAttachments []string,
) (*askAnswerExecution, error) {
	decidedVia := strings.TrimSpace(in.DecidedVia)
	if decidedVia == "" {
		decidedVia = "app"
	}
	nowTime := s.db.Now()
	now := dal.FormatISO(nowTime)

	var out *askAnswerExecution
	err := s.db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		itemRow, askRow, askPayload, inbRow, locErr := locateAskAndInboxInTx(ctx, tx, itemID, askCommentID, inboxItemID)
		if locErr != nil {
			return nil, locErr
		}
		if askPayload.State != AskStateOpen {
			return nil, errno.CollabAlreadyResolved.WithMessage(
				fmt.Sprintf("Question %q has already been %s.", askRow.ID, askPayload.State),
			)
		}
		if inbRow != nil {
			if inbRow.State != string(inbox.StatePending) {
				return nil, errno.CollabAlreadyResolved.WithMessage(
					fmt.Sprintf("Inbox item %q is already in terminal state %q.", inbRow.ID, inbRow.State),
				)
			}
			if isInboxRowExpired(inbRow, nowTime) {
				return nil, errno.CollabAlreadyResolved.WithMessage(fmt.Sprintf("Inbox item %q has expired.", inbRow.ID))
			}
			if in.ExpectedRevision != nil && inbRow.Revision != *in.ExpectedRevision {
				return nil, errno.RevisionConflict.WithMessage(
					fmt.Sprintf("Inbox item %q revision mismatch: expected %d, current %d.", inbRow.ID, *in.ExpectedRevision, inbRow.Revision),
				)
			}
		}

		resolvedDec, selectedOptIDs, selectedLabel, customNote, atts, isDismissed, vErr := normalizeAskAnswerDecision(
			itemRow.ID, askPayload, inbRow, in, explicitAttachments,
		)
		if vErr != nil {
			return nil, vErr
		}

		var events []dal.OutboxEvent
		var resResult *inbox.ResolutionResult
		resolvedInboxID := askPayload.InboxItemID

		if inbRow != nil {
			resolvedInboxID = inbRow.ID
			storedPayload := parseRawJSONObject(inbRow.PayloadJSON)
			computedHash, hErr := inbox.ComputeArgsHash(inbox.KindChoice, storedPayload)
			if hErr != nil {
				return nil, hErr
			}
			storedHash := ""
			if inbRow.ArgsHash != nil {
				storedHash = *inbRow.ArgsHash
			}
			if !inbox.VerifyArgsHash(storedHash, computedHash) {
				return nil, errno.Conflict.WithMessage(
					fmt.Sprintf("Stored payload for inbox item %q failed args_hash integrity verification.", inbRow.ID),
				).WithDetails(map[string]string{"reason": "stored_payload_tampered"})
			}
			if in.ExpectedArgsHash != nil && !inbox.VerifyArgsHash(storedHash, *in.ExpectedArgsHash) {
				return nil, errno.Conflict.WithMessage(
					fmt.Sprintf("Caller expected_args_hash does not match inbox item %q.", inbRow.ID),
				).WithDetails(map[string]string{"reason": "expected_args_hash_mismatch"})
			}

			var noteForInbox *string
			if customNote != "" {
				n := customNote
				noteForInbox = &n
			}
			newState, outVal, normRes, rErr := inbox.ValidateAndNormalizeResolution(
				inbox.KindChoice, storedPayload, resolvedDec, noteForInbox,
			)
			if rErr != nil {
				return nil, rErr
			}
			nextInbRev := inbRow.Revision + 1
			upd, uErr := tx.InboxItem.WithContext(ctx).
				Where(
					tx.InboxItem.ID.Eq(inbRow.ID),
					tx.InboxItem.State.Eq(string(inbox.StatePending)),
					tx.InboxItem.Revision.Eq(inbRow.Revision),
				).
				UpdateSimple(
					tx.InboxItem.State.Value(string(newState)),
					tx.InboxItem.ResolutionJSON.Value(string(normRes)),
					tx.InboxItem.DecidedVia.Value(decidedVia),
					tx.InboxItem.ResolvedAt.Value(now),
					tx.InboxItem.Revision.Value(nextInbRev),
				)
			if uErr != nil {
				return nil, uErr
			}
			if upd.RowsAffected == 0 {
				return nil, errno.RevisionConflict.WithMessage(fmt.Sprintf("Concurrent modification on inbox item %q.", inbRow.ID))
			}
			updatedInb, gErr := tx.InboxItem.WithContext(ctx).Where(tx.InboxItem.ID.Eq(inbRow.ID)).First()
			if gErr != nil {
				return nil, gErr
			}
			resResult = &inbox.ResolutionResult{
				Item:       inbox.RowToView(updatedInb),
				Outcome:    outVal,
				Resolution: normRes,
			}
			inbScope := map[string]string{"bot_id": updatedInb.BotID}
			if updatedInb.SessionID != nil {
				inbScope["session_id"] = *updatedInb.SessionID
			}
			events = append(events, dal.OutboxEvent{
				Entity:   "inbox",
				Action:   dal.ChangeActionStateChanged,
				EntityID: updatedInb.ID,
				Scope:    inbScope,
				Revision: &nextInbRev,
				Patch:    inbox.StatePatch{State: newState, Outcome: outVal, DecidedVia: decidedVia},
			})
		}

		if isDismissed {
			askPayload.State = AskStateVoided
		} else {
			askPayload.State = AskStateAnswered
		}
		askBytes, err := inbox.EncodeJSONNoEscape(askPayload)
		if err != nil {
			return nil, err
		}
		if _, err := tx.WorkItemComment.WithContext(ctx).
			Where(tx.WorkItemComment.ID.Eq(askRow.ID)).
			Update(tx.WorkItemComment.AskJSON, string(askBytes)); err != nil {
			return nil, err
		}

		plainNotes, plainAttachments, err := collectPlainUserNotesSinceInTx(ctx, tx, itemRow.ID, askRow.CreatedAt, askRow.ID)
		if err != nil {
			return nil, err
		}

		var createdAnswerView *CommentView
		if !isDismissed {
			ansID, idErr := constants.NewPrefixedID(constants.PrefixWorkItemComment)
			if idErr != nil {
				return nil, idErr
			}
			answerBody := composeAnswerCommentBody(selectedLabel, customNote)
			if answerBody == "" && len(atts) > 0 {
				answerBody = fmt.Sprintf("Attached %d file(s)", len(atts))
			}
			attBytes, mErr := json.Marshal(atts)
			if mErr != nil {
				return nil, mErr
			}
			replyToID := askRow.ID
			replyQ := askPayload.Question
			ansRow := &model.WorkItemComment{
				ID:               ansID,
				ItemID:           itemRow.ID,
				AuthorKind:       string(CommentAuthorUser),
				Kind:             string(CommentKindAnswer),
				Body:             answerBody,
				AttachmentsJSON:  string(attBytes),
				ReplyToCommentID: &replyToID,
				ReplyToQuestion:  &replyQ,
				CreatedAt:        now,
			}
			if err := tx.WorkItemComment.WithContext(ctx).Create(ansRow); err != nil {
				return nil, err
			}
			cv := rowToCommentView(ansRow)
			createdAnswerView = &cv
			if resResult == nil && resolvedInboxID != "" {
				// Construct synthetic resolution result if no inbox_items row existed.
				selIDs := selectedOptIDs
				if selIDs == nil {
					selIDs = []string{}
				}
				var notePtr *string
				if customNote != "" {
					n := customNote
					notePtr = &n
				}
				normBytes, normErr := inbox.MarshalCanonicalJSON(map[string]any{
					"kind":                "choice",
					"decision":            "selected",
					"selected_option_ids": selIDs,
					"attachments":         atts,
					"note":                notePtr,
					"outcome":             string(inbox.OutcomeSelected),
				})
				if normErr != nil {
					return nil, normErr
				}
				resResult = &inbox.ResolutionResult{
					Item:       inbox.ItemView{ID: resolvedInboxID, Kind: inbox.KindChoice, State: inbox.StateResolved},
					Outcome:    inbox.OutcomeSelected,
					Resolution: json.RawMessage(normBytes),
				}
			}
		}

		prevStatus := Status(itemRow.Status)
		wiEvents, updatedItem, stCommentID, err := transitionWorkItemAfterAskClosedInTx(ctx, tx, itemRow, resolvedInboxID, isDismissed, now)
		if err != nil {
			return nil, err
		}
		events = append(events, wiEvents...)
		cp := *updatedItem
		var askSnap *model.WorkItemComment
		if askRow != nil {
			ac := *askRow
			askSnap = &ac
		}
		var inbSnap *model.InboxItem
		if inbRow != nil {
			ic := *inbRow
			inbSnap = &ic
		}
		out = &askAnswerExecution{
			commentView:      createdAnswerView,
			resolutionRes:    resResult,
			inboxID:          resolvedInboxID,
			itemSnapshot:     &cp,
			askRowSnapshot:   askSnap,
			inbRowSnapshot:   inbSnap,
			statusCommentID:  stCommentID,
			prevStatus:       prevStatus,
			question:         askPayload.Question,
			multiSelect:      askPayload.MultiSelect,
			selectedCount:    len(selectedOptIDs),
			selectedLabel:    selectedLabel,
			replyText:        customNote,
			attachments:      atts,
			plainNotes:       plainNotes,
			plainAttachments: plainAttachments,
			isDismissed:      isDismissed,
		}
		return events, nil
	})
	if err != nil {
		return nil, err
	}
	if out != nil && out.itemSnapshot != nil && Status(out.itemSnapshot.Status) != out.prevStatus {
		if targetSID := resolveAskAnswerActivitySessionID(out); targetSID != "" {
			if node := s.emitWorkItemActivity(
				ctx,
				targetSID,
				nil,
				out.itemSnapshot.ID,
				out.itemSnapshot.Title,
				Status(out.itemSnapshot.Status),
				workItemTransitionSummary(out.prevStatus, Status(out.itemSnapshot.Status), out.itemSnapshot.WaitingNote),
			); node != nil && out.statusCommentID != "" {
				s.backfillCommentSource(ctx, out.itemSnapshot.ID, out.statusCommentID, node.SessionID, node.NodeID, nil)
			}
		}
	}
	return out, nil
}

// resolveAskAnswerActivitySessionID picks the timeline session for the status
// transition emitted when a user answers an ask: prefer the work item's bound
// session_id, falling back to the originating ask comment's source_session_id
// and then the inbox item's session_id for cross-session asks on unbound items.
func resolveAskAnswerActivitySessionID(out *askAnswerExecution) string {
	if out == nil {
		return ""
	}
	if out.itemSnapshot != nil {
		if sid := resolveActivitySessionID("", out.itemSnapshot.SessionID); sid != "" {
			return sid
		}
	}
	if out.askRowSnapshot != nil && out.askRowSnapshot.SourceSessionID != nil {
		if sid := strings.TrimSpace(*out.askRowSnapshot.SourceSessionID); sid != "" {
			return sid
		}
	}
	if out.inbRowSnapshot != nil && out.inbRowSnapshot.SessionID != nil {
		if sid := strings.TrimSpace(*out.inbRowSnapshot.SessionID); sid != "" {
			return sid
		}
	}
	return ""
}

func locateAskAndInboxInTx(
	ctx context.Context,
	tx *query.Query,
	itemID, askCommentID, inboxItemID string,
) (*model.WorkItem, *model.WorkItemComment, *AskPayload, *model.InboxItem, error) {
	if itemID != "" && askCommentID != "" {
		itemRow, err := loadWorkItemOr404InTx(ctx, tx, itemID)
		if err != nil {
			return nil, nil, nil, nil, err
		}
		askRow, err := tx.WorkItemComment.WithContext(ctx).
			Where(tx.WorkItemComment.ID.Eq(askCommentID), tx.WorkItemComment.ItemID.Eq(itemID)).
			First()
		if err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil, nil, nil, nil, errno.NotFound.WithMessage(
					fmt.Sprintf("Ask comment %q was not found on work item %q.", askCommentID, itemID),
				)
			}
			return nil, nil, nil, nil, err
		}
		askPayload := parseAskJSON(askRow.AskJSON, askRow.ID, askRow.CreatedAt)
		if askRow.Kind != string(CommentKindAsk) || askPayload == nil {
			return nil, nil, nil, nil, errno.ValidationError.WithMessage(
				fmt.Sprintf("Comment %q is not a structured ask comment.", askCommentID),
			)
		}
		var inbRow *model.InboxItem
		if askPayload.InboxItemID != "" {
			r, iErr := tx.InboxItem.WithContext(ctx).Where(tx.InboxItem.ID.Eq(askPayload.InboxItemID)).First()
			if iErr == nil {
				inbRow = r
			} else if !errors.Is(iErr, gorm.ErrRecordNotFound) {
				return nil, nil, nil, nil, iErr
			}
		}
		return itemRow, askRow, askPayload, inbRow, nil
	}

	inbRow, err := tx.InboxItem.WithContext(ctx).Where(tx.InboxItem.ID.Eq(inboxItemID)).First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil, nil, nil, errno.NotFound.WithMessage(fmt.Sprintf("Inbox item %q was not found.", inboxItemID))
		}
		return nil, nil, nil, nil, err
	}
	if inbRow.Kind != string(inbox.KindChoice) {
		return nil, nil, nil, nil, errUnlinkedChoiceInbox
	}

	var stored struct {
		ItemID     *string `json:"item_id"`
		WorkItemID *string `json:"work_item_id"`
		CommentID  *string `json:"comment_id"`
	}
	_ = json.Unmarshal([]byte(inbRow.PayloadJSON), &stored)
	resolvedItemID := ""
	if stored.WorkItemID != nil && strings.TrimSpace(*stored.WorkItemID) != "" {
		resolvedItemID = strings.TrimSpace(*stored.WorkItemID)
	} else if stored.ItemID != nil && strings.TrimSpace(*stored.ItemID) != "" {
		resolvedItemID = strings.TrimSpace(*stored.ItemID)
	}
	if resolvedItemID == "" {
		link, lErr := tx.WorkItemLink.WithContext(ctx).
			Where(tx.WorkItemLink.InboxItemID.Eq(inbRow.ID)).
			First()
		if lErr == nil && link != nil {
			resolvedItemID = link.ItemID
		}
	}
	if resolvedItemID == "" {
		return nil, nil, nil, nil, errUnlinkedChoiceInbox
	}

	itemRow, err := tx.WorkItem.WithContext(ctx).Where(tx.WorkItem.ID.Eq(resolvedItemID)).First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil, nil, nil, errUnlinkedChoiceInbox
		}
		return nil, nil, nil, nil, err
	}

	var askRow *model.WorkItemComment
	if stored.CommentID != nil && strings.TrimSpace(*stored.CommentID) != "" {
		r, cErr := tx.WorkItemComment.WithContext(ctx).
			Where(tx.WorkItemComment.ID.Eq(strings.TrimSpace(*stored.CommentID)), tx.WorkItemComment.ItemID.Eq(resolvedItemID)).
			First()
		if cErr == nil {
			askRow = r
		}
	}
	if askRow == nil {
		candidates, cErr := tx.WorkItemComment.WithContext(ctx).
			Where(tx.WorkItemComment.ItemID.Eq(resolvedItemID), tx.WorkItemComment.Kind.Eq(string(CommentKindAsk))).
			Order(tx.WorkItemComment.CreatedAt.Desc(), tx.WorkItemComment.ID.Desc()).
			Find()
		if cErr != nil {
			return nil, nil, nil, nil, cErr
		}
		for _, cand := range candidates {
			if parsed := parseAskJSON(cand.AskJSON, cand.ID, cand.CreatedAt); parsed != nil && parsed.InboxItemID == inbRow.ID {
				askRow = cand
				break
			}
		}
	}
	if askRow == nil {
		return nil, nil, nil, nil, errUnlinkedChoiceInbox
	}
	askPayload := parseAskJSON(askRow.AskJSON, askRow.ID, askRow.CreatedAt)
	if askPayload == nil {
		return nil, nil, nil, nil, errUnlinkedChoiceInbox
	}
	return itemRow, askRow, askPayload, inbRow, nil
}

func normalizeAskAnswerDecision(
	itemID string,
	askPayload *AskPayload,
	_ *model.InboxItem,
	in inbox.ResolveInput,
	explicitAttachments []string,
) (
	decision inbox.ChoiceResolutionDecision,
	selectedOptIDs []string,
	selectedLabel, customNote string,
	attachments []string,
	isDismissed bool,
	err error,
) {
	attachments = explicitAttachments
	if attachments == nil {
		attachments = []string{}
	}
	if in.Note != nil {
		customNote = strings.TrimSpace(*in.Note)
	}

	var rawSelected []string
	var rawDecStr string
	switch d := in.Decision.(type) {
	case inbox.ChoiceResolutionDecision:
		if d.Decision != nil {
			rawDecStr = strings.TrimSpace(*d.Decision)
		}
		rawSelected = d.SelectedOptionIDs
		if len(d.Attachments) > 0 && len(attachments) == 0 {
			attachments = d.Attachments
		}
	case string:
		rawDecStr = strings.TrimSpace(d)
	default:
		if rawBytes, mErr := json.Marshal(in.Decision); mErr == nil {
			var parsed struct {
				Decision          string   `json:"decision"`
				SelectedOptionIDs []string `json:"selected_option_ids"`
				Attachments       []string `json:"attachments"`
				Note              *string  `json:"note"`
			}
			if json.Unmarshal(rawBytes, &parsed) == nil {
				rawDecStr = strings.TrimSpace(parsed.Decision)
				rawSelected = parsed.SelectedOptionIDs
				if len(parsed.Attachments) > 0 && len(attachments) == 0 {
					attachments = parsed.Attachments
				}
				if customNote == "" && parsed.Note != nil {
					customNote = strings.TrimSpace(*parsed.Note)
				}
			}
		}
	}

	if len(attachments) > 0 {
		validatedAtts, aErr := inbox.ValidateAttachmentRefs(attachments, itemID)
		if aErr != nil {
			return inbox.ChoiceResolutionDecision{}, nil, "", "", nil, false, aErr
		}
		attachments = validatedAtts
	}

	if rawDecStr == "dismiss" || rawDecStr == "dismissed" {
		dec := "dismissed"
		return inbox.ChoiceResolutionDecision{
			Kind:              string(inbox.KindChoice),
			Decision:          &dec,
			SelectedOptionIDs: []string{},
		}, nil, "", customNote, attachments, true, nil
	}

	if !askPayload.MultiSelect && len(rawSelected) > 1 {
		return inbox.ChoiceResolutionDecision{}, nil, "", "", nil, false,
			errno.ValidationError.WithMessage("Multiple options selected for a single-select ask question.")
	}

	pickedIDs := make(map[string]struct{}, len(rawSelected))
	for _, rawEntry := range rawSelected {
		candidate := strings.TrimSpace(rawEntry)
		if candidate == "" {
			return inbox.ChoiceResolutionDecision{}, nil, "", "", nil, false,
				errno.ValidationError.WithMessage(fmt.Sprintf("Selected option %q is not present in ask options.", rawEntry))
		}
		matchedID := ""
		for _, opt := range askPayload.Options {
			if opt.ID == candidate || opt.Label == candidate {
				matchedID = opt.ID
				break
			}
		}
		if matchedID == "" {
			return inbox.ChoiceResolutionDecision{}, nil, "", "", nil, false,
				errno.ValidationError.WithMessage(fmt.Sprintf("Selected option %q is not present in ask options.", candidate))
		}
		pickedIDs[matchedID] = struct{}{}
	}
	if !askPayload.MultiSelect && len(pickedIDs) > 1 {
		return inbox.ChoiceResolutionDecision{}, nil, "", "", nil, false,
			errno.ValidationError.WithMessage("Multiple options selected for a single-select ask question.")
	}

	// Preserve option-definition order after deduplication so comments,
	// resolutions, and session wake prompts are deterministic.
	selectedOptIDs = make([]string, 0, len(pickedIDs))
	selectedLabels := make([]string, 0, len(pickedIDs))
	for _, opt := range askPayload.Options {
		if _, ok := pickedIDs[opt.ID]; !ok {
			continue
		}
		selectedOptIDs = append(selectedOptIDs, opt.ID)
		selectedLabels = append(selectedLabels, opt.Label)
	}
	selectedLabel = strings.Join(selectedLabels, ", ")

	// Strip redundant note when a caller echoes the exact preset option label
	// into body/note alongside selected_option_ids.
	if selectedLabel != "" && strings.TrimSpace(customNote) == strings.TrimSpace(selectedLabel) {
		customNote = ""
	}

	if len(selectedOptIDs) == 0 && customNote == "" && len(attachments) == 0 {
		return inbox.ChoiceResolutionDecision{}, nil, "", "", nil, false,
			errno.ValidationError.WithMessage("Reply requires selecting an option, entering reply text, or attaching a file.")
	}

	dec := "selected"
	return inbox.ChoiceResolutionDecision{
		Kind:              string(inbox.KindChoice),
		Decision:          &dec,
		SelectedOptionIDs: selectedOptIDs,
		Attachments:       attachments,
	}, selectedOptIDs, selectedLabel, customNote, attachments, false, nil
}

func composeAnswerCommentBody(selectedLabel, customNote string) string {
	sel := strings.TrimSpace(selectedLabel)
	note := strings.TrimSpace(customNote)
	switch {
	case sel != "" && note != "":
		if note == sel || strings.HasPrefix(note, sel) {
			return note
		}
		return sel + "\n" + note
	case sel != "":
		return sel
	default:
		return note
	}
}

func collectPlainUserNotesSinceInTx(
	ctx context.Context,
	tx *query.Query,
	itemID, sinceISO, excludeCommentID string,
) ([]string, []string, error) {
	rows, err := tx.WorkItemComment.WithContext(ctx).
		Where(
			tx.WorkItemComment.ItemID.Eq(itemID),
			tx.WorkItemComment.AuthorKind.Eq(string(CommentAuthorUser)),
			tx.WorkItemComment.Kind.Eq(string(CommentKindComment)),
			tx.WorkItemComment.CreatedAt.Gte(sinceISO),
		).
		Order(tx.WorkItemComment.CreatedAt.Asc(), tx.WorkItemComment.ID.Asc()).
		Find()
	if err != nil {
		return nil, nil, err
	}
	notes := make([]string, 0, len(rows))
	var plainAttachments []string
	for _, r := range rows {
		if r.ID == excludeCommentID || (r.CreatedAt == sinceISO && r.ID <= excludeCommentID) {
			continue
		}
		text := strings.TrimSpace(r.Body)
		attNames := normalizeWakeAttachmentNames(parseStringSliceJSON(r.AttachmentsJSON, r.ID))
		if len(attNames) > 0 {
			plainAttachments = append(plainAttachments, attNames...)
		}
		switch {
		case text != "" && len(attNames) > 0:
			notes = append(notes, fmt.Sprintf("%s (attachments: %s)", text, strings.Join(attNames, ", ")))
		case text != "":
			notes = append(notes, text)
		case len(attNames) > 0:
			notes = append(notes, fmt.Sprintf("[attachments: %s]", strings.Join(attNames, ", ")))
		}
	}
	return notes, normalizeWakeAttachmentNames(plainAttachments), nil
}

func transitionWorkItemAfterAskClosedInTx(
	ctx context.Context,
	tx *query.Query,
	item *model.WorkItem,
	closedInboxID string,
	isDismissed bool,
	now string,
) ([]dal.OutboxEvent, *model.WorkItem, string, error) {
	shouldReturnInProgress := false
	if item.Status == string(StatusNeedsYou) {
		hasOtherPending, err := hasOtherPendingAskOrInboxInTx(ctx, tx, item.ID, closedInboxID)
		if err != nil {
			return nil, nil, "", err
		}
		shouldReturnInProgress = !hasOtherPending
	}

	item.Revision++
	item.UpdatedAt = now
	if !shouldReturnInProgress {
		if _, err := tx.WorkItem.WithContext(ctx).
			Where(tx.WorkItem.ID.Eq(item.ID)).
			UpdateSimple(
				tx.WorkItem.Revision.Value(item.Revision),
				tx.WorkItem.UpdatedAt.Value(now),
			); err != nil {
			return nil, nil, "", err
		}
		rev := item.Revision
		return []dal.OutboxEvent{{
			Entity:   "work_item",
			Action:   dal.ChangeActionUpdated,
			EntityID: item.ID,
			Scope:    workItemScope(item),
			Revision: &rev,
			Patch:    workItemTouchedPatch{UpdatedAt: now},
		}}, item, "", nil
	}

	item.Status = string(StatusInProgress)
	item.ClosedAt = nil
	if _, err := tx.WorkItem.WithContext(ctx).
		Where(tx.WorkItem.ID.Eq(item.ID)).
		UpdateSimple(
			tx.WorkItem.Status.Value(item.Status),
			tx.WorkItem.ClosedAt.Null(),
			tx.WorkItem.Revision.Value(item.Revision),
			tx.WorkItem.UpdatedAt.Value(now),
		); err != nil {
		return nil, nil, "", err
	}

	statusCommentID, err := appendSystemEventWithIDInTx(ctx, tx, item.ID, FormatAskClosedStatusEvent(isDismissed), now)
	if err != nil {
		return nil, nil, "", err
	}

	rev := item.Revision
	return []dal.OutboxEvent{{
		Entity:   "work_item",
		Action:   dal.ChangeActionStateChanged,
		EntityID: item.ID,
		Scope:    workItemScope(item),
		Revision: &rev,
		Patch:    workItemPatch{Status: item.Status, Title: item.Title, OwnerBotID: item.OwnerBotID},
	}}, item, statusCommentID, nil
}

func hasOtherPendingAskOrInboxInTx(
	ctx context.Context,
	tx *query.Query,
	itemID, excludeInboxID string,
) (bool, error) {
	askRows, err := tx.WorkItemComment.WithContext(ctx).
		Where(tx.WorkItemComment.ItemID.Eq(itemID), tx.WorkItemComment.Kind.Eq(string(CommentKindAsk))).
		Find()
	if err != nil {
		return false, err
	}
	for _, r := range askRows {
		if ask := parseAskJSON(r.AskJSON, r.ID, r.CreatedAt); ask != nil && ask.State == AskStateOpen {
			return true, nil
		}
	}
	links, err := tx.WorkItemLink.WithContext(ctx).
		Where(tx.WorkItemLink.ItemID.Eq(itemID), tx.WorkItemLink.InboxItemID.IsNotNull()).
		Find()
	if err != nil || len(links) == 0 {
		return false, err
	}
	ids := make([]string, 0, len(links))
	for _, l := range links {
		if l.InboxItemID != nil && *l.InboxItemID != "" && *l.InboxItemID != excludeInboxID {
			ids = append(ids, *l.InboxItemID)
		}
	}
	if len(ids) == 0 {
		return false, nil
	}
	cnt, err := tx.InboxItem.WithContext(ctx).
		Where(tx.InboxItem.ID.In(ids...), tx.InboxItem.State.Eq(string(inbox.StatePending))).
		Count()
	if err != nil {
		return false, err
	}
	return cnt > 0, nil
}

func (s *Service) wakeSessionForAskAnswer(
	ctx context.Context,
	item *model.WorkItem,
	inbRow *model.InboxItem,
	commentID, question string,
	multiSelect bool,
	selectedCount int,
	selectedLabel, replyText string,
	attachments, plainNotes []string,
) *SourceView {
	// Hard invariant: cold-wake strictly prioritizes inbox_item.session_id
	// (the exact suspended caller/child session that issued the ask) and only
	// falls back to work_item.session_id / owner home session when
	// inbox_item.session_id is empty.
	var (
		sess *model.Session
		ok   bool
	)
	if inbRow != nil && inbRow.SessionID != nil && strings.TrimSpace(*inbRow.SessionID) != "" {
		targetID := strings.TrimSpace(*inbRow.SessionID)
		sessQ := s.db.ReaderQuery.Session
		loaded, err := sessQ.WithContext(ctx).Where(sessQ.ID.Eq(targetID)).First()
		if err != nil {
			s.logger.WarnContext(ctx, "workitem: inbox_item session_id not found for ask answer wake",
				"item_id", item.ID, "inbox_item_id", inbRow.ID, "comment_id", commentID, "session_id", targetID, "error", err)
			return nil
		}
		if loaded.ArchivedAt != nil {
			s.logger.WarnContext(ctx, "workitem: skipping ask answer wake because inbox_item session_id is archived",
				"item_id", item.ID, "inbox_item_id", inbRow.ID, "comment_id", commentID, "session_id", targetID)
			return nil
		}
		sess, ok = loaded, true
	} else {
		sess, ok = s.resolveCommentWakeSession(ctx, item, commentID)
	}
	if !ok {
		return nil
	}
	botRow, err := s.db.ReaderQuery.Bot.WithContext(ctx).
		Where(s.db.ReaderQuery.Bot.ID.Eq(sess.BotID)).
		First()
	if err != nil {
		s.logger.WarnContext(ctx, "workitem: skipping ask answer wake because target bot could not be loaded",
			"item_id", item.ID, "comment_id", commentID, "session_id", sess.ID, "bot_id", sess.BotID, "error", err)
		return nil
	}
	if botRow.ArchivedAt != nil || botRow.Enabled == 0 || botRow.Paused != 0 {
		s.logger.WarnContext(ctx, "workitem: skipping ask answer wake because target bot is paused or inactive",
			"item_id", item.ID, "comment_id", commentID, "session_id", sess.ID, "bot_id", botRow.ID)
		return nil
	}
	req := CommentWakeRequest{
		SessionID:   sess.ID,
		InputID:     "wiask:" + commentID,
		Text:        formatAskAnswerWakeText(item, commentID, question, multiSelect, selectedCount, selectedLabel, replyText, attachments, plainNotes),
		SourceKind:  "work_item_ask_answered",
		TriggerKind: "user",
	}
	wakeRes, err := s.commentWake.WakeSession(ctx, req)
	if err != nil {
		s.logger.WarnContext(ctx, "workitem: failed to wake session after ask answer",
			"item_id", item.ID, "comment_id", commentID, "session_id", sess.ID, "bot_id", botRow.ID, "error", err)
		return nil
	}
	if wakeRes.NodeID != nil && strings.TrimSpace(*wakeRes.NodeID) != "" {
		nid := strings.TrimSpace(*wakeRes.NodeID)
		sid := sess.ID
		if strings.TrimSpace(wakeRes.SessionID) != "" {
			sid = strings.TrimSpace(wakeRes.SessionID)
		}
		if s.backfillCommentSource(ctx, item.ID, commentID, sid, nid, wakeRes.RunID) {
			return s.hydrateSingleSource(ctx, sid, nid, wakeRes.RunID)
		}
	}
	return nil
}

func formatAskAnswerWakeText(
	item *model.WorkItem,
	commentID, question string,
	multiSelect bool,
	selectedCount int,
	selectedLabel, replyText string,
	attachments, plainNotes []string,
) string {
	shortCode := formatWorkItemShortCode(item.ID)
	var b strings.Builder
	fmt.Fprintf(&b, "[work_item_ask_answered] item=%s (%s) status=%s title=%q comment_id=%s\n",
		item.ID, shortCode, item.Status, item.Title, commentID)
	fmt.Fprintf(&b, "Question: %s\n", question)
	if selectedLabel != "" {
		if multiSelect || selectedCount > 1 {
			fmt.Fprintf(&b, "Selected options: %s\n", selectedLabel)
		} else {
			fmt.Fprintf(&b, "Selected option: %s\n", selectedLabel)
		}
	}
	if replyText != "" && replyText != selectedLabel {
		fmt.Fprintf(&b, "User reply: %s\n", replyText)
	}
	if attNames := normalizeWakeAttachmentNames(attachments); len(attNames) > 0 {
		writeWakeAttachmentsSection(&b, item.ID, attNames)
		b.WriteByte('\n')
	}
	if len(plainNotes) > 0 {
		fmt.Fprintf(&b, "Earlier user notes on this work item:\n- %s\n", strings.Join(plainNotes, "\n- "))
	}
	return strings.TrimRight(b.String(), "\n")
}

func parseRawJSONObject(raw string) json.RawMessage {
	trimmed := bytes.TrimSpace([]byte(raw))
	if len(trimmed) == 0 || trimmed[0] != '{' || !json.Valid(trimmed) {
		return json.RawMessage("{}")
	}
	return json.RawMessage(trimmed)
}

func isInboxRowExpired(row *model.InboxItem, now time.Time) bool {
	if row.ExpiresAt == nil || strings.TrimSpace(*row.ExpiresAt) == "" {
		return false
	}
	exp, err := dal.ParseISO(*row.ExpiresAt)
	if err != nil {
		return false
	}
	return !exp.After(now.UTC())
}
