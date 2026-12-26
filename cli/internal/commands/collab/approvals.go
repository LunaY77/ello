package collab

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/LunaY77/ello/cli/internal/api"
	"github.com/LunaY77/ello/cli/internal/clictx"
)

var (
	validApprovalKinds  = []string{"bot_offer", "choice_ask", "soul_edit", "tool_approval"}
	validApprovalStates = []string{"pending", "resolved", "approved", "rejected", "cancelled", "ignored", "superseded", "expired", "all"}
)

type approvalRecord struct {
	ID            string                              `json:"id"`
	Kind          string                              `json:"kind"`
	RawKind       string                              `json:"raw_kind,omitempty"`
	State         string                              `json:"state"`
	Outcome       string                              `json:"outcome,omitempty"`
	BotID         string                              `json:"bot_id,omitempty"`
	SessionID     string                              `json:"session_id,omitempty"`
	WorkItemID    string                              `json:"work_item_id,omitempty"`
	Title         string                              `json:"title,omitempty"`
	Summary       string                              `json:"summary,omitempty"`
	Question      string                              `json:"question,omitempty"`
	MultiSelect   bool                                `json:"multi_select,omitempty"`
	Options       []string                            `json:"options,omitempty"`
	OptionDetails []api.InternalWorkItemAskOptionView `json:"option_details,omitempty"`
	Choice        string                              `json:"choice,omitempty"`
	ReplyText     string                              `json:"reply_text,omitempty"`
	CreatedAt     string                              `json:"created_at,omitempty"`
	ResolvedAt    string                              `json:"resolved_at,omitempty"`
	Payload       map[string]any                      `json:"payload,omitempty"`
}

func newApprovalsCmd(rt *clictx.Runtime) *cobra.Command {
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

func newApprovalsListCmd(rt *clictx.Runtime) *cobra.Command {
	var (
		kind  string
		state string
		page  clictx.PaginationFlags
	)
	const hint = "ello approvals list [--kind bot_offer|choice_ask|soul_edit|tool_approval] [--state pending|resolved|approved|rejected|cancelled|ignored|superseded|expired|all] [--limit 50] [--cursor <c>] [--fields <cols>]"
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List approval cards (bot_offer, choice_ask, soul_edit, tool_approval)",
		Args:  cobra.NoArgs,
		RunE: rt.Run(hint, func(cmd *cobra.Command, _ []string) error {
			normKind := strings.ToLower(strings.TrimSpace(kind))
			normState := clictx.FirstNonEmpty(strings.ToLower(strings.TrimSpace(state)), "pending")
			rules := append(clictx.ValidatePagination(&page, 200),
				clictx.OneOf("--kind", normKind, validApprovalKinds),
				clictx.RequiredOneOf("--state", normState, validApprovalStates),
			)
			if err := clictx.Check(rules...); err != nil {
				return err
			}
			if rt.IsAgentRunEnv(cmd) {
				return listApprovalsViaAgentBridge(cmd, rt, normKind, normState, page, hint)
			}
			return listApprovalsViaPublicInbox(cmd, rt, normKind, normState, page, hint)
		}),
	}
	cmd.Flags().StringVar(&kind, "kind", "", "Filter by approval kind: bot_offer|choice_ask|soul_edit|tool_approval")
	cmd.Flags().StringVar(&state, "state", "pending", "Filter by state: pending|resolved|approved|rejected|cancelled|ignored|superseded|expired|all")
	clictx.BindPaginationFlags(cmd, &page, 50, "Maximum approvals to return (1-200)")
	return cmd
}

func listApprovalsViaPublicInbox(
	cmd *cobra.Command,
	rt *clictx.Runtime,
	normKind, normState string,
	page clictx.PaginationFlags,
	hint string,
) error {
	client, err := rt.RequireHostV1Client(cmd, "ello approvals list", hint)
	if err != nil {
		return err
	}
	req := &api.ListInboxItemsRequest{
		Cursor: strings.TrimSpace(page.Cursor),
		Limit:  api.PositiveInt32Ptr(page.Limit),
	}
	if normState != "" && normState != "all" {
		req.State = normState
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
		return err
	}
	items := make([]approvalRecord, 0, len(resp.Items))
	for _, it := range resp.Items {
		rec := normalizeInboxItem(it)
		if filterToolApproval && rec.Kind != "tool_approval" {
			continue
		}
		items = append(items, rec)
	}
	nextCur := api.DerefStr(resp.NextCursor)
	return rt.WriteResult(cmd, map[string]any{
		"ok":          true,
		"items":       items,
		"next_cursor": nextCur,
		"has_more":    resp.HasMore,
	}, clictx.NextPageOptions("ello approvals list --state "+normState, nextCur, page.Limit))
}

func listApprovalsViaAgentBridge(
	cmd *cobra.Command,
	rt *clictx.Runtime,
	normKind, normState string,
	page clictx.PaginationFlags,
	hint string,
) error {
	client, _, err := rt.BridgeClient(cmd, hint)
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
			Cursor: page.Cursor,
			Limit:  api.PositiveInt32Ptr(page.Limit),
		})
		if aErr != nil {
			return aErr
		}
		for _, it := range askResp.Items {
			items = append(items, normalizeInternalAsk(it))
		}
		if normKind == "choice_ask" {
			nextCursor = api.DerefStr(askResp.NextCursor)
			hasMore = askResp.HasMore
		}
	}

	if normKind == "" || normKind == "bot_offer" {
		offerResp, oErr := client.InternalListBotOffers(cmd.Context(), &api.InternalListBotOffersRequest{
			Status: normState,
			Limit:  api.PositiveInt32Ptr(page.Limit),
		})
		if oErr != nil {
			return oErr
		}
		for i := range offerResp.Items {
			items = append(items, normalizeBotOffer(&offerResp.Items[i]))
		}
	}

	opts := clictx.ResultOptions{NextCursor: nextCursor}
	if normKind == "soul_edit" || normKind == "tool_approval" {
		opts.Guidance = fmt.Sprintf(
			"Kind %q is only queryable in standalone host mode; inside an Agent Run, 'ello approvals list' only supports 'choice_ask' and 'bot_offer'.",
			normKind,
		)
	} else if len(items) > 0 && normState == "pending" {
		opts.Guidance = "Pending approval cards require human review. Present them clearly to the owner and end this turn to wait for wakeup."
	}
	return rt.WriteResult(cmd, map[string]any{
		"ok":          true,
		"items":       items,
		"next_cursor": nextCursor,
		"has_more":    hasMore,
	}, opts)
}

func newApprovalsShowCmd(rt *clictx.Runtime) *cobra.Command {
	const hint = "ello approvals show <approval_id> [--fields <cols>]"
	return &cobra.Command{
		Use:   "show <approval_id>",
		Short: "Inspect a single approval or decision card",
		Args:  cobra.ExactArgs(1),
		RunE: rt.Run(hint, func(cmd *cobra.Command, args []string) error {
			approvalID := strings.TrimSpace(args[0])
			if err := clictx.Check(clictx.ResourceID("approval_id", approvalID)); err != nil {
				return err
			}
			if rt.IsAgentRunEnv(cmd) {
				return showApprovalViaAgentBridge(cmd, rt, approvalID, hint)
			}
			client, err := rt.RequireHostV1Client(cmd, "ello approvals show", hint)
			if err != nil {
				return err
			}
			resp, err := client.GetInboxItem(cmd.Context(), &api.GetInboxItemRequest{ItemId: approvalID})
			if err != nil {
				return err
			}
			return rt.WriteResult(cmd, normalizeInboxItem(*resp))
		}),
	}
}

func showApprovalViaAgentBridge(cmd *cobra.Command, rt *clictx.Runtime, approvalID, hint string) error {
	client, _, err := rt.BridgeClient(cmd, hint)
	if err != nil {
		return err
	}
	if strings.HasPrefix(approvalID, "offer_") {
		resp, oErr := client.InternalGetBotOffer(cmd.Context(), &api.InternalGetBotOfferRequest{OfferId: approvalID})
		if oErr != nil {
			return oErr
		}
		return rt.WriteResult(cmd, normalizeBotOffer(resp))
	}
	asks, aErr := client.InternalListAsks(cmd.Context(), &api.InternalListAsksRequest{
		State: "all",
		Limit: api.Ptr(int32(200)),
	})
	if aErr != nil {
		return aErr
	}
	for _, it := range asks.Items {
		if it.InboxItemId == approvalID {
			return rt.WriteResult(cmd, normalizeInternalAsk(it))
		}
	}
	return clictx.NotFoundErr(
		"RESOURCE_NOT_FOUND",
		fmt.Sprintf("Approval %q was not found in the active Agent Run scope.", approvalID),
		hint,
		map[string]any{"approval_id": approvalID},
	)
}

func newApprovalsCancelCmd(rt *clictx.Runtime) *cobra.Command {
	var (
		reason    string
		sessionID string
	)
	const hint = "ello approvals cancel <approval_id> [--reason '...'] [--session <sid>] [--dry-run]"
	cmd := &cobra.Command{
		Use:   "cancel <approval_id>",
		Short: "Cancel a pending approval or decision card",
		Args:  cobra.ExactArgs(1),
		RunE: rt.Run(hint, func(cmd *cobra.Command, args []string) error {
			approvalID := strings.TrimSpace(args[0])
			if err := clictx.Check(
				clictx.ResourceID("approval_id", approvalID),
				clictx.TextInput("--reason", reason),
				clictx.OptionalResourceID("--session", sessionID),
			); err != nil {
				return err
			}
			cleanReason := strings.TrimSpace(reason)
			if rt.IsAgentRunEnv(cmd) {
				return cancelApprovalViaAgentBridge(cmd, rt, approvalID, cleanReason, hint)
			}
			if rt.IsHostRestricted(cmd) {
				return clictx.HostOnlyErr("ello approvals cancel")
			}
			return cancelApprovalViaPublicAPI(cmd, rt, approvalID, cleanReason, strings.TrimSpace(sessionID), hint)
		}),
	}
	cmd.Flags().StringVar(&reason, "reason", "", "Optional cancellation reason")
	cmd.Flags().StringVar(&sessionID, "session", "", "Session ID (used on host when cancelling a bot_offer card)")
	return cmd
}

func cancelApprovalViaAgentBridge(cmd *cobra.Command, rt *clictx.Runtime, approvalID, cleanReason, hint string) error {
	if strings.HasPrefix(approvalID, "offer_") {
		var dryBody any
		if cleanReason != "" {
			dryBody = map[string]string{"reason": cleanReason}
		}
		return rt.ExecSimpleMutation(cmd, hint, clictx.MutationSpec{
			Method: http.MethodPost,
			Path:   "/internal/v1/bots/offers/" + approvalID + "/cancel",
			Body:   dryBody,
			Bridge: true,
		}, func(client *api.Client, _ clictx.CallerContext) (any, error) {
			resp, err := client.InternalCancelBotOffer(cmd.Context(), &api.InternalCancelBotOfferRequest{
				OfferId: approvalID,
				Reason:  api.NonEmptyPtr(cleanReason),
			})
			if err != nil {
				return nil, err
			}
			return map[string]any{
				"ok":         true,
				"id":         resp.OfferId,
				"kind":       "bot_offer",
				"state":      "cancelled",
				"raw_state":  resp.Status,
				"cancelled":  true,
				"session_id": resp.SessionId,
			}, nil
		})
	}

	dryBody := map[string]any{}
	if cleanReason != "" {
		dryBody["reason"] = cleanReason
	}
	return rt.ExecSimpleMutation(cmd, hint, clictx.MutationSpec{
		Method: http.MethodPost,
		Path:   "/internal/v1/ask/" + approvalID + "/cancel",
		Body:   dryBody,
		Bridge: true,
	}, func(client *api.Client, _ clictx.CallerContext) (any, error) {
		resp, err := client.InternalCancelAsk(cmd.Context(), &api.InternalCancelAskRequest{
			InboxItemId: approvalID,
			Reason:      api.NonEmptyPtr(cleanReason),
		})
		if err != nil {
			// If the inbox item belongs to a soul_edit proposal rather than a
			// choice ask, route transparently to the SOUL proposal cancel endpoint.
			if strings.Contains(err.Error(), "not a choice ask") {
				soulResp, sErr := client.InternalCancelBotSoulEdit(cmd.Context(), &api.InternalCancelBotSoulEditRequest{
					InboxItemId: approvalID,
					Reason:      api.NonEmptyPtr(cleanReason),
				})
				if sErr != nil {
					return nil, sErr
				}
				return map[string]any{
					"ok":          true,
					"id":          soulResp.InboxItemId,
					"kind":        "soul_edit",
					"state":       "cancelled",
					"raw_state":   soulResp.State,
					"cancelled":   true,
					"bot_id":      soulResp.BotId,
					"reason":      soulResp.Reason,
					"resolved_at": soulResp.ResolvedAt,
				}, nil
			}
			return nil, err
		}
		return map[string]any{
			"ok":           true,
			"id":           resp.InboxItemId,
			"kind":         "choice_ask",
			"state":        "cancelled",
			"raw_state":    resp.State,
			"cancelled":    true,
			"work_item_id": resp.WorkItemId,
			"reason":       resp.Reason,
		}, nil
	})
}

func cancelApprovalViaPublicAPI(cmd *cobra.Command, rt *clictx.Runtime, approvalID, cleanReason, sessionID, hint string) error {
	if strings.HasPrefix(approvalID, "offer_") && sessionID != "" {
		req := &api.ResolveBotOfferRequest{
			Sid:     sessionID,
			OfferId: approvalID,
			Action:  api.Ptr("dismiss"),
		}
		return rt.ExecSimpleMutation(cmd, hint, clictx.MutationSpec{
			Method:      http.MethodPost,
			Path:        "/v1/sessions/" + sessionID + "/bot-offers/" + approvalID,
			Body:        map[string]any{"action": "dismiss"},
			HostOnlyCmd: "ello approvals cancel",
		}, func(client *api.Client, _ clictx.CallerContext) (any, error) {
			resp, err := client.ResolveBotOffer(cmd.Context(), req)
			if err != nil {
				return nil, err
			}
			return map[string]any{
				"ok":         true,
				"id":         approvalID,
				"kind":       "bot_offer",
				"state":      "cancelled",
				"cancelled":  true,
				"session_id": sessionID,
				"resolution": resp,
			}, nil
		})
	}

	dryBody := map[string]any{"decided_via": "cli"}
	if cleanReason != "" {
		dryBody["note"] = cleanReason
	}
	return rt.ExecSimpleMutation(cmd, hint, clictx.MutationSpec{
		Method:      http.MethodPost,
		Path:        "/v1/inbox/" + approvalID + "/resolve",
		Body:        dryBody,
		HostOnlyCmd: "ello approvals cancel",
	}, func(client *api.Client, _ clictx.CallerContext) (any, error) {
		item, err := client.GetInboxItem(cmd.Context(), &api.GetInboxItemRequest{ItemId: approvalID})
		if err != nil {
			return nil, err
		}
		req := buildCancelResolveRequest(approvalID, item, cleanReason)
		idemKey := fmt.Sprintf("cli-cancel-%s-%d", approvalID, time.Now().UnixNano())
		resp, err := client.WithIdempotencyKey(idemKey).ResolveInboxItem(cmd.Context(), req)
		if err != nil {
			return nil, err
		}
		return map[string]any{
			"ok":         true,
			"id":         approvalID,
			"kind":       mapInboxKindToCLI(item.Kind),
			"raw_kind":   item.Kind,
			"state":      "cancelled",
			"cancelled":  true,
			"resolution": resp,
		}, nil
	})
}

func buildCancelResolveRequest(approvalID string, item *api.InboxItemView, reason string) *api.ResolveInboxItemRequest {
	req := &api.ResolveInboxItemRequest{
		ItemId:     approvalID,
		Kind:       item.Kind,
		DecidedVia: api.Ptr("cli"),
		Note:       api.NonEmptyPtr(reason),
	}
	switch item.Kind {
	case "choice":
		req.Decision = api.Ptr("dismissed")
	case "soul_edit":
		req.Decision = api.Ptr("reject")
	case "bot_offer":
		req.Action = api.Ptr("dismiss")
	case "cmd", "browser_write", "computer_foreground":
		req.Decision = api.Ptr("deny")
		req.ExpectedArgsHash = api.NonEmptyPtr(api.DerefStr(item.ArgsHash))
	case "browser_handoff":
		req.Action = api.Ptr("cancel")
	case "fail":
		req.Action = api.Ptr("ignore")
	case "memory_candidate":
		req.Action = api.Ptr("reject")
	default:
		req.Decision = api.Ptr("deny")
	}
	return req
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
	var payloadMap map[string]any
	if len(it.Payload) > 0 {
		_ = json.Unmarshal(it.Payload, &payloadMap)
	}
	rec := approvalRecord{
		ID:         it.Id,
		Kind:       mapInboxKindToCLI(it.Kind),
		RawKind:    it.Kind,
		State:      it.State,
		Outcome:    api.DerefStr(it.Outcome),
		BotID:      it.BotId,
		SessionID:  api.DerefStr(it.SessionId),
		Title:      it.Title,
		Summary:    it.Summary,
		CreatedAt:  it.CreatedAt,
		ResolvedAt: api.DerefStr(it.ResolvedAt),
		Payload:    payloadMap,
	}
	if payloadMap != nil {
		if q := clictx.MapString(payloadMap, "question"); q != "" {
			rec.Question = q
		}
		if wi := clictx.FirstNonEmpty(clictx.MapString(payloadMap, "work_item_id"), clictx.MapString(payloadMap, "item_id")); wi != "" {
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
		ID:            it.InboxItemId,
		Kind:          "choice_ask",
		RawKind:       "choice",
		State:         it.State,
		WorkItemID:    it.WorkItemId,
		Question:      it.Question,
		MultiSelect:   it.MultiSelect,
		Options:       opts,
		OptionDetails: it.OptionDetails,
		Choice:        api.DerefStr(it.Choice),
		ReplyText:     api.DerefStr(it.ReplyText),
		CreatedAt:     it.CreatedAt,
		ResolvedAt:    api.DerefStr(it.ResolvedAt),
	}
}

func normalizeBotOffer(it *api.InternalBotOfferStatusResponse) approvalRecord {
	title := ""
	payload := map[string]any{"offer_id": it.OfferId}
	if inboxID := strings.TrimSpace(api.DerefStr(it.InboxItemId)); inboxID != "" {
		payload["inbox_item_id"] = inboxID
	}
	if it.Proposal != nil {
		if strings.TrimSpace(it.Proposal.Name) != "" {
			title = it.Proposal.Name
		}
		payload["proposal"] = it.Proposal
	}
	if createdID := strings.TrimSpace(api.DerefStr(it.CreatedBotId)); createdID != "" {
		payload["created_bot_id"] = createdID
		payload["accepted"] = true
	}
	if createdName := strings.TrimSpace(api.DerefStr(it.CreatedBotName)); createdName != "" {
		payload["created_bot_name"] = createdName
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
		ResolvedAt: api.DerefStr(it.ResolvedAt),
		Payload:    payload,
	}
}
