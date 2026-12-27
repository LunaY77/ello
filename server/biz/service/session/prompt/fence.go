package prompt

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// SanitizeFenceContent normalizes line endings to LF, strips invalid UTF-8
// byte sequences, removes C0/C1 control characters (preserving '\n' and '\t'),
// and strips invisible Unicode format characters (category Cf, including
// zero-width spaces, joiners, BOM, bidi overrides, and Unicode tag characters)
// so untrusted memory or document text cannot smuggle hidden prompt tokens or
// split closing fence delimiters with zero-width runes.
func SanitizeFenceContent(text string) string {
	if text == "" {
		return ""
	}
	var b strings.Builder
	b.Grow(len(text))

	for i := 0; i < len(text); {
		if text[i] == '\r' {
			b.WriteByte('\n')
			if i+1 < len(text) && text[i+1] == '\n' {
				i += 2
			} else {
				i++
			}
			continue
		}
		r, size := utf8.DecodeRuneInString(text[i:])
		if r == utf8.RuneError && size == 1 {
			i++
			continue
		}
		i += size

		switch r {
		case '\n', '\t':
			b.WriteRune(r)
		case '\u2028', '\u2029':
			b.WriteByte('\n')
		default:
			if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
				continue
			}
			b.WriteRune(r)
		}
	}
	return b.String()
}

// FenceQuotedText scrubs invisible control and zero-width characters from text,
// scans the sanitized content in a single pass for the longest consecutive run
// of '>' characters (L), and wraps the content in matching lines of max(3, L+1)
// '<' and '>' delimiters so untrusted text can never prematurely close the fence.
func FenceQuotedText(text string) string {
	cleaned := strings.TrimRight(SanitizeFenceContent(text), "\n")
	maxGreaterRun := 0
	curRun := 0
	for i := 0; i < len(cleaned); i++ {
		if cleaned[i] == '>' {
			curRun++
			if curRun > maxGreaterRun {
				maxGreaterRun = curRun
			}
		} else {
			curRun = 0
		}
	}
	width := max(3, maxGreaterRun+1)
	openFence := strings.Repeat("<", width)
	closeFence := strings.Repeat(">", width)
	return openFence + "\n" + cleaned + "\n" + closeFence
}
