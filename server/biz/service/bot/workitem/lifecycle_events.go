package workitem

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"gorm.io/gorm"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/dal/query"
	"github.com/LunaY77/ello/server/pkg/constants"
)

// AppendSystemEventInTx inserts a single system timeline comment
// (author_kind="system", kind="status_change", attachments_json="[]") inside an
// active SQLite write transaction without mutating the parent work_items row or
// emitting an Outbox event. Callers using this helper must update work_items
// timestamps/revision and emit a work_item Outbox event in the same transaction.
func AppendSystemEventInTx(
	ctx context.Context,
	tx *query.Query,
	itemID, body, now string,
) error {
	_, err := appendSystemEventWithIDInTx(ctx, tx, itemID, body, now)
	return err
}

func appendSystemEventWithIDInTx(
	ctx context.Context,
	tx *query.Query,
	itemID, body, now string,
) (string, error) {
	cleanItemID := strings.TrimSpace(itemID)
	cleanBody := strings.TrimSpace(body)
	if cleanItemID == "" || cleanBody == "" {
		return "", nil
	}
	cid, err := constants.NewPrefixedID(constants.PrefixWorkItemComment)
	if err != nil {
		return "", err
	}
	row := &model.WorkItemComment{
		ID:              cid,
		ItemID:          cleanItemID,
		AuthorKind:      string(CommentAuthorSystem),
		Kind:            string(CommentKindStatusChange),
		Body:            cleanBody,
		AttachmentsJSON: "[]",
		CreatedAt:       now,
	}
	if err := tx.WorkItemComment.WithContext(ctx).Create(row); err != nil {
		return "", err
	}
	return cid, nil
}

// RecordSystemEventInTx appends a system status_change comment to itemID inside
// an open SQLite write transaction, bumps work_items.revision and updated_at,
// and returns the work_item Outbox event so SSE subscribers refresh immediately.
// If itemID does not exist (for example, deleted before an async callback), it
// returns (nil, nil) rather than aborting the caller's transaction.
func RecordSystemEventInTx(
	ctx context.Context,
	tx *query.Query,
	itemID, body, now string,
) ([]dal.OutboxEvent, error) {
	cleanItemID := strings.TrimSpace(itemID)
	cleanBody := strings.TrimSpace(body)
	if cleanItemID == "" || cleanBody == "" {
		return nil, nil
	}
	item, err := tx.WorkItem.WithContext(ctx).
		Where(tx.WorkItem.ID.Eq(cleanItemID)).
		First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, err
	}
	if err := AppendSystemEventInTx(ctx, tx, item.ID, cleanBody, now); err != nil {
		return nil, err
	}
	return touchWorkItemInTx(ctx, tx, item, now)
}

// RecordSystemEventWithDB opens a SQLite IMMEDIATE write transaction on db and
// records a single system timeline comment on itemID with Outbox broadcast.
func RecordSystemEventWithDB(ctx context.Context, db *dal.DBPair, itemID, body string) error {
	cleanItemID := strings.TrimSpace(itemID)
	cleanBody := strings.TrimSpace(body)
	if db == nil || cleanItemID == "" || cleanBody == "" {
		return nil
	}
	now := db.NowISO()
	return db.WriteTx(ctx, func(tx *query.Query) ([]dal.OutboxEvent, error) {
		return RecordSystemEventInTx(ctx, tx, cleanItemID, cleanBody, now)
	})
}

// RecordSystemEvent appends an automatic system lifecycle entry to itemID's
// timeline and broadcasts a work_item change event through the Outbox.
func (s *Service) RecordSystemEvent(ctx context.Context, itemID, body string) error {
	if s == nil {
		return nil
	}
	return RecordSystemEventWithDB(ctx, s.db, itemID, body)
}

// LookupPureBotNameInTx resolves botID's persisted display name inside tx with
// any leading "@" stripped, falling back to the cleaned botID when unavailable.
func LookupPureBotNameInTx(ctx context.Context, tx *query.Query, botID string) string {
	cleanID := cleanPureBotDisplayName(botID)
	if tx == nil || cleanID == "" {
		return cleanID
	}
	row, err := tx.Bot.WithContext(ctx).
		Select(tx.Bot.ID, tx.Bot.Name).
		Where(tx.Bot.ID.Eq(strings.TrimSpace(botID))).
		First()
	if err == nil && row != nil {
		if name := cleanPureBotDisplayName(row.Name); name != "" {
			return name
		}
	}
	return cleanID
}

func cleanPureBotDisplayName(raw string) string {
	return strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(raw), "@"))
}

// StatusLabelZH returns the natural Chinese display label for a WorkItem status.
func StatusLabelZH(status Status) string {
	switch status {
	case StatusPlanned:
		return "已规划"
	case StatusInProgress:
		return "进行中"
	case StatusWaiting:
		return "等待中"
	case StatusNeedsYou:
		return "待你处理"
	case StatusDone:
		return "已完成"
	case StatusCancelled:
		return "已取消"
	default:
		return string(status)
	}
}

// FormatStatusTransitionEvent builds the single canonical Chinese system
// timeline description for a real status change (prev != next).
func FormatStatusTransitionEvent(
	prev, next Status,
	waitingNote, cancelReason, forceReason *string,
	force bool,
) string {
	if isTerminalStatus(prev) && next == StatusInProgress {
		return "已重新开启为进行中"
	}
	switch next {
	case StatusWaiting:
		if note := trimmedOptionalStr(waitingNote); note != "" {
			return "状态变更为 等待中：" + note
		}
		return "状态变更为 等待中"
	case StatusDone:
		reason := trimmedOptionalStr(forceReason)
		if force && reason != "" {
			return "状态变更为 已完成（强制覆盖门禁）：" + reason
		}
		if reason != "" {
			return "状态变更为 已完成：" + reason
		}
		return "状态变更为 已完成"
	case StatusCancelled:
		reason := trimmedOptionalStr(cancelReason)
		if reason == "" {
			reason = trimmedOptionalStr(forceReason)
		}
		if reason != "" {
			return "状态变更为 已取消：" + reason
		}
		return "状态变更为 已取消"
	default:
		return fmt.Sprintf("状态由 %s 变更为 %s", StatusLabelZH(prev), StatusLabelZH(next))
	}
}

// FormatWaitingNoteUpdatedEvent formats a waiting-reason change while the work
// item remains in the waiting status.
func FormatWaitingNoteUpdatedEvent(waitingNote string) string {
	note := strings.TrimSpace(waitingNote)
	if note == "" {
		return ""
	}
	return "状态变更为 等待中：" + note
}

// FormatOwnerChangedEvent formats an owner reassignment event using pure Bot
// names without any "@" prefix.
func FormatOwnerChangedEvent(prevBotName, newBotName string) string {
	prevClean := cleanPureBotDisplayName(prevBotName)
	newClean := cleanPureBotDisplayName(newBotName)
	if prevClean == "" || newClean == "" || prevClean == newClean {
		return ""
	}
	return fmt.Sprintf("负责人由 %s 变更为 %s", prevClean, newClean)
}

// FormatShareAddedEvent formats a collaborator share grant or access-level change.
func FormatShareAddedEvent(targetBotName string, access ShareAccessLevel) string {
	name := cleanPureBotDisplayName(targetBotName)
	if name == "" {
		return ""
	}
	levelLabel := "只读"
	if access == ShareAccessWrite {
		levelLabel = "可写"
	}
	return fmt.Sprintf("已共享给 %s（%s）", name, levelLabel)
}

// FormatShareRemovedEvent formats a collaborator share revocation event.
func FormatShareRemovedEvent(targetBotName string) string {
	name := cleanPureBotDisplayName(targetBotName)
	if name == "" {
		return ""
	}
	return fmt.Sprintf("已取消对 %s 的共享", name)
}

// FormatLinkAddedEvent formats an external link attachment event (excluding
// internal inbox_item links managed by the ask lifecycle).
func FormatLinkAddedEvent(kind LinkKind, label, targetRef string) string {
	if kind == LinkKindInboxItem {
		return ""
	}
	display := resolveLinkDisplayText(kind, label, targetRef)
	if display == "" {
		return ""
	}
	return fmt.Sprintf("已关联 %s：%s", linkKindLabelZH(kind), display)
}

// FormatLinkRemovedEvent formats an external link removal event.
func FormatLinkRemovedEvent(kind LinkKind, label, targetRef string) string {
	if kind == LinkKindInboxItem {
		return ""
	}
	display := resolveLinkDisplayText(kind, label, targetRef)
	if display == "" {
		return ""
	}
	return "已移除关联：" + display
}

// FormatSwarmTaskSpawnedEvent formats a Swarm child-task dispatch event on the
// linked work item timeline.
func FormatSwarmTaskSpawnedEvent(targetBotName, title string) string {
	name := cleanPureBotDisplayName(targetBotName)
	cleanTitle := strings.TrimSpace(title)
	if name == "" || cleanTitle == "" {
		return ""
	}
	return fmt.Sprintf("已派发子任务给 %s：%s", name, cleanTitle)
}

// FormatSwarmTaskSettledEvent formats a Swarm child-task terminal outcome
// (completed, failed, or cancelled) on the linked work item timeline.
func FormatSwarmTaskSettledEvent(status, targetBotName, title string) string {
	name := cleanPureBotDisplayName(targetBotName)
	cleanTitle := strings.TrimSpace(title)
	if name == "" || cleanTitle == "" {
		return ""
	}
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "completed":
		return fmt.Sprintf("子任务已完成（%s）：%s", name, cleanTitle)
	case "failed":
		return fmt.Sprintf("子任务失败（%s）：%s", name, cleanTitle)
	case "cancelled":
		return fmt.Sprintf("子任务已取消（%s）：%s", name, cleanTitle)
	default:
		return ""
	}
}

// FormatWatchPRStartedEvent formats a GitHub watch-pr registration event.
func FormatWatchPRStartedEvent(prSubject string) string {
	subj := strings.TrimSpace(prSubject)
	if subj == "" {
		return ""
	}
	return "开始监听 PR " + subj
}

// FormatWatchPRCancelledEvent formats a GitHub watch-pr cancellation event.
func FormatWatchPRCancelledEvent(prSubject string) string {
	subj := strings.TrimSpace(prSubject)
	if subj == "" {
		return ""
	}
	return "已取消监听 PR " + subj
}

// FormatWatchPRTriggeredEvent formats a GitHub watch-pr event wake-up or
// deadline-expiration timeline record.
func FormatWatchPRTriggeredEvent(prSubject, triggerSummary string) string {
	summary := strings.TrimSpace(triggerSummary)
	if summary == "" {
		summary = "监听事件已触发"
	}
	subj := strings.TrimSpace(prSubject)
	if subj == "" {
		return "监听触发：" + summary
	}
	return fmt.Sprintf("PR 监听触发（%s）：%s", subj, summary)
}

// FormatAskCancelledEvent formats a cancelled Needs you question status entry.
func FormatAskCancelledEvent(reason string) string {
	clean := strings.TrimSpace(reason)
	if clean == "" || clean == "cancelled_by_bot" {
		return "提问已取消"
	}
	return "提问已取消：" + clean
}

// FormatAskClosedStatusEvent formats the timeline entry emitted when answering
// or dismissing a Needs you question resumes the work item to in_progress.
func FormatAskClosedStatusEvent(isDismissed bool) string {
	if isDismissed {
		return "已忽略提问，恢复为进行中"
	}
	return "已回答提问，恢复为进行中"
}

func linkKindLabelZH(kind LinkKind) string {
	switch kind {
	case LinkKindGitHubPR:
		return "PR"
	case LinkKindGitHubIssue:
		return "Issue"
	case LinkKindSession:
		return "会话"
	case LinkKindSwarmTask:
		return "子任务"
	case LinkKindSwarmDispatch:
		return "子任务派发"
	case LinkKindBrowserTab:
		return "浏览器标签"
	case LinkKindURL:
		return "链接"
	default:
		return "资源"
	}
}

func resolveLinkDisplayText(kind LinkKind, label, targetRef string) string {
	cleanLabel := strings.TrimSpace(label)
	cleanTarget := strings.TrimSpace(targetRef)
	if (kind == LinkKindGitHubPR || kind == LinkKindGitHubIssue) &&
		isShortGitHubSubject(cleanTarget) &&
		(cleanLabel == "" || isGenericGitHubLinkLabel(cleanLabel)) {
		return cleanTarget
	}
	if cleanLabel != "" {
		return cleanLabel
	}
	return cleanTarget
}

func isShortGitHubSubject(ref string) bool {
	if ref == "" || strings.Contains(ref, "://") {
		return false
	}
	slashIdx := strings.IndexByte(ref, '/')
	hashIdx := strings.LastIndexByte(ref, '#')
	return slashIdx > 0 && hashIdx > slashIdx+1 && hashIdx < len(ref)-1
}

func isGenericGitHubLinkLabel(label string) bool {
	lower := strings.ToLower(strings.TrimSpace(label))
	return strings.HasPrefix(lower, "pr #") || strings.HasPrefix(lower, "issue #") || strings.HasPrefix(lower, "#")
}

func trimmedOptionalStr(p *string) string {
	if p == nil {
		return ""
	}
	return strings.TrimSpace(*p)
}
