package builtin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/LunaY77/ello/server/pkg/agent"
	"github.com/LunaY77/ello/server/pkg/agent/internal/pathguard"
	"github.com/LunaY77/ello/server/pkg/agent/tool"
)

const (
	// MaxReadBytes caps readable file size at 20 MiB.
	MaxReadBytes = 20 * 1024 * 1024
	// MaxImageBytes caps inline image read size at 3.75 MiB.
	MaxImageBytes = 3_932_160
	// MaxReadChars caps returned text characters per read call.
	MaxReadChars = 40000
	// DefaultReadLimit caps returned lines per read call.
	DefaultReadLimit = 2000
	// MaxLineChars clips individual display lines in cat -n output.
	MaxLineChars    = 2000
	binaryProbeSize = 8192
)

var readSchema = json.RawMessage(`{
  "type": "object",
  "properties": {
    "file_path": {"type": "string", "minLength": 1, "description": "Path of the file, absolute or relative to workspace root"},
    "offset": {"type": "integer", "minimum": 1, "description": "1-based starting line number"},
    "limit": {"type": "integer", "minimum": 1, "maximum": 2000, "description": "Maximum number of lines to return"}
  },
  "required": ["file_path"],
  "additionalProperties": false
}`)

type readArgs struct {
	FilePath string `json:"file_path"`
	Offset   int    `json:"offset"`
	Limit    int    `json:"limit"`
}

// ReadTool reads text lines or image bytes inside an os.OpenRoot sandbox and
// records the observed fingerprint into tool.FileState.
type ReadTool struct {
	rootDir   string
	fileState *tool.FileState
}

// NewReadTool constructs a ReadTool confined to rootDir.
func NewReadTool(rootDir string, fileState *tool.FileState) *ReadTool {
	return &ReadTool{rootDir: rootDir, fileState: fileState}
}

// Name returns "read".
func (t *ReadTool) Name() string { return "read" }

// Description describes the read tool contract.
func (t *ReadTool) Description() string {
	return "Read a text file in `cat -n` format (up to 2000 lines / 40,000 chars from offset) or inspect PNG/JPEG/GIF/WebP images. A file must be read before edit or write overwrites it."
}

// Schema returns the JSON Schema for read arguments.
func (t *ReadTool) Schema() json.RawMessage { return readSchema }

// ReadOnly returns true.
func (t *ReadTool) ReadOnly() bool { return true }

// ConcurrentSafe returns true.
func (t *ReadTool) ConcurrentSafe() bool { return true }

// Timeout returns 0 (no fixed timeout override).
func (t *ReadTool) Timeout() time.Duration { return 0 }

// Display formats a concise label for read calls.
func (t *ReadTool) Display(rawArgs json.RawMessage) tool.Display {
	var a readArgs
	if err := json.Unmarshal(rawArgs, &a); err != nil {
		return tool.Display{Title: "Read"}
	}
	return tool.Display{Title: "Read", Summary: a.FilePath}
}

// Execute reads the target file inside the sandbox, validating against traversal,
// symlinks, NTFS Junctions, ADS, reserved device names, and binary NUL bytes.
func (t *ReadTool) Execute(_ context.Context, rawArgs json.RawMessage) (tool.Result, error) {
	var args readArgs
	if err := json.Unmarshal(rawArgs, &args); err != nil {
		return tool.Result{}, agent.WrapError(agent.ErrKindTool, "invalid read arguments", err)
	}
	if args.Offset <= 0 {
		args.Offset = 1
	}
	if args.Limit <= 0 || args.Limit > DefaultReadLimit {
		args.Limit = DefaultReadLimit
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
	info, err := sb.OSRoot().Stat(relSlash)
	if err != nil {
		return tool.Result{}, mapFileError(relSlash, err)
	}
	if info.IsDir() {
		return tool.Result{}, agent.NewError(agent.ErrKindTool, fmt.Sprintf("%s is a directory. Use glob to list it.", relSlash))
	}
	if info.Size() > MaxReadBytes {
		return tool.Result{}, agent.NewError(agent.ErrKindTool, fmt.Sprintf("%s is %d bytes, larger than the 20 MB limit.", relSlash, info.Size()))
	}

	data, err := sb.OSRoot().ReadFile(relSlash)
	if err != nil {
		return tool.Result{}, mapFileError(relSlash, err)
	}
	return t.buildReadResult(relSlash, absPath, info.ModTime(), data, args)
}

func (t *ReadTool) buildReadResult(
	relSlash, absPath string,
	modTime time.Time,
	data []byte,
	args readArgs,
) (tool.Result, error) {
	if mediaType := sniffImageMediaType(data); mediaType != "" {
		if len(data) > MaxImageBytes {
			return tool.Result{}, agent.NewError(agent.ErrKindTool, fmt.Sprintf("%s is an image of %d bytes, larger than the 3.75 MB limit.", relSlash, len(data)))
		}
		t.fileState.Record(absPath, modTime, data)
		header := fmt.Sprintf("Image %s (%s, %d bytes)", relSlash, mediaType, len(data))
		return tool.Result{
			Content: header,
			Parts: []agent.ContentPart{
				{Type: agent.PartTypeText, Text: header},
				{Type: agent.PartTypeImage, MediaType: mediaType, Data: data},
			},
			Metadata: map[string]any{"path": relSlash, "media_type": mediaType, "size": len(data)},
			Summary:  fmt.Sprintf("image, %d bytes", len(data)),
		}, nil
	}
	probe := data
	if len(probe) > binaryProbeSize {
		probe = probe[:binaryProbeSize]
	}
	if bytes.IndexByte(probe, 0) >= 0 {
		return tool.Result{}, agent.NewError(agent.ErrKindTool, fmt.Sprintf("%s appears to be a binary file", relSlash))
	}

	t.fileState.Record(absPath, modTime, data)
	text := string(data)
	lines := splitLines(text)
	if len(lines) == 0 {
		return tool.Result{
			Content:  "(File is empty)",
			Metadata: map[string]any{"path": relSlash, "start_line": 1, "num_lines": 0, "total_lines": 0, "size": len(data)},
			Summary:  "0 lines",
		}, nil
	}
	if args.Offset > len(lines) {
		return tool.Result{}, agent.NewError(agent.ErrKindTool, fmt.Sprintf("offset %d is beyond end of file (%d lines)", args.Offset, len(lines)))
	}
	endIdx := min(len(lines), args.Offset-1+args.Limit)
	page, truncated := capPageChars(lines[args.Offset-1:endIdx], MaxReadChars)
	outText := formatNumbered(page, args.Offset)
	shownEnd := args.Offset + len(page) - 1
	if truncated {
		outText += fmt.Sprintf("\n[Showing lines %d-%d of %d (capped at %d chars). Use offset=%d to read more.]", args.Offset, shownEnd, len(lines), MaxReadChars, shownEnd+1)
	} else if shownEnd < len(lines) {
		outText += fmt.Sprintf("\n[Showing lines %d-%d of %d. Use offset to read more.]", args.Offset, shownEnd, len(lines))
	}
	return tool.Result{
		Content: outText,
		Metadata: map[string]any{
			"path":        relSlash,
			"start_line":  args.Offset,
			"num_lines":   len(page),
			"total_lines": len(lines),
			"size":        len(data),
		},
		Summary: fmt.Sprintf("%d of %d lines", len(page), len(lines)),
	}, nil
}

func sniffImageMediaType(data []byte) string {
	switch {
	case len(data) >= 8 && bytes.Equal(data[:8], []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}):
		return "image/png"
	case len(data) >= 3 && data[0] == 0xff && data[1] == 0xd8 && data[2] == 0xff:
		return "image/jpeg"
	case len(data) >= 6 && (bytes.Equal(data[:6], []byte("GIF87a")) || bytes.Equal(data[:6], []byte("GIF89a"))):
		return "image/gif"
	case len(data) >= 12 && bytes.Equal(data[:4], []byte("RIFF")) && bytes.Equal(data[8:12], []byte("WEBP")):
		return "image/webp"
	default:
		return ""
	}
}

func capPageChars(lines []string, maxChars int) ([]string, bool) {
	kept := make([]string, 0, len(lines))
	used := 0
	for _, line := range lines {
		rLen := len([]rune(line))
		cost := rLen + 12
		if len(kept) > 0 && used+cost > maxChars {
			return kept, true
		}
		if len(kept) == 0 && rLen > maxChars {
			runes := []rune(line)
			kept = append(kept, fmt.Sprintf("%s... [line truncated at %d chars]", string(runes[:maxChars]), maxChars))
			return kept, true
		}
		kept = append(kept, line)
		used += cost
	}
	return kept, false
}

func formatNumbered(lines []string, start int) string {
	var sb strings.Builder
	for i, line := range lines {
		if i > 0 {
			sb.WriteByte('\n')
		}
		fmt.Fprintf(&sb, "%6d\t%s", start+i, clipLine(line, MaxLineChars))
	}
	return sb.String()
}

func clipLine(line string, limit int) string {
	runes := []rune(line)
	if len(runes) <= limit {
		return line
	}
	return string(runes[:limit]) + "… [line truncated]"
}

func mapFileError(display string, err error) error {
	if errors.Is(err, os.ErrNotExist) {
		return agent.NewError(agent.ErrKindTool, fmt.Sprintf("File not found: %s", display))
	}
	if errors.Is(err, os.ErrPermission) {
		return agent.NewError(agent.ErrKindTool, fmt.Sprintf("Permission denied: %s", display))
	}
	if errors.Is(err, pathguard.ErrUnsafePath) {
		return agent.WrapError(agent.ErrKindSecurity, err.Error(), err)
	}
	return agent.WrapError(agent.ErrKindTool, fmt.Sprintf("%s: %v", display, err), err)
}
