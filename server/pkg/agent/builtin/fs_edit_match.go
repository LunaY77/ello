package builtin

import (
	"fmt"
	"slices"
	"strings"
)

func findRstripMatches(content, oldStr string) []lineMatch {
	fileLines := splitLines(content)
	oldLines := splitLines(oldStr)
	if len(oldLines) == 0 || len(oldLines) > len(fileLines) {
		return nil
	}
	target := make([]string, len(oldLines))
	for i, l := range oldLines {
		target[i] = strings.TrimRight(l, " \t\r")
	}
	var matches []lineMatch
	for i := 0; i <= len(fileLines)-len(oldLines); {
		ok := true
		for j := range oldLines {
			if strings.TrimRight(fileLines[i+j], " \t\r") != target[j] {
				ok = false
				break
			}
		}
		if ok {
			matches = append(matches, lineMatch{startLine: i, endLine: i + len(oldLines)})
			i += len(oldLines)
		} else {
			i++
		}
	}
	return matches
}

func findIndentShiftedMatches(content, oldStr string) []lineMatch {
	fileLines := splitLines(content)
	oldLines := splitLines(oldStr)
	if len(oldLines) == 0 || len(oldLines) > len(fileLines) {
		return nil
	}
	hasContent := false
	for _, l := range oldLines {
		if strings.TrimSpace(l) != "" {
			hasContent = true
			break
		}
	}
	if !hasContent {
		return nil
	}
	var matches []lineMatch
	for i := 0; i <= len(fileLines)-len(oldLines); i++ {
		if delta, ok := uniformIndentDelta(oldLines, fileLines[i:i+len(oldLines)]); ok {
			matches = append(matches, lineMatch{startLine: i, endLine: i + len(oldLines), indentDelta: delta})
		}
	}
	return matches
}

func uniformIndentDelta(oldLines, candLines []string) (int, bool) {
	delta := 0
	deltaSet := false
	for i := range oldLines {
		if strings.TrimSpace(oldLines[i]) != strings.TrimSpace(candLines[i]) {
			return 0, false
		}
		if strings.TrimSpace(oldLines[i]) == "" {
			continue
		}
		oldIndent, ok1 := leadingSpaces(oldLines[i])
		candIndent, ok2 := leadingSpaces(candLines[i])
		if !ok1 || !ok2 {
			return 0, false
		}
		d := candIndent - oldIndent
		if !deltaSet {
			delta = d
			deltaSet = true
		} else if d != delta {
			return 0, false
		}
	}
	return delta, deltaSet
}

func leadingSpaces(line string) (int, bool) {
	count := 0
	for i := 0; i < len(line); i++ {
		switch line[i] {
		case ' ':
			count++
		case '\t':
			return 0, false
		default:
			return count, true
		}
	}
	return count, true
}

func shiftIndentation(text string, delta int) string {
	if delta == 0 {
		return text
	}
	rawLines := splitKeepEnds(text)
	var sb strings.Builder
	for _, line := range rawLines {
		if strings.TrimSpace(line) == "" {
			sb.WriteString(line)
			continue
		}
		if delta > 0 {
			sb.WriteString(strings.Repeat(" ", delta))
			sb.WriteString(line)
		} else {
			lead, _ := leadingSpaces(line)
			remove := min(-delta, lead)
			sb.WriteString(line[remove:])
		}
	}
	return sb.String()
}

func replaceLineRanges(content string, matches []lineMatch, newText string) (string, int) {
	nl := "\n"
	if strings.Contains(content, "\r\n") {
		nl = "\r\n"
	}
	rawLines := splitKeepEnds(content)
	newLines := splitLines(newText)
	firstPos := 0
	for i := 0; i < matches[0].startLine && i < len(rawLines); i++ {
		firstPos += len(rawLines[i])
	}
	var sb strings.Builder
	cursor := 0
	for _, m := range matches {
		for _, l := range rawLines[cursor:m.startLine] {
			sb.WriteString(l)
		}
		hasTrailingNL := strings.HasSuffix(rawLines[m.endLine-1], "\n")
		for idx, l := range newLines {
			sb.WriteString(l)
			if idx < len(newLines)-1 || hasTrailingNL {
				sb.WriteString(nl)
			}
		}
		cursor = m.endLine
	}
	for _, l := range rawLines[cursor:] {
		sb.WriteString(l)
	}
	return sb.String(), firstPos
}

func splitKeepEnds(s string) []string {
	var out []string
	start := 0
	for i := 0; i < len(s); i++ {
		if s[i] == '\n' {
			out = append(out, s[start:i+1])
			start = i + 1
		}
	}
	if start < len(s) {
		out = append(out, s[start:])
	}
	return out
}

type similarCandidate struct {
	score float64
	start int
	seg   []string
}

func closestBlocksHint(content, oldStr string) string {
	fileLines := splitLines(content)
	oldLines := splitLines(oldStr)
	if len(fileLines) == 0 || len(oldLines) == 0 {
		return ""
	}
	win := min(len(oldLines), len(fileLines))
	scored := scoreSimilarWindows(fileLines, oldLines, win)
	selected := pickNonOverlappingCandidates(scored, win, maxSimilarCandidates)
	blocks := make([]string, 0, len(selected))
	for _, s := range selected {
		blocks = append(blocks, fmt.Sprintf(
			"--- lines %d-%d (similarity %.0f%%) ---\n%s",
			s.start, s.start+len(s.seg)-1, s.score*100, formatNumbered(s.seg, s.start),
		))
	}
	return strings.Join(blocks, "\n")
}

func scoreSimilarWindows(fileLines, oldLines []string, win int) []similarCandidate {
	targetSet := lineTokenSet(oldLines)
	step := 1
	if len(fileLines) > 2000 {
		step = len(fileLines) / 2000
	}
	var scored []similarCandidate
	for i := 0; i <= len(fileLines)-win; i += step {
		seg := fileLines[i : i+win]
		score := jaccardScore(targetSet, lineTokenSet(seg))
		if score >= 0.35 {
			scored = append(scored, similarCandidate{score: score, start: i + 1, seg: seg})
		}
	}
	slices.SortFunc(scored, func(a, b similarCandidate) int {
		if a.score > b.score {
			return -1
		}
		if a.score < b.score {
			return 1
		}
		return a.start - b.start
	})
	return scored
}

func pickNonOverlappingCandidates(scored []similarCandidate, win, limit int) []similarCandidate {
	var selected []similarCandidate
	for _, c := range scored {
		if overlapsSelected(selected, c.start, win) {
			continue
		}
		selected = append(selected, c)
		if len(selected) >= limit {
			break
		}
	}
	return selected
}

func overlapsSelected(selected []similarCandidate, start, win int) bool {
	for _, kept := range selected {
		d := start - kept.start
		if d < 0 {
			d = -d
		}
		if d < win {
			return true
		}
	}
	return false
}

func lineTokenSet(lines []string) map[string]struct{} {
	set := make(map[string]struct{}, len(lines)*4)
	for _, l := range lines {
		for _, tok := range strings.Fields(strings.ToLower(l)) {
			set[tok] = struct{}{}
		}
	}
	return set
}

func jaccardScore(a, b map[string]struct{}) float64 {
	if len(a) == 0 && len(b) == 0 {
		return 1
	}
	inter := 0
	for k := range a {
		if _, ok := b[k]; ok {
			inter++
		}
	}
	union := len(a) + len(b) - inter
	if union == 0 {
		return 0
	}
	return float64(inter) / float64(union)
}
