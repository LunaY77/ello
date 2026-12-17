package permission

import (
	"strconv"
	"strings"
	"unicode/utf8"
)

// preprocessWindowsBackslashes escapes literal backslashes outside single
// quotes ('...') and ANSI-C quotes ($'...') so mvdan.cc/sh/v3/syntax preserves
// Windows path separators verbatim while keeping \" double-quote escapes intact.
func preprocessWindowsBackslashes(src string) string {
	if !strings.ContainsRune(src, '\\') {
		return src
	}
	var out strings.Builder
	out.Grow(len(src) + 16)
	state := winQuoteNone

	for i := 0; i < len(src); i++ {
		nextIdx, nextState := writeWinBackslashStep(src, i, state, &out)
		i = nextIdx
		state = nextState
	}
	return out.String()
}

type winQuoteState uint8

const (
	winQuoteNone winQuoteState = iota
	winQuoteSingle
	winQuoteANSIC
	winQuoteDouble
)

func writeWinBackslashStep(src string, i int, state winQuoteState, out *strings.Builder) (int, winQuoteState) {
	ch := src[i]
	switch state {
	case winQuoteSingle:
		out.WriteByte(ch)
		if ch == '\'' {
			return i, winQuoteNone
		}
		return i, winQuoteSingle
	case winQuoteANSIC:
		return writeWinBackslashANSIC(src, i, out)
	case winQuoteDouble:
		return writeWinBackslashDouble(src, i, out)
	default:
		return writeWinBackslashUnquoted(src, i, out)
	}
}

func writeWinBackslashANSIC(src string, i int, out *strings.Builder) (int, winQuoteState) {
	ch := src[i]
	if ch == '\\' && i+1 < len(src) {
		out.WriteByte(ch)
		out.WriteByte(src[i+1])
		return i + 1, winQuoteANSIC
	}
	out.WriteByte(ch)
	if ch == '\'' {
		return i, winQuoteNone
	}
	return i, winQuoteANSIC
}

func writeWinBackslashDouble(src string, i int, out *strings.Builder) (int, winQuoteState) {
	ch := src[i]
	if ch == '\\' {
		if i+1 < len(src) && src[i+1] == '"' {
			out.WriteString(`\"`)
			return i + 1, winQuoteDouble
		}
		out.WriteString(`\\`)
		return i, winQuoteDouble
	}
	out.WriteByte(ch)
	if ch == '"' {
		return i, winQuoteNone
	}
	return i, winQuoteDouble
}

func writeWinBackslashUnquoted(src string, i int, out *strings.Builder) (int, winQuoteState) {
	ch := src[i]
	switch ch {
	case '$':
		if i+1 < len(src) && src[i+1] == '\'' {
			out.WriteString(`$'`)
			return i + 1, winQuoteANSIC
		}
		out.WriteByte(ch)
	case '\'':
		out.WriteByte(ch)
		return i, winQuoteSingle
	case '"':
		out.WriteByte(ch)
		return i, winQuoteDouble
	case '\\':
		out.WriteString(`\\`)
	default:
		out.WriteByte(ch)
	}
	return i, winQuoteNone
}

// unescapePOSIXLit decodes unquoted POSIX backslash escapes inside a syntax.Lit
// token so obfuscated executables such as `o\p` resolve to their real name.
func unescapePOSIXLit(raw string) string {
	if !strings.ContainsRune(raw, '\\') {
		return raw
	}
	var out strings.Builder
	out.Grow(len(raw))
	for i := 0; i < len(raw); i++ {
		if raw[i] == '\\' && i+1 < len(raw) {
			if raw[i+1] != '\n' {
				out.WriteByte(raw[i+1])
			}
			i++
			continue
		}
		out.WriteByte(raw[i])
	}
	return out.String()
}

// unescapeDblQuotedLit decodes POSIX double-quote escapes (\", \\, \$, \`, and
// line continuations) inside a syntax.DblQuoted literal segment.
func unescapeDblQuotedLit(raw string) string {
	if !strings.ContainsRune(raw, '\\') {
		return raw
	}
	var out strings.Builder
	out.Grow(len(raw))
	for i := 0; i < len(raw); i++ {
		if raw[i] == '\\' && i+1 < len(raw) {
			nxt := raw[i+1]
			switch nxt {
			case '\n':
				i++
				continue
			case '"', '\\', '$', '`':
				out.WriteByte(nxt)
				i++
				continue
			}
		}
		out.WriteByte(raw[i])
	}
	return out.String()
}

// decodeANSIC decodes POSIX/Bash ANSI-C single-quoted escape sequences
// (\xHH, \NNN, \uHHHH, \UHHHHHHHH, \cX, and standard single-character escapes)
// so obfuscated commands like $'\x6f\x70' cannot evade L3 blocking.
func decodeANSIC(raw string) string {
	if !strings.ContainsRune(raw, '\\') {
		return raw
	}
	var out strings.Builder
	out.Grow(len(raw))
	for i := 0; i < len(raw); i++ {
		if raw[i] != '\\' || i+1 >= len(raw) {
			out.WriteByte(raw[i])
			continue
		}
		nextIdx := decodeANSICEscape(raw, i+1, &out)
		i = nextIdx - 1
	}
	return out.String()
}

func decodeANSICEscape(raw string, idx int, out *strings.Builder) int {
	ch := raw[idx]
	switch ch {
	case 'a':
		out.WriteByte('\a')
	case 'b':
		out.WriteByte('\b')
	case 'e', 'E':
		out.WriteByte(0x1b)
	case 'f':
		out.WriteByte('\f')
	case 'n':
		out.WriteByte('\n')
	case 'r':
		out.WriteByte('\r')
	case 't':
		out.WriteByte('\t')
	case 'v':
		out.WriteByte('\v')
	case '\\', '\'', '"', '?':
		out.WriteByte(ch)
	case 'x':
		return decodeHexEscape(raw, idx+1, 2, true, out)
	case 'u':
		return decodeHexEscape(raw, idx+1, 4, false, out)
	case 'U':
		return decodeHexEscape(raw, idx+1, 8, false, out)
	case 'c':
		if idx+1 < len(raw) {
			out.WriteByte(raw[idx+1] & 0x1f)
			return idx + 2
		}
		out.WriteString(`\c`)
	default:
		if ch >= '0' && ch <= '7' {
			return decodeOctalEscape(raw, idx, out)
		}
		out.WriteByte('\\')
		out.WriteByte(ch)
	}
	return idx + 1
}

func decodeHexEscape(raw string, start, maxDigits int, asByte bool, out *strings.Builder) int {
	end := start
	for end < len(raw) && end-start < maxDigits && isHexDigit(raw[end]) {
		end++
	}
	if end == start {
		out.WriteByte('\\')
		out.WriteByte(raw[start-1])
		return start
	}
	v, err := strconv.ParseUint(raw[start:end], 16, 32)
	if err != nil {
		return end
	}
	if asByte {
		out.WriteByte(byte(v))
		return end
	}
	r := rune(v)
	if utf8.ValidRune(r) {
		out.WriteRune(r)
	}
	return end
}

func decodeOctalEscape(raw string, start int, out *strings.Builder) int {
	end := start
	for end < len(raw) && end-start < 3 && raw[end] >= '0' && raw[end] <= '7' {
		end++
	}
	v, err := strconv.ParseUint(raw[start:end], 8, 16)
	if err == nil {
		out.WriteByte(byte(v & 0xff))
	}
	return end
}

func isHexDigit(b byte) bool {
	return (b >= '0' && b <= '9') || (b >= 'a' && b <= 'f') || (b >= 'A' && b <= 'F')
}
