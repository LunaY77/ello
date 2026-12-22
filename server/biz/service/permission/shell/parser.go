package shell

import (
	"bytes"
	"fmt"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"unicode/utf8"

	"mvdan.cc/sh/v3/syntax"
)

// EnvAssignRe matches leading POSIX inline environment variable assignments (KEY=VALUE).
var EnvAssignRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*=.*$`)

var outputRedirOps = map[string]struct{}{
	">": {}, ">>": {}, ">|": {}, "&>": {}, "&>>": {}, "<>": {}, ">&": {},
}

// ParseError represents a lexical or grammatical error while parsing a shell
// command; parse errors always conservatively escalate to L2 approval (after
// running fail-closed raw L3 scanning).
type ParseError struct {
	Message string
}

// Error implements the standard error interface.
func (e *ParseError) Error() string {
	return e.Message
}

// ParsedCommand represents a single simple command extracted from a shell AST.
type ParsedCommand struct {
	EnvAssignments     []string
	Argv               []string
	Redirections       []RedirectionInfo
	InSubshell         bool
	HasCmdSub          bool
	HasVarExp          bool
	HasProcSub         bool
	Argv0HasCmdSub     bool
	Argv0UnresolvedVar bool
	Argv0Candidates    []string
	EmbeddedSnippets   []string
	HeredocScripts     []string
}

// ParsedAST holds all simple commands, control operators, and structural flags
// extracted from a mvdan.cc/sh/v3/syntax parse tree.
type ParsedAST struct {
	Commands    []ParsedCommand
	Operators   []string
	HasCompound bool
	HasSubshell bool
}

// ParseAST parses command using mvdan.cc/sh/v3/syntax (Bash dialect) and walks
// all simple and compound statements, redirections, heredocs, command/process
// substitutions, arithmetic expansions, and ANSI-C quotes ($'...').
//
// When preserveWinBackslash is true (or nil on Windows), unquoted backslashes
// are escaped prior to POSIX parsing so Windows paths (such as
// C:\Users\alice\.ssh\id_rsa) cannot be mangled by POSIX escape rules.
func ParseAST(command string, preserveWinBackslash *bool) (*ParsedAST, error) {
	winMode := runtime.GOOS == "windows"
	if preserveWinBackslash != nil {
		winMode = *preserveWinBackslash
	}
	src := command
	if winMode {
		src = preprocessWindowsBackslashes(command)
	}
	parser := syntax.NewParser(syntax.Variant(syntax.LangBash))
	file, err := parser.Parse(strings.NewReader(src), "")
	if err != nil {
		return nil, &ParseError{Message: err.Error()}
	}
	w := &astWalker{
		varEnv: make(map[string]string, 4),
	}
	w.walkStmts(file.Stmts, false)
	return &ParsedAST{
		Commands:    w.commands,
		Operators:   w.operators,
		HasCompound: w.hasCompound,
		HasSubshell: w.hasSubshell,
	}, nil
}

type astWalker struct {
	commands      []ParsedCommand
	operators     []string
	hasCompound   bool
	hasSubshell   bool
	subshellDepth int
	varEnv        map[string]string
}

type wordEvalFlags struct {
	hasCmdSub        bool
	hasVarExp        bool
	hasProcSub       bool
	hasUnresolvedVar bool
	snippets         []string
	paramFallbacks   []string
}

func (w *astWalker) walkStmts(stmts []*syntax.Stmt, nestedCompound bool) {
	if len(stmts) > 1 {
		w.hasCompound = true
	}
	for i, st := range stmts {
		if i > 0 {
			w.operators = append(w.operators, ";")
		}
		w.walkStmt(st, nestedCompound)
	}
}

func (w *astWalker) walkStmt(st *syntax.Stmt, nestedCompound bool) {
	if st == nil {
		return
	}
	if st.Negated {
		w.hasCompound = true
	}
	if st.Background {
		w.operators = append(w.operators, "&")
	}

	var stmtRedirs []RedirectionInfo
	var stmtHdocs []string
	var redirFlags wordEvalFlags
	for _, r := range st.Redirs {
		info, hdoc := w.evalRedirect(r, &redirFlags)
		if info.Operator != "" {
			stmtRedirs = append(stmtRedirs, info)
		}
		if hdoc != "" {
			stmtHdocs = append(stmtHdocs, hdoc)
		}
	}

	if st.Cmd == nil {
		if len(stmtRedirs) > 0 || len(redirFlags.snippets) > 0 {
			w.commands = append(w.commands, ParsedCommand{
				Redirections:     stmtRedirs,
				InSubshell:       w.subshellDepth > 0 || nestedCompound,
				HasCmdSub:        redirFlags.hasCmdSub,
				HasVarExp:        redirFlags.hasVarExp,
				HasProcSub:       redirFlags.hasProcSub,
				EmbeddedSnippets: redirFlags.snippets,
				HeredocScripts:   stmtHdocs,
			})
		}
		return
	}

	if call, ok := st.Cmd.(*syntax.CallExpr); ok {
		w.walkCallExpr(call, stmtRedirs, stmtHdocs, redirFlags, nestedCompound)
		return
	}
	w.walkCompoundCmd(st.Cmd, stmtRedirs, stmtHdocs, redirFlags)
}

func (w *astWalker) walkCallExpr(
	call *syntax.CallExpr,
	redirs []RedirectionInfo,
	hdocs []string,
	redirFlags wordEvalFlags,
	nestedCompound bool,
) {
	cmd := ParsedCommand{
		Redirections:     redirs,
		InSubshell:       w.subshellDepth > 0 || nestedCompound,
		HasCmdSub:        redirFlags.hasCmdSub,
		HasVarExp:        redirFlags.hasVarExp,
		HasProcSub:       redirFlags.hasProcSub,
		EmbeddedSnippets: append([]string(nil), redirFlags.snippets...),
		HeredocScripts:   hdocs,
	}

	for _, assign := range call.Assigns {
		w.recordAssign(assign, len(call.Args) == 0, &cmd)
	}
	for i, arg := range call.Args {
		var argFlags wordEvalFlags
		val := w.evalWord(arg, &argFlags)
		cmd.Argv = append(cmd.Argv, val)
		cmd.HasCmdSub = cmd.HasCmdSub || argFlags.hasCmdSub
		cmd.HasVarExp = cmd.HasVarExp || argFlags.hasVarExp
		cmd.HasProcSub = cmd.HasProcSub || argFlags.hasProcSub
		cmd.EmbeddedSnippets = append(cmd.EmbeddedSnippets, argFlags.snippets...)
		if i == 0 {
			cmd.Argv0HasCmdSub = argFlags.hasCmdSub
			cmd.Argv0UnresolvedVar = argFlags.hasUnresolvedVar
			if len(argFlags.paramFallbacks) > 0 {
				cmd.Argv0Candidates = append(cmd.Argv0Candidates, argFlags.paramFallbacks...)
			}
		}
	}
	w.commands = append(w.commands, cmd)
}

func (w *astWalker) recordAssign(assign *syntax.Assign, persistVar bool, cmd *ParsedCommand) {
	if assign == nil {
		return
	}
	name := ""
	if assign.Name != nil {
		name = assign.Name.Value
	}
	var vf wordEvalFlags
	val := ""
	if assign.Value != nil {
		val = w.evalWord(assign.Value, &vf)
	}
	if assign.Array != nil {
		for _, elem := range assign.Array.Elems {
			if elem.Value != nil {
				_ = w.evalWord(elem.Value, &vf)
			}
		}
	}
	cmd.HasCmdSub = cmd.HasCmdSub || vf.hasCmdSub
	cmd.HasVarExp = cmd.HasVarExp || vf.hasVarExp
	cmd.HasProcSub = cmd.HasProcSub || vf.hasProcSub
	cmd.EmbeddedSnippets = append(cmd.EmbeddedSnippets, vf.snippets...)
	if name != "" {
		cmd.EnvAssignments = append(cmd.EnvAssignments, name+"="+val)
		// Propagate static literal assignments (e.g. CMD=op; $CMD item get)
		// so variable indirection cannot bypass L3 CLI blocking.
		if persistVar && !vf.hasCmdSub && !vf.hasUnresolvedVar && assign.Array == nil {
			if assign.Append {
				w.varEnv[name] += val
			} else {
				w.varEnv[name] = val
			}
		}
	}
}

func (w *astWalker) walkCompoundCmd(
	cmd syntax.Command,
	redirs []RedirectionInfo,
	hdocs []string,
	redirFlags wordEvalFlags,
) {
	if len(redirs) > 0 || len(redirFlags.snippets) > 0 {
		w.commands = append(w.commands, ParsedCommand{
			Redirections:     redirs,
			InSubshell:       true,
			HasCmdSub:        redirFlags.hasCmdSub,
			HasVarExp:        redirFlags.hasVarExp,
			HasProcSub:       redirFlags.hasProcSub,
			EmbeddedSnippets: redirFlags.snippets,
		})
	}
	innerStart := len(w.commands)
	switch node := cmd.(type) {
	case *syntax.BinaryCmd:
		w.operators = append(w.operators, node.Op.String())
		w.walkStmt(node.X, false)
		w.walkStmt(node.Y, false)
	case *syntax.Subshell:
		w.hasSubshell = true
		w.subshellDepth++
		w.walkStmts(node.Stmts, true)
		w.subshellDepth--
	case *syntax.Block:
		w.hasSubshell = true
		w.walkStmts(node.Stmts, true)
	case *syntax.IfClause:
		w.hasCompound = true
		for cur := node; cur != nil; cur = cur.Else {
			w.walkStmts(cur.Cond, true)
			w.walkStmts(cur.Then, true)
		}
	case *syntax.WhileClause:
		w.hasCompound = true
		w.walkStmts(node.Cond, true)
		w.walkStmts(node.Do, true)
	case *syntax.ForClause:
		w.hasCompound = true
		var lf wordEvalFlags
		switch l := node.Loop.(type) {
		case *syntax.WordIter:
			for _, item := range l.Items {
				_ = w.evalWord(item, &lf)
			}
		case *syntax.CStyleLoop:
			w.walkArithmExpr(l.Init, &lf)
			w.walkArithmExpr(l.Cond, &lf)
			w.walkArithmExpr(l.Post, &lf)
		}
		w.recordExprFlags(lf)
		w.walkStmts(node.Do, true)
	case *syntax.CaseClause:
		w.hasCompound = true
		var cf wordEvalFlags
		if node.Word != nil {
			_ = w.evalWord(node.Word, &cf)
		}
		for _, item := range node.Items {
			for _, pat := range item.Patterns {
				_ = w.evalWord(pat, &cf)
			}
			w.walkStmts(item.Stmts, true)
		}
		w.recordExprFlags(cf)
	case *syntax.FuncDecl:
		w.hasCompound = true
		w.walkStmt(node.Body, true)
	case *syntax.TimeClause:
		w.hasCompound = true
		w.walkStmt(node.Stmt, true)
	case *syntax.CoprocClause:
		w.hasCompound = true
		w.walkStmt(node.Stmt, true)
	case *syntax.DeclClause:
		w.hasCompound = true
		dc := ParsedCommand{
			Argv:       []string{node.Variant.Value},
			InSubshell: w.subshellDepth > 0,
		}
		for _, assign := range node.Args {
			w.recordAssign(assign, true, &dc)
		}
		w.commands = append(w.commands, dc)
	case *syntax.TestClause:
		w.hasCompound = true
		if node.X != nil {
			var tf wordEvalFlags
			syntax.Walk(node.X, func(n syntax.Node) bool {
				if word, ok := n.(*syntax.Word); ok {
					_ = w.evalWord(word, &tf)
					return false
				}
				return true
			})
			w.recordExprFlags(tf)
		}
	case *syntax.ArithmCmd:
		w.hasCompound = true
		var af wordEvalFlags
		w.walkArithmExpr(node.X, &af)
		w.recordExprFlags(af)
	case *syntax.LetClause:
		w.hasCompound = true
		var af wordEvalFlags
		for _, expr := range node.Exprs {
			w.walkArithmExpr(expr, &af)
		}
		w.recordExprFlags(af)
	}

	// Propagate compound-level heredoc/herestring stdin payloads (e.g.
	// `{ sh; } <<EOF`, `(bash) <<EOF`, `if ...; fi <<< ...`) to every inner
	// command executed inside the compound construct so shell interpreters
	// reading inherited stdin cannot evade nested L3 analysis.
	if len(hdocs) > 0 {
		for i := innerStart; i < len(w.commands); i++ {
			if len(w.commands[i].Argv) > 0 {
				w.commands[i].HeredocScripts = append(w.commands[i].HeredocScripts, hdocs...)
			}
		}
	}
}

func (w *astWalker) recordExprFlags(f wordEvalFlags) {
	if !f.hasCmdSub && !f.hasVarExp && !f.hasProcSub && len(f.snippets) == 0 {
		return
	}
	w.commands = append(w.commands, ParsedCommand{
		InSubshell:       true,
		HasCmdSub:        f.hasCmdSub,
		HasVarExp:        f.hasVarExp,
		HasProcSub:       f.hasProcSub,
		EmbeddedSnippets: f.snippets,
	})
}

func (w *astWalker) evalRedirect(r *syntax.Redirect, flags *wordEvalFlags) (RedirectionInfo, string) {
	if r == nil {
		return RedirectionInfo{}, ""
	}
	op := r.Op.String()
	fd := ""
	if r.N != nil {
		fd = r.N.Value
	}
	target := ""
	if r.Word != nil {
		target = w.evalWord(r.Word, flags)
	}
	hdocBody := ""
	if r.Hdoc != nil {
		hdocBody = w.evalWord(r.Hdoc, flags)
	} else if r.Op == syntax.WordHdoc {
		// Bash/zsh herestring (<<< word) feeds r.Word directly to stdin.
		hdocBody = target
	}
	_, isOut := outputRedirOps[op]
	return RedirectionInfo{
		Operator: op,
		FD:       fd,
		Target:   target,
		IsOutput: isOut,
	}, hdocBody
}

func (w *astWalker) evalWord(word *syntax.Word, flags *wordEvalFlags) string {
	if word == nil {
		return ""
	}
	var b strings.Builder
	for _, part := range word.Parts {
		w.evalWordPart(part, &b, flags, false)
	}
	return b.String()
}

func (w *astWalker) evalWordPart(part syntax.WordPart, out *strings.Builder, flags *wordEvalFlags, inDblQuote bool) {
	switch p := part.(type) {
	case *syntax.Lit:
		if inDblQuote {
			out.WriteString(unescapeDblQuotedLit(p.Value))
		} else {
			out.WriteString(unescapePOSIXLit(p.Value))
		}
	case *syntax.SglQuoted:
		if p.Dollar {
			flags.hasVarExp = true
			out.WriteString(decodeANSIC(p.Value))
		} else {
			out.WriteString(p.Value)
		}
	case *syntax.DblQuoted:
		for _, sub := range p.Parts {
			w.evalWordPart(sub, out, flags, true)
		}
	case *syntax.ParamExp:
		w.evalParamExp(p, out, flags)
	case *syntax.CmdSubst:
		flags.hasCmdSub = true
		out.WriteString(printNode(p))
		w.subshellDepth++
		w.walkStmts(p.Stmts, true)
		w.subshellDepth--
	case *syntax.ProcSubst:
		flags.hasProcSub = true
		out.WriteString(printNode(p))
		w.subshellDepth++
		w.walkStmts(p.Stmts, true)
		w.subshellDepth--
	case *syntax.ArithmExp:
		flags.hasVarExp = true
		w.walkArithmExpr(p.X, flags)
		out.WriteString(printNode(p))
	case *syntax.BraceExp:
		for i, elem := range p.Elems {
			if i > 0 {
				out.WriteByte(',')
			}
			out.WriteString(w.evalWord(elem, flags))
		}
	case *syntax.ExtGlob:
		out.WriteString(printNode(p))
	}
}

func (w *astWalker) evalParamExp(p *syntax.ParamExp, out *strings.Builder, flags *wordEvalFlags) {
	flags.hasVarExp = true
	if p.Exp != nil && p.Exp.Word != nil {
		if fb := strings.TrimSpace(w.evalWord(p.Exp.Word, flags)); fb != "" {
			flags.paramFallbacks = append(flags.paramFallbacks, fb)
		}
	}
	if p.Repl != nil {
		_ = w.evalWord(p.Repl.Orig, flags)
		_ = w.evalWord(p.Repl.With, flags)
	}
	if p.Index != nil {
		w.walkArithmExpr(p.Index, flags)
	}
	if p.Slice != nil {
		w.walkArithmExpr(p.Slice.Offset, flags)
		w.walkArithmExpr(p.Slice.Length, flags)
	}
	if p.Param != nil && !p.Excl && !p.Length && p.Exp == nil && p.Repl == nil && p.Slice == nil && p.Index == nil {
		if resolved, ok := w.varEnv[p.Param.Value]; ok {
			out.WriteString(resolved)
			return
		}
	}
	flags.hasUnresolvedVar = true
	out.WriteString(printNode(p))
}

func (w *astWalker) walkArithmExpr(expr syntax.ArithmExpr, flags *wordEvalFlags) {
	if expr == nil {
		return
	}
	syntax.Walk(expr, func(n syntax.Node) bool {
		switch node := n.(type) {
		case *syntax.Word:
			_ = w.evalWord(node, flags)
			return false
		case *syntax.CmdSubst:
			flags.hasCmdSub = true
			w.subshellDepth++
			w.walkStmts(node.Stmts, true)
			w.subshellDepth--
			return false
		}
		return true
	})
}

func printNode(n syntax.Node) string {
	var buf bytes.Buffer
	if err := syntax.NewPrinter().Print(&buf, n); err != nil {
		return ""
	}
	return buf.String()
}

func formatParseFailure(err error) string {
	return fmt.Sprintf("Shell parse failure escalates to L2 approval: %s", err.Error())
}

// preprocessWindowsBackslashes escapes literal backslashes outside single
// quotes ('...') and ANSI-C quotes ($'...') so mvdan.cc/sh/v3/syntax preserves
// Windows path separators verbatim while keeping \" double-quote escapes intact.
func preprocessWindowsBackslashes(src string) string {
	if !strings.ContainsRune(src, '\\') {
		return src
	}
	const (
		qNone = iota
		qSingle
		qANSIC
		qDouble
	)
	var out strings.Builder
	out.Grow(len(src) + 16)
	state := qNone

	for i := 0; i < len(src); i++ {
		ch := src[i]
		switch state {
		case qSingle:
			out.WriteByte(ch)
			if ch == '\'' {
				state = qNone
			}
		case qANSIC:
			if ch == '\\' && i+1 < len(src) {
				out.WriteByte(ch)
				out.WriteByte(src[i+1])
				i++
				continue
			}
			out.WriteByte(ch)
			if ch == '\'' {
				state = qNone
			}
		case qDouble:
			if ch == '\\' {
				if i+1 < len(src) && src[i+1] == '"' {
					out.WriteString(`\"`)
					i++
				} else {
					out.WriteString(`\\`)
				}
				continue
			}
			out.WriteByte(ch)
			if ch == '"' {
				state = qNone
			}
		default:
			switch ch {
			case '$':
				if i+1 < len(src) && src[i+1] == '\'' {
					out.WriteString(`$'`)
					state = qANSIC
					i++
				} else {
					out.WriteByte(ch)
				}
			case '\'':
				out.WriteByte(ch)
				state = qSingle
			case '"':
				out.WriteByte(ch)
				state = qDouble
			case '\\':
				out.WriteString(`\\`)
			default:
				out.WriteByte(ch)
			}
		}
	}
	return out.String()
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
