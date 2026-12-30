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

func (s *Service) assertCallerRawScope(
	ctx context.Context,
	caller CallerScope,
	reqBotID, reqSessionID, reqWorktreeID string,
) (wtID, rawWTPath, botName string, err error) {
	if err := assertExplicitCallerIDs(caller, reqBotID, reqSessionID); err != nil {
		return "", "", "", err
	}
	return s.lookupCallerScopeRows(ctx, caller, reqWorktreeID)
}

func (s *Service) assertCallerScope(
	ctx context.Context,
	caller CallerScope,
	reqBotID, reqSessionID, reqWorktreeID string,
) (wtID, wtRoot, botName string, err error) {
	wtID, rawWTPath, botName, err := s.assertCallerRawScope(ctx, caller, reqBotID, reqSessionID, reqWorktreeID)
	if err != nil {
		return "", "", "", err
	}
	return wtID, s.resolveCallerWorkspaceRoot(caller.BotID, rawWTPath), botName, nil
}

func assertExplicitCallerIDs(caller CallerScope, reqBotID, reqSessionID string) error {
	if b := strings.TrimSpace(reqBotID); b != "" && b != caller.BotID {
		return errno.AuthForbidden.WithMessage(
			fmt.Sprintf("Cannot control bot %q from run scope bound to %q.", reqBotID, caller.BotID),
		)
	}
	if sid := strings.TrimSpace(reqSessionID); sid != "" && sid != caller.SessionID {
		return errno.AuthForbidden.WithMessage(
			fmt.Sprintf("Cannot control session %q from run scope bound to %q.", reqSessionID, caller.SessionID),
		)
	}
	return nil
}

// lookupCallerScopeRows resolves session, bot, and worktree rows for caller.
// Missing rows degrade cleanly (matching optional binding semantics), while
// genuine database failures are propagated rather than silently ignored.
// Unbound Home Chat sessions never fall back to bot.project_ids[0].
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
			return "", "", "", errno.AuthForbidden.WithMessage(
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
	return s.resolveBotWorkspaceRoot(botID, true)
}

func (s *Service) resolveBotWorkspaceRoot(botID string, createIfMissing bool) string {
	safeID, err := wsfiles.ValidateSafeScopeID(botID, "bot_id")
	if err != nil || strings.TrimSpace(s.elloHome) == "" {
		return ""
	}
	botWS := filepath.Join(s.elloHome, "bots", safeID, "workspace")
	if createIfMissing {
		_ = os.MkdirAll(botWS, 0o755)
	}
	if realWS, cErr := wsgit.CanonicalizePath(botWS); cErr == nil {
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
		return errno.AuthForbidden.WithMessage(
			fmt.Sprintf("Cannot control worktree %q from scope bound to %q.", req, effWTID),
		)
	}
	return nil
}

func (s *Service) assertLeaseOwned(leaseID, ownerScope string) error {
	for _, sn := range s.leases.List("", false) {
		if sn.LeaseID == leaseID && sn.OwnerScope != ownerScope {
			return errno.AuthForbidden.WithMessage(
				fmt.Sprintf("Lease %q belongs to another bot/session scope.", leaseID),
			)
		}
	}
	return nil
}

// workbenchFileRoot describes one concrete authorized root directory and its
// canonical file-scope identity.
type workbenchFileRoot struct {
	Kind           wsfiles.FileScopeRootKind
	ID             string
	Dir            string
	ReadOnly       bool
	AllowLocalHTML bool
}

func (r workbenchFileRoot) scopeRoot() wsfiles.FileScopeRoot {
	return wsfiles.FileScopeRoot{Kind: r.Kind, ID: r.ID}
}

// resolvedWorkbenchFile captures a confined, security-verified workbench file
// target together with the explicit File-Scope Root that owns it.
type resolvedWorkbenchFile struct {
	AbsPath  string
	RelPosix string
	Root     workbenchFileRoot
}

// validatedBrowserTarget describes a validated http(s) or managed local file://
// target ready for BrowserOpen / Stage.
type validatedBrowserTarget struct {
	URL              string
	AllowedLocalRoot string
	RootKind         wsfiles.FileScopeRootKind
	RootID           string
}

func (s *Service) validateBrowserURL(
	ctx context.Context,
	caller CallerScope,
	rawURL, wtID, rawWTPath, scratchDir string,
) (validatedBrowserTarget, error) {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return validatedBrowserTarget{}, errno.ValidationError.WithMessage("Browser URL must not be empty.")
	}
	lower := strings.ToLower(trimmed)
	if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") {
		u, err := url.Parse(trimmed)
		if err != nil || u.Host == "" {
			return validatedBrowserTarget{}, errno.ValidationError.WithMessage(fmt.Sprintf("Invalid HTTP(S) URL: %q", rawURL))
		}
		return validatedBrowserTarget{URL: trimmed}, nil
	}
	if strings.HasPrefix(lower, "ello-preview://") {
		return validatedBrowserTarget{}, errno.ValidationError.WithMessage(
			"The 'ello-preview://' scheme is unsupported; pass an http(s):// URL or a local .html path.",
		)
	}
	if _, _, hasExplicitScope, _ := wsfiles.ParseExplicitScopedFilePath(trimmed); !hasExplicitScope {
		isWinDrive := len(trimmed) >= 2 && safefs.IsASCIIAlpha(trimmed[0]) && trimmed[1] == ':'
		if idx := strings.Index(trimmed, "://"); idx > 0 && !strings.EqualFold(trimmed[:idx], "file") && !isWinDrive {
			return validatedBrowserTarget{}, errno.WorkspacePathForbidden.WithMessage(
				fmt.Sprintf("Unsupported browser URL scheme %q.", trimmed[:idx]),
			)
		}
	}
	bounds := s.makeFileScopeBounds(caller, wtID, rawWTPath, scratchDir)
	resolved, err := s.resolveWorkbenchFileTarget(ctx, caller, bounds, trimmed, true)
	if err != nil {
		return validatedBrowserTarget{}, err
	}
	if err := s.assertBrowserLocalHTMLAllowedForTarget(resolved, scratchDir, bounds.worktreeID, bounds.worktreeRoot); err != nil {
		return validatedBrowserTarget{}, err
	}
	return validatedBrowserTarget{
		URL:              localPathToFileURI(resolved.AbsPath),
		AllowedLocalRoot: resolved.Root.Dir,
		RootKind:         resolved.Root.Kind,
		RootID:           resolved.Root.ID,
	}, nil
}

// assertBrowserLocalHTMLAllowed enforces that local file:// HTML preview is
// strictly confined to authorized workspace roots and managed ELLO_HOME
// subtrees, while blocking sensitive files and scratch directories.
//
// Security invariants:
//   - Credential directories (.ssh, .gnupg, .aws, .kube, .docker, Keychain),
//     secret files (.env*, *.pem, *.key), and ELLO_HOME control-plane assets
//     (ello.db*, api.token, connector.key, server_identity.json, run/) are
//     unconditionally rejected on both lexical and canonical paths.
//   - Files inside ELLO_CHAT_SCRATCH_DIR (or chat-scratch/) are always rejected.
//   - Files under ELLO_HOME are permitted ONLY inside:
//     1. <ELLO_HOME>/worktrees/<project_id>/<worktree_dir>/ (bound worktree)
//     2. <ELLO_HOME>/bots/<bot_id>/workspace/ (managed Bot workspace)
//     3. <ELLO_HOME>/items/<item_id>/artifacts/ (managed WorkItem artifacts)
//   - Symlink/junction escapes out of the matched root are rejected.
const localFileHTTPAlternativeHint = "Run 'ello terminal stage --ready-port <port>' to serve a local HTTP preview, or place the file inside a bound worktree, bots/<id>/workspace, or items/<id>/artifacts directory."

func (s *Service) assertBrowserLocalHTMLAllowed(resolved, scratchDir, wtID, wtRoot string) error {
	return s.assertBrowserLocalHTMLAllowedCore(resolved, scratchDir, wtID, wtRoot, nil)
}

func (s *Service) assertBrowserLocalHTMLAllowedForTarget(
	target resolvedWorkbenchFile,
	scratchDir, wtID, wtRoot string,
) error {
	rootCopy := target.Root
	return s.assertBrowserLocalHTMLAllowedCore(target.AbsPath, scratchDir, wtID, wtRoot, &rootCopy)
}

func (s *Service) assertBrowserLocalHTMLAllowedCore(
	resolved, scratchDir, wtID, wtRoot string,
	matchedRoot *workbenchFileRoot,
) error {
	elloHomes := s.collectForbiddenElloHomes()
	if wsfiles.IsSensitivePath(resolved, elloHomes) {
		return errno.WorkspacePathForbidden.WithMessage(
			"Local file:// browser open target refers to a sensitive file or control-plane path. " + localFileHTTPAlternativeHint,
		).WithHint(localFileHTTPAlternativeHint).WithDetails(map[string]string{
			"usage_hint": localFileHTTPAlternativeHint,
		})
	}
	realResolved, err := wsgit.CanonicalizePath(resolved)
	if err != nil {
		return errno.WorkspacePathForbidden.WithMessage(
			"Local file:// browser open target path could not be canonicalized. " + localFileHTTPAlternativeHint,
		).WithHint(localFileHTTPAlternativeHint).WithDetails(map[string]string{
			"usage_hint": localFileHTTPAlternativeHint,
		})
	}
	if wsfiles.IsSensitivePath(realResolved, elloHomes) {
		return errno.WorkspacePathForbidden.WithMessage(
			"Local file:// browser open target resolves to a sensitive file or control-plane path. " + localFileHTTPAlternativeHint,
		).WithHint(localFileHTTPAlternativeHint).WithDetails(map[string]string{
			"usage_hint": localFileHTTPAlternativeHint,
		})
	}
	if s.isWithinScratchBoundary(realResolved, scratchDir) {
		return errno.ValidationError.WithMessage(
			"Local file:// browser open is not allowed inside ELLO_CHAT_SCRATCH_DIR. " + localFileHTTPAlternativeHint,
		).WithHint(localFileHTTPAlternativeHint).WithDetails(map[string]string{
			"usage_hint": localFileHTTPAlternativeHint,
		})
	}

	realWorktreeRoot := canonicalBoundWorktreeRoot(wtID, wtRoot)
	var realMatchedRoot string
	if matchedRoot != nil && matchedRoot.AllowLocalHTML && strings.TrimSpace(matchedRoot.Dir) != "" {
		if rr, rErr := wsfiles.ResolveRootReal(matchedRoot.Dir); rErr == nil {
			realMatchedRoot = rr
		}
	}

	withinAnyElloHome := false
	for _, fh := range elloHomes {
		realFH, fErr := wsgit.CanonicalizePath(fh)
		if fErr != nil || !wsgit.IsWithinRoot(realFH, realResolved) {
			continue
		}
		withinAnyElloHome = true
		if isManagedElloLocalHTMLAllowed(realFH, realWorktreeRoot, realMatchedRoot, matchedRoot, realResolved) {
			continue
		}
		return errno.ValidationError.WithMessage(
			"Local file:// browser open under ELLO_HOME requires an .html file inside a managed worktree, bot workspace, or item artifacts directory. " + localFileHTTPAlternativeHint,
		).WithHint(localFileHTTPAlternativeHint).WithDetails(map[string]string{
			"usage_hint": localFileHTTPAlternativeHint,
		})
	}

	if withinAnyElloHome {
		return nil
	}

	if strings.TrimSpace(wtID) == "" || realWorktreeRoot == "" {
		return errno.ValidationError.WithMessage(
			"Local file:// browser open requires a bound project worktree, managed bot workspace, or item artifacts directory. " + localFileHTTPAlternativeHint,
		).WithHint(localFileHTTPAlternativeHint).WithDetails(map[string]string{
			"usage_hint": localFileHTTPAlternativeHint,
		})
	}
	if !isStrictDescendant(realWorktreeRoot, realResolved) {
		return errno.WorkspacePathForbidden.WithMessage(
			"Local file:// browser open target escapes the bound project worktree. " + localFileHTTPAlternativeHint,
		).WithHint(localFileHTTPAlternativeHint).WithDetails(map[string]string{
			"usage_hint": localFileHTTPAlternativeHint,
		})
	}
	return nil
}

func isManagedElloLocalHTMLAllowed(
	realHome, realWorktreeRoot, realMatchedRoot string,
	matchedRoot *workbenchFileRoot,
	realResolved string,
) bool {
	if realWorktreeRoot != "" && isStrictDescendant(realWorktreeRoot, realResolved) {
		if kind, ok := wsfiles.IsManagedLocalHTMLRootUnderHome(realHome, realWorktreeRoot); ok && kind == wsfiles.FileScopeRootWorktree {
			return true
		}
	}
	if matchedRoot != nil && matchedRoot.AllowLocalHTML && realMatchedRoot != "" && isStrictDescendant(realMatchedRoot, realResolved) {
		kind, ok := wsfiles.IsManagedLocalHTMLRootUnderHome(realHome, realMatchedRoot)
		if ok && kind == matchedRoot.Kind &&
			(kind == wsfiles.FileScopeRootBotWorkspace || kind == wsfiles.FileScopeRootItemArtifacts) {
			return true
		}
	}
	return false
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
	return wsfiles.CollectSensitiveElloHomes(s.elloHome)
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

// workbenchPathBounds captures the authorized workspace, bot workspace, and
// scratch roots for a workbench file resolution so WORKBENCH_PATH_FORBIDDEN and
// RESOURCE_NOT_FOUND errors always surface actionable boundary hints without
// exposing secrets or out-of-scope host paths.
type workbenchPathBounds struct {
	worktreeID       string
	worktreeRoot     string
	botWorkspaceRoot string
	workspaceRoot    string
	scratchDir       string
	worktreeBound    bool
	primaryRoots     []workbenchFileRoot
}

func (s *Service) makeFileScopeBounds(
	caller CallerScope,
	wtID, rawWTPath, scratchDir string,
) workbenchPathBounds {
	var realWT string
	bound := strings.TrimSpace(wtID) != "" && strings.TrimSpace(rawWTPath) != ""
	if bound {
		if r, err := wsfiles.ResolveRootReal(rawWTPath); err == nil {
			realWT = r
		} else {
			realWT = filepath.Clean(rawWTPath)
		}
	}

	botWS := s.resolveBotWorkspaceRoot(caller.BotID, true)
	if botWS != "" {
		if r, err := wsfiles.ResolveRootReal(botWS); err == nil {
			botWS = r
		}
	}

	scDir := strings.TrimSpace(scratchDir)
	if scDir != "" {
		if r, err := wsfiles.ResolveRootReal(scDir); err == nil {
			scDir = r
		}
	}

	primaryRoots := make([]workbenchFileRoot, 0, 3)
	if bound && realWT != "" {
		primaryRoots = append(primaryRoots, workbenchFileRoot{
			Kind:           wsfiles.FileScopeRootWorktree,
			ID:             strings.TrimSpace(wtID),
			Dir:            realWT,
			ReadOnly:       false,
			AllowLocalHTML: true,
		})
	}
	if botWS != "" {
		primaryRoots = append(primaryRoots, workbenchFileRoot{
			Kind:           wsfiles.FileScopeRootBotWorkspace,
			ID:             caller.BotID,
			Dir:            botWS,
			ReadOnly:       false,
			AllowLocalHTML: true,
		})
	}
	if scDir != "" && strings.TrimSpace(caller.SessionID) != "" {
		primaryRoots = append(primaryRoots, workbenchFileRoot{
			Kind:           wsfiles.FileScopeRootSessionScratch,
			ID:             caller.SessionID,
			Dir:            scDir,
			ReadOnly:       false,
			AllowLocalHTML: false,
		})
	}

	wsDisplay := botWS
	if bound && realWT != "" {
		wsDisplay = realWT
	}
	if s != nil && s.redactor != nil {
		wsDisplay = s.redactor.RedactText(wsDisplay)
		scDir = s.redactor.RedactText(scDir)
	}
	return workbenchPathBounds{
		worktreeID:       strings.TrimSpace(wtID),
		worktreeRoot:     realWT,
		botWorkspaceRoot: botWS,
		workspaceRoot:    wsDisplay,
		scratchDir:       scDir,
		worktreeBound:    bound,
		primaryRoots:     primaryRoots,
	}
}

func enrichWorkbenchPathError(err error, bounds workbenchPathBounds) error {
	if err == nil {
		return nil
	}
	appErr, ok := errno.AsError(err)
	if !ok {
		return err
	}
	if appErr.Code() != errno.WorkspacePathForbidden.Code && appErr.Code() != errno.NotFound.Code {
		return err
	}
	existingDetails := appErr.Details()
	details := make(map[string]string, len(existingDetails)+4)
	for k, v := range existingDetails {
		details[k] = v
	}
	details["workspace_root"] = bounds.workspaceRoot
	details["scratch_dir"] = bounds.scratchDir
	details["worktree_bound"] = strconv.FormatBool(bounds.worktreeBound)
	if bounds.botWorkspaceRoot != "" {
		details["bot_workspace_root"] = bounds.botWorkspaceRoot
	}

	msg := strings.TrimSpace(appErr.Detail())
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

func (s *Service) resolveWorkbenchFileTarget(
	ctx context.Context,
	caller CallerScope,
	bounds workbenchPathBounds,
	rawPath string,
	requireHTML bool,
) (resolvedWorkbenchFile, error) {
	res, err := s.resolveWorkbenchFileTargetInner(ctx, caller, bounds, rawPath, requireHTML)
	if err != nil {
		return resolvedWorkbenchFile{}, enrichWorkbenchPathError(err, bounds)
	}
	return res, nil
}

func (s *Service) resolveWorkbenchFileTargetInner(
	ctx context.Context,
	caller CallerScope,
	bounds workbenchPathBounds,
	rawPath string,
	requireHTML bool,
) (resolvedWorkbenchFile, error) {
	trimmed := strings.TrimSpace(rawPath)
	if trimmed == "" || strings.ContainsRune(trimmed, '\x00') {
		return resolvedWorkbenchFile{}, errno.WorkspacePathForbidden.WithMessage("Target path must not be empty or contain null bytes.")
	}
	elloHomes := s.collectForbiddenElloHomes()

	if explicitRoot, explicitRel, hasExplicit, parseErr := wsfiles.ParseExplicitScopedFilePath(trimmed); hasExplicit {
		if parseErr != nil {
			return resolvedWorkbenchFile{}, errno.WorkspacePathForbidden.WithMessage(parseErr.Error())
		}
		return s.resolveExplicitScopedWorkbenchFile(ctx, caller, bounds, explicitRoot, explicitRel, rawPath, elloHomes, requireHTML)
	}

	cleaned, err := decodeAndValidateWorkbenchRawPath(trimmed)
	if err != nil {
		return resolvedWorkbenchFile{}, err
	}
	if wsfiles.IsSensitivePath(cleaned, elloHomes) {
		return resolvedWorkbenchFile{}, errno.WorkspacePathForbidden.WithMessage("Access to sensitive credential, key, or control-plane file is forbidden.")
	}

	existingPrimary := collectExistingWorkbenchRoots(bounds.primaryRoots)
	if filepath.IsAbs(cleaned) {
		matchedRoot, relPosix, matchErr := s.matchAbsWorkbenchFileRoot(ctx, caller, cleaned, existingPrimary, requireHTML)
		if matchErr != nil {
			return resolvedWorkbenchFile{}, matchErr
		}
		return finalizeConfinedWorkbenchFile(matchedRoot, relPosix, rawPath, elloHomes, requireHTML)
	}

	if len(existingPrimary) == 0 {
		return resolvedWorkbenchFile{}, errno.WorkspacePathForbidden.WithMessage("No authorized workspace or scratch root is available.")
	}
	matchedRoot, relPosix := matchRelWorkbenchRoot(cleaned, existingPrimary)
	return finalizeConfinedWorkbenchFile(matchedRoot, relPosix, rawPath, elloHomes, requireHTML)
}

func (s *Service) resolveExplicitScopedWorkbenchFile(
	ctx context.Context,
	caller CallerScope,
	bounds workbenchPathBounds,
	scopeRoot wsfiles.FileScopeRoot,
	rawRel string,
	rawOriginal string,
	elloHomes []string,
	requireHTML bool,
) (resolvedWorkbenchFile, error) {
	cleanedRel, err := decodeAndValidateWorkbenchRawPath(rawRel)
	if err != nil {
		return resolvedWorkbenchFile{}, err
	}
	if filepath.IsAbs(cleanedRel) {
		return resolvedWorkbenchFile{}, errno.WorkspacePathForbidden.WithMessage("Scoped file path must use a relative path after '<kind>:<id>/'.")
	}
	relPosix := strings.TrimPrefix(strings.ReplaceAll(cleanedRel, `\`, "/"), "./")
	if wsfiles.IsSensitivePath(relPosix, nil) {
		return resolvedWorkbenchFile{}, errno.WorkspacePathForbidden.WithMessage("Access to sensitive credential, key, or control-plane file is forbidden.")
	}

	candidates, err := s.resolveExplicitScopeCandidates(ctx, caller, bounds, scopeRoot, requireHTML)
	if err != nil {
		return resolvedWorkbenchFile{}, err
	}
	var lastNotFound error
	for _, cand := range candidates {
		realDir, rErr := wsfiles.ResolveRootReal(cand.Dir)
		if rErr != nil {
			lastNotFound = errno.NotFound.WithMessage("File not found.").
				WithDetails(map[string]string{"entity": "workspace_file", "entity_id": rawOriginal})
			continue
		}
		cand.Dir = realDir
		res, fErr := finalizeConfinedWorkbenchFile(cand, relPosix, rawOriginal, elloHomes, requireHTML)
		if fErr == nil {
			return res, nil
		}
		if !errors.Is(fErr, errno.NotFound) {
			return resolvedWorkbenchFile{}, fErr
		}
		lastNotFound = fErr
	}
	if lastNotFound != nil {
		return resolvedWorkbenchFile{}, lastNotFound
	}
	return resolvedWorkbenchFile{}, errno.NotFound.WithMessage("File not found.").
		WithDetails(map[string]string{"entity": "workspace_file", "entity_id": rawOriginal})
}

func (s *Service) resolveExplicitScopeCandidates(
	ctx context.Context,
	caller CallerScope,
	bounds workbenchPathBounds,
	scopeRoot wsfiles.FileScopeRoot,
	requireHTML bool,
) ([]workbenchFileRoot, error) {
	switch scopeRoot.Kind {
	case wsfiles.FileScopeRootWorktree:
		if !bounds.worktreeBound || scopeRoot.ID != bounds.worktreeID || bounds.worktreeRoot == "" {
			return nil, errno.AuthForbidden.WithMessage(
				fmt.Sprintf("Cannot access worktree %q from scope bound to %q.", scopeRoot.ID, bounds.worktreeID),
			)
		}
		return []workbenchFileRoot{{
			Kind:           wsfiles.FileScopeRootWorktree,
			ID:             bounds.worktreeID,
			Dir:            bounds.worktreeRoot,
			ReadOnly:       false,
			AllowLocalHTML: true,
		}}, nil

	case wsfiles.FileScopeRootBotWorkspace:
		readOnly := scopeRoot.ID != caller.BotID
		if readOnly {
			if err := s.verifyManagedBotExists(ctx, scopeRoot.ID); err != nil {
				return nil, err
			}
		}
		dir, err := s.resolveManagedElloSubdir("bots", scopeRoot.ID, "workspace", !readOnly)
		if err != nil {
			return nil, err
		}
		return []workbenchFileRoot{{
			Kind:           wsfiles.FileScopeRootBotWorkspace,
			ID:             scopeRoot.ID,
			Dir:            dir,
			ReadOnly:       readOnly,
			AllowLocalHTML: true,
		}}, nil

	case wsfiles.FileScopeRootItemArtifacts:
		if err := s.assertManagedWorkItemReadable(ctx, caller, scopeRoot.ID); err != nil {
			return nil, err
		}
		artDir, err := s.resolveManagedElloSubdir("items", scopeRoot.ID, "artifacts", false)
		if err != nil {
			return nil, err
		}
		cands := []workbenchFileRoot{{
			Kind:           wsfiles.FileScopeRootItemArtifacts,
			ID:             scopeRoot.ID,
			Dir:            artDir,
			ReadOnly:       true,
			AllowLocalHTML: true,
		}}
		if !requireHTML {
			attDir, attErr := s.resolveManagedElloSubdir("attachments", scopeRoot.ID, "", false)
			if attErr != nil {
				return nil, attErr
			}
			cands = append(cands, workbenchFileRoot{
				Kind:           wsfiles.FileScopeRootItemArtifacts,
				ID:             scopeRoot.ID,
				Dir:            attDir,
				ReadOnly:       true,
				AllowLocalHTML: false,
			})
		}
		return cands, nil

	case wsfiles.FileScopeRootSessionScratch:
		if scopeRoot.ID != caller.SessionID {
			return nil, errno.AuthForbidden.WithMessage(
				fmt.Sprintf("Cannot access session scratch %q from scope bound to %q.", scopeRoot.ID, caller.SessionID),
			)
		}
		if bounds.scratchDir == "" {
			return nil, errno.WorkspacePathForbidden.WithMessage("Session scratch directory is not available.")
		}
		return []workbenchFileRoot{{
			Kind:           wsfiles.FileScopeRootSessionScratch,
			ID:             caller.SessionID,
			Dir:            bounds.scratchDir,
			ReadOnly:       false,
			AllowLocalHTML: false,
		}}, nil
	default:
		return nil, errno.WorkspacePathForbidden.WithMessage("Unsupported file scope root.")
	}
}

func (s *Service) verifyManagedBotExists(ctx context.Context, botID string) error {
	if s.db == nil {
		return nil
	}
	botQ := s.db.ReaderQuery.Bot
	_, err := botQ.WithContext(ctx).Where(botQ.ID.Eq(botID)).First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return errno.NotFound.WithMessage("Bot workspace not found.").
				WithDetails(map[string]string{"entity": "bot", "entity_id": botID})
		}
		return fmt.Errorf("lookup bot %q: %w", botID, err)
	}
	return nil
}

func (s *Service) verifyManagedWorkItemExists(ctx context.Context, itemID string) error {
	if s.db == nil {
		return nil
	}
	itemQ := s.db.ReaderQuery.WorkItem
	_, err := itemQ.WithContext(ctx).Where(itemQ.ID.Eq(itemID)).First()
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return errno.NotFound.WithMessage("Work item artifacts not found.").
				WithDetails(map[string]string{"entity": "work_item", "entity_id": itemID})
		}
		return fmt.Errorf("lookup work item %q: %w", itemID, err)
	}
	return nil
}

// assertManagedWorkItemReadable verifies work item existence and, for Agent Run
// callers, enforces the canonical work-item read scope so private work-item
// artifacts and attachments cannot be read across bots.
func (s *Service) assertManagedWorkItemReadable(ctx context.Context, caller CallerScope, itemID string) error {
	if err := s.verifyManagedWorkItemExists(ctx, itemID); err != nil {
		return err
	}
	if !caller.IsAgentRun {
		return nil
	}
	if s.workItemChecker != nil {
		if err := s.workItemChecker(ctx, caller.BotID, caller.SessionID, caller.SwarmID, itemID); err != nil {
			if errors.Is(err, errno.NotFound) {
				return err
			}
			return errno.AuthForbidden.WithMessage(
				fmt.Sprintf("Work item %q artifacts are outside caller read scope.", itemID),
			)
		}
		return nil
	}
	if s.db != nil {
		row, err := s.db.ReaderQuery.WorkItem.WithContext(ctx).
			Where(s.db.ReaderQuery.WorkItem.ID.Eq(itemID)).First()
		if err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return errno.NotFound.WithMessage("Work item artifacts not found.").
					WithDetails(map[string]string{"entity": "work_item", "entity_id": itemID})
			}
			return fmt.Errorf("lookup work item %q: %w", itemID, err)
		}
		if row.OwnerBotID != caller.BotID && (row.OriginBotID == nil || *row.OriginBotID != caller.BotID) {
			return errno.AuthForbidden.WithMessage(
				fmt.Sprintf("Work item %q artifacts are outside caller read scope.", itemID),
			)
		}
	}
	return nil
}

func (s *Service) resolveManagedElloSubdir(topDir, entityID, leafDir string, createIfMissing bool) (string, error) {
	homeReal, err := wsfiles.ResolveRootReal(s.elloHome)
	if err != nil {
		return "", errno.WorkspacePathForbidden.WithMessage("Ello home directory is not available.")
	}
	segs := []string{topDir, entityID}
	if leafDir != "" {
		segs = append(segs, leafDir)
	}
	cur := homeReal
	for _, seg := range segs {
		cur = filepath.Join(cur, seg)
		isLink, lErr := safefs.IsSymlinkOrReparsePoint(cur)
		if lErr != nil {
			if errors.Is(lErr, os.ErrNotExist) {
				if !createIfMissing {
					return filepath.Join(append([]string{homeReal}, segs...)...), nil
				}
				break
			}
			return "", errno.WorkspacePathForbidden.WithMessage("Failed to inspect managed scope directory.")
		}
		if isLink {
			return "", errno.WorkspacePathForbidden.WithMessage("Managed scope directory must not be a symlink or NTFS junction.")
		}
	}
	full := filepath.Join(append([]string{homeReal}, segs...)...)
	if createIfMissing {
		if mkErr := os.MkdirAll(full, 0o755); mkErr != nil {
			return "", errno.WorkspacePathForbidden.WithMessage("Failed to prepare managed workspace directory.")
		}
	}
	if realDir, rErr := wsgit.CanonicalizePath(full); rErr == nil {
		if !wsgit.IsWithinRoot(homeReal, realDir) {
			return "", errno.WorkspacePathForbidden.WithMessage("Managed scope directory escapes ELLO_HOME boundary.")
		}
		return realDir, nil
	}
	return full, nil
}

func finalizeConfinedWorkbenchFile(
	matchedRoot workbenchFileRoot,
	relPosix string,
	rawPath string,
	elloHomes []string,
	requireHTML bool,
) (resolvedWorkbenchFile, error) {
	if wsfiles.IsSensitivePath(relPosix, nil) {
		return resolvedWorkbenchFile{}, errno.WorkspacePathForbidden.WithMessage("Access to sensitive credential, key, or control-plane file is forbidden.")
	}
	resolvedAbs, err := wsgit.ResolveContainedPathStrict(matchedRoot.Dir, relPosix)
	if err != nil {
		return resolvedWorkbenchFile{}, errno.WorkspacePathForbidden.WithMessage(err.Error())
	}
	if wsfiles.IsSensitivePath(resolvedAbs, elloHomes) {
		return resolvedWorkbenchFile{}, errno.WorkspacePathForbidden.WithMessage("Access to sensitive credential, key, or control-plane file is forbidden.")
	}
	if err := statRegularFileInWorkbenchRoot(matchedRoot.Dir, relPosix, rawPath); err != nil {
		return resolvedWorkbenchFile{}, err
	}
	if requireHTML {
		ext := strings.ToLower(filepath.Ext(resolvedAbs))
		if ext != ".html" && ext != ".htm" {
			return resolvedWorkbenchFile{}, errno.WorkspacePathForbidden.WithMessage("Local browser open only permits .html/.htm files.")
		}
	}
	return resolvedWorkbenchFile{
		AbsPath:  resolvedAbs,
		RelPosix: relPosix,
		Root:     matchedRoot,
	}, nil
}

func decodeAndValidateWorkbenchRawPath(rawPath string) (string, error) {
	cleaned := strings.TrimSpace(rawPath)
	if cleaned == "" || strings.ContainsRune(cleaned, '\x00') {
		return "", errno.WorkspacePathForbidden.WithMessage("Target path must not be empty or contain null bytes.")
	}
	if strings.HasPrefix(strings.ToLower(cleaned), "file://") {
		decoded, err := netguard.ValidateFileURI(cleaned)
		if err != nil {
			return "", errno.WorkspacePathForbidden.WithMessage(err.Error())
		}
		cleaned = filepath.FromSlash(decoded)
	}
	if cleaned == "~" || strings.HasPrefix(cleaned, "~/") || strings.HasPrefix(cleaned, `~\`) {
		for _, seg := range strings.Split(strings.ReplaceAll(cleaned, `\`, "/"), "/") {
			if seg == ".." {
				return "", errno.WorkspacePathForbidden.WithMessage("Parent traversal ('..') is forbidden.")
			}
		}
		home, hErr := os.UserHomeDir()
		if hErr != nil || strings.TrimSpace(home) == "" {
			return "", errno.WorkspacePathForbidden.WithMessage("Cannot expand home directory for '~/' path.")
		}
		if cleaned == "~" {
			cleaned = home
		} else {
			cleaned = filepath.Join(home, filepath.FromSlash(cleaned[2:]))
		}
	}
	if safefs.HasExtendedOrNTPrefix(cleaned) || safefs.IsUNCPath(cleaned) ||
		safefs.IsWindowsDriveRelative(cleaned) || wsgit.IsWindowsRootRelative(cleaned) ||
		safefs.HasNTFSADS(cleaned) {
		return "", errno.WorkspacePathForbidden.WithMessage("Unsafe local path syntax is forbidden.")
	}
	return cleaned, nil
}

func collectExistingWorkbenchRoots(roots []workbenchFileRoot) []workbenchFileRoot {
	out := make([]workbenchFileRoot, 0, len(roots))
	for _, r := range roots {
		if r.Dir == "" {
			continue
		}
		if rr, err := wsfiles.ResolveRootReal(r.Dir); err == nil {
			r.Dir = rr
			out = append(out, r)
		}
	}
	return out
}

func statRegularFileInWorkbenchRoot(matchedRoot, relPosix, rawPath string) error {
	osRoot, err := wsfiles.OpenSafeRoot(matchedRoot)
	if err != nil {
		return errno.WorkspacePathForbidden.WithMessage(err.Error())
	}
	defer func() { _ = osRoot.Close() }()

	fi, statErr := osRoot.Stat(relPosix)
	if statErr != nil {
		if errors.Is(statErr, os.ErrNotExist) {
			return errno.NotFound.WithMessage("File not found.").
				WithDetails(map[string]string{"entity": "workspace_file", "entity_id": rawPath})
		}
		return errno.WorkspacePathForbidden.WithMessage(statErr.Error())
	}
	if !fi.Mode().IsRegular() {
		return errno.WorkspacePathForbidden.WithMessage("Target path must be a regular file.")
	}
	return nil
}

func matchRelWorkbenchRoot(cleaned string, realRoots []workbenchFileRoot) (workbenchFileRoot, string) {
	relPosix := strings.TrimPrefix(strings.ReplaceAll(cleaned, `\`, "/"), "./")
	for _, r := range realRoots {
		if _, err := os.Lstat(filepath.Join(r.Dir, filepath.FromSlash(relPosix))); err == nil {
			return r, relPosix
		}
	}
	return realRoots[0], relPosix
}

func (s *Service) matchAbsWorkbenchFileRoot(
	ctx context.Context,
	caller CallerScope,
	cleaned string,
	primaryRoots []workbenchFileRoot,
	requireHTML bool,
) (workbenchFileRoot, string, error) {
	norm := filepath.ToSlash(cleaned)
	for _, seg := range strings.Split(norm, "/") {
		if seg == ".." {
			return workbenchFileRoot{}, "", errno.WorkspacePathForbidden.WithMessage("Parent traversal ('..') is forbidden.")
		}
	}
	cleanAbs := filepath.Clean(cleaned)
	if root, rel, ok := matchCleanAbsAgainstWorkbenchRoots(cleanAbs, primaryRoots); ok {
		return root, rel, nil
	}
	// Canonicalize the parent directory so Windows 8.3 short paths (e.g.
	// RUNNER~1) and macOS /var -> /private/var symlinks align with realRoots,
	// while keeping leaf & intermediate symlink/junction enforcement in
	// wsgit.ResolveContainedPathStrict.
	parentDir := filepath.Dir(cleanAbs)
	leaf := filepath.Base(cleanAbs)
	var parentReal string
	if parentDir != cleanAbs && leaf != "" && leaf != "." && leaf != ".." {
		if pr, err := wsgit.CanonicalizePath(parentDir); err == nil {
			parentReal = pr
			if root, rel, ok := matchParentAndLeafAgainstWorkbenchRoots(parentReal, leaf, primaryRoots); ok {
				return root, rel, nil
			}
		}
	}

	if collabRoot, collabRel, ok, err := s.matchManagedCollabAbsPath(ctx, caller, cleanAbs, parentReal, leaf, requireHTML); err != nil {
		return workbenchFileRoot{}, "", err
	} else if ok {
		return collabRoot, collabRel, nil
	}
	return workbenchFileRoot{}, "", errno.WorkspacePathForbidden.WithMessage("Path escapes authorized workspace or scratch boundary.")
}

func (s *Service) matchManagedCollabAbsPath(
	ctx context.Context,
	caller CallerScope,
	cleanAbs, parentReal, leaf string,
	requireHTML bool,
) (workbenchFileRoot, string, bool, error) {
	homeReal, err := wsfiles.ResolveRootReal(s.elloHome)
	if err != nil {
		return workbenchFileRoot{}, "", false, nil
	}
	var candidateRel string
	if wsgit.IsWithinRoot(homeReal, cleanAbs) {
		if rel, rErr := filepath.Rel(homeReal, cleanAbs); rErr == nil && rel != "." && rel != "" {
			candidateRel = filepath.ToSlash(rel)
		}
	}
	if candidateRel == "" && parentReal != "" && leaf != "" && wsgit.IsWithinRoot(homeReal, parentReal) {
		if pRel, rErr := filepath.Rel(homeReal, parentReal); rErr == nil {
			if pRel == "." || pRel == "" {
				candidateRel = leaf
			} else {
				candidateRel = filepath.ToSlash(pRel) + "/" + leaf
			}
		}
	}
	if candidateRel == "" {
		return workbenchFileRoot{}, "", false, nil
	}
	segs := strings.Split(candidateRel, "/")
	caseFold := runtime.GOOS == "darwin" || runtime.GOOS == "windows"
	eq := func(a, b string) bool {
		if caseFold {
			return strings.EqualFold(a, b)
		}
		return a == b
	}

	// Same-instance cross-Bot read-only access to bots/<bot_id>/workspace/<rel>.
	if len(segs) >= 4 && eq(segs[0], "bots") && eq(segs[2], "workspace") {
		botID, vErr := wsfiles.ValidateSafeScopeID(segs[1], "bot_id")
		if vErr != nil {
			return workbenchFileRoot{}, "", false, errno.WorkspacePathForbidden.WithMessage(vErr.Error())
		}
		if botID != caller.BotID {
			if bErr := s.verifyManagedBotExists(ctx, botID); bErr != nil {
				return workbenchFileRoot{}, "", false, bErr
			}
		}
		wsDir, dErr := s.resolveManagedElloSubdir("bots", botID, "workspace", false)
		if dErr != nil {
			return workbenchFileRoot{}, "", false, dErr
		}
		realWS, rErr := wsfiles.ResolveRootReal(wsDir)
		if rErr != nil {
			return workbenchFileRoot{}, "", false, errno.NotFound.WithMessage("File not found.")
		}
		return workbenchFileRoot{
			Kind:           wsfiles.FileScopeRootBotWorkspace,
			ID:             botID,
			Dir:            realWS,
			ReadOnly:       botID != caller.BotID,
			AllowLocalHTML: true,
		}, strings.Join(segs[3:], "/"), true, nil
	}

	// Shared WorkItem artifacts: items/<item_id>/artifacts/<rel>.
	if len(segs) >= 4 && eq(segs[0], "items") && eq(segs[2], "artifacts") {
		itemID, vErr := wsfiles.ValidateSafeScopeID(segs[1], "item_id")
		if vErr != nil {
			return workbenchFileRoot{}, "", false, errno.WorkspacePathForbidden.WithMessage(vErr.Error())
		}
		if iErr := s.assertManagedWorkItemReadable(ctx, caller, itemID); iErr != nil {
			return workbenchFileRoot{}, "", false, iErr
		}
		artDir, dErr := s.resolveManagedElloSubdir("items", itemID, "artifacts", false)
		if dErr != nil {
			return workbenchFileRoot{}, "", false, dErr
		}
		realArt, rErr := wsfiles.ResolveRootReal(artDir)
		if rErr != nil {
			return workbenchFileRoot{}, "", false, errno.NotFound.WithMessage("File not found.")
		}
		return workbenchFileRoot{
			Kind:           wsfiles.FileScopeRootItemArtifacts,
			ID:             itemID,
			Dir:            realArt,
			ReadOnly:       true,
			AllowLocalHTML: true,
		}, strings.Join(segs[3:], "/"), true, nil
	}

	// Compatible WorkItem attachments directory for non-HTML file preview: attachments/<item_id>/<rel>.
	if !requireHTML && len(segs) >= 3 && eq(segs[0], "attachments") {
		itemID, vErr := wsfiles.ValidateSafeScopeID(segs[1], "item_id")
		if vErr != nil {
			return workbenchFileRoot{}, "", false, errno.WorkspacePathForbidden.WithMessage(vErr.Error())
		}
		if iErr := s.assertManagedWorkItemReadable(ctx, caller, itemID); iErr != nil {
			return workbenchFileRoot{}, "", false, iErr
		}
		attDir, dErr := s.resolveManagedElloSubdir("attachments", itemID, "", false)
		if dErr != nil {
			return workbenchFileRoot{}, "", false, dErr
		}
		realAtt, rErr := wsfiles.ResolveRootReal(attDir)
		if rErr != nil {
			return workbenchFileRoot{}, "", false, errno.NotFound.WithMessage("File not found.")
		}
		return workbenchFileRoot{
			Kind:           wsfiles.FileScopeRootItemArtifacts,
			ID:             itemID,
			Dir:            realAtt,
			ReadOnly:       true,
			AllowLocalHTML: false,
		}, strings.Join(segs[2:], "/"), true, nil
	}

	return workbenchFileRoot{}, "", false, nil
}

func matchCleanAbsAgainstWorkbenchRoots(cleanAbs string, realRoots []workbenchFileRoot) (workbenchFileRoot, string, bool) {
	for _, r := range realRoots {
		if !wsgit.IsWithinRoot(r.Dir, cleanAbs) {
			continue
		}
		rel, err := filepath.Rel(r.Dir, cleanAbs)
		if err == nil && rel != "." && rel != "" {
			return r, filepath.ToSlash(rel), true
		}
	}
	return workbenchFileRoot{}, "", false
}

func matchParentAndLeafAgainstWorkbenchRoots(parentReal, leaf string, realRoots []workbenchFileRoot) (workbenchFileRoot, string, bool) {
	for _, r := range realRoots {
		if !wsgit.IsWithinRoot(r.Dir, parentReal) {
			continue
		}
		parentRel, err := filepath.Rel(r.Dir, parentReal)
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
	return workbenchFileRoot{}, "", false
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
