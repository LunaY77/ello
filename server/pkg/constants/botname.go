package constants

import (
	"fmt"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/LunaY77/ello/server/pkg/errno"
)

// BotNameMaxLength is the maximum rune length of a canonical single Bot display name.
const BotNameMaxLength = 64

var (
	botNameHorizontalWSRe = regexp.MustCompile(`[ \t\x{00a0}]+`)
	forbiddenBotNameChars = map[rune]struct{}{
		'@': {}, '/': {}, '\\': {}, '`': {}, '[': {}, ']': {}, '<': {}, '>': {},
	}
)

// ValidateBotName enforces Ello's single-name Bot policy across both Bot creation
// and inline Bot creation offers: strips leading '@', collapses horizontal
// whitespace, enforces 1..64 runes, and rejects forbidden punctuation or Unicode
// control, format, and line/paragraph separator characters.
func ValidateBotName(raw string) (string, error) {
	trimmed := strings.Trim(raw, " \t\u00a0")
	trimmed = strings.TrimLeft(trimmed, "@")
	collapsed := strings.Trim(botNameHorizontalWSRe.ReplaceAllString(trimmed, " "), " ")

	if collapsed == "" {
		return "", errno.ValidationError.WithMessage(fmt.Sprintf("Invalid bot name %q: name must not be empty.", raw)).WithDetails(map[string]string{
			"name":   raw,
			"reason": "empty",
		})
	}
	runeLen := utf8.RuneCountInString(collapsed)
	if runeLen > BotNameMaxLength {
		return "", errno.ValidationError.WithMessage(
			fmt.Sprintf("Invalid bot name %q: length %d exceeds %d characters.", raw, runeLen, BotNameMaxLength),
		).WithDetails(map[string]string{"name": raw})
	}
	for _, r := range collapsed {
		if _, bad := forbiddenBotNameChars[r]; bad {
			return "", errno.ValidationError.WithMessage(
				fmt.Sprintf("Invalid bot name %q: character %q is forbidden.", raw, r),
			).WithDetails(map[string]string{"name": raw, "forbidden_char": string(r)})
		}
		if r < 32 || unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || unicode.Is(unicode.Zl, r) || unicode.Is(unicode.Zp, r) {
			return "", errno.ValidationError.WithMessage(
				fmt.Sprintf("Invalid bot name %q: control or newline characters are forbidden.", raw),
			).WithDetails(map[string]string{"name": raw, "reason": "control_character"})
		}
	}
	return collapsed, nil
}
