package permission

import "fmt"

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
