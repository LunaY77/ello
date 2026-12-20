package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	hertzapp "github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/app/server"
	"github.com/cloudwego/hertz/pkg/network/standard"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	bridgehandler "github.com/LunaY77/ello/server/biz/handler/agentbridge"
	"github.com/LunaY77/ello/server/biz/middleware"
	"github.com/LunaY77/ello/server/biz/pack"
	agentbridgerouter "github.com/LunaY77/ello/server/biz/router/agentbridge"
	"github.com/LunaY77/ello/server/biz/service/bot/workitem"
	"github.com/LunaY77/ello/server/biz/service/orchestrate/routing"
	"github.com/LunaY77/ello/server/biz/service/session/scheduler"
	"github.com/LunaY77/ello/server/pkg/netguard"
)

// MintRunSubprocessEnv mints a single-run token and constructs the isolated
// environment variables passed into external agent CLI subprocesses.
//
// Security invariant: ELLO_URL (loopback public control-plane URL) is injected
// solely so health/discovery checks hit the live server port; ELLO_API_TOKEN
// and local admin credentials are NEVER injected or added to extraPass.
func MintRunSubprocessEnv(
	ctx context.Context,
	pair *dal.DBPair,
	tokens *RunTokenStore,
	internalURL string,
	req scheduler.RunExecRequest,
	publicURLs ...string,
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
		}
		populateRunSwarmAndDispatchScope(ctx, pair, &scope)
	}
	tok, err := tokens.Issue(scope, DefaultRunTokenTTL)
	if err != nil {
		return nil, nil, nil
	}
	env := map[string]string{
		"ELLO_RUN_TOKEN":    tok,
		"ELLO_RUN_ID":       req.RunID,
		"ELLO_SESSION_ID":   req.SessionID,
		"ELLO_BOT_ID":       req.BotID,
		"ELLO_INTERNAL_URL": internalURL,
	}
	if len(publicURLs) > 0 {
		if pubURL := normalizeLoopbackPublicURL(publicURLs[0]); pubURL != "" {
			env["ELLO_URL"] = pubURL
		}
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
	if cliPath, ok := resolveBundledElloCLI(os.Getenv, os.Executable, runtime.GOOS); ok {
		applyBundledElloCLIEnv(env, cliPath, os.Environ(), runtime.GOOS)
	}
	extraPass := map[string]struct{}{"ELLO_RUN_TOKEN": {}}
	cleanup := func() { tokens.Revoke(tok) }
	return env, extraPass, cleanup
}

func populateRunSwarmAndDispatchScope(ctx context.Context, pair *dal.DBPair, scope *workitem.InternalCallerScope) {
	if pair == nil || scope == nil {
		return
	}
	var dispRow *model.SwarmDispatch
	if runRow, err := pair.ReaderQuery.Run.WithContext(ctx).
		Select(pair.ReaderQuery.Run.DispatchID).
		Where(pair.ReaderQuery.Run.ID.Eq(scope.RunID)).
		First(); err == nil && runRow != nil && runRow.DispatchID != nil && strings.TrimSpace(*runRow.DispatchID) != "" {
		dispID := strings.TrimSpace(*runRow.DispatchID)
		if d, dErr := pair.ReaderQuery.SwarmDispatch.WithContext(ctx).
			Where(pair.ReaderQuery.SwarmDispatch.ID.Eq(dispID)).
			First(); dErr == nil && d != nil {
			dispRow = d
		}
	}
	if dispRow == nil {
		var candidates []*model.SwarmDispatch
		if err := pair.ReaderDB.WithContext(ctx).
			Table("swarm_dispatches").
			Joins("JOIN swarm_tasks ON swarm_tasks.id = swarm_dispatches.task_id AND swarm_tasks.active_dispatch_id = swarm_dispatches.id").
			Where("swarm_dispatches.session_id = ? AND swarm_dispatches.status = ?", scope.SessionID, "running").
			Order("swarm_dispatches.started_at DESC, swarm_dispatches.id DESC").
			Limit(1).
			Find(&candidates).Error; err == nil && len(candidates) > 0 {
			dispRow = candidates[0]
		}
	}
	if dispRow != nil {
		dID := dispRow.ID
		scope.DispatchID = &dID
		if taskRow, err := pair.ReaderQuery.SwarmTask.WithContext(ctx).
			Select(pair.ReaderQuery.SwarmTask.SwarmID).
			Where(pair.ReaderQuery.SwarmTask.ID.Eq(dispRow.TaskID)).
			First(); err == nil && taskRow != nil && strings.TrimSpace(taskRow.SwarmID) != "" {
			swID := strings.TrimSpace(taskRow.SwarmID)
			scope.SwarmID = &swID
			return
		}
	}
	if swID, err := routing.FindSwarmIDForSession(ctx, pair, scope.SessionID); err == nil && strings.TrimSpace(swID) != "" {
		cleaned := strings.TrimSpace(swID)
		scope.SwarmID = &cleaned
	}
}

// resolveBundledElloCLI locates the companion `ello` (or `ello.exe` on Windows)
// CLI binary so agent subprocesses can invoke bare `ello ...` commands without
// requiring a global system PATH installation.
//
// Resolution priority:
//  1. Explicit ELLO_CLI_BIN or ELLO_CLI_COMMAND pointing to an existing regular
//     executable file via a strict target-GOOS absolute path (rejecting bare
//     command names, relative/CWD paths, `..` traversal, Windows ADS / trailing
//     dot or space on any segment / reserved device names, and parent
//     directories containing the platform PATH separator).
//  2. Sibling `ello` / `ello.exe` in filepath.Dir(os.Executable()), falling
//     back to filepath.EvalSymlinks(exe) so symlinked server launchers still
//     discover their bundled CLI neighbor.
func resolveBundledElloCLI(
	lookupEnv func(string) string,
	executableFn func() (string, error),
	goos string,
) (string, bool) {
	if lookupEnv != nil {
		for _, envKey := range []string{"ELLO_CLI_BIN", "ELLO_CLI_COMMAND"} {
			raw := lookupEnv(envKey)
			if raw == "" || strings.TrimSpace(raw) == "" {
				continue
			}
			cleaned, ok := validateCLIPathCandidate(raw, goos)
			if !ok {
				continue
			}
			if isRegularExecutableFile(cleaned, goos) {
				return cleaned, true
			}
		}
	}

	if executableFn == nil {
		return "", false
	}
	exePath, err := executableFn()
	if err != nil || strings.TrimSpace(exePath) == "" {
		return "", false
	}
	absExe, err := filepath.Abs(exePath)
	if err != nil {
		absExe = exePath
	}
	if goos == "windows" {
		absExe = stripWindowsExtendedPrefix(absExe)
	}
	binName := elloCLIBinaryName(goos)

	direct := filepath.Join(filepath.Dir(absExe), binName)
	if isRegularExecutableFile(direct, goos) {
		return direct, true
	}

	if realExe, symErr := filepath.EvalSymlinks(absExe); symErr == nil && realExe != "" && realExe != absExe {
		if goos == "windows" {
			realExe = stripWindowsExtendedPrefix(realExe)
		}
		resolved := filepath.Join(filepath.Dir(realExe), binName)
		if isRegularExecutableFile(resolved, goos) {
			return resolved, true
		}
	}
	return "", false
}

// applyBundledElloCLIEnv exports ELLO_CLI_COMMAND and deduplicated-prepends the
// CLI's parent directory to PATH using the platform path-list separator (while
// honoring Windows Path/PATH case-insensitive lookup). If the CLI parent
// directory contains the platform PATH separator (':' on Unix, ';' on Windows),
// PATH is left untouched to prevent injecting extra PATH entries.
func applyBundledElloCLIEnv(env map[string]string, cliPath string, hostEnviron []string, goos string) {
	if env == nil || strings.TrimSpace(cliPath) == "" {
		return
	}
	if goos == "windows" {
		cliPath = stripWindowsExtendedPrefix(cliPath)
	}
	env["ELLO_CLI_COMMAND"] = cliPath
	cliDir := cliDirForGOOS(cliPath, goos)
	sep := pathListSeparatorForGOOS(goos)
	if cliDir == "" || strings.IndexByte(cliDir, sep) >= 0 {
		return
	}
	existing := lookupHostPath(hostEnviron, goos)
	env["PATH"] = prependPathDir(existing, cliDir, sep, goos == "windows")
}

func elloCLIBinaryName(goos string) string {
	if goos == "windows" {
		return "ello.exe"
	}
	return "ello"
}

func pathListSeparatorForGOOS(goos string) byte {
	if goos == runtime.GOOS {
		return os.PathListSeparator
	}
	if goos == "windows" {
		return ';'
	}
	return ':'
}

func cliDirForGOOS(cliPath, goos string) string {
	if goos == runtime.GOOS {
		return filepath.Dir(cliPath)
	}
	if goos == "windows" {
		idx := strings.LastIndexAny(cliPath, `\/`)
		if idx < 0 {
			return ""
		}
		if idx == 2 && cliPath[1] == ':' {
			return cliPath[:3]
		}
		return cliPath[:idx]
	}
	return path.Dir(cliPath)
}

func lookupHostPath(hostEnviron []string, goos string) string {
	caseInsensitive := goos == "windows"
	sep := string(pathListSeparatorForGOOS(goos))
	parts := make([]string, 0, 1)
	for _, entry := range hostEnviron {
		k, v, ok := strings.Cut(entry, "=")
		if !ok || v == "" {
			continue
		}
		if (caseInsensitive && strings.EqualFold(k, "PATH")) || (!caseInsensitive && k == "PATH") {
			parts = append(parts, v)
		}
	}
	return strings.Join(parts, sep)
}

func prependPathDir(existingPath, dir string, sep byte, caseInsensitive bool) string {
	cleanDir := strings.TrimSpace(dir)
	if cleanDir == "" {
		return existingPath
	}
	targetNorm := normalizePathEntryForCompare(cleanDir, caseInsensitive)
	sepStr := string(sep)
	rawEntries := strings.Split(existingPath, sepStr)
	out := make([]string, 0, len(rawEntries)+1)
	out = append(out, cleanDir)
	for _, entry := range rawEntries {
		if entry == "" {
			continue
		}
		if normalizePathEntryForCompare(entry, caseInsensitive) == targetNorm {
			continue
		}
		out = append(out, entry)
	}
	return strings.Join(out, sepStr)
}

func normalizePathEntryForCompare(entry string, caseInsensitive bool) string {
	s := strings.TrimSpace(entry)
	if caseInsensitive {
		s = strings.Trim(s, `"`)
		s = stripWindowsExtendedPrefix(s)
		s = strings.ReplaceAll(s, `\`, "/")
		s = path.Clean(s)
		// Preserve Windows drive root (e.g. "C:/") while stripping trailing slash on subdirs.
		if len(s) > 3 {
			s = strings.TrimRight(s, "/")
		}
		return strings.ToLower(s)
	}
	cleaned := filepath.Clean(s)
	if len(cleaned) > 1 {
		cleaned = strings.TrimRight(cleaned, "/")
	}
	return cleaned
}

func validateCLIPathCandidate(raw, goos string) (string, bool) {
	if raw == "" || strings.TrimSpace(raw) == "" {
		return "", false
	}
	if strings.ContainsAny(raw, "\x00\r\n") {
		return "", false
	}
	if goos == "windows" {
		return validateWindowsCLIPathCandidate(raw)
	}
	// POSIX: require strict leading '/' absolute path without leading/trailing
	// whitespace, `..` traversal segments, or PATH separator ':' in parent dir.
	if !strings.HasPrefix(raw, "/") || strings.HasSuffix(raw, "/") || strings.TrimSpace(raw) != raw {
		return "", false
	}
	for _, seg := range strings.Split(raw[1:], "/") {
		if seg == ".." {
			return "", false
		}
	}
	cleaned := filepath.Clean(raw)
	if goos != runtime.GOOS {
		cleaned = path.Clean(raw)
	}
	cliDir := cliDirForGOOS(cleaned, goos)
	if cliDir == "" || strings.IndexByte(cliDir, pathListSeparatorForGOOS(goos)) >= 0 {
		return "", false
	}
	return cleaned, true
}

func validateWindowsCLIPathCandidate(raw string) (string, bool) {
	s := stripWindowsExtendedPrefix(raw)
	if s == "" || s[0] == ' ' || s[0] == '\t' {
		return "", false
	}
	var remainder string
	isUNC := false
	switch {
	case len(s) >= 3 && isASCIIAlpha(s[0]) && s[1] == ':' && (s[2] == '\\' || s[2] == '/'):
		remainder = s[3:]
	case strings.HasPrefix(s, `\\`) && len(s) > 2 && s[2] != '\\' && s[2] != '/':
		isUNC = true
		remainder = s[2:]
	default:
		// Reject bare names, relative paths, drive-relative ("C:foo"), and root-relative ("\foo").
		return "", false
	}
	if last := s[len(s)-1]; last == '\\' || last == '/' {
		return "", false
	}
	// Reject NTFS Alternate Data Streams (colon outside drive prefix) and Windows PATH separator ';'.
	if strings.ContainsAny(remainder, ":;") {
		return "", false
	}
	segs := strings.FieldsFunc(remainder, func(r rune) bool { return r == '\\' || r == '/' })
	if len(segs) == 0 || (isUNC && len(segs) < 3) {
		return "", false
	}
	for _, seg := range segs {
		if seg == "." || seg == ".." {
			return "", false
		}
		// Reject trailing dots or spaces on BOTH intermediate and final Windows segments.
		if strings.TrimRight(seg, ". ") != seg {
			return "", false
		}
		if isWindowsReservedDeviceName(seg) {
			return "", false
		}
	}
	return s, true
}

func isASCIIAlpha(b byte) bool {
	return (b >= 'A' && b <= 'Z') || (b >= 'a' && b <= 'z')
}

func isWindowsReservedDeviceName(seg string) bool {
	base := seg
	if dot := strings.IndexByte(base, '.'); dot >= 0 {
		base = base[:dot]
	}
	switch strings.ToUpper(base) {
	case "CON", "PRN", "AUX", "NUL",
		"COM1", "COM2", "COM3", "COM4", "COM5", "COM6", "COM7", "COM8", "COM9",
		"LPT1", "LPT2", "LPT3", "LPT4", "LPT5", "LPT6", "LPT7", "LPT8", "LPT9":
		return true
	default:
		return false
	}
}

func stripWindowsExtendedPrefix(p string) string {
	if strings.HasPrefix(p, `\\?\UNC\`) {
		return `\\` + strings.TrimPrefix(p, `\\?\UNC\`)
	}
	if strings.HasPrefix(p, `\\?\`) {
		return strings.TrimPrefix(p, `\\?\`)
	}
	if strings.HasPrefix(p, `\\.\`) {
		return strings.TrimPrefix(p, `\\.\`)
	}
	return p
}

func isRegularExecutableFile(filePath, goos string) bool {
	fi, err := os.Stat(filePath)
	if err != nil || !fi.Mode().IsRegular() {
		return false
	}
	if goos != "windows" {
		return fi.Mode().Perm()&0o111 != 0
	}
	return true
}

// InitInternalBridgeListener binds a strictly local-only (loopback TCP or UDS)
// listener for the Internal Agent Bridge.
func InitInternalBridgeListener(rawAddr string) (ln net.Listener, boundAddr, internalURL, unixPath string, err error) {
	addr := strings.TrimSpace(rawAddr)
	if addr == "" {
		addr = "127.0.0.1:0"
	}
	if strings.HasPrefix(addr, "unix://") {
		sockPath := strings.TrimPrefix(addr, "unix://")
		if strings.TrimSpace(sockPath) == "" {
			return nil, "", "", "", errors.New("internal unix socket path must not be empty")
		}
		if mkErr := os.MkdirAll(filepath.Dir(sockPath), 0o700); mkErr != nil {
			return nil, "", "", "", fmt.Errorf("create internal bridge unix socket dir: %w", mkErr)
		}
		_ = os.Remove(sockPath)
		ln, err = net.Listen("unix", sockPath)
		if err != nil {
			return nil, "", "", "", fmt.Errorf("listen internal bridge unix %q: %w", sockPath, err)
		}
		if runtime.GOOS != "windows" {
			_ = os.Chmod(sockPath, 0o600)
		}
		return ln, sockPath, "unix://" + sockPath, sockPath, nil
	}

	host, _, splitErr := net.SplitHostPort(addr)
	if splitErr != nil {
		return nil, "", "", "", fmt.Errorf("invalid internal bridge address %q: %w", addr, splitErr)
	}
	if !isLoopbackBindHost(host) {
		return nil, "", "", "", fmt.Errorf("refusing non-loopback internal bridge listen host %q", host)
	}
	ln, err = net.Listen("tcp", addr)
	if err != nil {
		return nil, "", "", "", fmt.Errorf("listen internal bridge %q: %w", addr, err)
	}
	boundAddr = ln.Addr().String()
	return ln, boundAddr, "http://" + boundAddr, "", nil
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
	candidates := make([]string, 0, 8)
	if envPath := strings.TrimSpace(os.Getenv("ELLO_BUNDLED_SKILL_PATH")); envPath != "" {
		candidates = append(candidates, envPath)
	}
	if d := strings.TrimSpace(dataDir); d != "" {
		candidates = append(candidates, filepath.Join(d, "skills", "ello", "SKILL.md"))
	}
	if exe, err := os.Executable(); err == nil && strings.TrimSpace(exe) != "" {
		exeDir := filepath.Dir(exe)
		candidates = append(candidates,
			filepath.Join(exeDir, "skills", "ello", "SKILL.md"),
			filepath.Join(exeDir, "..", "skills", "ello", "SKILL.md"),
			filepath.Join(exeDir, "..", "Resources", "skills", "ello", "SKILL.md"),
			filepath.Join(exeDir, "..", "resources", "skills", "ello", "SKILL.md"),
		)
	}
	if cwd, err := os.Getwd(); err == nil && strings.TrimSpace(cwd) != "" {
		candidates = append(candidates, filepath.Join(cwd, "skills", "ello", "SKILL.md"))
	}
	for _, cand := range candidates {
		abs, err := filepath.Abs(cand)
		if err != nil {
			continue
		}
		if fi, statErr := os.Stat(abs); statErr == nil && fi.Mode().IsRegular() {
			return abs
		}
	}
	return ""
}

func buildInternalBridgeServer(
	opts Options,
	pair *dal.DBPair,
	b *domainBundle,
	drain *DrainState,
	redactor *SecretRedactorAdapter,
	idemStore middleware.IdempotencyStore,
	errWriter io.Writer,
) *server.Hertz {
	wtPathResolver := func(ctx context.Context, worktreeID string) (string, error) {
		if pair == nil || strings.TrimSpace(worktreeID) == "" {
			return "", nil
		}
		row, err := pair.ReaderQuery.Worktree.WithContext(ctx).
			Select(pair.ReaderQuery.Worktree.Path).
			Where(pair.ReaderQuery.Worktree.ID.Eq(worktreeID)).
			First()
		if err != nil || row == nil {
			return "", err
		}
		return row.Path, nil
	}
	bh := bridgehandler.NewHandler(
		b.sessionSvc,
		b.memorySvc,
		b.workItemSvc,
		b.inboxSvc,
		b.askWaiters,
		bridgehandler.WithBots(b.botSvc),
		bridgehandler.WithSessions(b.sessionSvc),
		bridgehandler.WithWorktreePathResolver(wtPathResolver),
		bridgehandler.WithPublicURLProvider(b.getPublicURL),
		bridgehandler.WithBundledSkillPath(resolveBundledSkillPath(b.dataDir)),
		bridgehandler.WithRedactor(redactor),
		bridgehandler.WithWorkbench(b.workbenchSvc),
		bridgehandler.WithWorktree(b.internalWorktree),
		bridgehandler.WithSlotReleaser(b.slotCoord),
	)

	maxBody := opts.Config.Server.MaxBodyBytes
	if maxBody <= 0 {
		maxBody = middleware.DefaultMaxBodyBytes
	}
	// Security invariant: the Internal Agent Bridge accepts callbacks exclusively
	// from local agent subprocesses over loopback TCP or Unix domain sockets.
	// BindMode: netguard.BindModeLoopback ensures LAN and Tailscale peers are
	// unconditionally rejected even if a socket is ever exposed beyond loopback.
	loopbackOnly := NewNetGuardPeerClassifier(PeerClassifierConfig{
		BindMode: netguard.BindModeLoopback,
		Policy: netguard.SourcePolicy{
			AllowPublic:  false,
			RefusePublic: true,
		},
	})

	ih := server.New(
		server.WithListener(b.internalListener),
		server.WithTransport(standard.NewTransporter),
		server.WithCustomBinder(pack.NewStrictBinder()),
		server.WithExitWaitTime(2*time.Second),
	)
	ih.Use(
		middleware.RecoveryWithHook(func(_ context.Context, _ *hertzapp.RequestContext, r any, stack []byte) {
			msg := redactor.RedactText(fmt.Sprintf("internal bridge panic recovered: %v\n%s\n", r, string(stack)))
			_, _ = io.WriteString(errWriter, msg)
		}),
		middleware.RequestID(),
		middleware.NetworkBoundary(loopbackOnly),
		middleware.BodyLimit(middleware.BodyLimitConfig{DefaultMaxBytes: maxBody}),
	)
	bridgeMWCfg := agentbridgerouter.MiddlewareConfig{
		RunTokens:   b.runTokens,
		Idempotency: idemStore,
	}
	agentbridgerouter.RegisterProtected(ih, bh, bridgeMWCfg)
	mountExtendedInternalRouters(ih, pair, b, drain, redactor, agentbridgerouter.AuthMiddleware(bridgeMWCfg))
	return ih
}
