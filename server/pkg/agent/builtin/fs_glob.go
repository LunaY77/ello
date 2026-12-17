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

	"github.com/bmatcuk/doublestar/v4"

	"github.com/LunaY77/ello/server/pkg/agent"
	"github.com/LunaY77/ello/server/pkg/agent/tool"
	"github.com/LunaY77/ello/server/pkg/safefs"
)

// GlobLimit caps the number of file paths returned by a single glob call.
const GlobLimit = 100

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
	sb, err := safefs.Open(t.rootDir)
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

func walkSandboxFiles(ctx context.Context, sb *safefs.Sandbox, startRel, pattern string) ([]matchedFile, error) {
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
	isLink, linkErr := safefs.IsSymlinkOrReparsePoint(absCandidate)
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

// matchGlobPattern matches relPath against pattern using doublestar/v4,
// supporting recursive `**`, `*`, `?`, character classes, and `{a,b}` brace
// alternation. Patterns without `/` match the file basename at any depth.
func matchGlobPattern(pattern, relPath string) bool {
	pat := strings.TrimPrefix(strings.ReplaceAll(pattern, `\`, "/"), "./")
	if pat == "" {
		return false
	}
	target := relPath
	if !strings.Contains(pat, "/") {
		target = path.Base(relPath)
	}
	ok, err := doublestar.Match(pat, target)
	return err == nil && ok
}
