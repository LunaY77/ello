package builtin

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/LunaY77/ello/server/pkg/agent"
	"github.com/LunaY77/ello/server/pkg/agent/internal/pathguard"
	"github.com/LunaY77/ello/server/pkg/agent/tool"
)

// GlobLimit caps the number of file paths returned by a single glob call.
const (
	GlobLimit          = 100
	maxBraceExpansions = 128
)

var excludedDirNames = map[string]struct{}{
	".git":          {},
	".hg":           {},
	".svn":          {},
	".jj":           {},
	"node_modules":  {},
	".venv":         {},
	".tox":          {},
	"__pycache__":   {},
	".pytest_cache": {},
	".mypy_cache":   {},
	"dist":          {},
	"build":         {},
}

var globSchema = json.RawMessage(`{
  "type": "object",
  "properties": {
    "pattern": {"type": "string", "minLength": 1, "description": "Glob pattern, e.g. **/*.go or src/**/test_*.ts"},
    "path": {"type": "string", "description": "Optional directory to search relative to workspace root"}
  },
  "required": ["pattern"],
  "additionalProperties": false
}`)

type globArgs struct {
	Pattern string `json:"pattern"`
	Path    string `json:"path"`
}

// GlobTool finds files inside an os.OpenRoot sandbox matching a glob pattern,
// ordered by modification time descending while refusing symlinks and NTFS Junctions.
type GlobTool struct {
	rootDir string
}

// NewGlobTool constructs a GlobTool confined to rootDir.
func NewGlobTool(rootDir string) *GlobTool {
	return &GlobTool{rootDir: rootDir}
}

// Name returns "glob".
func (t *GlobTool) Name() string { return "glob" }

// Description describes the glob tool contract.
func (t *GlobTool) Description() string {
	return "Find files by glob pattern, most recently modified first. Excludes VCS/build caches and never follows symlinks or NTFS junctions. Returns at most 100 paths."
}

// Schema returns the JSON Schema for glob arguments.
func (t *GlobTool) Schema() json.RawMessage { return globSchema }

// ReadOnly returns true.
func (t *GlobTool) ReadOnly() bool { return true }

// ConcurrentSafe returns true.
func (t *GlobTool) ConcurrentSafe() bool { return true }

// Timeout returns 20s.
func (t *GlobTool) Timeout() time.Duration { return 20 * time.Second }

// Display formats a concise label for glob calls.
func (t *GlobTool) Display(rawArgs json.RawMessage) tool.Display {
	var a globArgs
	if err := json.Unmarshal(rawArgs, &a); err != nil {
		return tool.Display{Title: "Glob"}
	}
	summary := a.Pattern
	if a.Path != "" {
		summary += " in " + a.Path
	}
	return tool.Display{Title: "Glob", Summary: summary}
}

type matchedFile struct {
	relPath string
	modTime time.Time
}

// Execute walks the sandbox-confined target directory without crossing symlinks/junctions.
func (t *GlobTool) Execute(ctx context.Context, rawArgs json.RawMessage) (tool.Result, error) {
	var args globArgs
	if err := json.Unmarshal(rawArgs, &args); err != nil {
		return tool.Result{}, agent.WrapError(agent.ErrKindTool, "invalid glob arguments", err)
	}
	sb, err := pathguard.Open(t.rootDir)
	if err != nil {
		return tool.Result{}, agent.WrapError(agent.ErrKindSecurity, "invalid workspace root", err)
	}
	defer func() { _ = sb.Close() }()

	startRel := "."
	if strings.TrimSpace(args.Path) != "" {
		rel, _, rErr := sb.Resolve(args.Path, true)
		if rErr != nil {
			return tool.Result{}, agent.WrapError(agent.ErrKindSecurity, rErr.Error(), rErr)
		}
		fi, sErr := sb.OSRoot().Stat(rel)
		if sErr != nil {
			return tool.Result{}, mapFileError(rel, sErr)
		}
		if !fi.IsDir() {
			return tool.Result{}, agent.NewError(agent.ErrKindTool, fmt.Sprintf("Not a directory: %s", rel))
		}
		startRel = rel
	}

	matches, err := walkSandboxFiles(ctx, sb, startRel, args.Pattern)
	if err != nil {
		return tool.Result{}, err
	}
	slices.SortFunc(matches, func(a, b matchedFile) int {
		if a.modTime.After(b.modTime) {
			return -1
		}
		if a.modTime.Before(b.modTime) {
			return 1
		}
		return strings.Compare(a.relPath, b.relPath)
	})
	total := len(matches)
	if total == 0 {
		return tool.Result{
			Content:  "No files found",
			Metadata: map[string]any{"paths": []string{}, "total": 0},
			Summary:  "0 files",
		}, nil
	}
	shown := min(total, GlobLimit)
	paths := make([]string, shown)
	for i := range shown {
		paths[i] = matches[i].relPath
	}
	content := strings.Join(paths, "\n")
	if total > shown {
		content += fmt.Sprintf("\n[Showing %d of %d files. Use a more specific pattern or path.]", shown, total)
	}
	return tool.Result{
		Content:  content,
		Metadata: map[string]any{"paths": paths, "total": total},
		Summary:  fmt.Sprintf("%d files", total),
	}, nil
}

func walkSandboxFiles(ctx context.Context, sb *pathguard.Sandbox, startRel, pattern string) ([]matchedFile, error) {
	var matches []matchedFile
	rootFS := sb.OSRoot().FS()
	err := fs.WalkDir(rootFS, startRel, func(p string, d fs.DirEntry, walkErr error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if walkErr != nil || p == "." {
			return nil
		}
		skip, skipErr := inspectWalkEntry(sb.RootDir(), p, d)
		if skip {
			return skipErr
		}
		matchTarget := p
		if startRel != "." {
			matchTarget = strings.TrimPrefix(p, startRel+"/")
		}
		if !matchGlobPattern(pattern, matchTarget) {
			return nil
		}
		if info, infoErr := d.Info(); infoErr == nil {
			matches = append(matches, matchedFile{relPath: p, modTime: info.ModTime()})
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return matches, nil
}

func inspectWalkEntry(rootDir, relPath string, d fs.DirEntry) (bool, error) {
	absCandidate := filepath.Join(rootDir, filepath.FromSlash(relPath))
	isLink, linkErr := pathguard.IsLinkOrReparse(absCandidate)
	if linkErr != nil || isLink {
		if d.IsDir() {
			return true, fs.SkipDir
		}
		return true, nil
	}
	if d.IsDir() {
		if _, excluded := excludedDirNames[d.Name()]; excluded {
			return true, fs.SkipDir
		}
		return true, nil
	}
	return false, nil
}

// matchGlobPattern supports `**`, `*`, `?`, character classes, and simple
// `{a,b}` brace alternation. Patterns without `/` match the file basename at any depth.
func matchGlobPattern(pattern, relPath string) bool {
	for _, pat := range expandBraces(strings.ReplaceAll(pattern, `\`, "/")) {
		if matchSingleGlob(pat, relPath) {
			return true
		}
	}
	return false
}

func matchSingleGlob(pat, relPath string) bool {
	pat = strings.TrimPrefix(pat, "./")
	if !strings.Contains(pat, "/") {
		ok, err := path.Match(pat, path.Base(relPath))
		return err == nil && ok
	}
	return matchSegments(strings.Split(pat, "/"), strings.Split(relPath, "/"))
}

func matchSegments(patSegs, pathSegs []string) bool {
	if len(patSegs) == 0 {
		return len(pathSegs) == 0
	}
	if patSegs[0] == "**" {
		if matchSegments(patSegs[1:], pathSegs) {
			return true
		}
		if len(pathSegs) > 0 {
			return matchSegments(patSegs, pathSegs[1:])
		}
		return false
	}
	if len(pathSegs) == 0 {
		return false
	}
	ok, err := path.Match(patSegs[0], pathSegs[0])
	if err != nil || !ok {
		return false
	}
	return matchSegments(patSegs[1:], pathSegs[1:])
}

func expandBraces(pat string) []string {
	work := []string{pat}
	for {
		expanded := false
		next := make([]string, 0, len(work))
		for _, cur := range work {
			openIdx := strings.IndexByte(cur, '{')
			if openIdx < 0 {
				next = append(next, cur)
				continue
			}
			closeIdx := strings.IndexByte(cur[openIdx:], '}')
			if closeIdx < 0 {
				next = append(next, cur)
				continue
			}
			closeIdx += openIdx
			prefix := cur[:openIdx]
			suffix := cur[closeIdx+1:]
			alts := strings.Split(cur[openIdx+1:closeIdx], ",")
			expanded = true
			for _, alt := range alts {
				next = append(next, prefix+alt+suffix)
				if len(next) >= maxBraceExpansions {
					return next[:maxBraceExpansions]
				}
			}
		}
		work = next
		if !expanded {
			return work
		}
	}
}
