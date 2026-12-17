package bot

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/service/bot/inbox"
	"github.com/LunaY77/ello/server/biz/service/bot/memory"
	"github.com/LunaY77/ello/server/biz/service/bot/workitem"
)

// ---- Transitional Re-Exports from bot/inbox ----

type (
	// InboxService aliases inbox.Service.
	InboxService = inbox.Service
	// InboxKind aliases inbox.Kind.
	InboxKind = inbox.Kind
	// InboxState aliases inbox.State.
	InboxState = inbox.State
	// InboxResolutionOutcome aliases inbox.ResolutionOutcome.
	InboxResolutionOutcome = inbox.ResolutionOutcome
	// ChoiceOption aliases inbox.ChoiceOption.
	ChoiceOption = inbox.ChoiceOption
	// CreateInboxItemInput aliases inbox.CreateItemInput.
	CreateInboxItemInput = inbox.CreateItemInput
	// ChoiceInboxInput aliases inbox.ChoiceInboxInput.
	ChoiceInboxInput = inbox.ChoiceInboxInput
	// ListInboxOptions aliases inbox.ListOptions.
	ListInboxOptions = inbox.ListOptions
	// ResolveInboxInput aliases inbox.ResolveInput.
	ResolveInboxInput = inbox.ResolveInput
	// InboxItemView aliases inbox.ItemView.
	InboxItemView = inbox.ItemView
	// InboxPage aliases inbox.Page.
	InboxPage = inbox.Page
	// InboxResolutionResult aliases inbox.ResolutionResult.
	InboxResolutionResult = inbox.ResolutionResult
	// InboxResolveView aliases inbox.ResolveView.
	InboxResolveView = inbox.ResolveView
	// AskUserResult aliases inbox.AskUserResult.
	AskUserResult = inbox.AskUserResult
	// AskWaiterRegistry aliases inbox.AskWaiterRegistry.
	AskWaiterRegistry = inbox.AskWaiterRegistry
	// CmdResolutionDecision aliases inbox.CmdResolutionDecision.
	CmdResolutionDecision = inbox.CmdResolutionDecision
	// ChoiceResolutionDecision aliases inbox.ChoiceResolutionDecision.
	ChoiceResolutionDecision = inbox.ChoiceResolutionDecision
	// FailResolutionDecision aliases inbox.FailResolutionDecision.
	FailResolutionDecision = inbox.FailResolutionDecision
	// MemoryCandidateResolutionDecision aliases inbox.MemoryCandidateResolutionDecision.
	MemoryCandidateResolutionDecision = inbox.MemoryCandidateResolutionDecision
	// BrowserHandoffResolutionDecision aliases inbox.BrowserHandoffResolutionDecision.
	BrowserHandoffResolutionDecision = inbox.BrowserHandoffResolutionDecision
	// AllowDenyResolutionDecision aliases inbox.AllowDenyResolutionDecision.
	AllowDenyResolutionDecision = inbox.AllowDenyResolutionDecision
)

// Canonical Inbox constants re-exported from bot/inbox.
const (
	InboxKindCmd                = inbox.KindCmd
	InboxKindChoice             = inbox.KindChoice
	InboxKindFail               = inbox.KindFail
	InboxKindMemoryCandidate    = inbox.KindMemoryCandidate
	InboxKindBrowserHandoff     = inbox.KindBrowserHandoff
	InboxKindBrowserWrite       = inbox.KindBrowserWrite
	InboxKindComputerForeground = inbox.KindComputerForeground

	InboxStatePending  = inbox.StatePending
	InboxStateResolved = inbox.StateResolved
	InboxStateRejected = inbox.StateRejected
	InboxStateIgnored  = inbox.StateIgnored
	InboxStateExpired  = inbox.StateExpired

	InboxOutcomeApproved  = inbox.OutcomeApproved
	InboxOutcomeDenied    = inbox.OutcomeDenied
	InboxOutcomeSelected  = inbox.OutcomeSelected
	InboxOutcomeDismissed = inbox.OutcomeDismissed
)

// NewInboxService forwards to inbox.NewService.
func NewInboxService(db *dal.DBPair, logger *slog.Logger) (*InboxService, error) {
	return inbox.NewService(db, logger)
}

// NewAskWaiterRegistry forwards to inbox.NewAskWaiterRegistry.
func NewAskWaiterRegistry() *AskWaiterRegistry {
	return inbox.NewAskWaiterRegistry()
}

// IsHighRiskInboxKind forwards to inbox.IsHighRiskKind.
func IsHighRiskInboxKind(kind InboxKind) bool {
	return inbox.IsHighRiskKind(kind)
}

// ComputeArgsHash forwards to inbox.ComputeArgsHash.
func ComputeArgsHash(kind InboxKind, payload json.RawMessage) (string, error) {
	return inbox.ComputeArgsHash(kind, payload)
}

// VerifyArgsHash forwards to inbox.VerifyArgsHash.
func VerifyArgsHash(expected, actual string) bool {
	return inbox.VerifyArgsHash(expected, actual)
}

// ValidateInboxPayload forwards to inbox.ValidatePayload.
func ValidateInboxPayload(kind InboxKind, raw json.RawMessage) (json.RawMessage, error) {
	return inbox.ValidatePayload(kind, raw)
}

// ValidateAndNormalizeResolution forwards to inbox.ValidateAndNormalizeResolution.
func ValidateAndNormalizeResolution(kind InboxKind, storedPayload json.RawMessage, decision any, note *string) (InboxState, InboxResolutionOutcome, json.RawMessage, error) {
	return inbox.ValidateAndNormalizeResolution(kind, storedPayload, decision, note)
}

// ExtractChoiceOutcome forwards to inbox.ExtractChoiceOutcome.
func ExtractChoiceOutcome(res *InboxResolutionResult) (approved bool, choice, note string) {
	return inbox.ExtractChoiceOutcome(res)
}

// EncodeCursor forwards to inbox.EncodeCursor.
func EncodeCursor(parts ...string) string {
	return inbox.EncodeCursor(parts...)
}

// DecodeCursor forwards to inbox.DecodeCursor.
func DecodeCursor(cursor string, expectedParts int) ([]string, error) {
	return inbox.DecodeCursor(cursor, expectedParts)
}

// DecodePairCursor forwards to inbox.DecodePairCursor.
func DecodePairCursor(cursor string) (first, second string, present bool, err error) {
	return inbox.DecodePairCursor(cursor)
}

// ---- Transitional Re-Exports from bot/memory ----

type (
	// MemoryService aliases memory.Service.
	MemoryService = memory.Service
	// MemoryType aliases memory.Type.
	MemoryType = memory.Type
	// MemoryMaintenance aliases memory.Maintenance.
	MemoryMaintenance = memory.Maintenance
	// UndoScope aliases memory.UndoScope.
	UndoScope = memory.UndoScope
	// MemoryTidyStatus aliases memory.TidyStatus.
	MemoryTidyStatus = memory.TidyStatus
	// SoulDocument aliases memory.SoulDocument.
	SoulDocument = memory.SoulDocument
	// MemoryTopicItem aliases memory.TopicItem.
	MemoryTopicItem = memory.TopicItem
	// MemoryTopicDetail aliases memory.TopicDetail.
	MemoryTopicDetail = memory.TopicDetail
	// MemoryProblemItem aliases memory.ProblemItem.
	MemoryProblemItem = memory.ProblemItem
	// MemoryStats aliases memory.Stats.
	MemoryStats = memory.Stats
	// MemoryListView aliases memory.ListView.
	MemoryListView = memory.ListView
	// ProjectMemoryListView aliases memory.ProjectListView.
	ProjectMemoryListView = memory.ProjectListView
	// PutTopicInput aliases memory.PutTopicInput.
	PutTopicInput = memory.PutTopicInput
	// TopicDraft aliases memory.TopicDraft.
	TopicDraft = memory.TopicDraft
	// InferredMemoryCandidate aliases memory.InferredCandidate.
	InferredMemoryCandidate = memory.InferredCandidate
	// TidyPlan aliases memory.TidyPlan.
	TidyPlan = memory.TidyPlan
	// TidyUpdateEntry aliases memory.TidyUpdateEntry.
	TidyUpdateEntry = memory.TidyUpdateEntry
	// TidySkippedEntry aliases memory.TidySkippedEntry.
	TidySkippedEntry = memory.TidySkippedEntry
	// TidyDiffSummary aliases memory.TidyDiffSummary.
	TidyDiffSummary = memory.TidyDiffSummary
	// MemoryTidyRunView aliases memory.TidyRunView.
	MemoryTidyRunView = memory.TidyRunView
	// MemoryTidyRunPage aliases memory.TidyRunPage.
	MemoryTidyRunPage = memory.TidyRunPage
	// MemoryTidyTriggerView aliases memory.TidyTriggerView.
	MemoryTidyTriggerView = memory.TidyTriggerView
	// SkippedModifiedTopic aliases memory.SkippedModifiedTopic.
	SkippedModifiedTopic = memory.SkippedModifiedTopic
	// UndoTidyResult aliases memory.UndoTidyResult.
	UndoTidyResult = memory.UndoTidyResult
	// InternalMemorySearchItem aliases memory.InternalSearchItem.
	InternalMemorySearchItem = memory.InternalSearchItem
	// InternalMemorySearchResult aliases memory.InternalSearchResult.
	InternalMemorySearchResult = memory.InternalSearchResult
	// InternalMemoryReadData aliases memory.InternalReadData.
	InternalMemoryReadData = memory.InternalReadData
	// InternalMemoryReadResult aliases memory.InternalReadResult.
	InternalMemoryReadResult = memory.InternalReadResult
	// InternalMemoryWriteData aliases memory.InternalWriteData.
	InternalMemoryWriteData = memory.InternalWriteData
	// InternalMemoryWriteResult aliases memory.InternalWriteResult.
	InternalMemoryWriteResult = memory.InternalWriteResult
)

// Canonical Memory constants re-exported from bot/memory.
const (
	SoulFilename              = memory.SoulFilename
	MemoryIndexFilename       = memory.MemoryIndexFilename
	DefaultMemoryIndexContent = memory.DefaultMemoryIndexContent
	DefaultMaxTidySnapshots   = memory.DefaultMaxTidySnapshots

	MemoryTypeUser      = memory.TypeUser
	MemoryTypeFeedback  = memory.TypeFeedback
	MemoryTypeProject   = memory.TypeProject
	MemoryTypeReference = memory.TypeReference

	MemoryMaintenanceAuto   = memory.MaintenanceAuto
	MemoryMaintenanceManual = memory.MaintenanceManual

	UndoScopeIndexOnly = memory.UndoScopeIndexOnly
	UndoScopeFull      = memory.UndoScopeFull

	TidyStatusRunning   = memory.TidyStatusRunning
	TidyStatusCompleted = memory.TidyStatusCompleted
	TidyStatusFailed    = memory.TidyStatusFailed
	TidyStatusUndone    = memory.TidyStatusUndone
)

// inboxCandidatePublisher bridges memory.CandidatePublisher to inbox.Service
// without introducing a direct package dependency from bot/memory to bot/inbox.
type inboxCandidatePublisher struct {
	inbox *inbox.Service
}

// PublishMemoryCandidate implements memory.CandidatePublisher by creating a
// pending memory_candidate Inbox approval card.
func (p *inboxCandidatePublisher) PublishMemoryCandidate(
	ctx context.Context,
	botID string,
	sessionID *string,
	c memory.InferredCandidate,
) error {
	sessID := c.SourceSessionID
	if sessID == nil {
		sessID = sessionID
	}
	conf := c.Confidence
	payloadBytes, err := inbox.MarshalCanonicalJSON(struct {
		BotID           string   `json:"bot_id"`
		TopicName       string   `json:"topic_name"`
		ProposedDiff    string   `json:"proposed_diff"`
		SourceSessionID *string  `json:"source_session_id,omitempty"`
		Confidence      *float64 `json:"confidence"`
	}{
		BotID:           botID,
		TopicName:       c.TopicName,
		ProposedDiff:    c.Body,
		SourceSessionID: sessID,
		Confidence:      &conf,
	})
	if err != nil {
		return err
	}
	_, err = p.inbox.CreateItem(ctx, inbox.CreateItemInput{
		Kind:      inbox.KindMemoryCandidate,
		BotID:     botID,
		SessionID: sessID,
		Title:     fmt.Sprintf("Review inferred memory: %s", c.TopicName),
		Summary:   c.Description,
		Payload:   json.RawMessage(payloadBytes),
	})
	return err
}

// NewMemoryService constructs a memory.Service wired with an Inbox candidate publisher.
func NewMemoryService(db *dal.DBPair, homeDir string, logger *slog.Logger) (*MemoryService, error) {
	inboxSvc, err := inbox.NewService(db, logger)
	if err != nil {
		return nil, err
	}
	return memory.NewService(db, homeDir, logger,
		memory.WithCandidatePublisher(&inboxCandidatePublisher{inbox: inboxSvc}),
	)
}

// ValidateSafeSegment forwards to memory.ValidateSafeSegment.
func ValidateSafeSegment(value, label string) (string, error) {
	return memory.ValidateSafeSegment(value, label)
}

// ValidateTopicName forwards to memory.ValidateTopicName.
func ValidateTopicName(topic string) error {
	return memory.ValidateTopicName(topic)
}

// MemoryURI forwards to memory.BotURI.
func MemoryURI(botID, topic string) string {
	return memory.BotURI(botID, topic)
}

// ProjectMemoryURI forwards to memory.ProjectURI.
func ProjectMemoryURI(projectID, topic string) string {
	return memory.ProjectURI(projectID, topic)
}

// ComputeETag forwards to memory.ComputeETag.
func ComputeETag(data []byte) string {
	return memory.ComputeETag(data)
}

// ComputeTopicRevision forwards to memory.ComputeTopicRevision.
func ComputeTopicRevision(data []byte) string {
	return memory.ComputeTopicRevision(data)
}

// DefaultSoulContent forwards to memory.DefaultSoulContent.
func DefaultSoulContent(name, role string) string {
	return memory.DefaultSoulContent(name, role)
}

// ResolveInternalMemoryScope forwards to memory.ResolveInternalScope.
func ResolveInternalMemoryScope(rawScope string, projectID *string) (scope, resolvedProjectID string, err error) {
	return memory.ResolveInternalScope(rawScope, projectID)
}

// ---- Transitional Re-Exports from bot/workitem ----

type (
	// WorkItemService aliases workitem.Service.
	WorkItemService = workitem.Service
	// WorkItemStatus aliases workitem.Status.
	WorkItemStatus = workitem.Status
	// WorkItemPriority aliases workitem.Priority.
	WorkItemPriority = workitem.Priority
	// WorkItemCommentAuthorKind aliases workitem.CommentAuthorKind.
	WorkItemCommentAuthorKind = workitem.CommentAuthorKind
	// WorkItemLinkKind aliases workitem.LinkKind.
	WorkItemLinkKind = workitem.LinkKind
	// WorkItemProgressSummary aliases workitem.ProgressSummary.
	WorkItemProgressSummary = workitem.ProgressSummary
	// WorkItemView aliases workitem.View.
	WorkItemView = workitem.View
	// WorkItemCommentView aliases workitem.CommentView.
	WorkItemCommentView = workitem.CommentView
	// WorkItemLinkView aliases workitem.LinkView.
	WorkItemLinkView = workitem.LinkView
	// WorkItemDependencyView aliases workitem.DependencyView.
	WorkItemDependencyView = workitem.DependencyView
	// WorkItemDetailView aliases workitem.DetailView.
	WorkItemDetailView = workitem.DetailView
	// WorkItemListResponse aliases workitem.ListResponse.
	WorkItemListResponse = workitem.ListResponse
	// WorkItemCommentListResponse aliases workitem.CommentListResponse.
	WorkItemCommentListResponse = workitem.CommentListResponse
	// CreateWorkItemInput aliases workitem.CreateInput.
	CreateWorkItemInput = workitem.CreateInput
	// UpdateWorkItemInput aliases workitem.UpdateInput.
	UpdateWorkItemInput = workitem.UpdateInput
	// ListWorkItemsOptions aliases workitem.ListOptions.
	ListWorkItemsOptions = workitem.ListOptions
	// CreateWorkItemCommentInput aliases workitem.CreateCommentInput.
	CreateWorkItemCommentInput = workitem.CreateCommentInput
	// CreateWorkItemLinkInput aliases workitem.CreateLinkInput.
	CreateWorkItemLinkInput = workitem.CreateLinkInput
	// AskNeedsYouInput aliases workitem.AskNeedsYouInput.
	AskNeedsYouInput = workitem.AskNeedsYouInput
	// AskNeedsYouResult aliases workitem.AskNeedsYouResult.
	AskNeedsYouResult = workitem.AskNeedsYouResult
	// InternalCallerScope aliases workitem.InternalCallerScope.
	InternalCallerScope = workitem.InternalCallerScope
	// AttachmentStore aliases workitem.AttachmentStore.
	AttachmentStore = workitem.AttachmentStore
	// AttachmentRangeResult aliases workitem.AttachmentRangeResult.
	AttachmentRangeResult = workitem.AttachmentRangeResult
)

// Canonical WorkItem constants re-exported from bot/workitem.
const (
	MaxItemTreeDepth           = workitem.MaxItemTreeDepth
	MaxItemDependenciesPerNode = workitem.MaxItemDependenciesPerNode
	MaxDAGTraversalNodes       = workitem.MaxDAGTraversalNodes
	DefaultItemsPageLimit      = workitem.DefaultItemsPageLimit
	MaxItemsPageLimit          = workitem.MaxItemsPageLimit

	WorkItemStatusPlanned    = workitem.StatusPlanned
	WorkItemStatusInProgress = workitem.StatusInProgress
	WorkItemStatusNeedsYou   = workitem.StatusNeedsYou
	WorkItemStatusWaiting    = workitem.StatusWaiting
	WorkItemStatusDone       = workitem.StatusDone
	WorkItemStatusCancelled  = workitem.StatusCancelled

	WorkItemPriorityP0 = workitem.PriorityP0
	WorkItemPriorityP1 = workitem.PriorityP1
	WorkItemPriorityP2 = workitem.PriorityP2
	WorkItemPriorityP3 = workitem.PriorityP3

	CommentAuthorUser   = workitem.CommentAuthorUser
	CommentAuthorBot    = workitem.CommentAuthorBot
	CommentAuthorSystem = workitem.CommentAuthorSystem

	LinkKindSession       = workitem.LinkKindSession
	LinkKindInboxItem     = workitem.LinkKindInboxItem
	LinkKindSwarmTask     = workitem.LinkKindSwarmTask
	LinkKindSwarmDispatch = workitem.LinkKindSwarmDispatch
	LinkKindGitHubPR      = workitem.LinkKindGitHubPR
	LinkKindGitHubIssue   = workitem.LinkKindGitHubIssue
	LinkKindBrowserTab    = workitem.LinkKindBrowserTab
	LinkKindURL           = workitem.LinkKindURL
)

// NewWorkItemService constructs a workitem.Service wired with NormalizeBotNameKey.
func NewWorkItemService(db *dal.DBPair, attachmentsDir string, logger *slog.Logger) (*WorkItemService, error) {
	return workitem.NewService(db, attachmentsDir, logger,
		workitem.WithBotNameNormalizer(NormalizeBotNameKey),
	)
}

// NewAttachmentStore forwards to workitem.NewAttachmentStore.
func NewAttachmentStore(baseDir string) (*AttachmentStore, error) {
	return workitem.NewAttachmentStore(baseDir)
}
