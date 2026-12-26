package commands

import (
	"context"
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/LunaY77/ello/cli/internal/api"
)

var validSessionSendBehaviors = []string{"auto", "steer", "queue", "interrupt"}

func newWhoAmICmd(rt *cliRuntime) *cobra.Command {
	return &cobra.Command{
		Use:   "whoami",
		Short: "Inspect caller identity, scopes, and active session",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			const hint = "ello whoami [--fields <cols>]"
			client, _, err := rt.v1Client(cmd, hint)
			if err != nil {
				return err
			}
			resp, err := client.GetWhoAmIAlias(cmd.Context(), &api.GetWhoAmIRequest{})
			if err != nil {
				return rt.failAPI(err, hint)
			}
			if resp.Scopes == nil {
				resp.Scopes = []string{}
			}
			return rt.writeResult(cmd, resp)
		},
	}
}

func newSessionCmd(rt *cliRuntime) *cobra.Command {
	sessCmd := &cobra.Command{
		Use:     "session",
		Aliases: []string{"sessions"},
		Short:   "Create, inspect, message, stop, and list sessions",
	}
	sessCmd.AddCommand(
		newSessionShowCmd(rt),
		newSessionListCmd(rt),
		newSessionNewCmd(rt),
		newSessionSendCmd(rt),
		newSessionStreamCmd(rt),
		newSessionStopCmd(rt),
		newSessionDelegationsCmd(rt),
	)
	return sessCmd
}

func newSessionShowCmd(rt *cliRuntime) *cobra.Command {
	return &cobra.Command{
		Use:   "show [session_id]",
		Short: "Show session workspace, run state, pending approvals, and item counts",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			const hint = "ello session show [session_id] [--fields <cols>]"
			var sessionID string
			if len(args) == 1 {
				sessionID = strings.TrimSpace(args[0])
				if err := validateResourceID(sessionID, "session_id"); err != nil {
					return rt.failValidation(err.Error(), hint)
				}
			}
			client, caller, err := rt.v1Client(cmd, hint)
			if err != nil {
				return err
			}
			if sessionID == "" {
				if caller.IsAgentRun {
					if err := rt.resolveCallerIdentity(cmd.Context(), client, &caller); err != nil {
						return rt.failAPI(err, hint)
					}
					sessionID = caller.SessionID
				}
				if sessionID == "" {
					sessionID = strings.TrimSpace(os.Getenv("ELLO_SESSION_ID"))
					if sessionID != "" {
						if err := validateResourceID(sessionID, "ELLO_SESSION_ID"); err != nil {
							return rt.failValidation(err.Error(), hint)
						}
					}
				}
			}
			if sessionID == "" {
				return rt.failValidation("session_id is required outside an active Agent Run session.", hint)
			}
			resp, err := client.GetSession(cmd.Context(), &api.GetSessionRequest{Sid: sessionID})
			if err != nil {
				return rt.failAPI(err, hint)
			}
			return rt.writeResult(cmd, resp)
		},
	}
}

func newSessionNewCmd(rt *cliRuntime) *cobra.Command {
	var (
		botRef         string
		title          string
		worktreeID     string
		projectID      string
		harnessID      string
		model          string
		idempotencyKey string
	)
	cmd := &cobra.Command{
		Use:   "new",
		Short: "Open a new session for a Bot (host-only)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			const hint = "ello session new --bot <name|id> [--title '...'] [--worktree <wid>] [--project <pid>] [--idempotency-key <k>] [--dry-run]"
			if rt.isHostRestricted(cmd) {
				return rt.failHostOnly("ello session new", hint)
			}
			cleanBot := strings.TrimSpace(botRef)
			if cleanBot == "" {
				return rt.failValidation("--bot is required.", hint)
			}
			if err := validateResourceID(cleanBot, "--bot"); err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			if err := validateNoControlChars(title, "--title"); err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			if err := validateOptionalResourceID(worktreeID, "--worktree"); err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			if err := validateOptionalResourceID(projectID, "--project"); err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			if err := validateIdempotencyKey(idempotencyKey); err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			cleanHarness := strings.TrimSpace(harnessID)
			if cleanHarness != "" && !slices.Contains(validBotEngines, cleanHarness) {
				return rt.failValidation(fmt.Sprintf("Invalid --harness %q (allowed: native, claude, codex, agy).", harnessID), hint)
			}
			if rt.isDryRun() {
				body := map[string]any{"bot_id": cleanBot}
				if strings.TrimSpace(title) != "" {
					body["title"] = strings.TrimSpace(title)
				}
				if strings.TrimSpace(worktreeID) != "" {
					body["worktree_id"] = strings.TrimSpace(worktreeID)
				}
				if strings.TrimSpace(projectID) != "" {
					body["project_id"] = strings.TrimSpace(projectID)
				}
				if cleanHarness != "" {
					body["harness_id"] = cleanHarness
				}
				if strings.TrimSpace(model) != "" {
					body["model_override"] = strings.TrimSpace(model)
				}
				var hdrs map[string]string
				if strings.TrimSpace(idempotencyKey) != "" {
					hdrs = map[string]string{"Idempotency-Key": strings.TrimSpace(idempotencyKey)}
				}
				return rt.emitDryRun(cmd, "POST", "/v1/sessions", nil, hdrs, body)
			}

			client, err := rt.requireHostV1Client(cmd, "ello session new", hint)
			if err != nil {
				return err
			}
			botID, err := resolveSessionFilterBotID(cmd.Context(), client, rt, cleanBot, "--bot", hint)
			if err != nil {
				return err
			}
			resolvedProjectID := strings.TrimSpace(projectID)
			cleanWT := strings.TrimSpace(worktreeID)
			if cleanWT != "" && resolvedProjectID == "" {
				if wt, gErr := client.GetWorktree(cmd.Context(), &api.GetWorktreeRequest{Wid: cleanWT}); gErr == nil && wt != nil {
					resolvedProjectID = wt.ProjectId
				}
			}
			sessKind := "project"
			if resolvedProjectID == "" && cleanWT == "" {
				sessKind = ""
			}
			resp, err := client.WithIdempotencyKey(idempotencyKey).CreateSession(cmd.Context(), &api.CreateSessionRequest{
				BotId:         botID,
				SessionKind:   sessKind,
				ProjectId:     resolvedProjectID,
				WorktreeId:    cleanWT,
				HarnessId:     cleanHarness,
				Title:         strings.TrimSpace(title),
				ModelOverride: strings.TrimSpace(model),
			})
			if err != nil {
				return rt.failAPI(err, hint)
			}
			return rt.writeResult(cmd, resp)
		},
	}
	cmd.Flags().StringVar(&botRef, "bot", "", "Target Bot name or ID (required)")
	cmd.Flags().StringVar(&title, "title", "", "Optional session title")
	cmd.Flags().StringVar(&worktreeID, "worktree", "", "Optional worktree ID to bind")
	cmd.Flags().StringVar(&projectID, "project", "", "Optional project ID to bind")
	cmd.Flags().StringVar(&harnessID, "harness", "", "Optional execution harness: native|claude|codex|agy")
	cmd.Flags().StringVar(&model, "model", "", "Optional model override")
	cmd.Flags().StringVar(&idempotencyKey, "idempotency-key", "", "Idempotency-Key header for safe retries")
	return cmd
}

func newSessionSendCmd(rt *cliRuntime) *cobra.Command {
	var (
		body           string
		bodyFile       string
		behavior       string
		idempotencyKey string
		stream         bool
		timeoutSecs    float64
	)
	cmd := &cobra.Command{
		Use:   "send <session_id>",
		Short: "Send a message to a session (host-only)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			const hint = "ello session send <session_id> (--body '...' | --body-file <path>) [--behavior steer|queue|interrupt] [--stream] [--timeout <s>] [--idempotency-key <k>] [--dry-run]"
			if rt.isHostRestricted(cmd) {
				return rt.failHostOnly("ello session send", hint)
			}
			sid := strings.TrimSpace(args[0])
			if err := validateResourceID(sid, "session_id"); err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			hasBody := cmd.Flags().Changed("body")
			hasFile := strings.TrimSpace(bodyFile) != ""
			if hasBody && hasFile {
				return rt.failValidation("Provide either --body or --body-file, not both.", hint)
			}
			resolvedBody := body
			if hasFile {
				raw, err := readSafeRegularFile(bodyFile, maxLocalFileBytes)
				if err != nil {
					return rt.failValidation(fmt.Sprintf("Failed to read --body-file: %v", err), hint)
				}
				resolvedBody = string(raw)
			}
			if strings.TrimSpace(resolvedBody) == "" {
				return rt.failValidation("Either --body or --body-file is required and must not be empty.", hint)
			}
			if err := validateTextInput(resolvedBody, "--body"); err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			cleanBehavior := strings.ToLower(strings.TrimSpace(behavior))
			if cleanBehavior != "" && !slices.Contains(validSessionSendBehaviors, cleanBehavior) {
				return rt.failValidation(fmt.Sprintf("Invalid --behavior %q (allowed: steer, queue, interrupt).", behavior), hint)
			}
			if err := validateIdempotencyKey(idempotencyKey); err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			if timeoutSecs < 0 {
				return rt.failValidation("--timeout must be >= 0 seconds.", hint)
			}

			parts := []map[string]any{{"type": "text", "text": resolvedBody}}
			if rt.isDryRun() {
				reqBody := map[string]any{"parts": parts}
				if cleanBehavior != "" {
					reqBody["delivery_mode"] = cleanBehavior
				}
				var hdrs map[string]string
				if strings.TrimSpace(idempotencyKey) != "" {
					hdrs = map[string]string{"Idempotency-Key": strings.TrimSpace(idempotencyKey)}
				}
				return rt.emitDryRun(cmd, "POST", "/v1/sessions/"+sid+"/messages", nil, hdrs, reqBody)
			}

			client, err := rt.requireHostV1Client(cmd, "ello session send", hint)
			if err != nil {
				return err
			}
			if stream {
				return runSessionSendStream(cmd, rt, client, sid, parts, cleanBehavior, idempotencyKey, timeoutSecs, hint)
			}
			resp, err := client.WithIdempotencyKey(idempotencyKey).SendSessionMessage(cmd.Context(), &api.SendSessionMessageRequest{
				Sid:          sid,
				Parts:        parts,
				DeliveryMode: cleanBehavior,
			})
			if err != nil {
				return rt.failAPI(err, hint)
			}
			return rt.writeResult(cmd, resp)
		},
	}
	cmd.Flags().StringVar(&body, "body", "", "Message text body")
	cmd.Flags().StringVar(&bodyFile, "body-file", "", "Path to a local file containing the message text")
	cmd.Flags().StringVar(&behavior, "behavior", "", "Delivery behavior when session is busy: steer|queue|interrupt")
	cmd.Flags().StringVar(&idempotencyKey, "idempotency-key", "", "Idempotency-Key header for safe retries")
	cmd.Flags().BoolVar(&stream, "stream", false, "Connect session SSE first and stream events until run completion")
	cmd.Flags().Float64Var(&timeoutSecs, "timeout", 0, "Optional stream timeout in seconds when --stream is enabled (0 = unlimited)")
	return cmd
}

func newSessionStopCmd(rt *cliRuntime) *cobra.Command {
	return &cobra.Command{
		Use:   "stop <session_id>",
		Short: "Stop the active run on a session (host-only)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			const hint = "ello session stop <session_id> [--dry-run]"
			if rt.isHostRestricted(cmd) {
				return rt.failHostOnly("ello session stop", hint)
			}
			sid := strings.TrimSpace(args[0])
			if err := validateResourceID(sid, "session_id"); err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			if rt.isDryRun() {
				return rt.emitDryRun(cmd, "POST", "/v1/sessions/"+sid+"/stop", nil, nil, nil)
			}
			client, err := rt.requireHostV1Client(cmd, "ello session stop", hint)
			if err != nil {
				return err
			}
			resp, err := client.StopSession(cmd.Context(), &api.StopSessionRequest{Sid: sid})
			if err != nil {
				return rt.failAPI(err, hint)
			}
			return rt.writeResult(cmd, resp)
		},
	}
}

func newSessionDelegationsCmd(rt *cliRuntime) *cobra.Command {
	return &cobra.Command{
		Use:   "delegations [session_id]",
		Short: "List live and recent delegated worker sessions for a session",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			const hint = "ello session delegations [session_id] [--fields <cols>]"
			var sessionID string
			if len(args) == 1 {
				sessionID = strings.TrimSpace(args[0])
				if err := validateResourceID(sessionID, "session_id"); err != nil {
					return rt.failValidation(err.Error(), hint)
				}
			}
			client, caller, err := rt.v1Client(cmd, hint)
			if err != nil {
				return err
			}
			if sessionID == "" {
				if caller.IsAgentRun {
					if err := rt.resolveCallerIdentity(cmd.Context(), client, &caller); err != nil {
						return rt.failAPI(err, hint)
					}
					sessionID = caller.SessionID
				}
				if sessionID == "" {
					sessionID = strings.TrimSpace(os.Getenv("ELLO_SESSION_ID"))
					if sessionID != "" {
						if err := validateResourceID(sessionID, "ELLO_SESSION_ID"); err != nil {
							return rt.failValidation(err.Error(), hint)
						}
					}
				}
			}
			if sessionID == "" {
				return rt.failValidation("session_id is required outside an active Agent Run session.", hint)
			}
			resp, err := client.ListSessionDelegations(cmd.Context(), &api.ListSessionDelegationsRequest{
				Sid: sessionID,
			})
			if err != nil {
				return rt.failAPI(err, hint)
			}
			if resp.Items == nil {
				resp.Items = []api.SessionDelegationView{}
			}
			return rt.writeResult(cmd, resp)
		},
	}
}

func newSessionListCmd(rt *cliRuntime) *cobra.Command {
	var (
		botRef           string
		fromRef          string
		parentSessionID  string
		originWorkflowID string
		live             bool
		q                string
		includeArchived  bool
		limit            int32
		cursor           string
	)
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List control-plane sessions with filters (host-only)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			const hint = "ello session list [--bot <id|name>] [--from <bot>] [--parent-session <sid>] [--workflow <wf_id>] [--live] [--q <query>] [--limit 50] [--cursor <c>] [--fields <cols>]"
			if rt.isHostRestricted(cmd) {
				return rt.failHostOnly("ello session list", hint)
			}
			if limit < 1 || limit > 200 {
				return rt.failValidation("--limit must be between 1 and 200.", hint)
			}
			if err := validateNoControlChars(botRef, "--bot"); err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			if err := validateNoControlChars(fromRef, "--from"); err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			if err := validateOptionalResourceID(parentSessionID, "--parent-session"); err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			if err := validateOptionalResourceID(originWorkflowID, "--workflow"); err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			if err := validateNoControlChars(q, "--q"); err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			if err := validateNoControlChars(cursor, "--cursor"); err != nil {
				return rt.failValidation(err.Error(), hint)
			}
			client, err := rt.requireHostV1Client(cmd, "ello session list", hint)
			if err != nil {
				return err
			}
			resolvedBotID, err := resolveSessionFilterBotID(cmd.Context(), client, rt, botRef, "--bot", hint)
			if err != nil {
				return err
			}
			resolvedOriginBotID, err := resolveSessionFilterBotID(cmd.Context(), client, rt, fromRef, "--from", hint)
			if err != nil {
				return err
			}
			var livePtr *bool
			if cmd.Flags().Changed("live") {
				v := live
				livePtr = &v
			}
			resp, err := client.ListSessions(cmd.Context(), &api.ListSessionsRequest{
				BotId:            resolvedBotID,
				OriginBotId:      resolvedOriginBotID,
				ParentSessionId:  strings.TrimSpace(parentSessionID),
				OriginWorkflowId: strings.TrimSpace(originWorkflowID),
				Live:             livePtr,
				Q:                strings.TrimSpace(q),
				IncludeArchived:  includeArchived,
				Limit:            limit,
				Cursor:           strings.TrimSpace(cursor),
			})
			if err != nil {
				return rt.failAPI(err, hint)
			}
			if resp.Items == nil {
				resp.Items = []api.SessionView{}
			}
			nextCmd := ""
			if resp.NextCursor != "" {
				nextCmd = fmt.Sprintf("ello session list --limit %d --cursor %s", limit, resp.NextCursor)
			}
			return rt.writeResult(cmd, resp, resultOptions{
				NextCursor:  resp.NextCursor,
				NextCommand: nextCmd,
			})
		},
	}
	cmd.Flags().StringVar(&botRef, "bot", "", "Filter by owner Bot ID or name")
	cmd.Flags().StringVar(&fromRef, "from", "", "Filter by originating Bot ID or name")
	cmd.Flags().StringVar(&parentSessionID, "parent-session", "", "Filter by parent session ID")
	cmd.Flags().StringVar(&originWorkflowID, "workflow", "", "Filter by originating workflow ID")
	cmd.Flags().BoolVar(&live, "live", false, "Filter live sessions")
	cmd.Flags().StringVar(&q, "q", "", "Filter sessions by title substring")
	cmd.Flags().BoolVar(&includeArchived, "include-archived", false, "Include archived sessions")
	cmd.Flags().Int32Var(&limit, "limit", 50, "Maximum sessions to return (1-200)")
	cmd.Flags().StringVar(&cursor, "cursor", "", "Pagination cursor")
	return cmd
}

func resolveSessionFilterBotID(
	ctx context.Context,
	client *api.Client,
	rt *cliRuntime,
	rawRef, flagName, hint string,
) (string, error) {
	cleaned := strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(rawRef), "@"))
	if cleaned == "" {
		return "", nil
	}
	if strings.HasPrefix(cleaned, "bot_") {
		return cleaned, nil
	}
	var cursor string
	for range 20 {
		resp, err := client.ListBots(ctx, &api.ListBotsRequest{
			IncludeArchived: true,
			Cursor:          cursor,
			Limit:           200,
		})
		if err != nil {
			return "", rt.failAPI(err, hint)
		}
		for _, bot := range resp.Items {
			if strings.EqualFold(strings.TrimSpace(bot.Name), cleaned) || bot.Id == cleaned {
				return bot.Id, nil
			}
		}
		if !resp.HasMore || strings.TrimSpace(resp.NextCursor) == "" {
			break
		}
		cursor = resp.NextCursor
	}
	return "", rt.failNotFound(
		"RESOURCE_NOT_FOUND",
		fmt.Sprintf("Bot %q specified by %s was not found.", rawRef, flagName),
		hint,
		map[string]any{"flag": flagName, "bot": rawRef},
	)
}
