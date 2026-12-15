package permission

import (
	"fmt"
	"regexp"
	"runtime"
	"strings"
)

// TokenKind classifies a lexical token produced by TokenizePOSIX.
type TokenKind string

// Canonical shell lexer token kinds.
const (
	TokenWord   TokenKind = "WORD"
	TokenOp     TokenKind = "OP"
	TokenRedir  TokenKind = "REDIR"
	TokenLParen TokenKind = "LPAREN"
	TokenRParen TokenKind = "RPAREN"
)

var (
	// EnvAssignRe matches leading POSIX inline environment variable assignments (KEY=VALUE).
	EnvAssignRe    = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*=.*$`)
	varExpansionRe = regexp.MustCompile(`^\$(?:[A-Za-z_][A-Za-z0-9_]*|[0-9?*@#$\-!_]|\{|\()`)
)

var controlOperators = map[string]struct{}{
	"&&": {}, "||": {}, ";": {}, "|": {}, "|&": {}, "&": {}, "\n": {},
}

var outputRedirOps = map[string]struct{}{
	">": {}, ">>": {}, ">|": {}, "&>": {}, "&>>": {}, "<>": {}, ">&": {},
}

var allRedirOps = map[string]struct{}{
	">": {}, ">>": {}, ">|": {}, "&>": {}, "&>>": {}, "<>": {}, ">&": {},
	"<": {}, "<<": {}, "<<-": {}, "<<<": {}, "<&": {},
}

// ShellParseError represents a lexical or grammatical error while parsing a
// shell command; parse errors always conservatively escalate to L2 approval.
type ShellParseError struct {
	Message string
}

// Error implements the standard error interface.
func (e *ShellParseError) Error() string {
	return e.Message
}

// ShellToken represents a single tokenized POSIX/Windows shell unit.
type ShellToken struct {
	Kind             TokenKind
	Value            string
	FD               string
	HasCmdSub        bool
	HasVarExp        bool
	HasProcSub       bool
	EmbeddedSnippets []string
}

// ParsedCommand represents a single simple command parsed from a token stream.
type ParsedCommand struct {
	EnvAssignments   []string
	Argv             []string
	Redirections     []ShellRedirectionInfo
	InSubshell       bool
	HasCmdSub        bool
	HasVarExp        bool
	HasProcSub       bool
	EmbeddedSnippets []string
}

func skipQuotedInParen(src string, idx int, quote byte, winMode bool) (int, error) {
	idx++
	for idx < len(src) {
		ch := src[idx]
		if quote == '"' && ch == '\\' && idx+1 < len(src) && (!winMode || src[idx+1] == '"') {
			idx += 2
			continue
		}
		if ch == quote {
			return idx + 1, nil
		}
		idx++
	}
	return 0, &ShellParseError{Message: "Unclosed quote inside command/process substitution."}
}

func scanBalancedParen(src string, start int, winMode bool) (string, int, error) {
	depth := 1
	idx := start
	for idx < len(src) && depth > 0 {
		ch := src[idx]
		if !winMode && ch == '\\' && idx+1 < len(src) {
			idx += 2
			continue
		}
		if ch == '\'' || ch == '"' {
			nextIdx, err := skipQuotedInParen(src, idx, ch, winMode)
			if err != nil {
				return "", 0, err
			}
			idx = nextIdx
			continue
		}
		switch ch {
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 {
				return src[start:idx], idx + 1, nil
			}
		}
		idx++
	}
	return "", 0, &ShellParseError{Message: "Unclosed command/process substitution parenthesis."}
}

func scanBackticks(src string, start int, winMode bool) (string, int, error) {
	idx := start
	var buf strings.Builder
	for idx < len(src) {
		ch := src[idx]
		if !winMode && ch == '\\' && idx+1 < len(src) {
			buf.WriteByte(src[idx+1])
			idx += 2
			continue
		}
		if ch == '`' {
			return buf.String(), idx + 1, nil
		}
		buf.WriteByte(ch)
		idx++
	}
	return "", 0, &ShellParseError{Message: "Unclosed backtick command substitution."}
}

func scanDoubleQuote(src string, start int, tok *ShellToken, out *strings.Builder, winMode bool) (int, error) {
	idx := start
	for idx < len(src) {
		ch := src[idx]
		if ch == '"' {
			return idx + 1, nil
		}
		if ch == '\\' && idx+1 < len(src) {
			idx = consumeDoubleQuoteEscape(src, idx, out, winMode)
			continue
		}
		if ch == '`' {
			snippet, nextIdx, err := scanBackticks(src, idx+1, winMode)
			if err != nil {
				return 0, err
			}
			tok.HasCmdSub = true
			tok.EmbeddedSnippets = append(tok.EmbeddedSnippets, snippet)
			out.WriteString("`" + snippet + "`")
			idx = nextIdx
			continue
		}
		if ch == '$' && idx+1 < len(src) && src[idx+1] == '(' {
			snippet, nextIdx, err := scanBalancedParen(src, idx+2, winMode)
			if err != nil {
				return 0, err
			}
			tok.HasCmdSub = true
			tok.EmbeddedSnippets = append(tok.EmbeddedSnippets, snippet)
			out.WriteString("$(" + snippet + ")")
			idx = nextIdx
			continue
		}
		if ch == '$' && varExpansionRe.MatchString(src[idx:]) {
			tok.HasVarExp = true
		}
		out.WriteByte(ch)
		idx++
	}
	return 0, &ShellParseError{Message: "Unclosed double quote."}
}

func consumeDoubleQuoteEscape(src string, idx int, out *strings.Builder, winMode bool) int {
	nxt := src[idx+1]
	if winMode {
		if nxt == '"' {
			out.WriteByte('"')
			return idx + 2
		}
		out.WriteByte('\\')
		return idx + 1
	}
	if nxt != '\n' {
		if nxt == '"' || nxt == '\\' || nxt == '$' || nxt == '`' {
			out.WriteByte(nxt)
		} else {
			out.WriteByte('\\')
			out.WriteByte(nxt)
		}
	}
	return idx + 2
}

func scanSingleQuote(src string, start int, out *strings.Builder) (int, error) {
	rel := strings.IndexByte(src[start:], '\'')
	if rel == -1 {
		return 0, &ShellParseError{Message: "Unclosed single quote."}
	}
	out.WriteString(src[start : start+rel])
	return start + rel + 1, nil
}

func matchOperator(src string, idx int) (TokenKind, string, bool) {
	for _, size := range []int{3, 2, 1} {
		if idx+size > len(src) {
			continue
		}
		cand := src[idx : idx+size]
		if _, ok := allRedirOps[cand]; ok {
			return TokenRedir, cand, true
		}
		if _, ok := controlOperators[cand]; ok {
			return TokenOp, cand, true
		}
	}
	switch src[idx] {
	case '(':
		return TokenLParen, "(", true
	case ')':
		return TokenRParen, ")", true
	default:
		return "", "", false
	}
}

func scanANSICSingleQuote(src string, start int, out *strings.Builder) (int, error) {
	idx := start
	for idx < len(src) {
		ch := src[idx]
		if ch == '\\' && idx+1 < len(src) {
			out.WriteByte(src[idx+1])
			idx += 2
			continue
		}
		if ch == '\'' {
			return idx + 1, nil
		}
		out.WriteByte(ch)
		idx++
	}
	return 0, &ShellParseError{Message: "Unclosed ANSI-C single quote."}
}

func scanDollarInWord(src string, idx int, tok *ShellToken, out *strings.Builder, winMode bool) (int, error) {
	var nxt byte
	if idx+1 < len(src) {
		nxt = src[idx+1]
	}
	if nxt == '(' {
		snippet, nextIdx, err := scanBalancedParen(src, idx+2, winMode)
		if err != nil {
			return 0, err
		}
		tok.HasCmdSub = true
		tok.EmbeddedSnippets = append(tok.EmbeddedSnippets, snippet)
		out.WriteString("$(" + snippet + ")")
		return nextIdx, nil
	}
	if nxt == '\'' {
		tok.HasVarExp = true
		return scanANSICSingleQuote(src, idx+2, out)
	}
	if varExpansionRe.MatchString(src[idx:]) {
		tok.HasVarExp = true
	}
	out.WriteByte('$')
	return idx + 1, nil
}

func scanSpecialWordChar(src string, idx int, tok *ShellToken, out *strings.Builder, winMode bool) (int, error) {
	ch := src[idx]
	switch ch {
	case '\'':
		return scanSingleQuote(src, idx+1, out)
	case '"':
		return scanDoubleQuote(src, idx+1, tok, out, winMode)
	case '\\':
		// Windows PowerShell/cmd treats backslash as a path separator rather than
		// an escape character; preserve it verbatim in Windows mode so unquoted
		// Windows paths (e.g. C:\Users\alice\.ssh\id_rsa) cannot hide escapes.
		if winMode {
			out.WriteByte('\\')
			return idx + 1, nil
		}
		if idx+1 >= len(src) {
			return 0, &ShellParseError{Message: "Trailing escape backslash."}
		}
		if src[idx+1] != '\n' {
			out.WriteByte(src[idx+1])
		}
		return idx + 2, nil
	case '`':
		snippet, nextIdx, err := scanBackticks(src, idx+1, winMode)
		if err != nil {
			return 0, err
		}
		tok.HasCmdSub = true
		tok.EmbeddedSnippets = append(tok.EmbeddedSnippets, snippet)
		out.WriteString("`" + snippet + "`")
		return nextIdx, nil
	case '$':
		return scanDollarInWord(src, idx, tok, out, winMode)
	default:
		out.WriteByte(ch)
		return idx + 1, nil
	}
}

func scanWord(src string, start int, winMode bool) (ShellToken, int, error) {
	idx := start
	var out strings.Builder
	tok := ShellToken{Kind: TokenWord}

	for idx < len(src) {
		ch := src[idx]
		if ch == ' ' || ch == '\t' || ch == '\r' {
			break
		}
		if (ch == '<' || ch == '>') && idx+1 < len(src) && src[idx+1] == '(' {
			snippet, nextIdx, err := scanBalancedParen(src, idx+2, winMode)
			if err != nil {
				return ShellToken{}, 0, err
			}
			tok.HasProcSub = true
			tok.EmbeddedSnippets = append(tok.EmbeddedSnippets, snippet)
			out.WriteByte(ch)
			out.WriteString("(" + snippet + ")")
			idx = nextIdx
			continue
		}
		if _, _, ok := matchOperator(src, idx); ok {
			break
		}
		nextIdx, err := scanSpecialWordChar(src, idx, &tok, &out, winMode)
		if err != nil {
			return ShellToken{}, 0, err
		}
		idx = nextIdx
	}

	tok.Value = out.String()
	return tok, idx, nil
}

func tryScanFDRedir(command string, idx int) (ShellToken, int, bool) {
	digitEnd := idx
	for digitEnd < len(command) && command[digitEnd] >= '0' && command[digitEnd] <= '9' {
		digitEnd++
	}
	if digitEnd >= len(command) || (command[digitEnd] != '<' && command[digitEnd] != '>') {
		return ShellToken{}, 0, false
	}
	kind, op, ok := matchOperator(command, digitEnd)
	if !ok || kind != TokenRedir {
		return ShellToken{}, 0, false
	}
	return ShellToken{Kind: TokenRedir, Value: op, FD: command[idx:digitEnd]}, digitEnd + len(op), true
}

func isCommentStart(command string, idx int) bool {
	if idx == 0 {
		return true
	}
	prev := command[idx-1]
	return prev == ' ' || prev == '\t' || prev == '\r' || prev == '\n' ||
		prev == ';' || prev == '|' || prev == '&' || prev == '('
}

// TokenizePOSIX scans a shell command string into a structured token stream.
// When preserveWinBackslash is nil, Windows mode defaults to runtime.GOOS == "windows".
func TokenizePOSIX(command string, preserveWinBackslash *bool) ([]ShellToken, error) {
	winMode := runtime.GOOS == "windows"
	if preserveWinBackslash != nil {
		winMode = *preserveWinBackslash
	}

	tokens := make([]ShellToken, 0, 8)
	idx := 0
	for idx < len(command) {
		idx = skipWhitespaceAndComments(command, idx)
		if idx >= len(command) {
			break
		}
		tok, nextIdx, err := nextShellToken(command, idx, winMode)
		if err != nil {
			return nil, err
		}
		tokens = append(tokens, tok)
		idx = nextIdx
	}
	return tokens, nil
}

func skipWhitespaceAndComments(command string, idx int) int {
	for idx < len(command) {
		ch := command[idx]
		if ch == ' ' || ch == '\t' || ch == '\r' {
			idx++
			continue
		}
		if ch == '#' && isCommentStart(command, idx) {
			nl := strings.IndexByte(command[idx:], '\n')
			if nl == -1 {
				return len(command)
			}
			idx += nl
			continue
		}
		break
	}
	return idx
}

func nextShellToken(command string, idx int, winMode bool) (ShellToken, int, error) {
	ch := command[idx]
	if (ch == '<' || ch == '>') && idx+1 < len(command) && command[idx+1] == '(' {
		return scanWord(command, idx, winMode)
	}
	if ch >= '0' && ch <= '9' {
		if tok, nextIdx, ok := tryScanFDRedir(command, idx); ok {
			return tok, nextIdx, nil
		}
	}
	if kind, op, ok := matchOperator(command, idx); ok {
		return ShellToken{Kind: kind, Value: op}, idx + len(op), nil
	}
	return scanWord(command, idx, winMode)
}

func mergeWordFlags(cmd *ParsedCommand, tok ShellToken) {
	if tok.HasCmdSub {
		cmd.HasCmdSub = true
	}
	if tok.HasVarExp {
		cmd.HasVarExp = true
	}
	if tok.HasProcSub {
		cmd.HasProcSub = true
	}
	if len(tok.EmbeddedSnippets) > 0 {
		cmd.EmbeddedSnippets = append(cmd.EmbeddedSnippets, tok.EmbeddedSnippets...)
	}
}

func appendWordToCommand(cur *ParsedCommand, tok ShellToken) bool {
	mergeWordFlags(cur, tok)
	if len(cur.Argv) == 0 && EnvAssignRe.MatchString(tok.Value) {
		cur.EnvAssignments = append(cur.EnvAssignments, tok.Value)
		return false
	}
	isGroup := len(cur.Argv) == 0 && (tok.Value == "{" || tok.Value == "}")
	if isGroup {
		cur.InSubshell = true
	}
	cur.Argv = append(cur.Argv, tok.Value)
	return isGroup
}

func consumeRedirection(cur *ParsedCommand, tokens []ShellToken, idx int) (int, error) {
	tok := tokens[idx]
	if idx+1 >= len(tokens) || tokens[idx+1].Kind != TokenWord {
		return 0, &ShellParseError{Message: fmt.Sprintf("Redirection '%s' missing target word.", tok.Value)}
	}
	target := tokens[idx+1]
	mergeWordFlags(cur, target)
	_, isOut := outputRedirOps[tok.Value]
	cur.Redirections = append(cur.Redirections, ShellRedirectionInfo{
		Operator: tok.Value,
		FD:       tok.FD,
		Target:   target.Value,
		IsOutput: isOut,
	})
	return idx + 2, nil
}

type tokenParserState struct {
	commands      []ParsedCommand
	operators     []string
	subshellDepth int
	hasSubshell   bool
	current       *ParsedCommand
}

func (s *tokenParserState) flush() {
	if s.current != nil {
		s.commands = append(s.commands, *s.current)
		s.current = nil
	}
}

func (s *tokenParserState) ensure() *ParsedCommand {
	if s.current == nil {
		s.current = &ParsedCommand{InSubshell: s.subshellDepth > 0}
	}
	return s.current
}

func (s *tokenParserState) handleParen(kind TokenKind) error {
	if kind == TokenLParen {
		s.subshellDepth++
	} else {
		s.subshellDepth--
	}
	if s.subshellDepth < 0 {
		return &ShellParseError{Message: "Unmatched closing parenthesis ')'."}
	}
	s.hasSubshell = true
	return nil
}

// ParseTokens converts a tokenized shell stream into simple commands,
// connecting control operators, and whether any subshell/group appeared.
func ParseTokens(tokens []ShellToken) (commands []ParsedCommand, operators []string, hasSubshell bool, err error) {
	var state tokenParserState
	for idx := 0; idx < len(tokens); {
		tok := tokens[idx]
		switch tok.Kind {
		case TokenLParen, TokenRParen:
			if pErr := state.handleParen(tok.Kind); pErr != nil {
				return nil, nil, false, pErr
			}
			idx++
		case TokenOp:
			state.flush()
			if tok.Value != "\n" || (len(state.commands) > 0 && idx+1 < len(tokens)) {
				state.operators = append(state.operators, tok.Value)
			}
			idx++
		case TokenRedir:
			nextIdx, rErr := consumeRedirection(state.ensure(), tokens, idx)
			if rErr != nil {
				return nil, nil, false, rErr
			}
			idx = nextIdx
		default:
			if appendWordToCommand(state.ensure(), tok) {
				state.hasSubshell = true
			}
			idx++
		}
	}

	if state.subshellDepth != 0 {
		return nil, nil, false, &ShellParseError{Message: "Unclosed subshell parenthesis '('."}
	}
	state.flush()
	return state.commands, state.operators, state.hasSubshell, nil
}
