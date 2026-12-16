package permission

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

var (
	subTokenRe             = regexp.MustCompile(`[^\s'"` + "`" + `;|&<>()]+`)
	attachedPathShortFlags = map[byte]struct{}{'C': {}, 'f': {}, 'F': {}, 'o': {}, 'O': {}, 'I': {}, 'a': {}}
	filePathArgExecutables = map[string]struct{}{
		"cat": {}, "head": {}, "tail": {}, "nl": {}, "stat": {}, "file": {},
		"ls": {}, "wc": {}, "realpath": {}, "readlink": {}, "diff": {}, "cmp": {},
		"comm": {}, "du": {},
	}
	fileArgValueFlags = map[string]map[string]struct{}{
		"head": {"-n": {}, "-c": {}, "--lines": {}, "--bytes": {}},
		"tail": {"-n": {}, "-c": {}, "--lines": {}, "--bytes": {}},
		"stat": {"-c": {}, "-f": {}, "--format": {}, "--printf": {}},
		"diff": {"-U": {}, "-C": {}, "--unified": {}, "--context": {}},
		"du":   {"-d": {}, "--max-depth": {}, "--threshold": {}},
		"ls":   {"--color": {}, "--sort": {}, "--time-style": {}, "-I": {}, "--ignore": {}},
	}
)

// CandidatePath pairs a path token extracted from a shell subcommand with
// whether the command references it as a write target.
type CandidatePath struct {
	Path    string
	IsWrite bool
}

func pathExistsLstat(p string) bool {
	_, err := os.Lstat(p)
	return err == nil
}

// hasFilenameDotExt reports whether token looks like a filename with an ASCII
// alphabetic extension (e.g. "foo.txt", "notes.md", "id_rsa.pem") while
// excluding prose endings ("done."), version numbers ("v1.2"), and whitespace.
func hasFilenameDotExt(token string) bool {
	if token == "" || strings.ContainsAny(token, " \t\r\n") {
		return false
	}
	dot := strings.LastIndexByte(token, '.')
	if dot <= 0 || dot >= len(token)-1 {
		return false
	}
	ext := token[dot+1:]
	if len(ext) > 10 || !isASCIIAlpha(ext[0]) {
		return false
	}
	for i := 1; i < len(ext); i++ {
		ch := ext[i]
		if !isASCIIAlpha(ch) && (ch < '0' || ch > '9') {
			return false
		}
	}
	return true
}

func hasFilenameSmugglingMarker(word string) bool {
	if hasWindowsReservedDeviceName(word) {
		return true
	}
	// Detect OS- and disk-existence-independent filename smuggling (trailing
	// dot/space or named NTFS ADS on a filename-shaped token such as
	// "foo.txt.", "notes.txt ", "nonexistent.txt:stream") without flagging
	// everyday prose or non-path tokens ("done.", "hello ", "key:value").
	if hasTrailingDotOrSpace(word) && hasFilenameDotExt(strings.TrimRight(word, ". ")) {
		return true
	}
	if strings.ContainsRune(word, ':') && HasNTFSADSSyntax(word) {
		prefix, _, _ := strings.Cut(word, ":")
		return hasFilenameDotExt(strings.TrimRight(prefix, ". "))
	}
	return false
}

func existsInCWDWithSmuggling(word, cwd string) bool {
	if pathExistsLstat(filepath.Join(cwd, word)) {
		return true
	}
	if trimmed := strings.TrimRight(word, ". "); trimmed != "" && trimmed != word {
		if pathExistsLstat(filepath.Join(cwd, trimmed)) {
			return true
		}
	}
	if strings.ContainsRune(word, ':') && HasNTFSADSSyntax(word) {
		prefix, _, _ := strings.Cut(word, ":")
		prefix = strings.TrimRight(prefix, ". ")
		return prefix != "" && pathExistsLstat(filepath.Join(cwd, prefix))
	}
	return false
}

func looksLikePath(word, cwd string) bool {
	if word == "" || word == "-" || word == "--" {
		return false
	}
	lower := strings.ToLower(word)
	basePart, _, _ := strings.Cut(lower, ":")
	cleanedBase := strings.TrimRight(basePart, ". ")
	if hasPathPrefixOrMarker(word, lower, cleanedBase) {
		return true
	}
	if strings.HasPrefix(word, "-") {
		return false
	}
	if hasFilenameSmugglingMarker(word) {
		return true
	}
	return cwd != "" && existsInCWDWithSmuggling(word, cwd)
}

func hasPathPrefixOrMarker(word, lower, cleanedBase string) bool {
	if strings.HasPrefix(word, "/") || strings.HasPrefix(word, "~") ||
		strings.HasPrefix(word, "./") || strings.HasPrefix(word, "../") ||
		strings.HasPrefix(word, `\`) || strings.HasPrefix(word, `.\`) || strings.HasPrefix(word, `..\`) ||
		strings.ContainsRune(word, '/') || strings.ContainsRune(word, '\\') ||
		word == ".." {
		return true
	}
	if len(word) >= 2 && isASCIIAlpha(word[0]) && word[1] == ':' {
		return true
	}
	if cleanedBase == ".env" || cleanedBase == ".envrc" || cleanedBase == ".git" ||
		strings.HasPrefix(cleanedBase, ".env.") || hasKeyFileExt(cleanedBase) {
		return true
	}
	if strings.Contains(lower, "$ello_home") || strings.Contains(lower, "${ello_home}") ||
		strings.Contains(lower, "ello.db") || HasExplicitNTFSADSType(word) {
		return true
	}
	return false
}

func hasKeyFileExt(nameLower string) bool {
	for ext := range keyFileExts {
		if strings.HasSuffix(nameLower, ext) {
			return true
		}
	}
	return false
}

// isGitObjectRevspec recognizes read-only git "<rev>:<path>" object references
// (such as "HEAD:README.md" or "origin/main:src/main.py") so they are not
// falsely flagged as Windows NTFS ADS paths.
func isGitObjectRevspec(arg, cwd string) bool {
	if strings.HasPrefix(arg, "-") || strings.ContainsRune(arg, '\\') ||
		!strings.ContainsRune(arg, ':') || strings.Contains(arg, "..") ||
		(len(arg) >= 2 && isASCIIAlpha(arg[0]) && arg[1] == ':') ||
		HasExplicitNTFSADSType(arg) {
		return false
	}
	rev, objPath, _ := strings.Cut(arg, ":")
	if rev == "" || objPath == "" || strings.HasPrefix(objPath, ":") {
		return false
	}
	if cwd != "" && pathExistsLstat(filepath.Join(cwd, rev)) {
		return false
	}
	return !isSensitiveGitRevOrObj(strings.ToLower(rev), strings.ToLower(objPath))
}

func isSensitiveGitRevOrObj(revLower, objLower string) bool {
	revTail := lastSlashSegment(revLower)
	revBase := strings.TrimRight(revTail, ". ")
	objTail := lastSlashSegment(objLower)
	objBase := strings.TrimRight(objTail, ". ")
	if revBase == ".env" || revBase == ".envrc" || revBase == ".git" || strings.HasPrefix(revBase, ".env.") {
		return true
	}
	if strings.Contains("/"+revLower+"/", "/.git/") || strings.Contains("/"+revLower+"/", "/.ssh/") {
		return true
	}
	if strings.Contains(revLower, "ello.db") || strings.Contains(objLower, "ello.db") {
		return true
	}
	if objBase == ".env" || objBase == ".envrc" || strings.HasPrefix(objBase, ".env.") || hasKeyFileExt(objBase) {
		return true
	}
	return false
}

func lastSlashSegment(s string) string {
	if idx := strings.LastIndexByte(s, '/'); idx >= 0 {
		return s[idx+1:]
	}
	return s
}

func extractArgPathValue(arg, cwd string) (string, bool) {
	if strings.HasPrefix(arg, "--") && strings.ContainsRune(arg, '=') {
		_, val, _ := strings.Cut(arg, "=")
		if looksLikePath(val, cwd) {
			return val, true
		}
		return "", false
	}
	if len(arg) > 2 && arg[0] == '-' && !strings.HasPrefix(arg, "--") {
		if _, ok := attachedPathShortFlags[arg[1]]; ok {
			attached := arg[2:]
			if looksLikePath(attached, cwd) {
				return attached, true
			}
		}
	}
	if looksLikePath(arg, cwd) {
		return arg, true
	}
	return "", false
}

func isAllDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// ExtractCandidatePaths collects redirection targets, path-like arguments, and
// embedded substitution tokens from a parsed subcommand for realpath inspection.
func ExtractCandidatePaths(cmd ParsedCommand, cwd string) []CandidatePath {
	candidates := make([]CandidatePath, 0, len(cmd.Redirections)+len(cmd.Argv))
	candidates = appendRedirCandidates(candidates, cmd.Redirections)
	candidates = appendArgCandidates(candidates, cmd.Argv, cwd)
	return appendEmbeddedCandidates(candidates, cmd.EmbeddedSnippets, cwd)
}

func appendRedirCandidates(dst []CandidatePath, redirs []ShellRedirectionInfo) []CandidatePath {
	for _, r := range redirs {
		if (r.Operator == ">&" || r.Operator == "<&") && isAllDigits(r.Target) {
			continue
		}
		dst = append(dst, CandidatePath{Path: r.Target, IsWrite: r.IsOutput})
	}
	return dst
}

func isFileCmdSmugglingArg(arg string, isFileCmd, afterDoubleDash bool) bool {
	if !isFileCmd || arg == "" || arg == "-" {
		return false
	}
	if !afterDoubleDash && strings.HasPrefix(arg, "-") {
		return false
	}
	return HasNTFSADSSyntax(arg) || hasTrailingDotOrSpace(arg) || hasWindowsReservedDeviceName(arg)
}

func appendArgCandidates(dst []CandidatePath, argv []string, cwd string) []CandidatePath {
	if len(argv) <= 1 {
		return dst
	}
	normExe := NormalizeExecutableName(argv[0], true)
	isGit := normExe == "git"
	_, isFileCmd := filePathArgExecutables[normExe]
	valFlags := fileArgValueFlags[normExe]
	afterDoubleDash := false
	skipNextValue := false

	for _, arg := range argv[1:] {
		if skipNextValue {
			skipNextValue = false
			continue
		}
		if !afterDoubleDash && arg == "--" {
			afterDoubleDash = true
			continue
		}
		if !afterDoubleDash && isFileCmd {
			if _, takesVal := valFlags[arg]; takesVal {
				skipNextValue = true
				continue
			}
		}
		if isGit && isGitObjectRevspec(arg, cwd) {
			continue
		}
		if extracted, ok := extractArgPathValue(arg, cwd); ok {
			dst = append(dst, CandidatePath{Path: extracted, IsWrite: false})
			continue
		}
		if isFileCmdSmugglingArg(arg, isFileCmd, afterDoubleDash) {
			dst = append(dst, CandidatePath{Path: arg, IsWrite: false})
		}
	}
	return dst
}

func appendEmbeddedCandidates(dst []CandidatePath, snippets []string, cwd string) []CandidatePath {
	for _, snippet := range snippets {
		for _, piece := range subTokenRe.FindAllString(snippet, -1) {
			if looksLikePath(piece, cwd) {
				dst = append(dst, CandidatePath{Path: piece, IsWrite: false})
			}
		}
	}
	return dst
}

// ResolveCWDForScan resolves the canonical working directory used by heuristic
// path-existence scanning.
func ResolveCWDForScan(policy *Policy) string {
	if policy == nil {
		return ""
	}
	if strings.TrimSpace(policy.CWD) != "" {
		return realpathClean(expandHome(stripWindowsExtendedPrefix(policy.CWD)))
	}
	if len(policy.AllowedRoots) > 0 && strings.TrimSpace(policy.AllowedRoots[0]) != "" {
		return realpathClean(expandHome(stripWindowsExtendedPrefix(policy.AllowedRoots[0])))
	}
	return ""
}
