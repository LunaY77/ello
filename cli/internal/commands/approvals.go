package commands

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/LunaY77/ello/cli/internal/api"
)

var (
	validApprovalKinds  = []string{"bot_offer", "choice_ask", "soul_edit", "tool_approval"}
	validApprovalStates = []string{"pending", "all"}
)

type approvalRecord struct {
	ID         string         `json:"id"`
	Kind       string         `json:"kind"`
	RawKind    string         `json:"raw_kind,omitempty"`
	State      string         `json:"state"`
	Outcome    string         `json:"outcome,omitempty"`
	BotID      string         `json:"bot_id,omitempty"`
	SessionID  string         `json:"session_id,omitempty"`
	WorkItemID string         `json:"work_item_id,omitempty"`
	Title      string         `json:"title,omitempty"`
	Summary    string         `json:"summary,omitempty"`
	Question   string         `json:"question,omitempty"`
	Options    []string       `json:"options,omitempty"`
	Choice     string         `json:"choice,omitempty"`
	ReplyText  string         `json:"reply_text,omitempty"`
	CreatedAt  string         `json:"created_at,omitempty"`
	ResolvedAt string         `json:"resolved_at,omitempty"`
	Payload    map[string]any `json:"payload,omitempty"`
}

func newApprovalsCmd(rt *cliRuntime) *cobra.Command {
	approvalsCmd := &cobra.Command{
		Use:   "approvals",
		Short: "List, inspect, and cancel approval and decision cards",
	}
	approvalsCmd.AddCommand(
		newApprovalsListCmd(rt),
		newApprovalsShowCmd(rt),
		newApprovalsCancelCmd(rt),
	)
	return approvalsCmd
}

func newApprovalsListCmd(rt *cliRuntime) *cobra.Command {
	var (
		kind   string
		state  string
		cursor string
		limit  int32
	)
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List approval cards (bot_offer, choice_ask, soul_edit, tool_approval)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			const hint = "ello approvals list [--kind bot_offer|choice_ask|soul_edit|tool_approval] [--state pending|all] [--limit 50] [--cursor <c>] [--fields <cols>]"
			normKind := strings.ToLower(strings.TrimSpace(kind))
			if normKind != "" && !slices.Contains(validApprovalKinds, normKind) {
				return rt.failValidation(fmt.Sprintf("Invalid --kind %q (allowed: bot_offer, choice_ask, soul_edit, tool_approval).", kind), hint)
			}
			normState := strings.ToLower(strings.TrimSpace(state))
			if normState == "" {
				normState = "pending"
			}
			if !slices.Contains(validApprovalStates, normState) {
				return rt.failValidation(fmt.Sprintf("Invalid --state %q (allowed: pending, all).", state), hint)
			}
			if limit < 1 || limit > 200 {
				return rt.failValidation("--limit must be between 1 and 200.", hint)
			}
			if err := validateNoControlChars(cursor, "--cursor"); err != nil {
				return rt.failValidation(err.Error(), hint)
			}

			if rt.isAgentRunEnv(cmd) {
				return listApprovalsViaAgentBridge(cmd, rt, normKind, normState, cursor, limit, hint)
			}
			return listApprovalsViaPublicInbox(cmd, rt, normKind, normState, cursor, limit, hint)
		},
	}
	cmd.Flags().StringVar(&kind, "kind", "", "Filter by approval kind: bot_offer|choice_ask|soul_edit|tool_approval")
	cmd.Flags().StringVar(&state, "state", "pending", "Filter by state: pending|all")
	cmd.Flags().StringVar(&cursor, "cursor", "", "Pagination cursor")
	cmd.Flags().Int32Var(&limit, "limit", 50, "Maximum approvals to return (1-200)")
	return cmd
}

func listApprovalsViaPublicInbox(
	cmd *cobra.Command,
	rt *cliRuntime,
	normKind, normState, cursor string,
	limit int32,
	hint string,
) error {
	client, err := rt.requireHostV1Client(cmd, "ello approvals list", hint)
	if err != nil {
		return err
	}
	req := &api.ListInboxItemsRequest{
		Cursor: strings.TrimSpace(cursor),
		Limit:  limit,
	}
	if normState == "pending" {
		req.State = "pending"
	}
	filterToolApproval := false
	switch normKind {
	case "choice_ask":
		req.Kind = "choice"
	case "soul_edit":
		req.Kind = "soul_edit"
	case "bot_offer":
		req.Kind = "bot_offer"
	case "tool_approval":
		// Tool approvals cover cmd, browser_write, and computer_foreground;
		// fetch unfiltered and filter locally so none are dropped.
		filterToolApproval = true
	}
	resp, err := client.ListInboxItems(cmd.Context(), req)
	if err != nil {
		return rt.failAPI(err, hint)
	}
	items := make([]approvalRecord, 0, len(resp.Items))
	for _, it := range resp.Items {
		rec := normalizeInboxItem(it)
		if filterToolApproval && rec.Kind != "tool_approval" {
			continue
		}
		items = append(items, rec)
	}
	nextCmd := ""
	if resp.NextCursor != "" {
		nextCmd = fmt.Sprintf("ello approvals list --state %s --limit %d --cursor %s", normState, limit, resp.NextCursor)
	}
	return rt.writeResult(cmd, map[string]any{
		"ok":          true,
		"items":       items,
		"next_cursor": resp.NextCursor,
		"has_more":    resp.HasMore,
	}, resultOptions{
		NextCursor:  resp.NextCursor,
		NextCommand: nextCmd,
	})
}

func listApprovalsViaAgentBridge(
	cmd *cobra.Command,
	rt *cliRuntime,
	normKind, normState, cursor string,
	limit int32,
	hint string,
) error {
	client, _, err := rt.bridgeClient(cmd, hint)
	if err != nil {
		return err
	}
	items := make([]approvalRecord, 0)
	var (
		nextCursor string
		hasMore    bool
	)

	if normKind == "" || normKind == "choice_ask" {
		askResp, aErr := client.InternalListAsks(cmd.Context(), &api.InternalListAsksRequest{
			State:  normState,
			Cursor: cursor,
			Limit:  limit,
		})
		if aErr != nil {
			return rt.failAPI(aErr, hint)
		}
		for _, it := range askResp.Items {
			items = append(items, normalizeInternalAsk(it))
		}
		if normKind == "choice_ask" {
			nextCursor = askResp.NextCursor
			hasMore = askResp.HasMore
		}
	}

	if normKind == "" || normKind == "bot_offer" {
		offerResp, oErr := client.ListBotOffersExact(cmd.Context(), normState, limit)
		if oErr != nil {
			return rt.failAPI(oErr, hint)
		}
		for _, it := range offerResp.Items {
			if it != nil {
				items = append(items, normalizeBotOffer(it))
			}
		}
	}

	opts := resultOptions{NextCursor: nextCursor}
	if normKind == "soul_edit" || normKind == "tool_approval" {
		opts.Guidance = fmt.Sprintf(
			"Kind %q is only queryable in standalone host mode; inside an Agent Run, 'ello approvals list' only supports 'choice_ask' and 'bot_offer'.",
			normKind,
		)
	} else if len(items) > 0 && normState == "pending" {
		opts.Guidance = "Pending approval cards require human review. Present them clearly to the owner and end this turn to wait for wakeup."
	}
	return rt.writeResult(cmd, map[string]any{
		"ok":          true,
		"items":       items,
		"next_cursor": nextCursor,
		"has_more":    hasMore,
	}, opts)
}

func newApprovalsShowCmd(rt *cliRuntime) *cobra.Command {
	return &cobra.Command{
		Use:   "show <approval_id>",
		Short: "Inspect a single approval or decision card",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			const hint = "ello approvals show <approval_id> [--fields <cols>]"
			approvalID := strings.TrimSpace(args[0])
			if err := validateResourceID(approvalID, "approval_id"); err != nil {
				return rt.failValidation(err.Error(), hint)
			}

			if rt.isAgentRunEnv(cmd) {
				return showApprovalViaAgentBridge(cmd, rt, approvalID, hint)
			}
			client, err := rt.requireHostV1Client(cmd, "ello approvals show", hint)
			if err != nil {
				return err
			}
			resp, err := client.GetInboxItem(cmd.Context(), &api.GetInboxItemRequest{ItemId: approvalID})
			if err != nil {
				return rt.failAPI(err, hint)
			}
			return rt.writeResult(cmd, normalizeInboxItem(*resp))
		},
	}
}

func showApprovalViaAgentBridge(cmd *cobra.Command, rt *cliRuntime, approvalID, hint string) error {
	client, _, err := rt.bridgeClient(cmd, hint)
	if err != nil {
		return err
	}
	if strings.HasPrefix(approvalID, "offer_") {
		resp, oErr := client.GetBotOfferExact(cmd.Context(), approvalID)
		if oErr != nil {
			return rt.failAPI(oErr, hint)
		}
		return rt.writeResult(cmd, normalizeBotOffer(resp))
	}
	asks, aErr := client.InternalListAsks(cmd.Context(), &api.InternalListAsksRequest{
		State: "all",
		Limit: 200,
	})
	if aErr != nil {
		return rt.failAPI(aErr, hint)
	}
	for _, it := range asks.Items {
		if it.InboxItemId == approvalID {
			return rt.writeResult(cmd, normalizeInternalAsk(it))
		}
	}
	return rt.failNotFound(
		"RESOURCE_NOT_FOUND",
		fmt.Sprintf("Approval %q was not found in the active Agent Run scope.", approvalID),
		hint,
		map[string]any{"approval_id": approvalID},
	)
}

func newApprovalsCancelCmd(rt *cliRuntime) *cobra.Command {
	var (
		reason    string
		sessionID string
	)
	cmd := &cobra.Command{
		Use:   "cancel <approval_id>",
		Short: "Cancel a pending approval or decision card",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			const hint = "ello approvals cancel <approval_id> [--reason '...'] [--session <sid>] [--dry-run]"
			approvalID := strings.TrimSpace(args[0])
			if err := validateResourceID(approvalID, "approval_id"); err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			if err := validateTextInput(reason, "--reason"); err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			if err := validateOptionalResourceID(sessionID, "--session"); err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			cleanReason := strings.TrimSpace(reason)

			if rt.isAgentRunEnv(cmd) {
				return cancelApprovalViaAgentBridge(cmd, rt, approvalID, cleanReason, hint)
			}
			if rt.isHostRestricted(cmd) {
				return rt.failHostOnly("ello approvals cancel", hint)
			}
			return cancelApprovalViaPublicAPI(cmd, rt, approvalID, cleanReason, strings.TrimSpace(sessionID), hint)
		},
	}
	cmd.Flags().StringVar(&reason, "reason", "", "Optional cancellation reason")
	cmd.Flags().StringVar(&sessionID, "session", "", "Session ID (used on host when cancelling a bot_offer card)")
	return cmd
}

func cancelApprovalViaAgentBridge(cmd *cobra.Command, rt *cliRuntime, approvalID, cleanReason, hint string) error {
	if strings.HasPrefix(approvalID, "offer_") {
		if rt.isDryRun() {
			var body any
			if cleanReason != "" {
				body = map[string]string{"reason": cleanReason}
			}
			return rt.emitDryRun(cmd, "POST", "/internal/v1/bots/offers/"+approvalID+"/cancel", nil, nil, body)
		}
		client, _, err := rt.bridgeClient(cmd, hint)
		if err != nil {
			return err
		}
		resp, err := client.CancelBotOfferExact(cmd.Context(), approvalID, cleanReason)
		if err != nil {
			return rt.failAPI(err, hint)
		}
		return rt.writeResult(cmd, map[string]any{
			"ok":         true,
			"id":         resp.OfferId,
			"kind":       "bot_offer",
			"state":      "cancelled",
			"raw_state":  resp.Status,
			"cancelled":  true,
			"session_id": resp.SessionId,
		})
	}

	if rt.isDryRun() {
		body := map[string]any{}
		if cleanReason != "" {
			body["reason"] = cleanReason
		}
		return rt.emitDryRun(cmd, "POST", "/internal/v1/ask/"+approvalID+"/cancel", nil, nil, body)
	}
	client, _, err := rt.bridgeClient(cmd, hint)
	if err != nil {
		return err
	}
	resp, err := client.InternalCancelAsk(cmd.Context(), &api.InternalCancelAskRequest{
		InboxItemId: approvalID,
		Reason:      cleanReason,
	})
	if err != nil {
		return rt.failAPI(err, hint)
	}
	return rt.writeResult(cmd, map[string]any{
		"ok":           true,
		"id":           resp.InboxItemId,
		"kind":         "choice_ask",
		"state":        "cancelled",
		"raw_state":    resp.State,
		"cancelled":    true,
		"work_item_id": resp.WorkItemId,
		"reason":       resp.Reason,
	})
}

func cancelApprovalViaPublicAPI(cmd *cobra.Command, rt *cliRuntime, approvalID, cleanReason, sessionID, hint string) error {
	if strings.HasPrefix(approvalID, "offer_") {
		if sessionID == "" {
			return rt.failValidation("--session <sid> is required on host when cancelling a bot_offer card.", hint)
		}
		body := map[string]any{"action": "dismiss"}
		if rt.isDryRun() {
			return rt.emitDryRun(cmd, "POST", "/v1/sessions/"+sessionID+"/bot-offers/"+approvalID, nil, nil, body)
		}
		client, err := rt.requireHostV1Client(cmd, "ello approvals cancel", hint)
		if err != nil {
			return err
		}
		resp, err := client.ResolveBotOfferRaw(cmd.Context(), sessionID, approvalID, body)
		if err != nil {
			return rt.failAPI(err, hint)
		}
		return rt.writeResult(cmd, map[string]any{
			"ok":         true,
			"id":         approvalID,
			"kind":       "bot_offer",
			"state":      "cancelled",
			"cancelled":  true,
			"session_id": sessionID,
			"resolution": resp,
		})
	}

	if rt.isDryRun() {
		body := map[string]any{
			"decided_via": "cli",
		}
		if cleanReason != "" {
			body["note"] = cleanReason
		}
		return rt.emitDryRun(cmd, "POST", "/v1/inbox/"+approvalID+"/resolve", nil, nil, body)
	}

	client, err := rt.requireHostV1Client(cmd, "ello approvals cancel", hint)
	if err != nil {
		return err
	}
	item, err := client.GetInboxItem(cmd.Context(), &api.GetInboxItemRequest{ItemId: approvalID})
	if err != nil {
		return rt.failAPI(err, hint)
	}
	resolveBody := buildCancelResolveBody(item, cleanReason)
	idemKey := fmt.Sprintf("cli-cancel-%s-%d", approvalID, time.Now().UnixNano())
	resp, err := client.WithIdempotencyKey(idemKey).ResolveInboxItemRaw(cmd.Context(), approvalID, resolveBody)
	if err != nil {
		return rt.failAPI(err, hint)
	}
	return rt.writeResult(cmd, map[string]any{
		"ok":         true,
		"id":         approvalID,
		"kind":       mapInboxKindToCLI(item.Kind),
		"raw_kind":   item.Kind,
		"state":      "cancelled",
		"cancelled":  true,
		"resolution": resp,
	})
}

func buildCancelResolveBody(item *api.InboxItemView, reason string) map[string]any {
	body := map[string]any{
		"kind":        item.Kind,
		"decided_via": "cli",
	}
	if reason != "" {
		body["note"] = reason
	}
	switch item.Kind {
	case "choice":
		body["decision"] = "dismissed"
		body["selected_option_ids"] = []string{}
	case "soul_edit":
		body["decision"] = "reject"
	case "cmd", "browser_write", "computer_foreground":
		body["decision"] = "deny"
		if strings.TrimSpace(item.ArgsHash) != "" {
			body["expected_args_hash"] = strings.TrimSpace(item.ArgsHash)
		}
	case "browser_handoff":
		body["action"] = "cancel"
	case "fail":
		body["action"] = "ignore"
	case "memory_candidate":
		body["action"] = "reject"
	default:
		body["decision"] = "deny"
	}
	return body
}

func mapInboxKindToCLI(rawKind string) string {
	switch strings.ToLower(strings.TrimSpace(rawKind)) {
	case "choice":
		return "choice_ask"
	case "soul_edit":
		return "soul_edit"
	case "bot_offer":
		return "bot_offer"
	case "cmd", "browser_write", "computer_foreground":
		return "tool_approval"
	default:
		return rawKind
	}
}

func normalizeInboxItem(it api.InboxItemView) approvalRecord {
	rec := approvalRecord{
		ID:         it.Id,
		Kind:       mapInboxKindToCLI(it.Kind),
		RawKind:    it.Kind,
		State:      it.State,
		Outcome:    it.Outcome,
		BotID:      it.BotId,
		SessionID:  it.SessionId,
		Title:      it.Title,
		Summary:    it.Summary,
		CreatedAt:  it.CreatedAt,
		ResolvedAt: it.ResolvedAt,
		Payload:    it.Payload,
	}
	if it.Payload != nil {
		if q := mapString(it.Payload, "question"); q != "" {
			rec.Question = q
		}
		if wi := firstNonEmpty(mapString(it.Payload, "work_item_id"), mapString(it.Payload, "item_id")); wi != "" {
			rec.WorkItemID = wi
		}
	}
	return rec
}

func normalizeInternalAsk(it api.InternalAskItemView) approvalRecord {
	opts := it.Options
	if opts == nil {
		opts = []string{}
	}
	return approvalRecord{
		ID:         it.InboxItemId,
		Kind:       "choice_ask",
		RawKind:    "choice",
		State:      it.State,
		WorkItemID: it.WorkItemId,
		Question:   it.Question,
		Options:    opts,
		Choice:     it.Choice,
		ReplyText:  it.ReplyText,
		CreatedAt:  it.CreatedAt,
		ResolvedAt: it.ResolvedAt,
	}
}

func normalizeBotOffer(it *api.BotOfferStatusExactResponse) approvalRecord {
	title := ""
	payload := map[string]any{
		"offer_id": it.OfferId,
	}
	if it.Proposal != nil {
		if strings.TrimSpace(it.Proposal.Name) != "" {
			title = it.Proposal.Name
		}
		payload["proposal"] = it.Proposal
	}
	if strings.TrimSpace(it.CreatedBotId) != "" {
		payload["created_bot_id"] = it.CreatedBotId
		payload["accepted"] = true
	}
	if strings.TrimSpace(it.CreatedBotName) != "" {
		payload["created_bot_name"] = it.CreatedBotName
	}
	return approvalRecord{
		ID:         it.OfferId,
		Kind:       "bot_offer",
		RawKind:    "bot_offer",
		State:      it.Status,
		BotID:      it.ProposerBotId,
		SessionID:  it.SessionId,
		Title:      title,
		CreatedAt:  it.OfferedAt,
		ResolvedAt: it.ResolvedAt,
		Payload:    payload,
	}
}
