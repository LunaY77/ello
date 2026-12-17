package permission

import (
	"regexp"
	"runtime"
	"strings"

	"mvdan.cc/sh/v3/syntax"
)

// EnvAssignRe matches leading POSIX inline environment variable assignments (KEY=VALUE).
var EnvAssignRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*=.*$`)

var outputRedirOps = map[string]struct{}{
	">": {}, ">>": {}, ">|": {}, "&>": {}, "&>>": {}, "<>": {}, ">&": {},
}

// ShellParseError represents a lexical or grammatical error while parsing a
// shell command; parse errors always conservatively escalate to L2 approval
// (and run fail-closed L3 scanning).
type ShellParseError struct {
	Message string
}

// Error implements the standard error interface.
func (e *ShellParseError) Error() string {
	return e.Message
}

// ParsedCommand represents a single simple command extracted from a shell AST.
type ParsedCommand struct {
	EnvAssignments     []string
	Argv               []string
	Redirections       []ShellRedirectionInfo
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

// ParsedShellAST holds all simple commands, control operators, and structural
// flags extracted from a mvdan.cc/sh/v3/syntax parse tree.
type ParsedShellAST struct {
	Commands    []ParsedCommand
	Operators   []string
	HasCompound bool
	HasSubshell bool
}

// ParseShellAST parses command using mvdan.cc/sh/v3/syntax (Bash dialect) and
// walks all simple and compound statements, redirections, heredocs, command/
// process substitutions, arithmetic expansions, and ANSI-C quotes ($'...').
// When preserveWinBackslash is true (or nil on Windows), unquoted backslashes
// are preserved verbatim so Windows paths (e.g. C:\Users\alice\.ssh\id_rsa)
// cannot be mangled by POSIX escape rules.
func ParseShellAST(command string, preserveWinBackslash *bool) (*ParsedShellAST, error) {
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
		return nil, &ShellParseError{Message: err.Error()}
	}
	w := &astWalker{
		varEnv: make(map[string]string, 4),
	}
	w.walkStmts(file.Stmts, false)
	return &ParsedShellAST{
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

	var stmtRedirs []ShellRedirectionInfo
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
	redirs []ShellRedirectionInfo,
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
	redirs []ShellRedirectionInfo,
	hdocs []string,
	redirFlags wordEvalFlags,
) {
	w.recordCompoundRedirs(redirs, redirFlags)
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
		w.walkIfClause(node)
	case *syntax.WhileClause:
		w.hasCompound = true
		w.walkStmts(node.Cond, true)
		w.walkStmts(node.Do, true)
	case *syntax.ForClause:
		w.hasCompound = true
		w.walkForLoop(node.Loop)
		w.walkStmts(node.Do, true)
	case *syntax.CaseClause:
		w.hasCompound = true
		w.walkCaseClause(node)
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
		w.walkDeclClause(node)
	case *syntax.TestClause:
		w.hasCompound = true
		w.walkTestExpr(node.X)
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
	w.attachCompoundHeredocs(innerStart, hdocs)
}

func (w *astWalker) recordCompoundRedirs(redirs []ShellRedirectionInfo, redirFlags wordEvalFlags) {
	if len(redirs) == 0 && len(redirFlags.snippets) == 0 {
		return
	}
	w.commands = append(w.commands, ParsedCommand{
		Redirections:     redirs,
		InSubshell:       true,
		HasCmdSub:        redirFlags.hasCmdSub,
		HasVarExp:        redirFlags.hasVarExp,
		HasProcSub:       redirFlags.hasProcSub,
		EmbeddedSnippets: redirFlags.snippets,
	})
}

// attachCompoundHeredocs propagates compound-level heredoc/herestring stdin
// payloads (e.g. `{ sh; } <<EOF`, `(bash) <<EOF`, `if ...; fi <<< ...`) to
// every inner command executed inside the compound construct so shell
// interpreters reading inherited stdin cannot evade nested L3 analysis.
func (w *astWalker) attachCompoundHeredocs(innerStart int, hdocs []string) {
	if len(hdocs) == 0 {
		return
	}
	for i := innerStart; i < len(w.commands); i++ {
		if len(w.commands[i].Argv) > 0 {
			w.commands[i].HeredocScripts = append(w.commands[i].HeredocScripts, hdocs...)
		}
	}
}

func (w *astWalker) walkIfClause(node *syntax.IfClause) {
	for cur := node; cur != nil; cur = cur.Else {
		w.walkStmts(cur.Cond, true)
		w.walkStmts(cur.Then, true)
	}
}

func (w *astWalker) walkForLoop(loop syntax.Loop) {
	var lf wordEvalFlags
	switch l := loop.(type) {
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
}

func (w *astWalker) walkCaseClause(node *syntax.CaseClause) {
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
}

func (w *astWalker) walkDeclClause(node *syntax.DeclClause) {
	w.hasCompound = true
	cmd := ParsedCommand{
		Argv:       []string{node.Variant.Value},
		InSubshell: w.subshellDepth > 0,
	}
	for _, assign := range node.Args {
		w.recordAssign(assign, true, &cmd)
	}
	w.commands = append(w.commands, cmd)
}

func (w *astWalker) walkTestExpr(expr syntax.TestExpr) {
	if expr == nil {
		return
	}
	var tf wordEvalFlags
	syntax.Walk(expr, func(n syntax.Node) bool {
		if word, ok := n.(*syntax.Word); ok {
			_ = w.evalWord(word, &tf)
			return false
		}
		return true
	})
	w.recordExprFlags(tf)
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
