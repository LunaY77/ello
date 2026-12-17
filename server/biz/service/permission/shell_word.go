package permission

import (
	"bytes"
	"fmt"
	"strings"

	"mvdan.cc/sh/v3/syntax"
)

// wordEvalFlags accumulates dynamic shell expansion signals discovered while
// evaluating a word, redirect target, or arithmetic/test expression.
type wordEvalFlags struct {
	hasCmdSub        bool
	hasVarExp        bool
	hasProcSub       bool
	hasUnresolvedVar bool
	snippets         []string
	paramFallbacks   []string
}

// evalRedirect inspects a syntax.Redirect, evaluating its target word and
// optional heredoc/herestring body while recording whether the operator writes output.
func (w *astWalker) evalRedirect(r *syntax.Redirect, flags *wordEvalFlags) (ShellRedirectionInfo, string) {
	if r == nil {
		return ShellRedirectionInfo{}, ""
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
	return ShellRedirectionInfo{
		Operator: op,
		FD:       fd,
		Target:   target,
		IsOutput: isOut,
	}, hdocBody
}

// evalWord flattens a syntax.Word into its best-effort static string value
// while walking any nested command substitutions, process substitutions, or
// arithmetic expressions.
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

// formatParseFailure formats a consistent L2 escalation reason on syntax error.
func formatParseFailure(err error) string {
	return fmt.Sprintf("Shell parse failure escalates to L2 approval: %s", err.Error())
}
