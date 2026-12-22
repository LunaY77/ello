package workbench

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"gorm.io/gorm"

	wsgit "github.com/LunaY77/ello/server/biz/service/workspace/git"
	wsfiles "github.com/LunaY77/ello/server/biz/service/workspacert/files"
	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/netguard"
	"github.com/LunaY77/ello/server/pkg/safefs"
)

func (s *Service) assertCallerScope(
	ctx context.Context,
	caller CallerScope,
	reqBotID, reqSessionID, reqWorktreeID string,
) (wtID, wtRoot, botName string, err error) {
	if err := assertExplicitCallerIDs(caller, reqBotID, reqSessionID); err != nil {
		return "", "", "", err
	}
	wtID, rawWTPath, botName, err := s.lookupCallerScopeRows(ctx, caller, reqWorktreeID)
	if err != nil {
		return "", "", "", err
	}
	return wtID, s.resolveCallerWorkspaceRoot(caller.BotID, rawWTPath), botName, nil
}

func assertExplicitCallerIDs(caller CallerScope, reqBotID, reqSessionID string) error {
	if b := strings.TrimSpace(reqBotID); b != "" && b != caller.BotID {
		return errno.WorkbenchScopeForbidden.WithMessage(
			fmt.Sprintf("Cannot control bot %q from run scope bound to %q.", reqBotID, caller.BotID),
		)
	}
	if sid := strings.TrimSpace(reqSessionID); sid != "" && sid != caller.SessionID {
		return errno.WorkbenchScopeForbidden.WithMessage(
			fmt.Sprintf("Cannot control session %q from run scope bound to %q.", reqSessionID, caller.SessionID),
		)
	}
	return nil
}

// lookupCallerScopeRows resolves session, bot, and worktree rows for caller.
// Missing rows degrade cleanly (matching optional binding semantics), while
// genuine database failures are propagated rather than silently ignored.
func (s *Service) lookupCallerScopeRows(
	ctx context.Context,
	caller CallerScope,
	reqWorktreeID string,
) (wtID, rawWTPath, botName string, err error) {
	botName = caller.BotID
	effWTID := caller.WorktreeID
	if s.db == nil {
		return effWTID, "", botName, assertWorktreeScopeMatch(effWTID, reqWorktreeID)
	}
	sessQ := s.db.ReaderQuery.Session
	sessRow, sErr := sessQ.WithContext(ctx).Where(sessQ.ID.Eq(caller.SessionID)).First()
	if sErr != nil && !errors.Is(sErr, gorm.ErrRecordNotFound) {
		return "", "", "", fmt.Errorf("load session %q for workbench scope: %w", caller.SessionID, sErr)
	}
	if sErr == nil {
		if sessRow.BotID != caller.BotID {
			return "", "", "", errno.WorkbenchScopeForbidden.WithMessage(
				"Authenticated session does not belong to authenticated bot.",
			)
		}
		if effWTID == "" && sessRow.WorktreeID != nil {
			effWTID = *sessRow.WorktreeID
		}
	}

	botQ := s.db.ReaderQuery.Bot
	botRow, bErr := botQ.WithContext(ctx).Where(botQ.ID.Eq(caller.BotID)).First()
	if bErr != nil && !errors.Is(bErr, gorm.ErrRecordNotFound) {
		return "", "", "", fmt.Errorf("load bot %q for workbench scope: %w", caller.BotID, bErr)
	}
	if bErr == nil && botRow.Name != "" {
		botName = botRow.Name
	}

	if err := assertWorktreeScopeMatch(effWTID, reqWorktreeID); err != nil {
		return "", "", "", err
	}
	if effWTID != "" {
		wtQ := s.db.ReaderQuery.Worktree
		wtRow, wErr := wtQ.WithContext(ctx).Where(wtQ.ID.Eq(effWTID)).First()
		if wErr != nil && !errors.Is(wErr, gorm.ErrRecordNotFound) {
			return "", "", "", fmt.Errorf("load worktree %q for workbench scope: %w", effWTID, wErr)
		}
		if wErr == nil && wtRow.Path != "" {
			return wtRow.ID, wtRow.Path, botName, nil
		}
	}
	return effWTID, "", botName, nil
}

func (s *Service) resolveCallerWorkspaceRoot(botID, rawWTPath string) string {
	if rawWTPath != "" {
		if realWT, err := wsgit.CanonicalizePath(rawWTPath); err == nil {
			return realWT
		}
		return filepath.Clean(rawWTPath)
	}
	botWS := filepath.Join(s.elloHome, "bots", botID, "workspace")
	_ = os.MkdirAll(botWS, 0o755)
	if realWS, err := wsgit.CanonicalizePath(botWS); err == nil {
		return realWS
	}
	return botWS
}

func assertWorktreeScopeMatch(effWTID, reqWTID string) error {
	req := strings.TrimSpace(reqWTID)
	if req == "" {
		return nil
	}
	if effWTID == "" || req != effWTID {
		return errno.WorkbenchScopeForbidden.WithMessage(
			fmt.Sprintf("Cannot control worktree %q from scope bound to %q.", req, effWTID),
		)
	}
	return nil
}

func (s *Service) assertLeaseOwned(leaseID, ownerScope string) error {
	for _, sn := range s.leases.List("", false) {
		if sn.LeaseID == leaseID && sn.OwnerScope != ownerScope {
			return errno.WorkbenchScopeForbidden.WithMessage(
				fmt.Sprintf("Lease %q belongs to another bot/session scope.", leaseID),
			)
		}
	}
	return nil
}

func (s *Service) validateBrowserURL(rawURL, wtID, wtRoot, scratchDir string) (string, error) {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return "", errno.ValidationError.WithMessage("Browser URL must not be empty.")
	}
	lower := strings.ToLower(trimmed)
	if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") {
		u, err := url.Parse(trimmed)
		if err != nil || u.Host == "" {
			return "", errno.ValidationError.WithMessage(fmt.Sprintf("Invalid HTTP(S) URL: %q", rawURL))
		}
		return trimmed, nil
	}
	if strings.HasPrefix(lower, "ello-preview://") {
		return "", errno.ValidationError.WithMessage(
			"The 'ello-preview://' scheme is unsupported; pass an http(s):// URL or a local .html path.",
		)
	}
	isWinDrive := len(trimmed) >= 2 && safefs.IsASCIIAlpha(trimmed[0]) && trimmed[1] == ':'
	if idx := strings.Index(trimmed, "://"); idx > 0 && !strings.EqualFold(trimmed[:idx], "file") && !isWinDrive {
		return "", errno.WorkbenchPathForbidden.WithMessage(
			fmt.Sprintf("Unsupported browser URL scheme %q.", trimmed[:idx]),
		)
	}
	resolved, err := resolveConfinedWorkbenchFile(trimmed, s.makePathBounds(wtID, wtRoot, scratchDir), true)
	if err != nil {
		return "", err
	}
	if err := s.assertBrowserLocalHTMLAllowed(resolved, scratchDir, wtID, wtRoot); err != nil {
		return "", err
	}
	return localPathToFileURI(resolved), nil
}

// assertBrowserLocalHTMLAllowed enforces that local file:// HTML preview is
// strictly confined to the caller's bound project worktree.
//
// Security invariants:
//   - Files inside ELLO_CHAT_SCRATCH_DIR (or the service scratch base) are
//     always rejected.
//   - Files under ELLO_HOME (s.elloHome, ~/.ello, $ELLO_HOME) are permitted
//     ONLY when the caller has a bound project worktree (wtID != "") whose
//     canonical directory resides strictly under
//     <ELLO_HOME>/worktrees/<project_id>/<worktree_dir>/ and the canonical
//     target file is a strict descendant of that bound worktree root.
//   - ELLO_HOME root files (ello.db*, api.token, server_identity.json), run/,
//     bots/, chat-scratch/, unbound worktrees, and symlink/junction escapes
//     are unconditionally rejected.
const localFileHTTPAlternativeHint = "Start a local HTTP server bound to 127.0.0.1 (e.g. python3 -m http.server --bind 127.0.0.1 0) and open http://127.0.0.1:<port>/... instead, or run inside a project worktree session."

func (s *Service) assertBrowserLocalHTMLAllowed(resolved, scratchDir, wtID, wtRoot string) error {
	realResolved, err := wsgit.CanonicalizePath(resolved)
	if err != nil {
		return errno.WorkbenchPathForbidden.WithMessage(
			"Local file:// browser open target path could not be canonicalized. " + localFileHTTPAlternativeHint,
		).WithDetails(map[string]string{
			"usage_hint": localFileHTTPAlternativeHint,
		})
	}
	if s.isWithinScratchBoundary(realResolved, scratchDir) {
		return errno.ValidationError.WithMessage(
			"Local file:// browser open is not allowed inside ELLO_CHAT_SCRATCH_DIR. " + localFileHTTPAlternativeHint,
		).WithDetails(map[string]string{
			"usage_hint": localFileHTTPAlternativeHint,
		})
	}

	realWorktreeRoot := canonicalBoundWorktreeRoot(wtID, wtRoot)
	for _, fh := range s.collectForbiddenElloHomes() {
		realFH, fErr := wsgit.CanonicalizePath(fh)
		if fErr != nil || !wsgit.IsWithinRoot(realFH, realResolved) {
			continue
		}
		if !isManagedWorktreeLocalHTML(realFH, realWorktreeRoot, realResolved) {
			return errno.ValidationError.WithMessage(
				"Local file:// browser open requires an .html file inside a bound project worktree (managed worktrees must reside under ELLO_HOME/worktrees/<project_id>/<worktree>/). " + localFileHTTPAlternativeHint,
			).WithDetails(map[string]string{
				"usage_hint": localFileHTTPAlternativeHint,
			})
		}
	}

	if strings.TrimSpace(wtID) == "" || realWorktreeRoot == "" {
		return errno.ValidationError.WithMessage(
			"Local file:// browser open requires a bound project worktree. " + localFileHTTPAlternativeHint,
		).WithDetails(map[string]string{
			"usage_hint": localFileHTTPAlternativeHint,
		})
	}
	if !isStrictDescendant(realWorktreeRoot, realResolved) {
		return errno.WorkbenchPathForbidden.WithMessage(
			"Local file:// browser open target escapes the bound project worktree. " + localFileHTTPAlternativeHint,
		).WithDetails(map[string]string{
			"usage_hint": localFileHTTPAlternativeHint,
		})
	}
	return nil
}

func (s *Service) isWithinScratchBoundary(realResolved, scratchDir string) bool {
	for _, candidate := range []string{scratchDir, s.scratchBase} {
		if strings.TrimSpace(candidate) == "" {
			continue
		}
		if realScratch, err := wsgit.CanonicalizePath(candidate); err == nil {
			if wsgit.IsWithinRoot(realScratch, realResolved) {
				return true
			}
		}
	}
	return false
}

func (s *Service) collectForbiddenElloHomes() []string {
	homes := make([]string, 0, 3)
	if strings.TrimSpace(s.elloHome) != "" {
		homes = append(homes, s.elloHome)
	}
	if home, err := os.UserHomeDir(); err == nil && strings.TrimSpace(home) != "" {
		homes = append(homes, filepath.Join(home, ".ello"))
	}
	if envHome := strings.TrimSpace(os.Getenv("ELLO_HOME")); envHome != "" {
		homes = append(homes, envHome)
	}
	return homes
}

func canonicalBoundWorktreeRoot(wtID, wtRoot string) string {
	if strings.TrimSpace(wtID) == "" || strings.TrimSpace(wtRoot) == "" {
		return ""
	}
	realWT, err := wsfiles.ResolveRootReal(wtRoot)
	if err != nil {
		return ""
	}
	return realWT
}

// isManagedWorktreeLocalHTML reports whether realResolved is a strict
// descendant of realWorktreeRoot AND realWorktreeRoot itself is a legitimate
// managed worktree directory under <realHome>/worktrees/<project_id>/<wt>.
func isManagedWorktreeLocalHTML(realHome, realWorktreeRoot, realResolved string) bool {
	if realHome == "" || realWorktreeRoot == "" || realResolved == "" {
		return false
	}
	if !isStrictDescendant(realWorktreeRoot, realResolved) {
		return false
	}
	return isManagedWorktreeRootUnderHome(realHome, realWorktreeRoot)
}

// isManagedWorktreeRootUnderHome verifies that canonical realWorktreeRoot sits
// at least two path segments beneath <realHome>/worktrees/
// (i.e. <realHome>/worktrees/<project_id>/<worktree_dir>[/...]).
func isManagedWorktreeRootUnderHome(realHome, realWorktreeRoot string) bool {
	if !wsgit.IsWithinRoot(realHome, realWorktreeRoot) {
		return false
	}
	rel, err := filepath.Rel(wsgit.NormPathKey(realHome), wsgit.NormPathKey(realWorktreeRoot))
	if err != nil || rel == "" || rel == "." {
		return false
	}
	segs := strings.Split(filepath.ToSlash(rel), "/")
	if len(segs) < 3 || segs[0] != "worktrees" {
		return false
	}
	for _, seg := range segs {
		if seg == "" || seg == "." || seg == ".." {
			return false
		}
	}
	return true
}

func isStrictDescendant(root, target string) bool {
	if root == "" || target == "" {
		return false
	}
	rel, err := filepath.Rel(wsgit.NormPathKey(root), wsgit.NormPathKey(target))
	if err != nil || rel == "" || rel == "." || rel == ".." {
		return false
	}
	return !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// workbenchPathBounds captures the authorized workspace and scratch roots for
// a workbench file resolution so WORKBENCH_PATH_FORBIDDEN and
// RESOURCE_NOT_FOUND errors always surface actionable boundary hints without
// exposing secrets or out-of-scope host paths.
type workbenchPathBounds struct {
	workspaceRoot string
	scratchDir    string
	worktreeBound bool
}

func (s *Service) makePathBounds(wtID, wtRoot, scratchDir string) workbenchPathBounds {
	wsRoot := strings.TrimSpace(wtRoot)
	if wsRoot != "" {
		if realWS, err := wsfiles.ResolveRootReal(wsRoot); err == nil {
			wsRoot = realWS
		}
	}
	scDir := strings.TrimSpace(scratchDir)
	if scDir != "" {
		if realSC, err := wsfiles.ResolveRootReal(scDir); err == nil {
			scDir = realSC
		}
	}
	if s != nil && s.redactor != nil {
		wsRoot = s.redactor.RedactText(wsRoot)
		scDir = s.redactor.RedactText(scDir)
	}
	return workbenchPathBounds{
		workspaceRoot: wsRoot,
		scratchDir:    scDir,
		worktreeBound: strings.TrimSpace(wtID) != "",
	}
}

func enrichWorkbenchPathError(err error, bounds workbenchPathBounds) error {
	if err == nil {
		return nil
	}
	var appErr errno.ErrNo
	if !errors.As(err, &appErr) {
		return err
	}
	if appErr.Key != errno.WorkbenchPathForbidden.Key && appErr.Key != errno.ResourceNotFound.Key {
		return err
	}
	details := make(map[string]string, len(appErr.Details)+3)
	for k, v := range appErr.Details {
		details[k] = v
	}
	details["workspace_root"] = bounds.workspaceRoot
	details["scratch_dir"] = bounds.scratchDir
	details["worktree_bound"] = strconv.FormatBool(bounds.worktreeBound)

	msg := strings.TrimSpace(appErr.Message)
	if !strings.Contains(msg, "workspace_root=") {
		wsDisplay := bounds.workspaceRoot
		if wsDisplay == "" {
			wsDisplay = "(none)"
		}
		scDisplay := bounds.scratchDir
		if scDisplay == "" {
			scDisplay = "(none)"
		}
		if bounds.worktreeBound {
			msg = fmt.Sprintf(
				"%s Allowed roots (worktree_bound=true): workspace_root=%s, scratch_dir=%s.",
				msg, wsDisplay, scDisplay,
			)
		} else {
			msg = fmt.Sprintf(
				"%s No project worktree is bound to this session (worktree_bound=false); allowed roots: workspace_root=%s, scratch_dir=%s.",
				msg, wsDisplay, scDisplay,
			)
		}
	}
	return appErr.WithMessage(msg).WithDetails(details)
}

func resolveConfinedWorkbenchFile(rawPath string, bounds workbenchPathBounds, requireHTML bool) (string, error) {
	resolved, err := resolveConfinedWorkbenchFileInner(rawPath, []string{bounds.workspaceRoot, bounds.scratchDir}, requireHTML)
	if err != nil {
		return "", enrichWorkbenchPathError(err, bounds)
	}
	return resolved, nil
}

func resolveConfinedWorkbenchFileInner(rawPath string, allowedRoots []string, requireHTML bool) (string, error) {
	cleaned, err := decodeAndValidateWorkbenchRawPath(rawPath)
	if err != nil {
		return "", err
	}
	realRoots := collectExistingRealRoots(allowedRoots)
	if len(realRoots) == 0 {
		return "", errno.WorkbenchPathForbidden.WithMessage("No authorized workspace or scratch root is available.")
	}
	matchedRoot, relPosix, err := matchWorkbenchRoot(cleaned, realRoots)
	if err != nil {
		return "", err
	}
	resolvedAbs, err := wsgit.ResolveContainedPathStrict(matchedRoot, relPosix)
	if err != nil {
		return "", errno.WorkbenchPathForbidden.WithMessage(err.Error())
	}
	if err := statRegularFileInWorkbenchRoot(matchedRoot, relPosix, rawPath); err != nil {
		return "", err
	}
	if requireHTML {
		ext := strings.ToLower(filepath.Ext(resolvedAbs))
		if ext != ".html" && ext != ".htm" {
			return "", errno.WorkbenchPathForbidden.WithMessage("Local browser open only permits .html/.htm files.")
		}
	}
	return resolvedAbs, nil
}

func decodeAndValidateWorkbenchRawPath(rawPath string) (string, error) {
	cleaned := strings.TrimSpace(rawPath)
	if cleaned == "" || strings.ContainsRune(cleaned, '\x00') {
		return "", errno.WorkbenchPathForbidden.WithMessage("Target path must not be empty or contain null bytes.")
	}
	if strings.HasPrefix(strings.ToLower(cleaned), "file://") {
		decoded, err := netguard.ValidateFileURI(cleaned)
		if err != nil {
			return "", errno.WorkbenchPathForbidden.WithMessage(err.Error())
		}
		cleaned = filepath.FromSlash(decoded)
	}
	if safefs.HasExtendedOrNTPrefix(cleaned) || safefs.IsUNCPath(cleaned) ||
		safefs.IsWindowsDriveRelative(cleaned) || wsgit.IsWindowsRootRelative(cleaned) ||
		safefs.HasNTFSADS(cleaned) {
		return "", errno.WorkbenchPathForbidden.WithMessage("Unsafe local path syntax is forbidden.")
	}
	return cleaned, nil
}

func collectExistingRealRoots(allowedRoots []string) []string {
	realRoots := make([]string, 0, len(allowedRoots))
	for _, r := range allowedRoots {
		if r == "" {
			continue
		}
		if rr, err := wsfiles.ResolveRootReal(r); err == nil {
			realRoots = append(realRoots, rr)
		}
	}
	return realRoots
}

func statRegularFileInWorkbenchRoot(matchedRoot, relPosix, rawPath string) error {
	osRoot, err := wsfiles.OpenSafeRoot(matchedRoot)
	if err != nil {
		return errno.WorkbenchPathForbidden.WithMessage(err.Error())
	}
	defer func() { _ = osRoot.Close() }()

	fi, statErr := osRoot.Stat(relPosix)
	if statErr != nil {
		if errors.Is(statErr, os.ErrNotExist) {
			return errno.ResourceNotFound.WithMessage("File not found.").
				WithDetails(map[string]string{"entity": "workspace_file", "entity_id": rawPath})
		}
		return errno.WorkbenchPathForbidden.WithMessage(statErr.Error())
	}
	if !fi.Mode().IsRegular() {
		return errno.WorkbenchPathForbidden.WithMessage("Target path must be a regular file.")
	}
	return nil
}

func matchWorkbenchRoot(cleaned string, realRoots []string) (string, string, error) {
	if filepath.IsAbs(cleaned) {
		return matchAbsWorkbenchRoot(cleaned, realRoots)
	}

	relPosix := strings.TrimPrefix(strings.ReplaceAll(cleaned, `\`, "/"), "./")
	for _, r := range realRoots {
		if _, err := os.Lstat(filepath.Join(r, filepath.FromSlash(relPosix))); err == nil {
			return r, relPosix, nil
		}
	}
	return realRoots[0], relPosix, nil
}

func matchAbsWorkbenchRoot(cleaned string, realRoots []string) (string, string, error) {
	norm := filepath.ToSlash(cleaned)
	for _, seg := range strings.Split(norm, "/") {
		if seg == ".." {
			return "", "", errno.WorkbenchPathForbidden.WithMessage("Parent traversal ('..') is forbidden.")
		}
	}
	cleanAbs := filepath.Clean(cleaned)
	if root, rel, ok := matchCleanAbsAgainstRoots(cleanAbs, realRoots); ok {
		return root, rel, nil
	}
	// Canonicalize the parent directory so Windows 8.3 short paths (e.g.
	// RUNNER~1) and macOS /var -> /private/var symlinks align with realRoots,
	// while keeping leaf & intermediate symlink/junction enforcement in
	// wsgit.ResolveContainedPathStrict.
	parentDir := filepath.Dir(cleanAbs)
	leaf := filepath.Base(cleanAbs)
	if parentDir != cleanAbs && leaf != "" && leaf != "." && leaf != ".." {
		if parentReal, err := wsgit.CanonicalizePath(parentDir); err == nil {
			if root, rel, ok := matchParentAndLeafAgainstRoots(parentReal, leaf, realRoots); ok {
				return root, rel, nil
			}
		}
	}
	return "", "", errno.WorkbenchPathForbidden.WithMessage("Path escapes authorized workspace or scratch boundary.")
}

func matchCleanAbsAgainstRoots(cleanAbs string, realRoots []string) (string, string, bool) {
	for _, r := range realRoots {
		if !wsgit.IsWithinRoot(r, cleanAbs) {
			continue
		}
		rel, err := filepath.Rel(r, cleanAbs)
		if err == nil && rel != "." && rel != "" {
			return r, filepath.ToSlash(rel), true
		}
	}
	return "", "", false
}

func matchParentAndLeafAgainstRoots(parentReal, leaf string, realRoots []string) (string, string, bool) {
	for _, r := range realRoots {
		if !wsgit.IsWithinRoot(r, parentReal) {
			continue
		}
		parentRel, err := filepath.Rel(r, parentReal)
		if err != nil {
			continue
		}
		rel := leaf
		if parentRel != "." && parentRel != "" {
			rel = filepath.ToSlash(parentRel) + "/" + leaf
		}
		if rel != "" && rel != "." {
			return r, rel, true
		}
	}
	return "", "", false
}

func resolveProbeHTTPURL(waitHTTP string, waitPort *int) (string, error) {
	trimmed := strings.TrimSpace(waitHTTP)
	if trimmed == "" {
		return "", nil
	}
	if strings.HasPrefix(trimmed, "http://") || strings.HasPrefix(trimmed, "https://") {
		if err := validateLoopbackProbeURL(trimmed); err != nil {
			return "", err
		}
		return trimmed, nil
	}
	if strings.HasPrefix(trimmed, "/") {
		if waitPort == nil {
			return "", errno.ValidationError.WithMessage("Relative wait_http path requires wait_port.")
		}
		candidate := fmt.Sprintf("http://127.0.0.1:%d%s", *waitPort, trimmed)
		if err := validateLoopbackProbeURL(candidate); err != nil {
			return "", err
		}
		return candidate, nil
	}
	return "", errno.ValidationError.WithMessage("Invalid wait_http value: expected http(s)://... or leading '/' path.")
}

func resolveStageTargetURL(req SpaceStageRequest) (string, error) {
	if u := strings.TrimSpace(req.URL); u != "" {
		return u, nil
	}
	if h := strings.TrimSpace(req.WaitHTTP); strings.HasPrefix(h, "http://") || strings.HasPrefix(h, "https://") {
		return h, nil
	}
	if req.WaitPort != nil {
		suffix := ""
		if h := strings.TrimSpace(req.WaitHTTP); strings.HasPrefix(h, "/") {
			suffix = h
		}
		return fmt.Sprintf("http://127.0.0.1:%d%s", *req.WaitPort, suffix), nil
	}
	if req.NoOpen {
		return "", nil
	}
	return "", errno.ValidationError.WithMessage("stage requires url, wait_port, or full http(s):// wait_http.")
}

func paneForSplit(split string) string {
	if split == "current" {
		return "primary"
	}
	return "secondary"
}

func resolveEffectiveFileMode(ext string, line *int, explicit string) string {
	if line != nil {
		return "source"
	}
	if explicit == "preview" || explicit == "source" || explicit == "diff" {
		return explicit
	}
	if ext == ".md" || ext == ".mdx" {
		return "preview"
	}
	return "source"
}

func relativeOrAbsolutePath(resolved, wtRoot string) string {
	roots := make([]string, 0, 2)
	if wtRoot != "" {
		if realRoot, err := wsgit.CanonicalizePath(wtRoot); err == nil && realRoot != "" {
			roots = append(roots, realRoot)
		}
		roots = append(roots, wtRoot)
	}
	for _, root := range roots {
		if wsgit.IsWithinRoot(root, resolved) {
			if rel, err := filepath.Rel(root, resolved); err == nil && rel != "." && rel != "" {
				return filepath.ToSlash(rel)
			}
		}
	}
	return resolved
}

func localPathToFileURI(absPath string) string {
	slash := filepath.ToSlash(absPath)
	if runtime.GOOS == "windows" || (len(slash) >= 2 && slash[1] == ':') {
		return "file:///" + slash
	}
	if !strings.HasPrefix(slash, "/") {
		slash = "/" + slash
	}
	return "file://" + slash
}
