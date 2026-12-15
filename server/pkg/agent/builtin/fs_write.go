package builtin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/LunaY77/ello/server/pkg/agent"
	"github.com/LunaY77/ello/server/pkg/agent/internal/pathguard"
	"github.com/LunaY77/ello/server/pkg/agent/tool"
)

var writeSchema = json.RawMessage(`{
  "type": "object",
  "properties": {
    "file_path": {"type": "string", "minLength": 1, "description": "Path of the file, absolute or relative to workspace root"},
    "content": {"type": "string", "description": "Complete replacement file content"}
  },
  "required": ["file_path", "content"],
  "additionalProperties": false
}`)

type writeArgs struct {
	FilePath string `json:"file_path"`
	Content  string `json:"content"`
}

// WriteTool creates a new file or replaces an existing previously-read file
// inside an os.OpenRoot sandbox with FileState stale-write protection.
type WriteTool struct {
	rootDir   string
	fileState *tool.FileState
}

// NewWriteTool constructs a WriteTool confined to rootDir.
func NewWriteTool(rootDir string, fileState *tool.FileState) *WriteTool {
	return &WriteTool{rootDir: rootDir, fileState: fileState}
}

// Name returns "write".
func (t *WriteTool) Name() string { return "write" }

// Description describes the write tool contract.
func (t *WriteTool) Description() string {
	return "Create a new file or replace the entire content of an existing file. Parent directories are created automatically. Existing files must be read first."
}

// Schema returns the JSON Schema for write arguments.
func (t *WriteTool) Schema() json.RawMessage { return writeSchema }

// ReadOnly returns false.
func (t *WriteTool) ReadOnly() bool { return false }

// ConcurrentSafe returns false.
func (t *WriteTool) ConcurrentSafe() bool { return false }

// Timeout returns 0.
func (t *WriteTool) Timeout() time.Duration { return 0 }

// TargetPath exposes the target file path for per-path Scheduler locking.
func (t *WriteTool) TargetPath(rawArgs json.RawMessage) string {
	var a writeArgs
	if err := json.Unmarshal(rawArgs, &a); err != nil {
		return ""
	}
	return a.FilePath
}

// Display formats a concise label for write calls.
func (t *WriteTool) Display(rawArgs json.RawMessage) tool.Display {
	var a writeArgs
	if err := json.Unmarshal(rawArgs, &a); err != nil {
		return tool.Display{Title: "Write"}
	}
	return tool.Display{Title: "Write", Summary: a.FilePath}
}

// Execute writes content safely inside the sandbox and records the new FileState.
func (t *WriteTool) Execute(_ context.Context, rawArgs json.RawMessage) (tool.Result, error) {
	var args writeArgs
	if err := json.Unmarshal(rawArgs, &args); err != nil {
		return tool.Result{}, agent.WrapError(agent.ErrKindTool, "invalid write arguments", err)
	}
	sb, err := pathguard.Open(t.rootDir)
	if err != nil {
		return tool.Result{}, agent.WrapError(agent.ErrKindSecurity, "invalid workspace root", err)
	}
	defer func() { _ = sb.Close() }()

	relSlash, absPath, err := sb.Resolve(args.FilePath, false)
	if err != nil {
		return tool.Result{}, agent.WrapError(agent.ErrKindSecurity, err.Error(), err)
	}

	created := true
	var oldContent string
	if info, statErr := sb.OSRoot().Stat(relSlash); statErr == nil {
		if info.IsDir() {
			return tool.Result{}, agent.NewError(agent.ErrKindTool, fmt.Sprintf("%s is a directory", relSlash))
		}
		existingBytes, readErr := sb.OSRoot().ReadFile(relSlash)
		if readErr != nil {
			return tool.Result{}, mapFileError(relSlash, readErr)
		}
		if err := t.fileState.Check(absPath, relSlash, info.ModTime(), existingBytes); err != nil {
			return tool.Result{}, err
		}
		created = false
		oldContent = string(existingBytes)
	} else if !errors.Is(statErr, os.ErrNotExist) {
		return tool.Result{}, mapFileError(relSlash, statErr)
	}

	rawBytes := []byte(args.Content)
	newInfo, err := sb.WriteFile(relSlash, rawBytes, 0o644)
	if err != nil {
		return tool.Result{}, mapFileError(relSlash, err)
	}
	t.fileState.Record(absPath, newInfo.ModTime(), rawBytes)

	numLines := len(splitLines(args.Content))
	var hunks []DiffHunk
	summary := fmt.Sprintf("created, %d lines", numLines)
	verb := "Created"
	if !created {
		verb = "Updated"
		hunks = ComputeDiffHunks(oldContent, args.Content)
		added, removed := ChangedLineCounts(hunks)
		summary = fmt.Sprintf("+%d -%d", added, removed)
	}
	return tool.Result{
		Content: fmt.Sprintf("%s %s (%d lines)", verb, relSlash, numLines),
		Metadata: map[string]any{
			"path":      relSlash,
			"created":   created,
			"num_lines": numLines,
			"patch":     hunks,
		},
		Summary: summary,
	}, nil
}
