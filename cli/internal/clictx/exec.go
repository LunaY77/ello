package clictx

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/LunaY77/ello/cli/internal/api"
	"github.com/LunaY77/ello/cli/internal/output"
	"github.com/LunaY77/ello/cli/internal/transport"
)

// MutationSpec describes a side-effecting HTTP operation handled uniformly by
// Runtime.ExecMutation (host-only guard, --dry-run preview, Idempotency-Key
// header propagation, client construction, and JSON output).
type MutationSpec struct {
	Method         string
	Path           string
	Query          url.Values
	Headers        map[string]string
	IdempotencyKey string
	Body           any
	HostOnlyCmd    string
	Timeout        time.Duration
	Bridge         bool
}

// ExecMutation runs a standard mutation flow: enforces optional HostOnlyCmd
// guard before --dry-run, emits zero-network dry-run JSON when --dry-run is
// set, initializes the appropriate API client with Idempotency-Key propagation,
// invokes call, and renders the response through WriteResult.
func (r *Runtime) ExecMutation(
	cmd *cobra.Command,
	hint string,
	spec MutationSpec,
	call func(client *api.Client, caller CallerContext) (any, ResultOptions, error),
) error {
	if spec.HostOnlyCmd != "" && r.IsHostRestricted(cmd) {
		return r.FailHostOnly(spec.HostOnlyCmd, hint)
	}

	hdrs := mergeIdempotencyHeader(spec.Headers, spec.IdempotencyKey)
	if r.IsDryRun() {
		return r.EmitDryRun(cmd, spec.Method, spec.Path, spec.Query, hdrs, spec.Body)
	}

	var (
		client *api.Client
		caller CallerContext
		err    error
	)
	switch {
	case spec.Bridge:
		var creds BridgeCredentials
		client, creds, err = r.BridgeClientWithTimeout(cmd, hint, spec.Timeout)
		if err == nil {
			caller = CallerContext{
				IsAgentRun: true,
				BaseURL:    creds.URL,
				RunID:      creds.RunID,
				SessionID:  creds.SessionID,
				BotID:      creds.BotID,
				ProjectID:  creds.ProjectID,
				DispatchID: creds.DispatchID,
			}
		}
	case spec.HostOnlyCmd != "":
		client, err = r.RequireHostV1Client(cmd, spec.HostOnlyCmd, hint)
		if err == nil && spec.Timeout > 0 {
			client = client.WithTimeout(spec.Timeout)
		}
	default:
		client, caller, err = r.V1ClientWithTimeout(cmd, hint, spec.Timeout)
	}
	if err != nil {
		return err
	}
	if strings.TrimSpace(spec.IdempotencyKey) != "" {
		client = client.WithIdempotencyKey(spec.IdempotencyKey)
	}

	payload, opts, err := call(client, caller)
	if err != nil {
		return r.HandleError(err, hint)
	}
	return r.WriteResult(cmd, payload, opts)
}

// ExecSimpleMutation wraps ExecMutation for handlers that return default ResultOptions.
func (r *Runtime) ExecSimpleMutation(
	cmd *cobra.Command,
	hint string,
	spec MutationSpec,
	call func(client *api.Client, caller CallerContext) (any, error),
) error {
	return r.ExecMutation(cmd, hint, spec, func(client *api.Client, caller CallerContext) (any, ResultOptions, error) {
		payload, err := call(client, caller)
		return payload, ResultOptions{}, err
	})
}

func mergeIdempotencyHeader(base map[string]string, key string) map[string]string {
	trimmed := strings.TrimSpace(key)
	if len(base) == 0 && trimmed == "" {
		return nil
	}
	out := make(map[string]string, len(base)+1)
	maps.Copy(out, base)
	if trimmed != "" {
		out["Idempotency-Key"] = trimmed
	}
	return out
}

// PaginationFlags captures standard --limit / --cursor pagination flags.
type PaginationFlags struct {
	Cursor string
	Limit  int32
}

// BindPaginationFlags binds standard --cursor and --limit flags onto cmd.
func BindPaginationFlags(cmd *cobra.Command, p *PaginationFlags, defaultLimit int32, limitDesc string) {
	p.Limit = defaultLimit
	cmd.Flags().StringVar(&p.Cursor, "cursor", "", "Pagination cursor")
	cmd.Flags().Int32Var(&p.Limit, "limit", defaultLimit, limitDesc)
}

// ValidatePagination returns composable validation rules for standard
// --limit [1..maxLimit] and --cursor control-character guards.
func ValidatePagination(p *PaginationFlags, maxLimit int) []Rule {
	return []Rule{
		IntRange("--limit", int(p.Limit), 1, maxLimit),
		NoControl("--cursor", p.Cursor),
	}
}

// NextPageOptions builds ResultOptions carrying NextCursor and a suggested
// follow-up command when nextCursor is non-empty.
func NextPageOptions(baseCmd, nextCursor string, limit int32) ResultOptions {
	trimmed := strings.TrimSpace(nextCursor)
	if trimmed == "" {
		return ResultOptions{}
	}
	return ResultOptions{
		NextCursor:  trimmed,
		NextCommand: fmt.Sprintf("%s --limit %d --cursor %s", baseCmd, limit, trimmed),
	}
}

// ResolveTextOrFile resolves mutually exclusive --<textFlag> and --<fileFlag>
// inputs with safe local file reading bounded by maxBytes.
func ResolveTextOrFile(cmd *cobra.Command, textFlag, textVal, fileFlag, fileVal string, maxBytes int64) (string, bool, error) {
	hasText := cmd.Flags().Changed(textFlag)
	hasFile := strings.TrimSpace(fileVal) != ""
	if hasText && hasFile {
		return "", false, fmt.Errorf("provide either --%s or --%s, not both", textFlag, fileFlag)
	}
	if hasFile {
		raw, err := ReadSafeRegularFile(fileVal, maxBytes)
		if err != nil {
			return "", false, fmt.Errorf("failed to read --%s: %w", fileFlag, err)
		}
		return string(raw), true, nil
	}
	if hasText {
		return textVal, true, nil
	}
	return "", false, nil
}

// ResolveTextFileOrStdin resolves mutually exclusive --<textFlag>, --<fileFlag>,
// and --stdin inputs bounded by maxBytes.
func ResolveTextFileOrStdin(
	cmd *cobra.Command,
	textFlag, textVal, fileFlag, fileVal string,
	fromStdin bool,
	maxBytes int64,
) (string, bool, error) {
	sources := 0
	if cmd.Flags().Changed(textFlag) {
		sources++
	}
	if strings.TrimSpace(fileVal) != "" {
		sources++
	}
	if fromStdin {
		sources++
	}
	if sources > 1 {
		return "", false, fmt.Errorf("provide at most one of --%s, --%s, or --stdin", textFlag, fileFlag)
	}
	switch {
	case strings.TrimSpace(fileVal) != "":
		raw, err := ReadSafeRegularFile(fileVal, maxBytes)
		if err != nil {
			return "", false, fmt.Errorf("failed to read --%s: %w", fileFlag, err)
		}
		return string(raw), true, nil
	case fromStdin:
		raw, err := io.ReadAll(io.LimitReader(cmd.InOrStdin(), maxBytes+1))
		if err != nil {
			return "", false, fmt.Errorf("failed to read --stdin: %w", err)
		}
		if int64(len(raw)) > maxBytes {
			return "", false, fmt.Errorf("stdin content exceeds %d byte limit", maxBytes)
		}
		return string(raw), true, nil
	case cmd.Flags().Changed(textFlag):
		return textVal, true, nil
	default:
		return "", false, nil
	}
}

// ParseJSONObject parses an optional JSON object string into raw JSON bytes.
func ParseJSONObject(raw, flagName string) (json.RawMessage, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, nil
	}
	var obj map[string]any
	if err := json.Unmarshal([]byte(trimmed), &obj); err != nil || obj == nil {
		return nil, fmt.Errorf("%s must decode to a JSON object", flagName)
	}
	return json.RawMessage(bytes.TrimSpace([]byte(trimmed))), nil
}

// ParseJSONObjectMap parses an optional JSON object string into map[string]any.
func ParseJSONObjectMap(raw, flagName string) (map[string]any, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, nil
	}
	var obj map[string]any
	if err := json.Unmarshal([]byte(trimmed), &obj); err != nil || obj == nil {
		return nil, fmt.Errorf("%s must be a valid JSON object", flagName)
	}
	return obj, nil
}

// ResolveStringAlias merges a primary string flag and its alias, failing when
// both are provided with conflicting non-empty values.
func ResolveStringAlias(primary, alias, primaryName, aliasName string) (string, error) {
	p := strings.TrimSpace(primary)
	a := strings.TrimSpace(alias)
	if p != "" && a != "" && p != a {
		return "", fmt.Errorf("specify either %s or %s, not conflicting values", primaryName, aliasName)
	}
	return FirstNonEmpty(p, a), nil
}

// ResolveInt32Alias merges a primary int32 flag and its alias, failing when
// both are non-zero and differ.
func ResolveInt32Alias(primary, alias int32, primaryName, aliasName string) (int32, error) {
	if primary != 0 && alias != 0 && primary != alias {
		return 0, fmt.Errorf("specify either %s or %s, not conflicting values", primaryName, aliasName)
	}
	if primary != 0 {
		return primary, nil
	}
	return alias, nil
}

// NormalizeCSVFlags splits repeatable comma-separated flag entries into a flat
// trimmed string slice.
func NormalizeCSVFlags(raw []string) []string {
	if len(raw) == 0 {
		return nil
	}
	out := make([]string, 0, len(raw))
	for _, entry := range raw {
		for _, part := range strings.Split(entry, ",") {
			if trimmed := strings.TrimSpace(part); trimmed != "" {
				out = append(out, trimmed)
			}
		}
	}
	return out
}

// FirstNonEmpty returns the first trimmed non-empty string among vals.
func FirstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

// EnsureSuccessOK returns a copy of resp guaranteed to include `"ok": true`.
func EnsureSuccessOK(resp map[string]any) map[string]any {
	if resp == nil {
		return map[string]any{"ok": true}
	}
	if _, exists := resp["ok"]; !exists {
		out := make(map[string]any, len(resp)+1)
		maps.Copy(out, resp)
		out["ok"] = true
		return out
	}
	return resp
}

// MapString extracts a trimmed string field from a map, or "" if absent.
func MapString(m map[string]any, key string) string {
	if m == nil {
		return ""
	}
	v, ok := m[key]
	if !ok || v == nil {
		return ""
	}
	s, ok := v.(string)
	if !ok {
		return ""
	}
	return strings.TrimSpace(s)
}

// NestedMapString extracts a trimmed string field from m[parentKey][childKey].
func NestedMapString(m map[string]any, parentKey, childKey string) string {
	if m == nil {
		return ""
	}
	sub, ok := m[parentKey].(map[string]any)
	if !ok {
		return ""
	}
	return MapString(sub, childKey)
}

// ResolveBotRef resolves a Bot filter or target reference (name or ID) using a
// fast-path when the value already carries the `bot_` ID prefix.
func ResolveBotRef(ctx context.Context, client *api.Client, rawRef, flagName string) (string, error) {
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
			Limit:           api.Ptr(int32(200)),
		})
		if err != nil {
			return "", APIErr(err)
		}
		for _, bot := range resp.Items {
			if strings.EqualFold(strings.TrimSpace(bot.Name), cleaned) || bot.Id == cleaned {
				return bot.Id, nil
			}
		}
		nextCur := strings.TrimSpace(api.DerefStr(resp.NextCursor))
		if !resp.HasMore || nextCur == "" {
			break
		}
		cursor = nextCur
	}
	return "", NotFoundErr(
		"RESOURCE_NOT_FOUND",
		fmt.Sprintf("Bot %q specified by %s was not found.", rawRef, flagName),
		"",
		map[string]any{"flag": flagName, "bot": rawRef},
	)
}

// ResolveBotExact scans paginated Bots matching exact Bot ID first, then
// case-insensitive Bot name (handling Bots whose names begin with "bot_").
func ResolveBotExact(ctx context.Context, client *api.Client, idOrName string) (string, error) {
	cleaned := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(idOrName), "@"))
	if cleaned == "" {
		return "", NotFoundErr("RESOURCE_NOT_FOUND", fmt.Sprintf("bot %q was not found", idOrName), "", map[string]any{"target": idOrName})
	}
	const maxPages = 50
	var (
		cursor    string
		nameMatch string
	)
	for range maxPages {
		page, err := client.ListBots(ctx, &api.ListBotsRequest{
			IncludeArchived: true,
			Cursor:          cursor,
			Limit:           api.Ptr(int32(200)),
		})
		if err != nil {
			return "", APIErr(err)
		}
		for _, b := range page.Items {
			if b.Id == cleaned {
				return b.Id, nil
			}
			if nameMatch == "" && strings.EqualFold(b.Name, cleaned) {
				nameMatch = b.Id
			}
		}
		nextCur := strings.TrimSpace(api.DerefStr(page.NextCursor))
		if !page.HasMore || nextCur == "" || nextCur == cursor {
			break
		}
		cursor = nextCur
	}
	if nameMatch != "" {
		return nameMatch, nil
	}
	return "", NotFoundErr("RESOURCE_NOT_FOUND", fmt.Sprintf("bot %q was not found", idOrName), "", map[string]any{"target": idOrName})
}

// ResolveProjectID3Tier resolves a project ID from an explicit `--project`
// value (ID or case-insensitive name), or when omitted follows the strict
// 3-tier priority:
//  1. Active session bound project (ELLO_PROJECT_ID / run auth / GET /v1/whoami)
//  2. Current working directory matching a registered project root_path
//  3. Sole visible/authorized project
//
// When multiple candidate projects exist without an unambiguous match, it
// returns AMBIGUOUS_PROJECT (exit code 2) listing all project names.
func ResolveProjectID3Tier(
	cmd *cobra.Command,
	rt *Runtime,
	client *api.Client,
	caller *CallerContext,
	explicitRef string,
	cmdPrefix string,
) (string, error) {
	cleaned := strings.TrimSpace(explicitRef)
	if cleaned != "" {
		if strings.HasPrefix(cleaned, "proj_") {
			if err := ValidateResourceID(cleaned, "--project"); err != nil {
				return "", ValidationErr(err.Error())
			}
			return cleaned, nil
		}
		projects, err := fetchAllVisibleProjects(cmd.Context(), client)
		if err != nil {
			return "", APIErr(err)
		}
		var matches []api.ProjectInfo
		for _, p := range projects {
			if p.Id == cleaned || strings.EqualFold(strings.TrimSpace(p.Name), cleaned) {
				matches = append(matches, p)
			}
		}
		if len(matches) == 1 {
			return matches[0].Id, nil
		}
		if len(matches) > 1 {
			return "", ambiguousProjectsErr(cmdPrefix, matches)
		}
		return "", NotFoundErr("RESOURCE_NOT_FOUND", fmt.Sprintf("Project %q was not found.", explicitRef), "", map[string]any{"project": explicitRef})
	}

	if caller != nil && caller.IsAgentRun {
		if caller.ProjectID == "" {
			_ = rt.ResolveCallerIdentity(cmd.Context(), client, caller)
		}
		if strings.TrimSpace(caller.ProjectID) != "" {
			return strings.TrimSpace(caller.ProjectID), nil
		}
	}

	projects, err := fetchAllVisibleProjects(cmd.Context(), client)
	if err != nil {
		return "", APIErr(err)
	}
	if len(projects) == 0 {
		return "", NotFoundErr("NO_PROJECTS", "No projects are registered or authorized in the current scope.", "", nil)
	}
	if matched, ok := matchProjectByCWD(projects); ok {
		return matched.Id, nil
	}
	if len(projects) == 1 {
		return projects[0].Id, nil
	}
	return "", ambiguousProjectsErr(cmdPrefix, projects)
}

func fetchAllVisibleProjects(ctx context.Context, client *api.Client) ([]api.ProjectInfo, error) {
	var (
		all    []api.ProjectInfo
		cursor string
	)
	for range 20 {
		page, err := client.ListProjects(ctx, &api.ListProjectsRequest{
			Cursor: cursor,
			Limit:  api.Ptr(int32(100)),
		})
		if err != nil {
			return nil, err
		}
		all = append(all, page.Items...)
		nextCur := strings.TrimSpace(api.DerefStr(page.NextCursor))
		if !page.HasMore || nextCur == "" || nextCur == cursor {
			break
		}
		cursor = nextCur
	}
	return all, nil
}

func matchProjectByCWD(projects []api.ProjectInfo) (api.ProjectInfo, bool) {
	cwd, err := os.Getwd()
	if err != nil || strings.TrimSpace(cwd) == "" {
		return api.ProjectInfo{}, false
	}
	normCWD := normalizeRealPath(cwd)

	var (
		best    api.ProjectInfo
		bestLen = -1
		tied    bool
	)
	for _, p := range projects {
		root := strings.TrimSpace(p.RootPath)
		if root == "" {
			continue
		}
		normRoot := normalizeRealPath(root)
		if isPathWithinRoot(normCWD, normRoot) {
			if len(normRoot) > bestLen {
				best = p
				bestLen = len(normRoot)
				tied = false
			} else if len(normRoot) == bestLen {
				tied = true
			}
		}
	}
	if bestLen >= 0 && !tied {
		return best, true
	}
	return api.ProjectInfo{}, false
}

func normalizeRealPath(p string) string {
	abs, err := filepath.Abs(p)
	if err == nil {
		p = abs
	}
	if resolved, err := filepath.EvalSymlinks(p); err == nil {
		p = resolved
	}
	return filepath.Clean(p)
}

func isPathWithinRoot(target, root string) bool {
	if target == root {
		return true
	}
	rel, err := filepath.Rel(root, target)
	if err != nil {
		return false
	}
	if rel == "." {
		return true
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func ambiguousProjectsErr(cmdPrefix string, projects []api.ProjectInfo) error {
	names := make([]string, 0, len(projects))
	details := make([]map[string]string, 0, len(projects))
	for _, p := range projects {
		label := p.Name
		if strings.TrimSpace(label) == "" {
			label = p.Id
		} else {
			label = fmt.Sprintf("%s (%s)", p.Name, p.Id)
		}
		names = append(names, label)
		details = append(details, map[string]string{
			"id":        p.Id,
			"name":      p.Name,
			"root_path": p.RootPath,
		})
	}
	exampleRef := projects[0].Name
	if strings.TrimSpace(exampleRef) == "" {
		exampleRef = projects[0].Id
	}
	return ValidationCodeErr(
		"AMBIGUOUS_PROJECT",
		fmt.Sprintf("Multiple projects match; specify --project explicitly. Available projects: %s", strings.Join(names, ", ")),
		fmt.Sprintf("Pass --project <name|id>, e.g. '%s --project %s' (available: %s).", cmdPrefix, exampleRef, strings.Join(names, ", ")),
		map[string]any{"available_projects": details},
	)
}

// DecodeSSEEventJSON decodes an SSE frame payload into a JSON map preserving
// exact numeric representations and attaching event/id metadata when missing.
func DecodeSSEEventJSON(ev transport.SSEEvent) map[string]any {
	trimmed := strings.TrimSpace(ev.Data)
	if trimmed != "" {
		var obj map[string]any
		dec := json.NewDecoder(strings.NewReader(trimmed))
		dec.UseNumber()
		if err := dec.Decode(&obj); err == nil && obj != nil {
			if _, hasEvent := obj["event"]; !hasEvent && ev.Event != "" {
				obj["event"] = ev.Event
			}
			if ev.ID != "" {
				if _, hasID := obj["id"]; !hasID {
					obj["id"] = ev.ID
				}
			}
			return obj
		}
	}
	out := map[string]any{
		"event": ev.Event,
		"data":  ev.Data,
	}
	if ev.ID != "" {
		out["id"] = ev.ID
	}
	return out
}

// BuildResyncNotice constructs a standardized NDJSON resync_required frame with
// self-healing guidance and next_actions.
func BuildResyncNotice(ev transport.SSEEvent, lastCursor, nextCmd string) map[string]any {
	obj := DecodeSSEEventJSON(ev)
	obj["event"] = "resync_required"
	obj["resync_required"] = true
	if lastCursor != "" {
		obj["last_event_id"] = lastCursor
	}
	obj["guidance"] = "SSE stream reported resync_required (cursor gap or slow consumer). Refresh state before resuming the stream."
	obj["next_actions"] = []output.NextAction{
		{Command: nextCmd, Description: "Fetch missed control-plane state"},
	}
	return obj
}

// BuildStreamResumeHint formats a follow-up resume command hint for interrupted SSE streams.
func BuildStreamResumeHint(baseCmd, lastCursor string) string {
	if strings.TrimSpace(lastCursor) == "" {
		return "Re-run: " + baseCmd
	}
	return fmt.Sprintf("Resume from last received cursor: %s --after %s", baseCmd, lastCursor)
}

type flusher interface {
	Flush()
}

type errFlusher interface {
	Flush() error
}

// WriteNDJSONLine encodes v as a single compact JSON line and flushes w if supported.
func WriteNDJSONLine(w io.Writer, v any) error {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return err
	}
	if _, err := w.Write(buf.Bytes()); err != nil {
		return err
	}
	if f, ok := w.(flusher); ok {
		f.Flush()
	} else if ef, ok := w.(errFlusher); ok {
		_ = ef.Flush()
	}
	return nil
}
