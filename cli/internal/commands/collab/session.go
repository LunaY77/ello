package collab

import (
	"encoding/json"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/LunaY77/ello/cli/internal/api"
	"github.com/LunaY77/ello/cli/internal/clictx"
)

var validSessionSendBehaviors = []string{"auto", "steer", "queue", "interrupt"}

func newSessionCmd(rt *clictx.Runtime) *cobra.Command {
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

func resolveSessionIDArg(cmd *cobra.Command, rt *clictx.Runtime, client *api.Client, caller *clictx.CallerContext, args []string) (string, error) {
	if len(args) == 1 {
		sid := strings.TrimSpace(args[0])
		if err := clictx.ValidateResourceID(sid, "session_id"); err != nil {
			return "", clictx.ValidationErr(err.Error())
		}
		return sid, nil
	}
	var sessionID string
	if caller != nil && caller.IsAgentRun {
		if err := rt.ResolveCallerIdentity(cmd.Context(), client, caller); err != nil {
			return "", err
		}
		sessionID = caller.SessionID
	}
	if sessionID == "" {
		sessionID = strings.TrimSpace(os.Getenv("ELLO_SESSION_ID"))
		if sessionID != "" {
			if err := clictx.ValidateResourceID(sessionID, "ELLO_SESSION_ID"); err != nil {
				return "", clictx.ValidationErr(err.Error())
			}
		}
	}
	if sessionID == "" {
		return "", clictx.ValidationErr("session_id is required outside an active Agent Run session.")
	}
	return sessionID, nil
}

func newSessionShowCmd(rt *clictx.Runtime) *cobra.Command {
	const hint = "ello session show [session_id] [--fields <cols>]"
	return &cobra.Command{
		Use:   "show [session_id]",
		Short: "Show session workspace, run state, pending approvals, and item counts",
		Args:  cobra.MaximumNArgs(1),
		RunE: rt.Run(hint, func(cmd *cobra.Command, args []string) error {
			if len(args) == 1 {
				if err := clictx.Check(clictx.ResourceID("session_id", args[0])); err != nil {
					return err
				}
			}
			client, caller, err := rt.V1Client(cmd, hint)
			if err != nil {
				return err
			}
			sessionID, err := resolveSessionIDArg(cmd, rt, client, &caller, args)
			if err != nil {
				return err
			}
			resp, err := client.GetSession(cmd.Context(), &api.GetSessionRequest{Sid: sessionID})
			if err != nil {
				return err
			}
			return rt.WriteResult(cmd, resp)
		}),
	}
}

func newSessionNewCmd(rt *clictx.Runtime) *cobra.Command {
	var (
		botRef         string
		title          string
		worktreeID     string
		projectID      string
		harnessID      string
		model          string
		idempotencyKey string
	)
	const hint = "ello session new --bot <name|id> [--title '...'] [--worktree <wid>] [--project <pid>] [--idempotency-key <k>] [--dry-run]"
	cmd := &cobra.Command{
		Use:   "new",
		Short: "Open a new session for a Bot (host-only)",
		Args:  cobra.NoArgs,
		RunE: rt.Run(hint, func(cmd *cobra.Command, _ []string) error {
			if rt.IsHostRestricted(cmd) {
				return clictx.HostOnlyErr("ello session new")
			}
			cleanBot := strings.TrimSpace(botRef)
			cleanHarness := strings.TrimSpace(harnessID)
			if err := clictx.Check(
				clictx.ResourceID("--bot", cleanBot),
				clictx.NoControl("--title", title),
				clictx.OptionalResourceID("--worktree", worktreeID),
				clictx.OptionalResourceID("--project", projectID),
				clictx.IdempotencyKey(idempotencyKey),
				clictx.OneOf("--harness", cleanHarness, validBotEngines),
			); err != nil {
				return err
			}

			dryBody := map[string]any{"bot_id": cleanBot}
			if v := strings.TrimSpace(title); v != "" {
				dryBody["title"] = v
			}
			if v := strings.TrimSpace(worktreeID); v != "" {
				dryBody["worktree_id"] = v
			}
			if v := strings.TrimSpace(projectID); v != "" {
				dryBody["project_id"] = v
			}
			if cleanHarness != "" {
				dryBody["harness_id"] = cleanHarness
			}
			if v := strings.TrimSpace(model); v != "" {
				dryBody["model_override"] = v
			}

			return rt.ExecSimpleMutation(cmd, hint, clictx.MutationSpec{
				Method:         http.MethodPost,
				Path:           "/v1/sessions",
				IdempotencyKey: idempotencyKey,
				Body:           dryBody,
				HostOnlyCmd:    "ello session new",
			}, func(client *api.Client, _ clictx.CallerContext) (any, error) {
				botID, err := clictx.ResolveBotExact(cmd.Context(), client, cleanBot)
				if err != nil {
					return nil, err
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
				return client.CreateSession(cmd.Context(), &api.CreateSessionRequest{
					BotId:         botID,
					SessionKind:   api.NonEmptyPtr(sessKind),
					ProjectId:     api.NonEmptyPtr(resolvedProjectID),
					WorktreeId:    api.NonEmptyPtr(cleanWT),
					HarnessId:     api.NonEmptyPtr(cleanHarness),
					Title:         api.NonEmptyPtr(title),
					ModelOverride: api.NonEmptyPtr(model),
				})
			})
		}),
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

func newSessionSendCmd(rt *clictx.Runtime) *cobra.Command {
	var (
		body           string
		bodyFile       string
		behavior       string
		idempotencyKey string
		stream         bool
		timeoutSecs    float64
	)
	const hint = "ello session send <session_id> (--body '...' | --body-file <path>) [--behavior steer|queue|interrupt] [--stream] [--timeout <s>] [--idempotency-key <k>] [--dry-run]"
	cmd := &cobra.Command{
		Use:   "send <session_id>",
		Short: "Send a message to a session (host-only)",
		Args:  cobra.ExactArgs(1),
		RunE: rt.Run(hint, func(cmd *cobra.Command, args []string) error {
			if rt.IsHostRestricted(cmd) {
				return clictx.HostOnlyErr("ello session send")
			}
			sid := strings.TrimSpace(args[0])
			resolvedBody, _, err := clictx.ResolveTextOrFile(cmd, "body", body, "body-file", bodyFile, clictx.MaxLocalFileBytes)
			if err != nil {
				return clictx.ValidationErr(err.Error())
			}
			cleanBehavior := strings.ToLower(strings.TrimSpace(behavior))
			if err := clictx.Check(
				clictx.ResourceID("session_id", sid),
				clictx.Required("--body", resolvedBody),
				clictx.TextInput("--body", resolvedBody),
				clictx.OneOf("--behavior", cleanBehavior, validSessionSendBehaviors),
				clictx.IdempotencyKey(idempotencyKey),
				clictx.Reject(timeoutSecs < 0, "--timeout must be >= 0 seconds."),
			); err != nil {
				return err
			}

			partRaw, err := json.Marshal(map[string]any{"type": "text", "text": resolvedBody})
			if err != nil {
				return err
			}
			parts := []json.RawMessage{partRaw}
			reqBody := map[string]any{"parts": parts}
			if cleanBehavior != "" {
				reqBody["delivery_mode"] = cleanBehavior
			}
			if rt.IsDryRun() {
				var hdrs map[string]string
				if strings.TrimSpace(idempotencyKey) != "" {
					hdrs = map[string]string{"Idempotency-Key": strings.TrimSpace(idempotencyKey)}
				}
				return rt.EmitDryRun(cmd, http.MethodPost, "/v1/sessions/"+sid+"/messages", nil, hdrs, reqBody)
			}

			client, err := rt.RequireHostV1Client(cmd, "ello session send", hint)
			if err != nil {
				return err
			}
			if stream {
				return runSessionSendStream(cmd, rt, client, sid, parts, cleanBehavior, idempotencyKey, timeoutSecs, hint)
			}
			resp, err := client.WithIdempotencyKey(idempotencyKey).SendSessionMessage(cmd.Context(), &api.SendSessionMessageRequest{
				Sid:          sid,
				Parts:        parts,
				DeliveryMode: api.NonEmptyPtr(cleanBehavior),
			})
			if err != nil {
				return err
			}
			return rt.WriteResult(cmd, resp)
		}),
	}
	cmd.Flags().StringVar(&body, "body", "", "Message text body")
	cmd.Flags().StringVar(&bodyFile, "body-file", "", "Path to a local file containing the message text")
	cmd.Flags().StringVar(&behavior, "behavior", "", "Delivery behavior when session is busy: steer|queue|interrupt")
	cmd.Flags().StringVar(&idempotencyKey, "idempotency-key", "", "Idempotency-Key header for safe retries")
	cmd.Flags().BoolVar(&stream, "stream", false, "Connect session SSE first and stream events until run completion")
	cmd.Flags().Float64Var(&timeoutSecs, "timeout", 0, "Optional stream timeout in seconds when --stream is enabled (0 = unlimited)")
	return cmd
}

func newSessionStopCmd(rt *clictx.Runtime) *cobra.Command {
	const hint = "ello session stop <session_id> [--dry-run]"
	return &cobra.Command{
		Use:   "stop <session_id>",
		Short: "Stop the active run on a session (host-only)",
		Args:  cobra.ExactArgs(1),
		RunE: rt.Run(hint, func(cmd *cobra.Command, args []string) error {
			if rt.IsHostRestricted(cmd) {
				return clictx.HostOnlyErr("ello session stop")
			}
			sid := strings.TrimSpace(args[0])
			if err := clictx.Check(clictx.ResourceID("session_id", sid)); err != nil {
				return err
			}
			return rt.ExecSimpleMutation(cmd, hint, clictx.MutationSpec{
				Method:      http.MethodPost,
				Path:        "/v1/sessions/" + sid + "/stop",
				HostOnlyCmd: "ello session stop",
				Timeout:     30 * time.Second,
			}, func(client *api.Client, _ clictx.CallerContext) (any, error) {
				return client.StopSession(cmd.Context(), &api.StopSessionRequest{Sid: sid})
			})
		}),
	}
}

func newSessionDelegationsCmd(rt *clictx.Runtime) *cobra.Command {
	const hint = "ello session delegations [session_id] [--fields <cols>]"
	return &cobra.Command{
		Use:   "delegations [session_id]",
		Short: "List live and recent delegated worker sessions for a session",
		Args:  cobra.MaximumNArgs(1),
		RunE: rt.Run(hint, func(cmd *cobra.Command, args []string) error {
			if len(args) == 1 {
				if err := clictx.Check(clictx.ResourceID("session_id", args[0])); err != nil {
					return err
				}
			}
			client, caller, err := rt.V1Client(cmd, hint)
			if err != nil {
				return err
			}
			sessionID, err := resolveSessionIDArg(cmd, rt, client, &caller, args)
			if err != nil {
				return err
			}
			resp, err := client.ListSessionDelegations(cmd.Context(), &api.ListSessionDelegationsRequest{
				Sid: sessionID,
			})
			if err != nil {
				return err
			}
			if resp.Items == nil {
				resp.Items = []api.SessionDelegationView{}
			}
			return rt.WriteResult(cmd, resp)
		}),
	}
}

func newSessionListCmd(rt *clictx.Runtime) *cobra.Command {
	var (
		botRef             string
		fromRef            string
		parentSessionID    string
		originAutomationID string
		live               bool
		q                  string
		includeArchived    bool
		page               clictx.PaginationFlags
	)
	const hint = "ello session list [--bot <id|name>] [--from <bot>] [--parent-session <sid>] [--automation <auto_id>] [--live] [--q <query>] [--limit 50] [--cursor <c>] [--fields <cols>]"
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List control-plane sessions with filters (host-only)",
		Args:  cobra.NoArgs,
		RunE: rt.Run(hint, func(cmd *cobra.Command, _ []string) error {
			if rt.IsHostRestricted(cmd) {
				return clictx.HostOnlyErr("ello session list")
			}
			rules := append(clictx.ValidatePagination(&page, 200),
				clictx.NoControl("--bot", botRef),
				clictx.NoControl("--from", fromRef),
				clictx.OptionalResourceID("--parent-session", parentSessionID),
				clictx.OptionalResourceID("--automation", originAutomationID),
				clictx.NoControl("--q", q),
			)
			if err := clictx.Check(rules...); err != nil {
				return err
			}
			client, err := rt.RequireHostV1Client(cmd, "ello session list", hint)
			if err != nil {
				return err
			}
			var resolvedBotID string
			if strings.TrimSpace(botRef) != "" {
				resolvedBotID, err = clictx.ResolveBotExact(cmd.Context(), client, botRef)
				if err != nil {
					return err
				}
			}
			var resolvedOriginBotID string
			if strings.TrimSpace(fromRef) != "" {
				resolvedOriginBotID, err = clictx.ResolveBotExact(cmd.Context(), client, fromRef)
				if err != nil {
					return err
				}
			}
			var livePtr *bool
			if cmd.Flags().Changed("live") {
				livePtr = api.Ptr(live)
			}
			resp, err := client.ListSessions(cmd.Context(), &api.ListSessionsRequest{
				BotId:              resolvedBotID,
				OriginBotId:        resolvedOriginBotID,
				ParentSessionId:    strings.TrimSpace(parentSessionID),
				OriginAutomationId: strings.TrimSpace(originAutomationID),
				Live:               livePtr,
				Q:                  strings.TrimSpace(q),
				IncludeArchived:    includeArchived,
				Limit:              api.PositiveInt32Ptr(page.Limit),
				Cursor:             strings.TrimSpace(page.Cursor),
			})
			if err != nil {
				return err
			}
			if resp.Items == nil {
				resp.Items = []api.SessionView{}
			}
			return rt.WriteResult(cmd, resp, clictx.NextPageOptions("ello session list", api.DerefStr(resp.NextCursor), page.Limit))
		}),
	}
	cmd.Flags().StringVar(&botRef, "bot", "", "Filter by owner Bot ID or name")
	cmd.Flags().StringVar(&fromRef, "from", "", "Filter by originating Bot ID or name")
	cmd.Flags().StringVar(&parentSessionID, "parent-session", "", "Filter by parent session ID")
	cmd.Flags().StringVar(&originAutomationID, "automation", "", "Filter by originating automation ID")
	cmd.Flags().BoolVar(&live, "live", false, "Filter live sessions")
	cmd.Flags().StringVar(&q, "q", "", "Filter sessions by title substring")
	cmd.Flags().BoolVar(&includeArchived, "include-archived", false, "Include archived sessions")
	clictx.BindPaginationFlags(cmd, &page, 50, "Maximum sessions to return (1-200)")
	return cmd
}
