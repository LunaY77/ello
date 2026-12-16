package workspace

import (
	"bytes"
	"regexp"
	"strconv"
	"strings"

	wsmodel "github.com/LunaY77/ello/server/biz/model/public/workspace"
)

var hunkHeaderRe = regexp.MustCompile(`^@@ -(\d+)(?:,(\d+))? \+(\d+)(?:,(\d+))? @@(.*)$`)

type numstatItem struct {
	path     string
	oldPath  *string
	added    int32
	deleted  int32
	isBinary bool
}

type nameStatusItem struct {
	status  string
	oldPath *string
}

func parseNumstatZ(raw []byte) []numstatItem {
	tokens := bytes.Split(raw, []byte{0})
	out := make([]numstatItem, 0, 8)
	for idx := 0; idx < len(tokens); {
		tok := tokens[idx]
		idx++
		if len(tok) == 0 {
			continue
		}
		item, nextIdx, ok := parseSingleNumstatToken(tok, tokens, idx)
		idx = nextIdx
		if ok {
			out = append(out, item)
		}
	}
	return out
}

func parseSingleNumstatToken(tok []byte, tokens [][]byte, idx int) (numstatItem, int, bool) {
	parts := strings.SplitN(string(tok), "\t", 3)
	if len(parts) < 3 {
		return numstatItem{}, idx, false
	}
	isBin := parts[0] == "-" || parts[1] == "-"
	added, deleted := parseNumstatCounts(parts[0], parts[1], isBin)
	if parts[2] != "" {
		return numstatItem{path: parts[2], added: added, deleted: deleted, isBinary: isBin}, idx, true
	}
	var oldP, newP string
	if idx < len(tokens) {
		oldP = string(tokens[idx])
	}
	if idx+1 < len(tokens) {
		newP = string(tokens[idx+1])
	}
	var oldPtr *string
	if oldP != "" {
		oldPtr = &oldP
	}
	return numstatItem{path: newP, oldPath: oldPtr, added: added, deleted: deleted, isBinary: isBin}, idx + 2, true
}

func parseNumstatCounts(addRaw, delRaw string, isBin bool) (int32, int32) {
	if isBin {
		return 0, 0
	}
	a, _ := strconv.Atoi(addRaw)
	d, _ := strconv.Atoi(delRaw)
	return int32(a), int32(d)
}

func parseNameStatusZ(raw []byte) map[string]nameStatusItem {
	tokens := bytes.Split(raw, []byte{0})
	out := make(map[string]nameStatusItem, 8)
	for idx := 0; idx < len(tokens); {
		tok := tokens[idx]
		idx++
		if len(tok) == 0 {
			continue
		}
		code := string(tok)
		st := mapDiffStatusChar(code)
		if strings.HasPrefix(code, "R") || strings.HasPrefix(code, "C") {
			if idx+1 >= len(tokens) {
				break
			}
			oldP := string(tokens[idx])
			newP := string(tokens[idx+1])
			idx += 2
			out[newP] = nameStatusItem{status: st, oldPath: &oldP}
		} else {
			if idx >= len(tokens) {
				break
			}
			p := string(tokens[idx])
			idx++
			out[p] = nameStatusItem{status: st}
		}
	}
	return out
}

func mapDiffStatusChar(code string) string {
	if code == "" {
		return "modified"
	}
	switch code[0] {
	case 'A':
		return "added"
	case 'M':
		return "modified"
	case 'D':
		return "deleted"
	case 'R':
		return "renamed"
	case 'C':
		return "copied"
	default:
		return "modified"
	}
}

type parsedFileHunks struct {
	hunks     []*wsmodel.DiffHunk
	truncated bool
}

type unifiedDiffParser struct {
	result    map[string]parsedFileHunks
	curPath   string
	hunks     []*wsmodel.DiffHunk
	curHunk   *wsmodel.DiffHunk
	oldLine   int32
	newLine   int32
	oldRem    int32
	newRem    int32
	fileBytes int
	truncated bool
}

// ParseUnifiedDiffHunks parses `git diff --unified=3` output into structured
// per-file hunks while enforcing the 2 MiB per-file truncation guard.
func ParseUnifiedDiffHunks(rawDiff string) map[string]parsedFileHunks {
	p := &unifiedDiffParser{result: make(map[string]parsedFileHunks)}
	normalized := strings.TrimSuffix(strings.ReplaceAll(rawDiff, "\r\n", "\n"), "\n")
	if normalized == "" {
		return p.result
	}
	for _, line := range strings.Split(normalized, "\n") {
		p.feed(line)
	}
	p.flushFile()
	return p.result
}

func (p *unifiedDiffParser) flushHunk() {
	if p.curHunk != nil {
		p.hunks = append(p.hunks, p.curHunk)
		p.curHunk = nil
	}
	p.oldRem = 0
	p.newRem = 0
}

func (p *unifiedDiffParser) flushFile() {
	p.flushHunk()
	if p.curPath != "" {
		hunks := p.hunks
		if hunks == nil {
			hunks = make([]*wsmodel.DiffHunk, 0)
		}
		p.result[p.curPath] = parsedFileHunks{hunks: hunks, truncated: p.truncated}
	}
	p.curPath = ""
	p.hunks = nil
	p.fileBytes = 0
	p.truncated = false
}

func (p *unifiedDiffParser) feed(line string) {
	// While inside an active hunk body (remaining old/new line counts > 0), every
	// line is strictly hunk content — never treat "-- " or "++ " code lines as
	// file headers.
	if p.oldRem > 0 || p.newRem > 0 {
		p.handleBodyLine(line)
		return
	}
	switch {
	case strings.HasPrefix(line, "diff --git "):
		p.flushFile()
	case strings.HasPrefix(line, "+++ "):
		if parsed := parseDiffHeaderPath(line[4:], "b/"); parsed != "" {
			p.curPath = parsed
		}
	case strings.HasPrefix(line, "--- "):
		if p.curPath == "" {
			if parsed := parseDiffHeaderPath(line[4:], "a/"); parsed != "" {
				p.curPath = parsed
			}
		}
	case p.curPath == "":
		return
	default:
		if m := hunkHeaderRe.FindStringSubmatch(line); m != nil {
			p.handleHunkHeader(m, line)
		}
	}
}

func parseDiffHeaderPath(raw, stripPrefix string) string {
	cleaned := raw
	if strings.HasPrefix(cleaned, `"`) {
		if unquoted, ok := unquoteGitPath(cleaned); ok {
			cleaned = unquoted
		}
	} else if tab := strings.IndexByte(cleaned, '\t'); tab >= 0 {
		cleaned = cleaned[:tab]
	}
	if cleaned == "" || cleaned == "/dev/null" {
		return ""
	}
	return strings.TrimPrefix(cleaned, stripPrefix)
}

// unquoteGitPath decodes a Git C-quoted header path (e.g. `"b/\344\270\255.md"\t`),
// stopping at the closing unescaped quote and preserving raw UTF-8 octal bytes.
func unquoteGitPath(raw string) (string, bool) {
	if len(raw) < 2 || raw[0] != '"' {
		return "", false
	}
	out := make([]byte, 0, len(raw))
	for i := 1; i < len(raw); i++ {
		ch := raw[i]
		if ch == '"' {
			return string(out), true
		}
		if ch != '\\' {
			out = append(out, ch)
			continue
		}
		i++
		if i >= len(raw) {
			return "", false
		}
		esc := raw[i]
		switch esc {
		case 'a':
			out = append(out, '\a')
		case 'b':
			out = append(out, '\b')
		case 'f':
			out = append(out, '\f')
		case 'n':
			out = append(out, '\n')
		case 'r':
			out = append(out, '\r')
		case 't':
			out = append(out, '\t')
		case 'v':
			out = append(out, '\v')
		case '\\', '"':
			out = append(out, esc)
		default:
			if esc >= '0' && esc <= '7' && i+2 < len(raw) &&
				raw[i+1] >= '0' && raw[i+1] <= '7' &&
				raw[i+2] >= '0' && raw[i+2] <= '7' {
				v := (esc-'0')*64 + (raw[i+1]-'0')*8 + (raw[i+2] - '0')
				out = append(out, v)
				i += 2
			} else {
				out = append(out, esc)
			}
		}
	}
	return "", false
}

func (p *unifiedDiffParser) handleHunkHeader(m []string, line string) {
	p.flushHunk()
	oldStart, _ := strconv.Atoi(m[1])
	oldCount := 1
	if m[2] != "" {
		oldCount, _ = strconv.Atoi(m[2])
	}
	newStart, _ := strconv.Atoi(m[3])
	newCount := 1
	if m[4] != "" {
		newCount, _ = strconv.Atoi(m[4])
	}
	p.oldLine = int32(oldStart)
	p.newLine = int32(newStart)
	p.oldRem = int32(oldCount)
	p.newRem = int32(newCount)
	if p.truncated {
		return
	}
	p.curHunk = &wsmodel.DiffHunk{
		Header:   line,
		OldStart: int32(oldStart),
		OldCount: int32(oldCount),
		NewStart: int32(newStart),
		NewCount: int32(newCount),
		Lines:    make([]*wsmodel.DiffLine, 0, oldCount+newCount),
	}
}

func (p *unifiedDiffParser) handleBodyLine(line string) {
	if strings.HasPrefix(line, `\ No newline at end of file`) {
		return
	}
	var kind, text string
	switch {
	case strings.HasPrefix(line, "+"):
		if p.newRem > 0 {
			p.newRem--
		}
		kind = "add"
		text = line[1:]
	case strings.HasPrefix(line, "-"):
		if p.oldRem > 0 {
			p.oldRem--
		}
		kind = "del"
		text = line[1:]
	case strings.HasPrefix(line, " "):
		if p.oldRem > 0 {
			p.oldRem--
		}
		if p.newRem > 0 {
			p.newRem--
		}
		kind = "ctx"
		text = line[1:]
	case line == "" && p.oldRem > 0 && p.newRem > 0:
		p.oldRem--
		p.newRem--
		kind = "ctx"
		text = ""
	default:
		return
	}

	if p.truncated || p.curHunk == nil {
		return
	}
	lineSize := len(line) + 1
	if p.fileBytes+lineSize > MaxDiffFileBytes {
		p.truncated = true
		return
	}
	p.fileBytes += lineSize
	switch kind {
	case "add":
		nl := p.newLine
		p.curHunk.Lines = append(p.curHunk.Lines, &wsmodel.DiffLine{Kind: "add", NewLine: &nl, Text: text})
		p.newLine++
	case "del":
		ol := p.oldLine
		p.curHunk.Lines = append(p.curHunk.Lines, &wsmodel.DiffLine{Kind: "del", OldLine: &ol, Text: text})
		p.oldLine++
	case "ctx":
		ol, nl := p.oldLine, p.newLine
		p.curHunk.Lines = append(p.curHunk.Lines, &wsmodel.DiffLine{Kind: "ctx", OldLine: &ol, NewLine: &nl, Text: text})
		p.oldLine++
		p.newLine++
	}
}
