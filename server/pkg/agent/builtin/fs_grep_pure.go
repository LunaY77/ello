package builtin

import (
	"bytes"
	"context"
	"fmt"
	"io/fs"
	"regexp"
	"slices"
	"strings"

	"github.com/LunaY77/ello/server/pkg/agent"
	"github.com/LunaY77/ello/server/pkg/agent/internal/pathguard"
	"github.com/LunaY77/ello/server/pkg/agent/tool"
)

func (t *GrepTool) runPureGo(ctx context.Context, sb *pathguard.Sandbox, targetRel string, args grepArgs) (tool.Result, error) {
	re, err := compileGrepRegex(args)
	if err != nil {
		return tool.Result{}, agent.WrapError(agent.ErrKindTool, "invalid regex pattern", err)
	}
	files, err := collectGrepFiles(ctx, sb, targetRel, args.Glob)
	if err != nil {
		return tool.Result{}, err
	}
	switch args.OutputMode {
	case "count":
		var counts []grepCount
		totalMatches := 0
		for _, f := range files {
			if n := countFileMatches(sb, f, re, args.Multiline); n > 0 {
				counts = append(counts, grepCount{Path: f, Count: n})
				totalMatches += n
			}
		}
		slices.SortFunc(counts, func(a, b grepCount) int { return strings.Compare(a.Path, b.Path) })
		return paginateCounts(counts, totalMatches, args)
	case "content":
		var lines []grepLine
		for _, f := range files {
			lines = append(lines, searchFileLines(sb, f, re, args.Before, args.After, args.Multiline)...)
		}
		return paginateContent(lines, args)
	default:
		var matched []string
		for _, f := range files {
			if countFileMatches(sb, f, re, args.Multiline) > 0 {
				matched = append(matched, f)
			}
		}
		return paginateFiles(matched, args)
	}
}

func compileGrepRegex(args grepArgs) (*regexp.Regexp, error) {
	prefix := ""
	if args.IgnoreCase {
		prefix += "i"
	}
	if args.Multiline {
		prefix += "ms"
	}
	expr := args.Pattern
	if prefix != "" {
		expr = "(?" + prefix + ")" + expr
	}
	return regexp.Compile(expr)
}

func collectGrepFiles(ctx context.Context, sb *pathguard.Sandbox, targetRel, globFilter string) ([]string, error) {
	fi, err := sb.OSRoot().Stat(targetRel)
	if err != nil {
		return nil, mapFileError(targetRel, err)
	}
	if !fi.IsDir() {
		return []string{targetRel}, nil
	}
	globs := splitCommaGlobs(globFilter)
	var files []string
	err = fs.WalkDir(sb.OSRoot().FS(), targetRel, func(p string, d fs.DirEntry, wErr error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if wErr != nil || p == "." {
			return nil
		}
		skip, skipErr := inspectWalkEntry(sb.RootDir(), p, d)
		if skip {
			return skipErr
		}
		if len(globs) > 0 && !matchesAnyGlob(globs, p) {
			return nil
		}
		files = append(files, p)
		return nil
	})
	return files, err
}

func countFileMatches(sb *pathguard.Sandbox, relPath string, re *regexp.Regexp, multiline bool) int {
	data, err := sb.OSRoot().ReadFile(relPath)
	if err != nil || bytes.IndexByte(data[:min(len(data), binaryProbeSize)], 0) >= 0 {
		return 0
	}
	if multiline {
		normalized := strings.ReplaceAll(string(data), "\r\n", "\n")
		return len(re.FindAllStringIndex(normalized, -1))
	}
	n := 0
	for _, line := range splitLines(string(data)) {
		if re.MatchString(line) {
			n++
		}
	}
	return n
}

func searchFileLines(sb *pathguard.Sandbox, relPath string, re *regexp.Regexp, before, after int, multiline bool) []grepLine {
	data, err := sb.OSRoot().ReadFile(relPath)
	if err != nil || bytes.IndexByte(data[:min(len(data), binaryProbeSize)], 0) >= 0 {
		return nil
	}
	if multiline {
		return searchFileMultiline(relPath, string(data), re, before, after)
	}
	lines := splitLines(string(data))
	matched := make([]bool, len(lines))
	included := make([]bool, len(lines))
	anyHit := false
	for i, l := range lines {
		if re.MatchString(l) {
			matched[i] = true
			anyHit = true
			lo := max(0, i-before)
			hi := min(len(lines)-1, i+after)
			for j := lo; j <= hi; j++ {
				included[j] = true
			}
		}
	}
	if !anyHit {
		return nil
	}
	return buildGrepLines(relPath, lines, matched, included)
}

func searchFileMultiline(relPath, raw string, re *regexp.Regexp, before, after int) []grepLine {
	content := strings.ReplaceAll(raw, "\r\n", "\n")
	locs := re.FindAllStringIndex(content, -1)
	if len(locs) == 0 {
		return nil
	}
	lines := splitLines(content)
	if len(lines) == 0 {
		return nil
	}
	starts := computeLineStarts(content, len(lines))
	matched := make([]bool, len(lines))
	included := make([]bool, len(lines))
	for _, loc := range locs {
		startOff := loc[0]
		endOff := loc[1]
		if endOff > startOff {
			endOff--
		}
		if endOff > startOff && content[endOff] == '\n' {
			endOff--
		}
		startLine := offsetToLine(starts, startOff)
		endLine := offsetToLine(starts, endOff)
		for l := startLine; l <= endLine && l < len(lines); l++ {
			matched[l] = true
		}
		lo := max(0, startLine-before)
		hi := min(len(lines)-1, endLine+after)
		for j := lo; j <= hi; j++ {
			included[j] = true
		}
	}
	return buildGrepLines(relPath, lines, matched, included)
}

func computeLineStarts(content string, lineCount int) []int {
	starts := make([]int, 0, lineCount)
	starts = append(starts, 0)
	for i := 0; i < len(content); i++ {
		if content[i] == '\n' && len(starts) < lineCount {
			starts = append(starts, i+1)
		}
	}
	return starts
}

func offsetToLine(starts []int, off int) int {
	lo, hi := 0, len(starts)-1
	for lo < hi {
		mid := (lo + hi + 1) / 2
		if starts[mid] <= off {
			lo = mid
		} else {
			hi = mid - 1
		}
	}
	return lo
}

func buildGrepLines(relPath string, lines []string, matched, included []bool) []grepLine {
	var out []grepLine
	for i, inc := range included {
		if inc {
			out = append(out, grepLine{
				Path:    relPath,
				Line:    i + 1,
				Text:    clipLine(lines[i], maxGrepMatchChars),
				IsMatch: matched[i],
			})
		}
	}
	return out
}

func paginateFiles(paths []string, args grepArgs) (tool.Result, error) {
	total := len(paths)
	if total == 0 {
		return tool.Result{Content: "No matches found", Metadata: map[string]any{"mode": "files_with_matches", "total": 0}, Summary: "0 files"}, nil
	}
	if args.Offset >= total {
		return tool.Result{}, agent.NewError(agent.ErrKindTool, fmt.Sprintf("offset %d is beyond the %d results", args.Offset, total))
	}
	end := min(total, args.Offset+args.HeadLimit)
	page := paths[args.Offset:end]
	content := capRenderedGrep(page, args.Offset, total)
	return tool.Result{
		Content:  content,
		Metadata: map[string]any{"mode": "files_with_matches", "paths": page, "total": total, "offset": args.Offset},
		Summary:  fmt.Sprintf("%d files", total),
	}, nil
}

func paginateCounts(counts []grepCount, totalMatches int, args grepArgs) (tool.Result, error) {
	total := len(counts)
	if total == 0 {
		return tool.Result{Content: "No matches found", Metadata: map[string]any{"mode": "count", "total": 0, "total_matches": 0}, Summary: "0 matches"}, nil
	}
	if args.Offset >= total {
		return tool.Result{}, agent.NewError(agent.ErrKindTool, fmt.Sprintf("offset %d is beyond the %d results", args.Offset, total))
	}
	end := min(total, args.Offset+args.HeadLimit)
	page := counts[args.Offset:end]
	lines := make([]string, 0, len(page)+1)
	for _, c := range page {
		lines = append(lines, fmt.Sprintf("%s:%d", c.Path, c.Count))
	}
	lines = append(lines, fmt.Sprintf("Found %d matches across %d files", totalMatches, total))
	return tool.Result{
		Content:  capRenderedGrep(lines, args.Offset, total),
		Metadata: map[string]any{"mode": "count", "counts": page, "total": total, "total_matches": totalMatches, "offset": args.Offset},
		Summary:  fmt.Sprintf("%d matches in %d files", totalMatches, total),
	}, nil
}

func paginateContent(items []grepLine, args grepArgs) (tool.Result, error) {
	total := len(items)
	if total == 0 {
		return tool.Result{Content: "No matches found", Metadata: map[string]any{"mode": "content", "total": 0}, Summary: "0 lines"}, nil
	}
	if args.Offset >= total {
		return tool.Result{}, agent.NewError(agent.ErrKindTool, fmt.Sprintf("offset %d is beyond the %d results", args.Offset, total))
	}
	end := min(total, args.Offset+args.HeadLimit)
	page := items[args.Offset:end]
	lines := make([]string, 0, len(page))
	for i, item := range page {
		if i > 0 && (page[i-1].Path != item.Path || page[i-1].Line+1 != item.Line) {
			lines = append(lines, "--")
		}
		sep := "-"
		if item.IsMatch {
			sep = ":"
		}
		lines = append(lines, fmt.Sprintf("%s%s%d%s%s", item.Path, sep, item.Line, sep, item.Text))
	}
	return tool.Result{
		Content:  capRenderedGrep(lines, args.Offset, total),
		Metadata: map[string]any{"mode": "content", "lines": page, "total": total, "offset": args.Offset},
		Summary:  fmt.Sprintf("%d lines", total),
	}, nil
}

func capRenderedGrep(lines []string, offset, total int) string {
	var kept []string
	used := 0
	capped := false
	for _, l := range lines {
		cost := len(l) + 1
		if len(kept) > 0 && used+cost > maxGrepChars {
			capped = true
			break
		}
		kept = append(kept, l)
		used += cost
	}
	end := offset + len(kept)
	if capped || end < total {
		kept = append(kept, fmt.Sprintf("[Showing results %d-%d of %d. Narrow your search or use offset=%d.]", offset+1, end, total, end))
	}
	return strings.Join(kept, "\n")
}

func splitCommaGlobs(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	var out []string
	var cur strings.Builder
	depth := 0
	for i := 0; i < len(raw); i++ {
		ch := raw[i]
		switch {
		case ch == '{':
			depth++
			cur.WriteByte(ch)
		case ch == '}' && depth > 0:
			depth--
			cur.WriteByte(ch)
		case depth == 0 && (ch == ',' || ch == ' ' || ch == '\t'):
			if cur.Len() > 0 {
				out = append(out, cur.String())
				cur.Reset()
			}
		default:
			cur.WriteByte(ch)
		}
	}
	if cur.Len() > 0 {
		out = append(out, cur.String())
	}
	return out
}

func matchesAnyGlob(globs []string, relPath string) bool {
	hasInclude := false
	matchedInclude := false
	for _, g := range globs {
		if strings.HasPrefix(g, "!") {
			excl := strings.TrimPrefix(g, "!")
			if excl != "" && matchGlobPattern(excl, relPath) {
				return false
			}
			continue
		}
		hasInclude = true
		if matchGlobPattern(g, relPath) {
			matchedInclude = true
		}
	}
	if !hasInclude {
		return true
	}
	return matchedInclude
}
