package connector

import (
	"fmt"
	"path"
	"strings"

	"github.com/LunaY77/ello/server/pkg/errno"
)

var (
	ghValueFlags = map[string]struct{}{
		"-R": {}, "--repo": {}, "--hostname": {}, "-H": {}, "--header": {},
		"-f": {}, "--raw-field": {}, "-F": {}, "--field": {}, "--input": {},
		"-q": {}, "--jq": {}, "-t": {}, "--template": {}, "-p": {}, "--preview": {}, "--cache": {},
	}
	ghBodyFieldFlags = map[string]struct{}{
		"-f": {}, "--raw-field": {}, "-F": {}, "--field": {}, "--input": {},
	}
	gitGlobalValueFlags = map[string]struct{}{
		"-C": {}, "-c": {}, "--git-dir": {}, "--work-tree": {}, "--namespace": {}, "--super-prefix": {}, "--config-env": {},
	}
	gitPushValueFlags = map[string]struct{}{
		"-o": {}, "--push-option": {}, "--repo": {}, "--receive-pack": {}, "--exec": {},
	}
)

// AssertGitHubCLIArgvAllowed guards `gh` and `git` subprocess arguments against
// automatic merges, repository deletion, dangerous `gh api` calls, and direct
// pushes to protected branches.
func AssertGitHubCLIArgvAllowed(argv []string) error {
	tokens := make([]string, 0, len(argv))
	for _, tok := range argv {
		if trimmed := strings.TrimSpace(tok); trimmed != "" {
			tokens = append(tokens, trimmed)
		}
	}
	if len(tokens) == 0 {
		return nil
	}
	exe := strings.ToLower(path.Base(strings.ReplaceAll(tokens[0], "\\", "/")))
	exe = strings.TrimSuffix(exe, ".exe")
	switch exe {
	case "gh":
		return checkGHCLIArgv(tokens[1:])
	case "git":
		return checkGitPushArgv(tokens[1:])
	default:
		return nil
	}
}

func checkGHCLIArgv(args []string) error {
	type posArg struct {
		idx int
		val string
	}
	var pos []posArg
	endFlags := false
	for i := 0; i < len(args); {
		tok := args[i]
		if endFlags {
			pos = append(pos, posArg{i, tok})
			i++
			continue
		}
		if tok == "--" {
			endFlags = true
			i++
			continue
		}
		if strings.HasPrefix(tok, "-") {
			if strings.Contains(tok, "=") {
				i++
				continue
			}
			if _, takesVal := ghValueFlags[tok]; takesVal && i+1 < len(args) {
				i += 2
				continue
			}
			i++
			continue
		}
		pos = append(pos, posArg{i, tok})
		i++
	}
	if len(pos) == 0 {
		return nil
	}
	sub := strings.ToLower(pos[0].val)
	if sub == "pr" && len(pos) > 1 && strings.EqualFold(pos[1].val, "merge") {
		return errno.GitHubForbiddenOperation.WithMessage("Executing 'gh pr merge' via automation is strictly forbidden.")
	}
	if sub == "repo" && len(pos) > 1 && strings.EqualFold(pos[1].val, "delete") {
		return errno.GitHubForbiddenOperation.WithMessage("Executing 'gh repo delete' via automation is strictly forbidden.")
	}
	if sub == "api" {
		return checkGHAPIArgs(args[pos[0].idx+1:])
	}
	return nil
}

func checkGHAPIArgs(apiArgs []string) error {
	explicitMethod := ""
	hasBody := false
	forceFlag := false
	endpoint := ""
	endFlags := false
	for i := 0; i < len(apiArgs); {
		cur := apiArgs[i]
		if endFlags || !strings.HasPrefix(cur, "-") {
			if endpoint == "" {
				endpoint = cur
			}
			i++
			continue
		}
		if cur == "--" {
			endFlags = true
			i++
			continue
		}
		step, methodOpt, bodyOpt, forceOpt := parseGHAPIFlag(apiArgs, i)
		if methodOpt != "" {
			explicitMethod = methodOpt
		}
		hasBody = hasBody || bodyOpt
		forceFlag = forceFlag || forceOpt
		i += step
	}
	if endpoint == "" {
		return nil
	}
	method := explicitMethod
	if method == "" {
		if hasBody {
			method = "POST"
		} else {
			method = "GET"
		}
	}
	return AssertGitHubHTTPOperationAllowed(method, endpoint, forceFlag)
}

func parseGHAPIFlag(args []string, i int) (step int, method string, hasBody, isForce bool) {
	cur := args[i]
	if (cur == "-X" || cur == "--method") && i+1 < len(args) {
		return 2, strings.ToUpper(strings.TrimSpace(args[i+1])), false, false
	}
	if strings.HasPrefix(cur, "--method=") {
		return 1, strings.ToUpper(strings.TrimSpace(strings.TrimPrefix(cur, "--method="))), false, false
	}
	if len(cur) > 2 && strings.HasPrefix(cur, "-X") {
		return 1, strings.ToUpper(strings.TrimSpace(cur[2:])), false, false
	}
	if _, ok := ghBodyFieldFlags[cur]; ok && i+1 < len(args) {
		val := strings.ToLower(strings.TrimSpace(args[i+1]))
		return 2, "", true, val == "force=true" || val == "force=1"
	}
	if strings.HasPrefix(cur, "--raw-field=") || strings.HasPrefix(cur, "--field=") ||
		strings.HasPrefix(cur, "--input=") || (len(cur) > 2 && (strings.HasPrefix(cur, "-f") || strings.HasPrefix(cur, "-F"))) {
		val := cur[2:]
		if idx := strings.IndexByte(cur, '='); idx >= 0 {
			val = cur[idx+1:]
		}
		val = strings.ToLower(strings.TrimSpace(val))
		return 1, "", true, val == "force=true" || val == "force=1"
	}
	if strings.Contains(cur, "=") {
		return 1, "", false, false
	}
	if _, takesVal := ghValueFlags[cur]; takesVal && i+1 < len(args) {
		return 2, "", false, false
	}
	return 1, "", false, false
}

func checkGitPushArgv(args []string) error {
	sub, subArgs := findGitSubcommand(args)
	if sub != "push" {
		return nil
	}
	pos, hasExplicitRepo := parseGitPushPositionals(subArgs)
	refspecs := pos
	if !hasExplicitRepo && len(pos) > 0 {
		refspecs = pos[1:]
	}
	for _, spec := range refspecs {
		target := spec
		if idx := strings.LastIndexByte(spec, ':'); idx >= 0 {
			target = spec[idx+1:]
		}
		target = strings.TrimLeft(target, "+")
		if IsProtectedBranch(target) {
			return errno.GitHubForbiddenOperation.
				WithMessage(fmt.Sprintf("Direct push to protected branch %q is strictly forbidden.", target)).
				WithDetails(map[string]string{"operation": "git_push_protected_branch", "branch": target})
		}
	}
	return nil
}

func parseGitPushPositionals(subArgs []string) ([]string, bool) {
	var pos []string
	hasExplicitRepo := false
	endFlags := false
	for i := 0; i < len(subArgs); {
		tok := subArgs[i]
		if endFlags || !strings.HasPrefix(tok, "-") {
			pos = append(pos, tok)
			i++
			continue
		}
		if tok == "--" {
			endFlags = true
			i++
			continue
		}
		step, isRepo := consumeGitPushFlag(subArgs, i)
		hasExplicitRepo = hasExplicitRepo || isRepo
		i += step
	}
	return pos, hasExplicitRepo
}

func consumeGitPushFlag(subArgs []string, i int) (int, bool) {
	tok := subArgs[i]
	if tok == "--repo" && i+1 < len(subArgs) {
		return 2, true
	}
	if strings.HasPrefix(tok, "--repo=") {
		return 1, true
	}
	if !strings.Contains(tok, "=") {
		if _, takesVal := gitPushValueFlags[tok]; takesVal && i+1 < len(subArgs) {
			return 2, false
		}
	}
	return 1, false
}

func findGitSubcommand(args []string) (string, []string) {
	for i := 0; i < len(args); {
		tok := args[i]
		if tok == "--" {
			if i+1 < len(args) {
				return strings.ToLower(args[i+1]), args[i+2:]
			}
			return "", nil
		}
		if strings.HasPrefix(tok, "-") {
			if strings.Contains(tok, "=") {
				i++
				continue
			}
			if _, takesVal := gitGlobalValueFlags[tok]; takesVal && i+1 < len(args) {
				i += 2
				continue
			}
			i++
			continue
		}
		return strings.ToLower(tok), args[i+1:]
	}
	return "", nil
}
