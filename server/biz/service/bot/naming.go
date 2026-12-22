package bot

import (
	"regexp"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/cases"

	"github.com/LunaY77/ello/server/pkg/constants"
)

// BotNameMaxLength is the maximum rune length of a canonical single Bot display name.
const BotNameMaxLength = constants.BotNameMaxLength

var (
	fencedCodeRe = regexp.MustCompile("(?s)(`{3,}|~{3,}).*?(`{3,}|~{3,})")
	inlineCodeRe = regexp.MustCompile("`+[^\\n`]*`+")
	urlSpanRe    = regexp.MustCompile(`https?://\S+`)

	validLeftOpeningPunct = map[rune]struct{}{
		'(': {}, '[': {}, '{': {}, '（': {}, '「': {}, '『': {}, '【': {},
		'，': {}, '。': {}, '；': {}, '、': {}, '：': {}, '！': {}, '？': {},
		'"': {}, '\'': {}, '“': {}, '‘': {}, '\ufffc': {},
	}
)

// ---- Naming & @mention Matching ----

// ValidateBotName enforces Ello's single-name Bot policy by delegating to the
// canonical constants.ValidateBotName validator shared across bot and session services.
func ValidateBotName(raw string) (string, error) {
	return constants.ValidateBotName(raw)
}

// NormalizeBotNameKey validates raw and computes its Unicode case-folded unique
// database lookup key (zero '@' prefix).
func NormalizeBotNameKey(raw string) (string, error) {
	cleaned, err := ValidateBotName(raw)
	if err != nil {
		return "", err
	}
	return caseFoldString(cleaned), nil
}

// caseFoldString performs standard Unicode full case-folding (including ß -> ss
// and locale-independent folding) via golang.org/x/text/cases.
func caseFoldString(s string) string {
	return cases.Fold().String(s)
}

// MentionTarget is the minimal Bot projection required for longest-prefix @mention matching.
type MentionTarget struct {
	ID      string
	Name    string
	NameKey string
}

// MaskNonMentionSpans replaces fenced code blocks, inline code spans, and
// http(s):// URLs with equal-length ASCII spaces while preserving indices.
func MaskNonMentionSpans(text string) string {
	blank := func(s string) string {
		return strings.Repeat(" ", utf8.RuneCountInString(s))
	}
	masked := fencedCodeRe.ReplaceAllStringFunc(text, blank)
	masked = inlineCodeRe.ReplaceAllStringFunc(masked, blank)
	return urlSpanRe.ReplaceAllStringFunc(masked, blank)
}

// MatchBotMentionsLongest matches @mentions against active bots in descending
// name-length order while ignoring code blocks and URLs, returning deduplicated
// targets in first-mention order.
func MatchBotMentionsLongest(text string, active []MentionTarget) []MentionTarget {
	if text == "" || len(active) == 0 {
		return nil
	}
	origRunes := []rune(text)
	maskedRunes := []rune(MaskNonMentionSpans(text))
	cands := sortedMentionCandidates(active)
	if len(cands) == 0 {
		return nil
	}
	seen := make(map[string]struct{})
	var matched []MentionTarget
	for cursor := 0; cursor < len(maskedRunes); {
		if maskedRunes[cursor] != '@' || !isValidLeftMentionBoundary(origRunes, cursor) {
			cursor++
			continue
		}
		hit, endIdx, ok := matchLongestAt(cursor, origRunes, maskedRunes, cands)
		if !ok {
			cursor++
			continue
		}
		if _, dup := seen[hit.ID]; !dup {
			seen[hit.ID] = struct{}{}
			matched = append(matched, hit)
		}
		cursor = endIdx
	}
	return matched
}

// MatchLeadingBotMention matches a leading "@<Bot Name> [body]" prefix.
func MatchLeadingBotMention(text string, active []MentionTarget) (target MentionTarget, body string, ok bool) {
	trimmed := strings.TrimSpace(text)
	if !strings.HasPrefix(trimmed, "@") || len(active) == 0 {
		return MentionTarget{}, "", false
	}
	runes := []rune(trimmed)
	cands := sortedMentionCandidates(active)
	hit, endIdx, found := matchLongestAt(0, runes, runes, cands)
	if !found {
		return MentionTarget{}, "", false
	}
	return hit, strings.TrimSpace(string(runes[endIdx:])), true
}

type mentionCandidate struct {
	target   MentionTarget
	nameRune []rune
	key      string
}

func sortedMentionCandidates(active []MentionTarget) []mentionCandidate {
	out := make([]mentionCandidate, 0, len(active))
	for _, b := range active {
		if b.Name == "" {
			continue
		}
		key := b.NameKey
		if key == "" {
			key = caseFoldString(b.Name)
		}
		out = append(out, mentionCandidate{
			target:   b,
			nameRune: []rune(b.Name),
			key:      key,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if len(out[i].nameRune) != len(out[j].nameRune) {
			return len(out[i].nameRune) > len(out[j].nameRune)
		}
		return out[i].target.ID < out[j].target.ID
	})
	return out
}

func isValidLeftMentionBoundary(runes []rune, atIdx int) bool {
	if atIdx == 0 {
		return true
	}
	prev := runes[atIdx-1]
	isEmailLocal := (prev >= 'A' && prev <= 'Z') || (prev >= 'a' && prev <= 'z') ||
		(prev >= '0' && prev <= '9') || prev == '.' || prev == '_' || prev == '+' || prev == '-'
	if isEmailLocal {
		return false
	}
	if unicode.IsSpace(prev) {
		return true
	}
	_, ok := validLeftOpeningPunct[prev]
	return ok
}

func matchLongestAt(atIdx int, origRunes, maskedRunes []rune, cands []mentionCandidate) (MentionTarget, int, bool) {
	isASCIIToken := func(r rune) bool {
		return (r >= 'A' && r <= 'Z') || (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '_' || r == '-'
	}
	for _, c := range cands {
		endIdx := atIdx + 1 + len(c.nameRune)
		if endIdx > len(maskedRunes) {
			continue
		}
		seg := string(maskedRunes[atIdx+1 : endIdx])
		if caseFoldString(seg) != c.key {
			continue
		}
		if endIdx < len(origRunes) {
			next := origRunes[endIdx]
			if next == '/' {
				continue
			}
			if len(c.nameRune) > 0 && isASCIIToken(c.nameRune[len(c.nameRune)-1]) && isASCIIToken(next) {
				continue
			}
		}
		return c.target, endIdx, true
	}
	return MentionTarget{}, 0, false
}
