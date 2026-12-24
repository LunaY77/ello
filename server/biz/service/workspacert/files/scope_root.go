package files

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"

	"gorm.io/gorm"

	"github.com/LunaY77/ello/server/biz/dal"
	wsgit "github.com/LunaY77/ello/server/biz/service/workspace/git"
	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/safefs"
)

// FileScopeRootKind identifies one of the four managed file-scope root kinds
// used across workspace file reads and workbench previews.
type FileScopeRootKind string

// Canonical file-scope root kinds.
const (
	FileScopeRootWorktree       FileScopeRootKind = "worktree"
	FileScopeRootBotWorkspace   FileScopeRootKind = "bot_workspace"
	FileScopeRootItemArtifacts  FileScopeRootKind = "item_artifacts"
	FileScopeRootSessionScratch FileScopeRootKind = "session_scratch"
)

// Virtual worktree identifier prefixes accepted by public read/tree/search routes.
const (
	VirtualPrefixBotWorkspace   = "botws_"
	VirtualPrefixItemArtifacts  = "item_"
	VirtualPrefixSessionScratch = "scratch_"
)

// FileScopeRoot uniquely identifies a managed file root by kind and entity ID.
type FileScopeRoot struct {
	Kind FileScopeRootKind
	ID   string
}

// CanonicalPrefix returns the explicit "<kind>:<id>" root prefix.
func (r FileScopeRoot) CanonicalPrefix() string {
	return string(r.Kind) + ":" + r.ID
}

// VirtualWorktreeID returns the route identifier used in /v1/worktrees/:id/*.
func (r FileScopeRoot) VirtualWorktreeID() string {
	switch r.Kind {
	case FileScopeRootBotWorkspace:
		return VirtualPrefixBotWorkspace + r.ID
	case FileScopeRootItemArtifacts:
		return VirtualPrefixItemArtifacts + r.ID
	case FileScopeRootSessionScratch:
		return VirtualPrefixSessionScratch + r.ID
	default:
		return r.ID
	}
}

// FormatScopedPath returns "<kind>:<id>/<relPosix>" for explicit cross-end resolution.
func (r FileScopeRoot) FormatScopedPath(relPosix string) string {
	clean := strings.TrimPrefix(strings.ReplaceAll(strings.TrimSpace(relPosix), `\`, "/"), "/")
	if clean == "" {
		return r.CanonicalPrefix()
	}
	return r.CanonicalPrefix() + "/" + clean
}

// IsReadOnlyVirtual reports whether this root is a read-only virtual scope
// (bot_workspace, item_artifacts, or session_scratch) on public file routes.
func (r FileScopeRoot) IsReadOnlyVirtual() bool {
	return r.Kind != FileScopeRootWorktree
}

var safeScopeIDRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)

// ValidateSafeScopeID verifies that raw is a single flat identifier safe for
// constructing managed paths inside ELLO_HOME without traversal, ADS, or
// Windows reserved device names.
func ValidateSafeScopeID(raw, label string) (string, error) {
	id := strings.TrimSpace(raw)
	if id == "" || id == "." || id == ".." || !safeScopeIDRe.MatchString(id) {
		return "", errno.InvalidWorkspacePath.WithMessage(
			fmt.Sprintf("Invalid %s %q.", label, raw),
		).WithDetails(map[string]string{"label": label, "value": raw})
	}
	if safefs.HasTrailingDotOrSpace(id) || safefs.IsWindowsReservedDeviceName(id) || strings.ContainsRune(id, ':') {
		return "", errno.HardBlockedL3.WithMessage(
			fmt.Sprintf("Forbidden %s segment %q.", label, raw),
		).WithDetails(map[string]string{"label": label, "value": raw})
	}
	return id, nil
}

// ParseFileScopeRootID parses either a canonical "<kind>:<id>" scope root,
// a virtual route ID ("botws_<id>", "item_<id>", "scratch_<id>"), or a plain
// worktree identifier.
func ParseFileScopeRootID(raw string) (FileScopeRoot, bool, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return FileScopeRoot{}, false, errno.ValidationError.WithMessage("worktree_id must not be empty.")
	}
	if kind, id, ok := splitCanonicalScopePrefix(trimmed); ok {
		safeID, err := ValidateSafeScopeID(id, string(kind)+"_id")
		if err != nil {
			return FileScopeRoot{}, true, err
		}
		return FileScopeRoot{Kind: kind, ID: safeID}, true, nil
	}
	switch {
	case strings.HasPrefix(trimmed, VirtualPrefixBotWorkspace):
		safeID, err := ValidateSafeScopeID(strings.TrimPrefix(trimmed, VirtualPrefixBotWorkspace), "bot_id")
		if err != nil {
			return FileScopeRoot{}, true, err
		}
		return FileScopeRoot{Kind: FileScopeRootBotWorkspace, ID: safeID}, true, nil
	case strings.HasPrefix(trimmed, VirtualPrefixItemArtifacts):
		safeID, err := ValidateSafeScopeID(strings.TrimPrefix(trimmed, VirtualPrefixItemArtifacts), "item_id")
		if err != nil {
			return FileScopeRoot{}, true, err
		}
		return FileScopeRoot{Kind: FileScopeRootItemArtifacts, ID: safeID}, true, nil
	case strings.HasPrefix(trimmed, VirtualPrefixSessionScratch):
		safeID, err := ValidateSafeScopeID(strings.TrimPrefix(trimmed, VirtualPrefixSessionScratch), "session_id")
		if err != nil {
			return FileScopeRoot{}, true, err
		}
		return FileScopeRoot{Kind: FileScopeRootSessionScratch, ID: safeID}, true, nil
	default:
		return FileScopeRoot{Kind: FileScopeRootWorktree, ID: trimmed}, false, nil
	}
}

// ParseExplicitScopedFilePath parses an explicit scoped file path of the form
// "<kind>:<id>/<rel_path>" for worktree, bot_workspace, item_artifacts, or
// session_scratch. Plain relative or absolute paths return ok=false, err=nil.
func ParseExplicitScopedFilePath(raw string) (FileScopeRoot, string, bool, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return FileScopeRoot{}, "", false, nil
	}
	norm := strings.ReplaceAll(trimmed, `\`, "/")
	colon := strings.IndexByte(norm, ':')
	if colon <= 1 {
		return FileScopeRoot{}, "", false, nil
	}
	var kind FileScopeRootKind
	switch norm[:colon] {
	case string(FileScopeRootWorktree):
		kind = FileScopeRootWorktree
	case string(FileScopeRootBotWorkspace):
		kind = FileScopeRootBotWorkspace
	case string(FileScopeRootItemArtifacts):
		kind = FileScopeRootItemArtifacts
	case string(FileScopeRootSessionScratch):
		kind = FileScopeRootSessionScratch
	default:
		return FileScopeRoot{}, "", false, nil
	}
	rest := norm[colon+1:]
	slash := strings.IndexByte(rest, '/')
	if slash <= 0 || slash >= len(rest)-1 {
		return FileScopeRoot{}, "", true, errno.InvalidWorkspacePath.WithMessage(
			fmt.Sprintf("Scoped file path %q must use '<kind>:<id>/<relative_path>' format.", raw),
		)
	}
	idPart := rest[:slash]
	relPart := strings.TrimPrefix(rest[slash+1:], "./")
	safeID, err := ValidateSafeScopeID(idPart, string(kind)+"_id")
	if err != nil {
		return FileScopeRoot{}, "", true, err
	}
	if strings.TrimSpace(relPart) == "" {
		return FileScopeRoot{}, "", true, errno.InvalidWorkspacePath.WithMessage("Scoped file relative path must not be empty.")
	}
	return FileScopeRoot{Kind: kind, ID: safeID}, relPart, true, nil
}

func splitCanonicalScopePrefix(raw string) (FileScopeRootKind, string, bool) {
	for _, kind := range []FileScopeRootKind{
		FileScopeRootWorktree,
		FileScopeRootBotWorkspace,
		FileScopeRootItemArtifacts,
		FileScopeRootSessionScratch,
	} {
		prefix := string(kind) + ":"
		if strings.HasPrefix(raw, prefix) {
			return kind, strings.TrimPrefix(raw, prefix), true
		}
	}
	return "", "", false
}

// ResolveDefaultElloHome resolves the effective ELLO_HOME directory using an
// explicit override first, then ELLO_DATA_DIR / ELLO_HOME, and finally ~/.ello.
func ResolveDefaultElloHome(explicit string) string {
	if trimmed := strings.TrimSpace(explicit); trimmed != "" {
		return filepath.Clean(trimmed)
	}
	if envData := strings.TrimSpace(os.Getenv("ELLO_DATA_DIR")); envData != "" {
		return filepath.Clean(envData)
	}
	if envHome := strings.TrimSpace(os.Getenv("ELLO_HOME")); envHome != "" {
		return filepath.Clean(envHome)
	}
	if home, err := os.UserHomeDir(); err == nil && strings.TrimSpace(home) != "" {
		return filepath.Join(home, ".ello")
	}
	return ""
}

// CollectSensitiveElloHomes returns a deduplicated list of candidate ELLO_HOME
// directories (explicit config, ELLO_DATA_DIR, ELLO_HOME, and ~/.ello) used to
// enforce control-plane exclusion rules consistently.
func CollectSensitiveElloHomes(explicit string) []string {
	candidates := make([]string, 0, 4)
	seen := make(map[string]struct{}, 4)
	add := func(raw string) {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			return
		}
		cleaned := filepath.Clean(safefs.StripExtendedPrefix(trimmed))
		key := wsgit.NormPathKey(cleaned)
		if _, dup := seen[key]; !dup {
			seen[key] = struct{}{}
			candidates = append(candidates, cleaned)
		}
		if realHome, err := wsgit.CanonicalizePath(cleaned); err == nil && realHome != "" {
			realKey := wsgit.NormPathKey(realHome)
			if _, dup := seen[realKey]; !dup {
				seen[realKey] = struct{}{}
				candidates = append(candidates, realHome)
			}
		}
	}
	add(explicit)
	add(os.Getenv("ELLO_DATA_DIR"))
	add(os.Getenv("ELLO_HOME"))
	if home, err := os.UserHomeDir(); err == nil && strings.TrimSpace(home) != "" {
		add(filepath.Join(home, ".ello"))
	}
	return candidates
}

// Sensitive directory and file blacklist kept aligned with Electron's local
// preview and IPC guards so credentials and control-plane state are never read.
var sensitiveDirSegments = map[string]struct{}{
	".ssh":      {},
	".gnupg":    {},
	".aws":      {},
	".kube":     {},
	".docker":   {},
	".secrets":  {},
	"keychain":  {},
	"keychains": {},
}

var sensitiveExactNames = map[string]struct{}{
	".npmrc":               {},
	".pypirc":              {},
	".netrc":               {},
	".git-credentials":     {},
	".htpasswd":            {},
	"api.token":            {},
	"connector.key":        {},
	"server_identity.json": {},
	"shadow":               {},
	"passwd":               {},
	"sudoers":              {},
}

var sensitiveFileExts = map[string]struct{}{
	".pem":         {},
	".key":         {},
	".p12":         {},
	".pfx":         {},
	".jks":         {},
	".keystore":    {},
	".kdbx":        {},
	".keychain":    {},
	".keychain-db": {},
}

var sensitiveTokenPattern = regexp.MustCompile(`(?i)(?:^|[._-])(?:id_rsa|id_ed25519|id_dsa|id_ecdsa|master\.key|private[_-]?key)(?:[._-]|$)`)

// IsSensitivePath reports whether targetPath (lexical or canonical) refers to
// a forbidden credential directory, secret file (.env*, *.pem, *.key, Keychain),
// or ELLO_HOME control-plane asset (ello.db*, api.token, connector.key,
// server_identity.json, or <ELLO_HOME>/run/).
func IsSensitivePath(targetPath string, elloHomes []string) bool {
	trimmed := strings.TrimSpace(targetPath)
	if trimmed == "" {
		return false
	}
	stripped := safefs.StripExtendedPrefix(trimmed)
	slashed := strings.ReplaceAll(stripped, `\`, "/")
	segments := strings.Split(slashed, "/")
	var nonEmpty []string
	for _, seg := range segments {
		if seg == "" || seg == "." {
			continue
		}
		nonEmpty = append(nonEmpty, seg)
		if _, blocked := sensitiveDirSegments[strings.ToLower(seg)]; blocked {
			return true
		}
	}
	if len(nonEmpty) > 0 {
		if isSensitiveBaseName(nonEmpty[len(nonEmpty)-1]) {
			return true
		}
	}
	if isUnderElloRunDir(stripped, elloHomes) {
		return true
	}
	return false
}

func isSensitiveBaseName(base string) bool {
	lower := strings.ToLower(strings.TrimSpace(base))
	if lower == "" {
		return false
	}
	if strings.HasPrefix(lower, ".env") {
		return true
	}
	if lower == "ello.db" || strings.HasPrefix(lower, "ello.db-") || strings.HasPrefix(lower, "ello.db.") {
		return true
	}
	if _, exact := sensitiveExactNames[lower]; exact {
		return true
	}
	if ext := strings.ToLower(filepath.Ext(lower)); ext != "" {
		if _, blockedExt := sensitiveFileExts[ext]; blockedExt {
			return true
		}
	}
	return sensitiveTokenPattern.MatchString(lower)
}

func isUnderElloRunDir(strippedPath string, elloHomes []string) bool {
	if len(elloHomes) == 0 || !filepath.IsAbs(strippedPath) {
		return false
	}
	cleanTarget := filepath.Clean(strippedPath)
	for _, home := range elloHomes {
		if strings.TrimSpace(home) == "" {
			continue
		}
		cleanHome := filepath.Clean(safefs.StripExtendedPrefix(home))
		if !wsgit.IsWithinRoot(cleanHome, cleanTarget) {
			continue
		}
		rel, err := filepath.Rel(wsgit.NormPathKey(cleanHome), wsgit.NormPathKey(cleanTarget))
		if err != nil {
			continue
		}
		if rel == "." || rel == "" {
			return true
		}
		segs := strings.Split(filepath.ToSlash(rel), "/")
		if len(segs) > 0 && strings.EqualFold(segs[0], "run") {
			return true
		}
	}
	return false
}

// IsManagedLocalHTMLRootUnderHome verifies whether canonical realRoot inside
// canonical realHome belongs to one of the three explicitly allowed managed
// ELLO_HOME local HTML preview subtrees:
//   - <realHome>/worktrees/<project_id>/<worktree_dir>[/...]
//   - <realHome>/bots/<bot_id>/workspace[/...]
//   - <realHome>/items/<item_id>/artifacts[/...]
func IsManagedLocalHTMLRootUnderHome(realHome, realRoot string) (FileScopeRootKind, bool) {
	if realHome == "" || realRoot == "" || !wsgit.IsWithinRoot(realHome, realRoot) {
		return "", false
	}
	rel, err := filepath.Rel(wsgit.NormPathKey(realHome), wsgit.NormPathKey(realRoot))
	if err != nil || rel == "" || rel == "." {
		return "", false
	}
	segs := strings.Split(filepath.ToSlash(rel), "/")
	if len(segs) < 3 {
		return "", false
	}
	for _, seg := range segs {
		if seg == "" || seg == "." || seg == ".." || strings.EqualFold(seg, ".ello") {
			return "", false
		}
		if _, blocked := sensitiveDirSegments[strings.ToLower(seg)]; blocked {
			return "", false
		}
	}
	caseFold := runtime.GOOS == "darwin" || runtime.GOOS == "windows"
	eq := func(a, b string) bool {
		if caseFold {
			return strings.EqualFold(a, b)
		}
		return a == b
	}
	switch {
	case eq(segs[0], "worktrees"):
		return FileScopeRootWorktree, true
	case eq(segs[0], "bots") && eq(segs[2], "workspace"):
		if _, err := ValidateSafeScopeID(segs[1], "bot_id"); err != nil {
			return "", false
		}
		return FileScopeRootBotWorkspace, true
	case eq(segs[0], "items") && eq(segs[2], "artifacts"):
		if _, err := ValidateSafeScopeID(segs[1], "item_id"); err != nil {
			return "", false
		}
		return FileScopeRootItemArtifacts, true
	default:
		return "", false
	}
}

type resolvedFileScope struct {
	Root     FileScopeRoot
	Dirs     []string
	ReadOnly bool
}

func resolveFileScopeDirs(
	ctx context.Context,
	db *dal.DBPair,
	elloHome string,
	rawScopeID string,
) (resolvedFileScope, error) {
	parsed, _, err := ParseFileScopeRootID(rawScopeID)
	if err != nil {
		return resolvedFileScope{}, err
	}
	if parsed.Kind == FileScopeRootWorktree {
		if db == nil {
			return resolvedFileScope{}, errno.ResourceNotFound.WithMessage("Worktree not found.").
				WithDetails(map[string]string{"entity": "worktree", "entity_id": parsed.ID})
		}
		w := db.ReaderQuery.Worktree
		row, wErr := w.WithContext(ctx).Where(w.ID.Eq(parsed.ID)).First()
		if wErr != nil {
			if errors.Is(wErr, gorm.ErrRecordNotFound) {
				return resolvedFileScope{}, errno.ResourceNotFound.WithMessage("Worktree not found.").
					WithDetails(map[string]string{"entity": "worktree", "entity_id": parsed.ID})
			}
			return resolvedFileScope{}, fmt.Errorf("load worktree %q: %w", parsed.ID, wErr)
		}
		return resolvedFileScope{
			Root:     parsed,
			Dirs:     []string{row.Path},
			ReadOnly: false,
		}, nil
	}

	homeDir := ResolveDefaultElloHome(elloHome)
	if homeDir == "" {
		return resolvedFileScope{}, errno.ResourceNotFound.WithMessage("Ello home directory is not configured.")
	}
	homeReal, err := ResolveRootReal(homeDir)
	if err != nil {
		return resolvedFileScope{}, errno.ResourceNotFound.WithMessage("Ello home directory not found.").
			WithDetails(map[string]string{"entity": string(parsed.Kind), "entity_id": parsed.ID})
	}

	switch parsed.Kind {
	case FileScopeRootBotWorkspace:
		if db != nil {
			botQ := db.ReaderQuery.Bot
			if _, bErr := botQ.WithContext(ctx).Where(botQ.ID.Eq(parsed.ID)).First(); bErr != nil {
				if errors.Is(bErr, gorm.ErrRecordNotFound) {
					return resolvedFileScope{}, errno.ResourceNotFound.WithMessage("Bot workspace not found.").
						WithDetails(map[string]string{"entity": "bot", "entity_id": parsed.ID})
				}
				return resolvedFileScope{}, fmt.Errorf("load bot %q: %w", parsed.ID, bErr)
			}
		}
		wsDir, cErr := verifyContainedManagedDir(homeReal, filepath.Join(homeReal, "bots", parsed.ID, "workspace"))
		if cErr != nil {
			return resolvedFileScope{}, cErr
		}
		return resolvedFileScope{
			Root:     parsed,
			Dirs:     []string{wsDir},
			ReadOnly: true,
		}, nil

	case FileScopeRootItemArtifacts:
		if db != nil {
			itemQ := db.ReaderQuery.WorkItem
			if _, iErr := itemQ.WithContext(ctx).Where(itemQ.ID.Eq(parsed.ID)).First(); iErr != nil {
				if errors.Is(iErr, gorm.ErrRecordNotFound) {
					return resolvedFileScope{}, errno.ResourceNotFound.WithMessage("Work item artifacts not found.").
						WithDetails(map[string]string{"entity": "work_item", "entity_id": parsed.ID})
				}
				return resolvedFileScope{}, fmt.Errorf("load work item %q: %w", parsed.ID, iErr)
			}
		}
		artDir, aErr := verifyContainedManagedDir(homeReal, filepath.Join(homeReal, "items", parsed.ID, "artifacts"))
		if aErr != nil {
			return resolvedFileScope{}, aErr
		}
		attDir, attErr := verifyContainedManagedDir(homeReal, filepath.Join(homeReal, "attachments", parsed.ID))
		if attErr != nil {
			return resolvedFileScope{}, attErr
		}
		return resolvedFileScope{
			Root:     parsed,
			Dirs:     []string{artDir, attDir},
			ReadOnly: true,
		}, nil

	case FileScopeRootSessionScratch:
		if db != nil {
			sessQ := db.ReaderQuery.Session
			if _, sErr := sessQ.WithContext(ctx).Where(sessQ.ID.Eq(parsed.ID)).First(); sErr != nil {
				if errors.Is(sErr, gorm.ErrRecordNotFound) {
					return resolvedFileScope{}, errno.ResourceNotFound.WithMessage("Session scratch directory not found.").
						WithDetails(map[string]string{"entity": "session", "entity_id": parsed.ID})
				}
				return resolvedFileScope{}, fmt.Errorf("load session %q: %w", parsed.ID, sErr)
			}
		}
		scratchDir := safefs.ScratchDirFor(homeReal, parsed.ID)
		verifiedScratch, sErr := verifyContainedManagedDir(homeReal, scratchDir)
		if sErr != nil {
			return resolvedFileScope{}, sErr
		}
		return resolvedFileScope{
			Root:     parsed,
			Dirs:     []string{verifiedScratch},
			ReadOnly: true,
		}, nil
	default:
		return resolvedFileScope{}, errno.InvalidWorkspacePath.WithMessage("Unsupported file scope root.")
	}
}

// verifyContainedManagedDir checks that every existing component from homeReal
// down to candidateDir is neither a symlink/NTFS junction nor escapes homeReal.
// Non-existent trailing directories are permitted so callers can distinguish
// an uninitialized workspace/artifacts folder from a security violation.
func verifyContainedManagedDir(homeReal, candidateDir string) (string, error) {
	if candidateDir == "" || !wsgit.IsWithinRoot(homeReal, candidateDir) {
		return "", errno.HardBlockedL3.WithMessage("Managed scope root escapes ELLO_HOME boundary.")
	}
	rel, err := filepath.Rel(homeReal, candidateDir)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", errno.HardBlockedL3.WithMessage("Managed scope root escapes ELLO_HOME boundary.")
	}
	cur := homeReal
	for _, seg := range strings.Split(filepath.ToSlash(rel), "/") {
		cur = filepath.Join(cur, seg)
		isLink, lErr := safefs.IsSymlinkOrReparsePoint(cur)
		if lErr != nil {
			if errors.Is(lErr, os.ErrNotExist) {
				return candidateDir, nil
			}
			return "", errno.HardBlockedL3.WithMessage("Failed to inspect managed scope root.").WithCause(lErr)
		}
		if isLink {
			return "", errno.HardBlockedL3.WithMessage("Managed scope root must not traverse symlinks or NTFS junctions.")
		}
	}
	realDir, rErr := wsgit.CanonicalizePath(candidateDir)
	if rErr != nil {
		return "", errno.HardBlockedL3.WithMessage("Failed to canonicalize managed scope root.").WithCause(rErr)
	}
	if !wsgit.IsWithinRoot(homeReal, realDir) {
		return "", errno.HardBlockedL3.WithMessage("Managed scope root escapes ELLO_HOME boundary.")
	}
	return realDir, nil
}
