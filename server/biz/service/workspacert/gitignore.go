package workspacert

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/LunaY77/ello/server/pkg/proc"
)

// IgnoreCandidate pairs a slash-separated workspace relative path with its directory flag.
type IgnoreCandidate struct {
	RelPosix string
	IsDir    bool
}

type ignoreRule struct {
	baseRel  string
	negated  bool
	dirOnly  bool
	anchored bool
	regex    *regexp.Regexp
}

// ComputeIgnoredPaths determines which candidates are ignored by .gitignore,
// preferring `git check-ignore --stdin -z` inside Git repositories and falling
// back to pure-Go .gitignore rule evaluation when git is unavailable or fails.
func ComputeIgnoredPaths(
	ctx context.Context,
	rootReal string,
	candidates []IgnoreCandidate,
	timeout time.Duration,
) map[string]struct{} {
	if len(candidates) == 0 {
		return map[string]struct{}{}
	}
	if timeout <= 0 {
		timeout = DefaultGitIgnoreTimeout
	}
	gitBin, err := exec.LookPath("git")
	if err != nil || !hasGitMarkerInAncestors(rootReal) {
		return MatchLocalGitignore(rootReal, candidates)
	}
	ignored, ok := runGitCheckIgnore(ctx, gitBin, rootReal, candidates, timeout)
	if !ok {
		return MatchLocalGitignore(rootReal, candidates)
	}
	return ignored
}

func hasGitMarkerInAncestors(rootReal string) bool {
	cur := filepath.Clean(rootReal)
	for {
		if _, err := os.Lstat(filepath.Join(cur, ".git")); err == nil {
			return true
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return false
		}
		cur = parent
	}
}

func runGitCheckIgnore(
	ctx context.Context,
	gitBin, rootReal string,
	candidates []IgnoreCandidate,
	timeout time.Duration,
) (map[string]struct{}, bool) {
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	var stdinBuf bytes.Buffer
	for _, c := range candidates {
		stdinBuf.WriteString(c.RelPosix)
		stdinBuf.WriteByte(0)
	}

	cmd := exec.CommandContext(runCtx, gitBin, "-C", rootReal, "check-ignore", "--stdin", "-z")
	cmd.Stdin = &stdinBuf
	var stdout bytes.Buffer
	cmd.Stdout = &stdout
	guard, gErr := proc.NewTreeGuard()
	if gErr == nil {
		guard.ConfigureCmd(cmd)
		defer func() { _ = guard.Close() }()
	}
	if err := cmd.Start(); err != nil {
		return nil, false
	}
	if guard != nil && cmd.Process != nil {
		_ = guard.Attach(cmd.Process.Pid)
	}
	waitErr := cmd.Wait()
	if waitErr != nil {
		var exitErr *exec.ExitError
		if !isExitCodeOne(waitErr, &exitErr) {
			return nil, false
		}
	}

	ignored := make(map[string]struct{})
	for _, raw := range bytes.Split(stdout.Bytes(), []byte{0}) {
		item := strings.TrimRight(string(raw), "/")
		if item != "" {
			ignored[item] = struct{}{}
		}
	}
	return ignored, true
}

func isExitCodeOne(err error, target **exec.ExitError) bool {
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		if target != nil {
			*target = ee
		}
		return ee.ExitCode() == 1
	}
	return false
}

// MatchLocalGitignore evaluates local .gitignore rule chains inside rootReal
// using Go 1.25 os.Root when git is unavailable.
func MatchLocalGitignore(rootReal string, candidates []IgnoreCandidate) map[string]struct{} {
	ignored := make(map[string]struct{})
	if len(candidates) == 0 {
		return ignored
	}
	root, err := os.OpenRoot(rootReal)
	if err != nil {
		return ignored
	}
	defer func() { _ = root.Close() }()

	cache := make(map[string][]ignoreRule, 8)
	for _, cand := range candidates {
		parentRel := ""
		if idx := strings.LastIndex(cand.RelPosix, "/"); idx >= 0 {
			parentRel = cand.RelPosix[:idx]
		}
		rules, ok := cache[parentRel]
		if !ok {
			rules = loadGitignoreChain(root, parentRel)
			cache[parentRel] = rules
		}
		if evalIgnoreRules(rules, cand.RelPosix, cand.IsDir) {
			ignored[cand.RelPosix] = struct{}{}
		}
	}
	return ignored
}

func loadGitignoreChain(root *os.Root, relDir string) []ignoreRule {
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
	var all []ignoreRule
	for _, dir := range chain {
		all = append(all, readGitignoreInRoot(root, dir)...)
	}
	return all
}

func readGitignoreInRoot(root *os.Root, relPrefix string) []ignoreRule {
	fileRel := ".gitignore"
	if relPrefix != "" {
		fileRel = relPrefix + "/.gitignore"
	}
	raw, err := root.ReadFile(fileRel)
	if err != nil {
		return nil
	}
	lines := strings.Split(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n")
	rules := make([]ignoreRule, 0, len(lines))
	for _, line := range lines {
		if rule, ok := parseGitignoreLine(line, relPrefix); ok {
			rules = append(rules, rule)
		}
	}
	return rules
}

func parseGitignoreLine(rawLine, baseRel string) (ignoreRule, bool) {
	line := strings.TrimRight(rawLine, "\r\n")
	if line == "" || strings.HasPrefix(strings.TrimLeft(line, " \t"), "#") {
		return ignoreRule{}, false
	}
	if strings.HasPrefix(line, `\#`) || strings.HasPrefix(line, `\!`) {
		line = line[1:]
	}
	negated := strings.HasPrefix(line, "!")
	if negated {
		line = line[1:]
	}
	if line == "" {
		return ignoreRule{}, false
	}
	dirOnly := strings.HasSuffix(line, "/")
	if dirOnly {
		line = strings.TrimRight(line, "/")
	}
	if line == "" {
		return ignoreRule{}, false
	}
	anchored := strings.HasPrefix(line, "/") || strings.ContainsRune(line, '/')
	pattern := strings.TrimLeft(line, "/")
	re, err := compileGitignoreGlob(pattern)
	if err != nil {
		return ignoreRule{}, false
	}
	return ignoreRule{
		baseRel:  baseRel,
		negated:  negated,
		dirOnly:  dirOnly,
		anchored: anchored,
		regex:    re,
	}, true
}

func compileGitignoreGlob(pattern string) (*regexp.Regexp, error) {
	var b strings.Builder
	b.WriteByte('^')
	for i := 0; i < len(pattern); {
		tok, next := consumeGlobToken(pattern, i)
		b.WriteString(tok)
		i = next
	}
	b.WriteByte('$')
	return regexp.Compile(b.String())
}

func consumeGlobToken(pattern string, idx int) (string, int) {
	ch := pattern[idx]
	switch ch {
	case '*':
		if idx+1 < len(pattern) && pattern[idx+1] == '*' {
			if idx+2 < len(pattern) && pattern[idx+2] == '/' {
				return "(?:.*/)?", idx + 3
			}
			return ".*", idx + 2
		}
		return "[^/]*", idx + 1
	case '?':
		return "[^/]", idx + 1
	case '[':
		if end := strings.IndexByte(pattern[idx+1:], ']'); end >= 0 {
			content := pattern[idx+1 : idx+1+end]
			if strings.HasPrefix(content, "!") {
				content = "^" + content[1:]
			}
			return "[" + content + "]", idx + 1 + end + 1
		}
	}
	return regexp.QuoteMeta(pattern[idx : idx+1]), idx + 1
}

func evalIgnoreRules(rules []ignoreRule, relPosix string, isDir bool) bool {
	ignored := false
	for _, r := range rules {
		if matchIgnoreRule(r, relPosix, isDir) {
			ignored = !r.negated
		}
	}
	return ignored
}

func matchIgnoreRule(r ignoreRule, relPosix string, isDir bool) bool {
	if r.dirOnly && !isDir {
		return false
	}
	sub := relPosix
	if r.baseRel != "" {
		prefix := r.baseRel + "/"
		if !strings.HasPrefix(relPosix, prefix) {
			return false
		}
		sub = relPosix[len(prefix):]
	}
	if r.anchored {
		return r.regex.MatchString(sub)
	}
	base := sub
	if idx := strings.LastIndex(sub, "/"); idx >= 0 {
		base = sub[idx+1:]
	}
	return r.regex.MatchString(base) || r.regex.MatchString(sub)
}
