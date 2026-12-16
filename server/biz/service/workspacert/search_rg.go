package workspacert

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"os/exec"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/proc"
)

var rgExcludeVCSArgs = []string{
	"--glob", "!.git",
	"--glob", "!.hg",
	"--glob", "!.svn",
	"--glob", "!.jj",
}

// BuildRGContentArgs builds ripgrep arguments with strict `--` separation so
// queries beginning with `-` can never be parsed as flags.
func BuildRGContentArgs(maxCountPerFile int, query string, caseSensitive, wholeWord bool) []string {
	args := make([]string, 0, 20)
	args = append(args,
		"--json",
		"--no-require-git",
		"--max-count", strconv.Itoa(maxCountPerFile),
		"--fixed-strings",
		"--color=never",
		"--no-messages",
	)
	if caseSensitive {
		args = append(args, "--case-sensitive")
	} else {
		args = append(args, "--ignore-case")
	}
	if wholeWord {
		args = append(args, "--word-regexp")
	}
	args = append(args, rgExcludeVCSArgs...)
	args = append(args, "--", query, ".")
	return args
}

// BuildRGFileArgs builds `rg --files` arguments with strict `--` separation.
func BuildRGFileArgs() []string {
	args := make([]string, 0, 14)
	args = append(args, "--files", "--no-require-git", "--color=never")
	args = append(args, rgExcludeVCSArgs...)
	args = append(args, "--", ".")
	return args
}

func (s *SearchService) listFilesRG(ctx context.Context, rootReal, rgBin string) ([]string, bool, error) {
	runCtx, cancel := context.WithTimeout(ctx, s.cfg.Timeout)
	defer cancel()

	cmd := exec.CommandContext(runCtx, rgBin, BuildRGFileArgs()...)
	cmd.Dir = rootReal
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, false, err
	}
	guard, gErr := proc.NewTreeGuard()
	if gErr == nil {
		guard.ConfigureCmd(cmd)
		defer func() { _ = guard.Close() }()
	}
	if err := cmd.Start(); err != nil {
		return nil, false, err
	}
	if guard != nil && cmd.Process != nil {
		_ = guard.Attach(cmd.Process.Pid)
	}

	paths, capped := drainRGFileLines(stdout, s.cfg.MaxOutputBytes, s.cfg.MaxScannedFiles)
	if capped {
		cancel()
	}
	_ = cmd.Wait()
	if errors.Is(runCtx.Err(), context.DeadlineExceeded) && !capped {
		return nil, false, errno.SearchTimeout.WithMessage("Workspace search timed out.")
	}
	return filterContainedRelPaths(rootReal, paths), capped, nil
}

func drainRGFileLines(r io.Reader, maxOutputBytes, maxFiles int) ([]string, bool) {
	if maxOutputBytes <= 0 {
		return nil, true
	}
	// Cap the underlying stream so a single oversized line without newlines
	// cannot allocate unbounded memory before the byte limit is checked.
	br := bufio.NewReaderSize(io.LimitReader(r, int64(maxOutputBytes)+1), 64*1024)
	paths := make([]string, 0, 64)
	bytesRead := 0
	for {
		line, err := br.ReadBytes('\n')
		if len(line) > 0 {
			bytesRead += len(line)
			if bytesRead > maxOutputBytes {
				return paths, true
			}
			if rel, ok := normalizeSearchRelPath(strings.TrimSpace(string(line))); ok {
				paths = append(paths, rel)
				if len(paths) >= maxFiles {
					return paths, true
				}
			}
		}
		if err != nil {
			return paths, false
		}
	}
}

type rgRawMatch struct {
	relPath    string
	lineNumber int
	lineText   string
	submatches []SearchSubmatch
}

func (s *SearchService) searchContentsRG(
	ctx context.Context,
	rootReal, rgBin, query string,
	caseSensitive, wholeWord bool,
	limit int,
) ([]SearchMatchItem, bool, error) {
	runCtx, cancel := context.WithTimeout(ctx, s.cfg.Timeout)
	defer cancel()

	args := BuildRGContentArgs(s.cfg.MaxCountPerFile, query, caseSensitive, wholeWord)
	cmd := exec.CommandContext(runCtx, rgBin, args...)
	cmd.Dir = rootReal
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, false, err
	}
	guard, gErr := proc.NewTreeGuard()
	if gErr == nil {
		guard.ConfigureCmd(cmd)
		defer func() { _ = guard.Close() }()
	}
	if err := cmd.Start(); err != nil {
		return nil, false, err
	}
	if guard != nil && cmd.Process != nil {
		_ = guard.Attach(cmd.Process.Pid)
	}

	collectCap := limit + 32
	rawMatches, truncated := drainRGContentLines(stdout, collectCap, s.cfg.MaxOutputBytes, s.cfg.MaxLineChars)
	if truncated {
		cancel()
	}
	_ = cmd.Wait()
	if errors.Is(runCtx.Err(), context.DeadlineExceeded) && !truncated {
		return nil, false, errno.SearchTimeout.WithMessage("Workspace search timed out.")
	}

	uniquePaths := make([]string, 0, len(rawMatches))
	seen := make(map[string]struct{}, len(rawMatches))
	for _, m := range rawMatches {
		if _, ok := seen[m.relPath]; !ok {
			seen[m.relPath] = struct{}{}
			uniquePaths = append(uniquePaths, m.relPath)
		}
	}
	allowed := make(map[string]struct{}, len(uniquePaths))
	for _, p := range filterContainedRelPaths(rootReal, uniquePaths) {
		allowed[p] = struct{}{}
	}
	items := make([]SearchMatchItem, 0, min(len(rawMatches), limit))
	for _, m := range rawMatches {
		if _, ok := allowed[m.relPath]; !ok {
			continue
		}
		ln := m.lineNumber
		lt := m.lineText
		items = append(items, SearchMatchItem{
			Path:       m.relPath,
			Kind:       "content",
			Language:   DetectLanguage(m.relPath, false),
			LineNumber: &ln,
			LineText:   &lt,
			Submatches: m.submatches,
		})
		if len(items) > limit {
			truncated = true
			items = items[:limit]
			break
		}
	}
	return items, truncated, nil
}

func drainRGContentLines(r io.Reader, collectCap, maxOutputBytes, maxLineChars int) ([]rgRawMatch, bool) {
	if maxOutputBytes <= 0 {
		return nil, true
	}
	// Bound total buffered bytes via io.LimitReader so a minified multi-MB line
	// never exceeds MaxOutputBytes in memory.
	br := bufio.NewReaderSize(io.LimitReader(r, int64(maxOutputBytes)+1), 64*1024)
	matches := make([]rgRawMatch, 0, min(collectCap, 64))
	bytesRead := 0
	for {
		line, err := br.ReadBytes('\n')
		if len(line) > 0 {
			bytesRead += len(line)
			if bytesRead > maxOutputBytes {
				return matches, true
			}
			if parsed, ok := parseRGMatchLine(line, maxLineChars); ok {
				matches = append(matches, parsed)
				if len(matches) >= collectCap {
					return matches, true
				}
			}
		}
		if err != nil {
			return matches, false
		}
	}
}

type rgJSONEnvelope struct {
	Type string `json:"type"`
	Data struct {
		Path       rgTextField `json:"path"`
		Lines      rgTextField `json:"lines"`
		LineNumber int         `json:"line_number"`
		Submatches []struct {
			Match rgTextField `json:"match"`
			Start int         `json:"start"`
			End   int         `json:"end"`
		} `json:"submatches"`
	} `json:"data"`
}

type rgTextField struct {
	Text  *string `json:"text"`
	Bytes *string `json:"bytes"`
}

func (f rgTextField) toBytes() []byte {
	if f.Text != nil {
		return []byte(*f.Text)
	}
	if f.Bytes != nil {
		if decoded, err := base64.StdEncoding.DecodeString(*f.Bytes); err == nil {
			return decoded
		}
	}
	return nil
}

func (f rgTextField) toString() string {
	if f.Text != nil {
		return *f.Text
	}
	return strings.ToValidUTF8(string(f.toBytes()), "\uFFFD")
}

func parseRGMatchLine(rawLine []byte, maxLineChars int) (rgRawMatch, bool) {
	var env rgJSONEnvelope
	if err := json.Unmarshal(rawLine, &env); err != nil || env.Type != "match" {
		return rgRawMatch{}, false
	}
	rel, ok := normalizeSearchRelPath(env.Data.Path.toString())
	if !ok || env.Data.LineNumber < 1 {
		return rgRawMatch{}, false
	}
	lineBytes := env.Data.Lines.toBytes()
	clipped := clipSearchLine(env.Data.Lines.toString(), maxLineChars)
	clippedRunes := utf8.RuneCountInString(clipped)
	subs := make([]SearchSubmatch, 0, len(env.Data.Submatches))
	for _, sm := range env.Data.Submatches {
		if sm.Start < 0 || sm.End < sm.Start {
			continue
		}
		cs := min(byteOffsetToRuneIndex(lineBytes, sm.Start), clippedRunes)
		ce := min(byteOffsetToRuneIndex(lineBytes, sm.End), clippedRunes)
		if ce < cs {
			ce = cs
		}
		subs = append(subs, SearchSubmatch{
			Start: cs,
			End:   ce,
			Text:  sm.Match.toString(),
		})
	}
	return rgRawMatch{
		relPath:    rel,
		lineNumber: env.Data.LineNumber,
		lineText:   clipped,
		submatches: subs,
	}, true
}

func byteOffsetToRuneIndex(raw []byte, offset int) int {
	if offset <= 0 {
		return 0
	}
	if offset > len(raw) {
		offset = len(raw)
	}
	return utf8.RuneCount(raw[:offset])
}

func clipSearchLine(line string, maxChars int) string {
	stripped := strings.TrimRight(line, "\r\n")
	if utf8.RuneCountInString(stripped) <= maxChars {
		return stripped
	}
	runes := []rune(stripped)
	return string(runes[:maxChars])
}
