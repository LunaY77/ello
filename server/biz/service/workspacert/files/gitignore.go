package files

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"time"

	ignore "github.com/sabhiram/go-gitignore"
)

// In-memory .gitignore evaluator backed by github.com/sabhiram/go-gitignore.

// IgnoreCandidate pairs a slash-separated workspace relative path with its directory flag.
type IgnoreCandidate struct {
	RelPosix string
	IsDir    bool
}

// ignoreEvaluator caches parsed root-to-directory .gitignore chains (plus
// .git/info/exclude) for an entire tree or search traversal, eliminating the
// per-directory `git check-ignore` subprocess storm while honoring nested
// negation rules and directory-only patterns.
type ignoreEvaluator struct {
	osRoot       *os.Root
	excludeLines []string
	rawDirLines  map[string][]string
	compiled     map[string]*ignore.GitIgnore
}

func newIgnoreEvaluator(rootReal string) *ignoreEvaluator {
	osRoot, err := os.OpenRoot(rootReal)
	if err != nil {
		return nil
	}
	return &ignoreEvaluator{
		osRoot:       osRoot,
		excludeLines: readGitInfoExcludeLines(rootReal),
		rawDirLines:  make(map[string][]string, 16),
		compiled:     make(map[string]*ignore.GitIgnore, 16),
	}
}

// close releases the underlying os.Root directory handle.
func (e *ignoreEvaluator) close() {
	if e != nil && e.osRoot != nil {
		_ = e.osRoot.Close()
	}
}

// IsIgnored reports whether relPosix (a slash-separated path under rootReal)
// matches any applicable .git/info/exclude or ancestor .gitignore rule.
func (e *ignoreEvaluator) IsIgnored(relPosix string, isDir bool) bool {
	if e == nil || relPosix == "" {
		return false
	}
	parentRel := ""
	if idx := strings.LastIndex(relPosix, "/"); idx >= 0 {
		parentRel = relPosix[:idx]
	}
	matcher := e.matcherForDir(parentRel)
	if matcher == nil {
		return false
	}
	probe := relPosix
	if isDir {
		probe += "/"
	}
	return matcher.MatchesPath(probe)
}

func (e *ignoreEvaluator) matcherForDir(relDir string) *ignore.GitIgnore {
	if m, ok := e.compiled[relDir]; ok {
		return m
	}
	chain := []string{""}
	if relDir != "" {
		prefix := ""
		for _, part := range strings.Split(relDir, "/") {
			if prefix == "" {
				prefix = part
			} else {
				prefix += "/" + part
			}
			chain = append(chain, prefix)
		}
	}
	allLines := make([]string, 0, len(e.excludeLines)+16)
	allLines = append(allLines, e.excludeLines...)
	for _, dir := range chain {
		lines := e.loadDirLines(dir)
		if dir == "" {
			allLines = append(allLines, lines...)
		} else {
			allLines = append(allLines, scopeGitignoreLines(dir, lines)...)
		}
	}
	if len(allLines) == 0 {
		e.compiled[relDir] = nil
		return nil
	}
	m := ignore.CompileIgnoreLines(allLines...)
	e.compiled[relDir] = m
	return m
}

func (e *ignoreEvaluator) loadDirLines(relDir string) []string {
	if cached, ok := e.rawDirLines[relDir]; ok {
		return cached
	}
	fileRel := ".gitignore"
	if relDir != "" {
		fileRel = relDir + "/.gitignore"
	}
	raw, err := e.osRoot.ReadFile(fileRel)
	if err != nil {
		e.rawDirLines[relDir] = nil
		return nil
	}
	lines := strings.Split(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n")
	e.rawDirLines[relDir] = lines
	return lines
}

// scopeGitignoreLines rewrites lines from <dir>/.gitignore into root-relative
// patterns so a single compiled GitIgnore preserves cross-level negation
// semantics (e.g. root `*.log` overridden by `sub/.gitignore` `!keep.log`).
func scopeGitignoreLines(dir string, lines []string) []string {
	out := make([]string, 0, len(lines)*2)
	for _, rawLine := range lines {
		line := strings.TrimRight(rawLine, "\r\n")
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		negPrefix := ""
		body := line
		if strings.HasPrefix(body, "!") {
			negPrefix = "!"
			body = body[1:]
		}
		if body == "" {
			continue
		}
		bodyWithoutTrailSlash := strings.TrimSuffix(body, "/")
		if strings.HasPrefix(body, "/") || strings.ContainsRune(bodyWithoutTrailSlash, '/') {
			out = append(out, negPrefix+"/"+dir+"/"+strings.TrimPrefix(body, "/"))
			continue
		}
		out = append(out, negPrefix+"/"+dir+"/"+body)
		out = append(out, negPrefix+"/"+dir+"/**/"+body)
	}
	return out
}

// readGitInfoExcludeLines reads `.git/info/exclude` for both regular repos and
// linked git worktrees (where `.git` is a file containing `gitdir: ...`).
func readGitInfoExcludeLines(rootReal string) []string {
	gitDir := resolveGitDirForExclude(rootReal)
	if gitDir == "" {
		return nil
	}
	raw, err := os.ReadFile(filepath.Join(gitDir, "info", "exclude"))
	if err != nil {
		return nil
	}
	return strings.Split(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n")
}

func resolveGitDirForExclude(rootReal string) string {
	dotGit := filepath.Join(rootReal, ".git")
	fi, err := os.Lstat(dotGit)
	if err != nil {
		return ""
	}
	if fi.IsDir() {
		return dotGit
	}
	if !fi.Mode().IsRegular() {
		return ""
	}
	raw, err := os.ReadFile(dotGit)
	if err != nil {
		return ""
	}
	firstLine := strings.TrimSpace(strings.SplitN(string(raw), "\n", 2)[0])
	const prefix = "gitdir:"
	if !strings.HasPrefix(strings.ToLower(firstLine), prefix) {
		return ""
	}
	target := strings.TrimSpace(firstLine[len(prefix):])
	if target == "" {
		return ""
	}
	if !filepath.IsAbs(target) {
		target = filepath.Join(rootReal, target)
	}
	// Linked worktree gitdirs carry a `commondir` pointer to the shared repo
	// metadata directory where `info/exclude` resides.
	if commonRaw, cErr := os.ReadFile(filepath.Join(target, "commondir")); cErr == nil {
		common := strings.TrimSpace(string(commonRaw))
		if common != "" {
			if !filepath.IsAbs(common) {
				common = filepath.Join(target, common)
			}
			return filepath.Clean(common)
		}
	}
	return filepath.Clean(target)
}

// ComputeIgnoredPaths evaluates which candidates are ignored by `.git/info/exclude`
// and local `.gitignore` chains inside rootReal using the in-memory go-gitignore
// evaluator (zero subprocess spawning).
func ComputeIgnoredPaths(
	_ context.Context,
	rootReal string,
	candidates []IgnoreCandidate,
	_ time.Duration,
) map[string]struct{} {
	return MatchLocalGitignore(rootReal, candidates)
}

// MatchLocalGitignore evaluates `.git/info/exclude` and local `.gitignore`
// rule chains inside rootReal via os.Root and go-gitignore.
func MatchLocalGitignore(rootReal string, candidates []IgnoreCandidate) map[string]struct{} {
	ignored := make(map[string]struct{})
	if len(candidates) == 0 {
		return ignored
	}
	eval := newIgnoreEvaluator(rootReal)
	if eval == nil {
		return ignored
	}
	defer eval.close()
	for _, cand := range candidates {
		if eval.IsIgnored(cand.RelPosix, cand.IsDir) {
			ignored[cand.RelPosix] = struct{}{}
		}
	}
	return ignored
}
