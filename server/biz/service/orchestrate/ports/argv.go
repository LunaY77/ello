package ports

import (
	"errors"
	"fmt"
	"strings"

	"mvdan.cc/sh/v3/expand"
	"mvdan.cc/sh/v3/syntax"
)

// SplitPOSIXArgv parses a single POSIX shell command string into literal argv
// tokens using mvdan.cc/sh/v3/syntax. Control characters, pipelines, shell
// operators, redirections, environment prefixes, command substitutions, and
// parameter expansions are rejected fail-closed so the returned argv can be
// executed directly via exec.CommandContext without invoking a shell.
func SplitPOSIXArgv(cmd string) ([]string, error) {
	stages, err := ParsePOSIXPipeline(cmd, false)
	if err != nil {
		return nil, err
	}
	if len(stages) != 1 {
		return nil, errors.New("expected a single command without shell operators")
	}
	return stages[0], nil
}

// ParsePOSIXPipeline parses a POSIX command string into one or more pure-argv
// stages using mvdan.cc/sh/v3/syntax. When allowPipes is true, stages may be
// connected solely by '|'; all other shell operators (';', '&&', '||', '&',
// redirections, subshells, compound statements, env assignments, parameter
// expansion, command substitution, and ANSI-C escapes) are rejected fail-closed.
func ParsePOSIXPipeline(cmd string, allowPipes bool) ([][]string, error) {
	if err := rejectForbiddenCommandBytes(cmd); err != nil {
		return nil, err
	}
	trimmed := strings.TrimSpace(cmd)
	if trimmed == "" {
		return nil, errors.New("command must not be empty")
	}

	parser := syntax.NewParser(syntax.Variant(syntax.LangPOSIX))
	file, err := parser.Parse(strings.NewReader(trimmed), "")
	if err != nil {
		return nil, fmt.Errorf("invalid POSIX shell syntax: %w", err)
	}
	if len(file.Stmts) != 1 {
		return nil, errors.New("multiple statements and shell separators are forbidden")
	}
	stmt := file.Stmts[0]
	if stmt.Background || stmt.Negated || stmt.Coprocess {
		return nil, errors.New("background, negation, and coprocess operators are forbidden")
	}
	if len(stmt.Redirs) > 0 {
		return nil, errors.New("shell redirections are forbidden")
	}

	var stages [][]string
	if err := collectPurePipelineStages(stmt.Cmd, allowPipes, &stages); err != nil {
		return nil, err
	}
	if len(stages) == 0 {
		return nil, errors.New("command must not be empty")
	}
	return stages, nil
}

func rejectForbiddenCommandBytes(cmd string) error {
	for i := 0; i < len(cmd); i++ {
		ch := cmd[i]
		if ch == '\n' || ch == '\r' || ch == 0 || (ch < 0x20 && ch != '\t') {
			return errors.New("control characters and newlines are forbidden")
		}
		if ch == '`' {
			return errors.New("backtick command substitution is forbidden")
		}
		if ch == '$' && i+1 < len(cmd) {
			next := cmd[i+1]
			if next == '(' || next == '{' || next == '_' || next == '\'' ||
				(next >= 'A' && next <= 'Z') || (next >= 'a' && next <= 'z') {
				return errors.New("command substitution and shell variable expansion are forbidden")
			}
		}
	}
	return nil
}

func collectPurePipelineStages(node syntax.Command, allowPipes bool, out *[][]string) error {
	switch c := node.(type) {
	case *syntax.CallExpr:
		if len(c.Assigns) > 0 {
			return fmt.Errorf("environment variable prefix %q is forbidden", c.Assigns[0].Name.Value)
		}
		if len(c.Args) == 0 {
			return errors.New("empty command stage")
		}
		argv := make([]string, 0, len(c.Args))
		for _, w := range c.Args {
			val, err := extractStrictLiteralWord(w)
			if err != nil {
				return err
			}
			argv = append(argv, val)
		}
		*out = append(*out, argv)
		return nil

	case *syntax.BinaryCmd:
		if !allowPipes || c.Op != syntax.Pipe {
			return fmt.Errorf("forbidden shell operator %q", c.Op.String())
		}
		if c.X == nil || c.Y == nil {
			return errors.New("empty command stage around '|'")
		}
		if c.X.Background || c.X.Negated || len(c.X.Redirs) > 0 ||
			c.Y.Background || c.Y.Negated || len(c.Y.Redirs) > 0 {
			return errors.New("redirections and control modifiers inside pipes are forbidden")
		}
		if err := collectPurePipelineStages(c.X.Cmd, allowPipes, out); err != nil {
			return err
		}
		return collectPurePipelineStages(c.Y.Cmd, allowPipes, out)

	default:
		return fmt.Errorf("unsupported shell construct %T", node)
	}
}

// extractStrictLiteralWord verifies that every part of w is strictly literal
// (no parameter expansion, command substitution, arithmetic expansion, process
// substitution, or ANSI-C escape) before decoding POSIX quotes/escapes via
// mvdan.cc/sh/v3/expand.Literal.
func extractStrictLiteralWord(w *syntax.Word) (string, error) {
	if w == nil || len(w.Parts) == 0 {
		return "", errors.New("empty word")
	}
	for _, part := range w.Parts {
		if err := verifyLiteralPart(part); err != nil {
			return "", err
		}
	}
	// Pass a dedicated Config rather than nil because expand.prepareConfig
	// mutates a shared global default when cfg is nil (data race under -race).
	lit, err := expand.Literal(&expand.Config{}, w)
	if err != nil {
		return "", fmt.Errorf("decode POSIX literal word: %w", err)
	}
	return lit, nil
}

func verifyLiteralPart(part syntax.WordPart) error {
	switch p := part.(type) {
	case *syntax.Lit:
		return nil
	case *syntax.SglQuoted:
		if p.Dollar {
			return errors.New("ANSI-C $'...' quoting is forbidden")
		}
		return nil
	case *syntax.DblQuoted:
		if p.Dollar {
			return errors.New("localized $\"...\" quoting is forbidden")
		}
		for _, inner := range p.Parts {
			if _, ok := inner.(*syntax.Lit); !ok {
				return fmt.Errorf("dynamic expansion %T inside double quotes is forbidden", inner)
			}
		}
		return nil
	default:
		return fmt.Errorf("shell expansion %T is forbidden", part)
	}
}
