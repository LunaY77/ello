package memory

import (
	"strings"
	"unicode"
)

// TokenizeForIndex converts raw text (Chinese, English, file paths, and code
// identifiers) into a space-delimited normalized token stream optimized for
// SQLite FTS5 with unicode61 tokenchars '_-=#'.
//
// Tokenization invariants:
//   - Contiguous CJK ideograph runs emit all sliding bigrams followed by all
//     unigrams so two-character and multi-character Chinese queries achieve
//     high precision while single-character queries still recall.
//   - Mixed Chinese/ASCII runs without whitespace (such as "使用Go编写") split
//     cleanly on script boundaries into ("使用", "使", "用", "go", "编写", "编", "写").
//   - Path and dotted selectors ('/' and '.') always act as token separators so
//     sub-path queries like "biz/service/agent" match "server/biz/service/agent".
//   - Compound code tokens preserving '_', '-', '=', '#' (such as "CGO_ENABLED=0",
//     "#440", "event_waits", "SpanAttributeRedactor") emit both the intact
//     lowercased identifier and its snake_case / kebab-case / CamelCase subwords.
func TokenizeForIndex(text string) string {
	if strings.TrimSpace(text) == "" {
		return ""
	}
	var out []string
	appendUniqueRun := func(tok string) {
		if tok != "" {
			out = append(out, tok)
		}
	}

	runes := []rune(text)
	n := len(runes)
	i := 0
	for i < n {
		r := runes[i]
		switch {
		case isCJKRune(r):
			start := i
			for i < n && isCJKRune(runes[i]) {
				i++
			}
			cjkRun := runes[start:i]
			for j := 0; j+1 < len(cjkRun); j++ {
				appendUniqueRun(string(cjkRun[j : j+2]))
			}
			for _, cr := range cjkRun {
				appendUniqueRun(string(cr))
			}

		case isCodeIdentRune(r):
			start := i
			for i < n && isCodeIdentRune(runes[i]) {
				i++
			}
			rawTok := trimIdentPunct(string(runes[start:i]))
			if rawTok == "" {
				continue
			}
			lowerFull := strings.ToLower(rawTok)
			appendUniqueRun(lowerFull)
			for _, sub := range splitCodeSubwords(rawTok) {
				if sub != "" && sub != lowerFull {
					appendUniqueRun(sub)
				}
			}

		default:
			// Separators including whitespace, '/', '.', quotes, brackets, etc.
			i++
		}
	}
	return strings.Join(out, " ")
}

const maxFTSQueryClauses = 32

// BuildFTSMatchQuery compiles a user search query into a safe SQLite FTS5 MATCH
// boolean expression aligned with TokenizeForIndex. Returns "" when rawQuery
// contains no searchable tokens, and bounds clause count so oversized queries
// never overflow the SQLite FTS5 expression parser.
func BuildFTSMatchQuery(rawQuery string) string {
	if strings.TrimSpace(rawQuery) == "" {
		return ""
	}
	var clauses []string
	seen := make(map[string]struct{}, 16)
	addClause := func(clause string) bool {
		if clause == "" {
			return false
		}
		if _, dup := seen[clause]; dup {
			return false
		}
		seen[clause] = struct{}{}
		clauses = append(clauses, clause)
		return len(clauses) >= maxFTSQueryClauses
	}

	runes := []rune(rawQuery)
	n := len(runes)
	i := 0
	for i < n {
		r := runes[i]
		switch {
		case isCJKRune(r):
			start := i
			for i < n && isCJKRune(runes[i]) {
				i++
			}
			if addClause(buildCJKQueryClause(runes[start:i])) {
				return strings.Join(clauses, " AND ")
			}

		case isCodeIdentRune(r):
			start := i
			for i < n && isCodeIdentRune(runes[i]) {
				i++
			}
			rawTok := trimIdentPunct(string(runes[start:i]))
			if rawTok == "" {
				continue
			}
			if addClause(quoteFTSToken(strings.ToLower(rawTok))) {
				return strings.Join(clauses, " AND ")
			}

		default:
			i++
		}
	}
	if len(clauses) == 0 {
		return ""
	}
	return strings.Join(clauses, " AND ")
}

func buildCJKQueryClause(cjkRun []rune) string {
	switch len(cjkRun) {
	case 0:
		return ""
	case 1:
		return quoteFTSToken(string(cjkRun))
	case 2:
		return quoteFTSToken(string(cjkRun))
	case 3:
		b1 := quoteFTSToken(string(cjkRun[0:2]))
		b2 := quoteFTSToken(string(cjkRun[1:3]))
		return "(" + b1 + " AND " + b2 + ")"
	default:
		// For 4+ character CJK compounds (e.g. "飞书鉴权", "并发读写", "中文分词"),
		// combine full sliding bigrams (highest BM25 rank for exact contiguous phrase)
		// with non-overlapping covering bigrams (recalls compounds separated by particles).
		sliding := make([]string, 0, len(cjkRun)-1)
		for j := 0; j+1 < len(cjkRun); j++ {
			sliding = append(sliding, quoteFTSToken(string(cjkRun[j:j+2])))
		}
		var covering []string
		for j := 0; j+1 < len(cjkRun); j += 2 {
			covering = append(covering, quoteFTSToken(string(cjkRun[j:j+2])))
		}
		if len(cjkRun)%2 == 1 {
			covering = append(covering, quoteFTSToken(string(cjkRun[len(cjkRun)-2:])))
		}
		strictExpr := "(" + strings.Join(sliding, " AND ") + ")"
		coverExpr := "(" + strings.Join(covering, " AND ") + ")"
		if strictExpr == coverExpr {
			return strictExpr
		}
		return "(" + strictExpr + " OR " + coverExpr + ")"
	}
}

func quoteFTSToken(tok string) string {
	escaped := strings.ReplaceAll(tok, `"`, `""`)
	return `"` + escaped + `"`
}

func isCJKRune(r rune) bool {
	return unicode.Is(unicode.Han, r) ||
		unicode.Is(unicode.Hiragana, r) ||
		unicode.Is(unicode.Katakana, r) ||
		unicode.Is(unicode.Hangul, r)
}

func isCodeIdentRune(r rune) bool {
	if r == '_' || r == '-' || r == '=' || r == '#' {
		return true
	}
	if isCJKRune(r) {
		return false
	}
	return unicode.IsLetter(r) || unicode.IsDigit(r)
}

// trimIdentPunct strips leading/trailing '-', '_', '=' when isolated while
// preserving leading '#' on issue/PR tokens like "#440" and trailing values
// like "CGO_ENABLED=0".
func trimIdentPunct(s string) string {
	s = strings.Trim(s, "-_=")
	if s == "#" {
		return ""
	}
	// Collapse trailing '#' while keeping leading '#440'.
	s = strings.TrimRight(s, "#-_=")
	if s == "" || s == "#" {
		return ""
	}
	return s
}

// splitCodeSubwords breaks an identifier on '_', '-', '=', '#' delimiters as
// well as CamelCase and letter/digit transitions.
func splitCodeSubwords(raw string) []string {
	segments := strings.FieldsFunc(raw, func(r rune) bool {
		return r == '_' || r == '-' || r == '=' || r == '#'
	})
	var out []string
	seen := make(map[string]struct{}, len(segments)*2)
	emit := func(part string) {
		low := strings.ToLower(strings.TrimSpace(part))
		if low == "" {
			return
		}
		if _, ok := seen[low]; !ok {
			seen[low] = struct{}{}
			out = append(out, low)
		}
	}
	for _, seg := range segments {
		if seg == "" {
			continue
		}
		emit(seg)
		for _, camel := range splitCamelCaseRunes([]rune(seg)) {
			emit(camel)
		}
	}
	return out
}

func splitCamelCaseRunes(rs []rune) []string {
	if len(rs) <= 1 {
		return nil
	}
	var parts []string
	start := 0
	for i := 1; i < len(rs); i++ {
		prev := rs[i-1]
		cur := rs[i]
		var next rune
		hasNext := i+1 < len(rs)
		if hasNext {
			next = rs[i+1]
		}

		splitHere := false
		switch {
		// lower -> Upper (e.g. "spanAttribute" -> "span" | "Attribute")
		case unicode.IsLower(prev) && unicode.IsUpper(cur):
			splitHere = true
		// Acronym -> Upper+lower (e.g. "HTTPServer" -> "HTTP" | "Server")
		case unicode.IsUpper(prev) && unicode.IsUpper(cur) && hasNext && unicode.IsLower(next):
			splitHere = true
		// Letter <-> Digit boundary (e.g. "FTS5" -> "FTS" | "5")
		case (unicode.IsLetter(prev) && unicode.IsDigit(cur)) || (unicode.IsDigit(prev) && unicode.IsLetter(cur)):
			splitHere = true
		}
		if splitHere {
			parts = append(parts, string(rs[start:i]))
			start = i
		}
	}
	parts = append(parts, string(rs[start:]))
	return parts
}
