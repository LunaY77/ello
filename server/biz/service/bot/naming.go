// Package bot implements Ello's Bot, BotFolder, Memory/SOUL/Tidy, WorkItem
// (with Range attachment streaming), and 7-kind Inbox approval domain services.
package bot

import (
	"encoding/base64"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/LunaY77/ello/server/pkg/errno"
)

// BotNameMaxLength is the maximum rune length of a canonical single Bot display name.
const BotNameMaxLength = 64

var (
	horizontalWSRe = regexp.MustCompile(`[ \t\x{00a0}]+`)
	fencedCodeRe   = regexp.MustCompile("(?s)(`{3,}|~{3,}).*?(`{3,}|~{3,})")
	inlineCodeRe   = regexp.MustCompile("`+[^\\n`]*`+")
	urlSpanRe      = regexp.MustCompile(`https?://\S+`)
)

var forbiddenBotNameChars = map[rune]struct{}{
	'@': {}, '/': {}, '\\': {}, '`': {}, '[': {}, ']': {}, '<': {}, '>': {},
}

var validLeftOpeningPunct = map[rune]struct{}{
	'(': {}, '[': {}, '{': {}, '（': {}, '「': {}, '『': {}, '【': {},
	'，': {}, '。': {}, '；': {}, '、': {}, '：': {}, '！': {}, '？': {},
	'"': {}, '\'': {}, '“': {}, '‘': {}, '\ufffc': {},
}

func isEmailLocalChar(r rune) bool {
	return (r >= 'A' && r <= 'Z') || (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') ||
		r == '.' || r == '_' || r == '+' || r == '-'
}

func isASCIITokenChar(r rune) bool {
	return (r >= 'A' && r <= 'Z') || (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') ||
		r == '_' || r == '-'
}

func hasControlOrNewlineChar(r rune) bool {
	if r < 32 {
		return true
	}
	return unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || unicode.Is(unicode.Zl, r) || unicode.Is(unicode.Zp, r)
}

// ValidateBotName enforces Ello's single-name Bot policy: strips leading '@',
// collapses horizontal whitespace, enforces 1..64 runes, and rejects forbidden
// punctuation or control/newline characters.
func ValidateBotName(raw string) (string, error) {
	trimmed := strings.Trim(raw, " \t\u00a0")
	trimmed = strings.TrimLeft(trimmed, "@")
	collapsed := strings.Trim(horizontalWSRe.ReplaceAllString(trimmed, " "), " ")

	if collapsed == "" {
		return "", errno.InvalidBotName.WithMessage(fmt.Sprintf("Invalid bot name %q: name must not be empty.", raw)).WithDetails(map[string]string{
			"name":   raw,
			"reason": "empty",
		})
	}
	runeLen := utf8.RuneCountInString(collapsed)
	if runeLen > BotNameMaxLength {
		return "", errno.InvalidBotName.WithMessage(
			fmt.Sprintf("Invalid bot name %q: length %d exceeds %d characters.", raw, runeLen, BotNameMaxLength),
		).WithDetails(map[string]string{
			"name": raw,
		})
	}
	for _, r := range collapsed {
		if _, bad := forbiddenBotNameChars[r]; bad {
			return "", errno.InvalidBotName.WithMessage(
				fmt.Sprintf("Invalid bot name %q: character %q is forbidden.", raw, r),
			).WithDetails(map[string]string{
				"name":           raw,
				"forbidden_char": string(r),
			})
		}
		if hasControlOrNewlineChar(r) {
			return "", errno.InvalidBotName.WithMessage(
				fmt.Sprintf("Invalid bot name %q: control or newline characters are forbidden.", raw),
			).WithDetails(map[string]string{
				"name":   raw,
				"reason": "control_character",
			})
		}
	}
	return collapsed, nil
}

// NormalizeBotNameKey validates raw and computes its case-insensitive unique
// database lookup key (zero '@' prefix).
func NormalizeBotNameKey(raw string) (string, error) {
	cleaned, err := ValidateBotName(raw)
	if err != nil {
		return "", err
	}
	return caseFoldString(cleaned), nil
}

func caseFoldString(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if r == 'ß' {
			b.WriteString("ss")
			continue
		}
		b.WriteRune(unicode.ToLower(r))
	}
	return b.String()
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

func isValidLeftMentionBoundary(runes []rune, atIdx int) bool {
	if atIdx == 0 {
		return true
	}
	prev := runes[atIdx-1]
	if isEmailLocalChar(prev) {
		return false
	}
	if unicode.IsSpace(prev) {
		return true
	}
	_, ok := validLeftOpeningPunct[prev]
	return ok
}

func isValidRightMentionBoundary(botRunes []rune, textRunes []rune, endIdx int) bool {
	if endIdx >= len(textRunes) {
		return true
	}
	next := textRunes[endIdx]
	if next == '/' {
		return false
	}
	if len(botRunes) > 0 && isASCIITokenChar(botRunes[len(botRunes)-1]) && isASCIITokenChar(next) {
		return false
	}
	return true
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

func matchLongestAt(atIdx int, origRunes, maskedRunes []rune, cands []mentionCandidate) (MentionTarget, int, bool) {
	for _, c := range cands {
		endIdx := atIdx + 1 + len(c.nameRune)
		if endIdx > len(maskedRunes) {
			continue
		}
		seg := string(maskedRunes[atIdx+1 : endIdx])
		if caseFoldString(seg) != c.key {
			continue
		}
		if !isValidRightMentionBoundary(c.nameRune, origRunes, endIdx) {
			continue
		}
		return c.target, endIdx, true
	}
	return MentionTarget{}, 0, false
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
		if maskedRunes[cursor] != '@' {
			cursor++
			continue
		}
		if !isValidLeftMentionBoundary(origRunes, cursor) {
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

// EncodeCursor encodes cursor tuple parts into URL-safe Base64.
func EncodeCursor(parts ...string) string {
	return base64.URLEncoding.EncodeToString([]byte(strings.Join(parts, "|")))
}

// DecodeCursor decodes a URL-safe Base64 cursor with an exact part count.
func DecodeCursor(cursor string, expectedParts int) ([]string, error) {
	if cursor == "" {
		return nil, nil
	}
	raw, err := base64.URLEncoding.DecodeString(cursor)
	if err != nil {
		return nil, errno.InvalidCursor.WithMessage("Invalid pagination cursor.")
	}
	parts := strings.Split(string(raw), "|")
	if len(parts) != expectedParts {
		return nil, errno.InvalidCursor.WithMessage("Invalid pagination cursor.")
	}
	for _, p := range parts {
		if p == "" {
			return nil, errno.InvalidCursor.WithMessage("Invalid pagination cursor.")
		}
	}
	return parts, nil
}

// DecodePairCursor decodes a 2-part keyset cursor (timestamp, id).
func DecodePairCursor(cursor string) (first, second string, present bool, err error) {
	if cursor == "" {
		return "", "", false, nil
	}
	parts, err := DecodeCursor(cursor, 2)
	if err != nil {
		return "", "", false, err
	}
	return parts[0], parts[1], true, nil
}

func clampPageLimit(limit, def, max int) int {
	if limit <= 0 {
		return def
	}
	if limit > max {
		return max
	}
	return limit
}
