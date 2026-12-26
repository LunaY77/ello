package app

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/service/bot/workitem"
	sessionprompt "github.com/LunaY77/ello/server/biz/service/session/prompt"
	"github.com/LunaY77/ello/server/biz/service/session/scheduler"
	"github.com/LunaY77/ello/server/pkg/tracer"
)

// MintRunSubprocessEnv mints a single-run ert_ token and constructs the
// isolated environment variables passed into external agent CLI subprocesses
// targeting the single loopback /v1/ control-plane listener.
//
// Security invariant: ELLO_URL (loopback control-plane URL) and ELLO_RUN_TOKEN
// (ert_*) are injected for scoped agent CLI operations; ELLO_API_TOKEN and
// local admin credentials are NEVER injected or added to extraPass.
func MintRunSubprocessEnv(
	ctx context.Context,
	pair *dal.DBPair,
	tokens *RunTokenStore,
	publicURL string,
	req scheduler.RunExecRequest,
) (map[string]string, map[string]struct{}, func()) {
	if tokens == nil || req.RunID == "" || req.SessionID == "" || req.BotID == "" {
		return nil, nil, nil
	}
	scope := workitem.InternalCallerScope{
		RunID:     req.RunID,
		SessionID: req.SessionID,
		BotID:     req.BotID,
	}
	if pair != nil {
		if sRow, err := pair.ReaderQuery.Session.WithContext(ctx).
			Where(pair.ReaderQuery.Session.ID.Eq(req.SessionID)).First(); err == nil && sRow != nil {
			scope.ProjectID = sRow.ProjectID
			scope.WorktreeID = sRow.WorktreeID
		}
		populateRunSwarmAndDispatchScope(ctx, pair, &scope)
	}
	tok, err := tokens.Issue(scope, DefaultRunTokenTTL)
	if err != nil {
		return nil, nil, nil
	}
	env := map[string]string{
		"ELLO_RUN_TOKEN":  tok,
		"ELLO_RUN_ID":     req.RunID,
		"ELLO_SESSION_ID": req.SessionID,
		"ELLO_BOT_ID":     req.BotID,
	}
	if pubURL := normalizeLoopbackPublicURL(publicURL); pubURL != "" {
		env["ELLO_URL"] = pubURL
	}
	if scope.ProjectID != nil && *scope.ProjectID != "" {
		env["ELLO_PROJECT_ID"] = *scope.ProjectID
	}
	if scope.SwarmID != nil && *scope.SwarmID != "" {
		env["ELLO_SWARM_ID"] = *scope.SwarmID
	}
	if scope.DispatchID != nil && *scope.DispatchID != "" {
		env["ELLO_DISPATCH_ID"] = *scope.DispatchID
	}
	if strings.TrimSpace(req.ScratchDir) != "" {
		env["ELLO_CHAT_SCRATCH_DIR"] = strings.TrimSpace(req.ScratchDir)
	}
	if cliPath, ok := resolveBundledElloCLI(os.Getenv, os.Executable, runtime.GOOS); ok {
		applyBundledElloCLIEnv(env, cliPath, os.Environ(), runtime.GOOS)
	}
	extraPass := map[string]struct{}{"ELLO_RUN_TOKEN": {}}
	if tp, ts := tracer.InjectTraceHeaders(ctx); tp != "" {
		env["TRACEPARENT"] = tp
		extraPass["TRACEPARENT"] = struct{}{}
		if ts != "" {
			env["TRACESTATE"] = ts
			extraPass["TRACESTATE"] = struct{}{}
		}
	}
	cleanup := func() { tokens.Revoke(tok) }
	return env, extraPass, cleanup
}

func populateRunSwarmAndDispatchScope(ctx context.Context, pair *dal.DBPair, scope *workitem.InternalCallerScope) {
	if pair == nil || scope == nil {
		return
	}
	var dispRow *model.DelegationDispatch
	if runRow, err := pair.ReaderQuery.Run.WithContext(ctx).
		Select(pair.ReaderQuery.Run.DispatchID).
		Where(pair.ReaderQuery.Run.ID.Eq(scope.RunID)).
		First(); err == nil && runRow != nil && runRow.DispatchID != nil && strings.TrimSpace(*runRow.DispatchID) != "" {
		dispID := strings.TrimSpace(*runRow.DispatchID)
		if d, dErr := pair.ReaderQuery.DelegationDispatch.WithContext(ctx).
			Where(pair.ReaderQuery.DelegationDispatch.ID.Eq(dispID)).
			First(); dErr == nil && d != nil {
			dispRow = d
		}
	}
	if dispRow == nil {
		var candidates []*model.DelegationDispatch
		if err := pair.ReaderDB.WithContext(ctx).
			Table("delegation_dispatches").
			Joins("JOIN delegation_tasks ON delegation_tasks.id = delegation_dispatches.task_id AND delegation_tasks.active_dispatch_id = delegation_dispatches.id").
			Where("delegation_dispatches.session_id = ? AND delegation_dispatches.status = ?", scope.SessionID, "running").
			Order("delegation_dispatches.started_at DESC, delegation_dispatches.id DESC").
			Limit(1).
			Find(&candidates).Error; err == nil && len(candidates) > 0 {
			dispRow = candidates[0]
		}
	}
	if dispRow != nil {
		dID := dispRow.ID
		scope.DispatchID = &dID
		if taskRow, err := pair.ReaderQuery.DelegationTask.WithContext(ctx).
			Select(pair.ReaderQuery.DelegationTask.SwarmID).
			Where(pair.ReaderQuery.DelegationTask.ID.Eq(dispRow.TaskID)).
			First(); err == nil && taskRow != nil && strings.TrimSpace(taskRow.SwarmID) != "" {
			swID := strings.TrimSpace(taskRow.SwarmID)
			scope.SwarmID = &swID
		}
	}
}

func isLoopbackBindHost(host string) bool {
	trimmed := strings.TrimSpace(host)
	if strings.EqualFold(trimmed, "localhost") {
		return true
	}
	ip := net.ParseIP(trimmed)
	return ip != nil && ip.IsLoopback()
}

func resolveBundledSkillPath(dataDir string) string {
	if envPath := strings.TrimSpace(os.Getenv("ELLO_BUNDLED_SKILL_PATH")); envPath != "" {
		if abs, err := filepath.Abs(envPath); err == nil {
			if fi, statErr := os.Stat(abs); statErr == nil && fi.Mode().IsRegular() {
				return abs
			}
		}
	}
	cand := sessionprompt.BundledSkillPath(dataDir)
	if cand == "" || cand == sessionprompt.FallbackBundledSkillPath {
		return ""
	}
	if fi, statErr := os.Lstat(cand); statErr == nil && fi.Mode().IsRegular() {
		return cand
	}
	return ""
}
