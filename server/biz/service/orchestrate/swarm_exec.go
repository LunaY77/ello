package orchestrate

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/LunaY77/ello/server/pkg/proc"
)

func defaultVerifierExec(ctx context.Context, argv []string, cwd string, timeout time.Duration) (int, string) {
	if len(argv) == 0 {
		return 1, "Empty command."
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	guard, guardErr := proc.NewTreeGuard()
	cmd := exec.CommandContext(runCtx, argv[0], argv[1:]...)
	cmd.Dir = cwd
	if guardErr == nil {
		guard.ConfigureCmd(cmd)
		defer func() { _ = guard.Close() }()
	}
	var outBuf bytes.Buffer
	cmd.Stdout = &outBuf
	cmd.Stderr = &outBuf

	if err := cmd.Start(); err != nil {
		return 127, truncateUTF8Tail(fmt.Sprintf("Failed to execute command %q: %v", argv[0], err), MaxReceiptStdoutBytes)
	}
	if guardErr == nil && cmd.Process != nil {
		_ = guard.Attach(cmd.Process.Pid)
	}

	waitErr := cmd.Wait()
	if errors.Is(runCtx.Err(), context.DeadlineExceeded) {
		if guardErr == nil {
			termCtx, termCancel := context.WithTimeout(context.WithoutCancel(ctx), verifierKillGrace)
			_, _ = guard.Terminate(termCtx, verifierKillGrace)
			termCancel()
		}
		return 124, fmt.Sprintf("Verification command timed out after %ds.", int(timeout.Seconds()))
	}
	output := strings.TrimSpace(outBuf.String())
	if waitErr == nil {
		return 0, truncateUTF8Tail(output, MaxReceiptStdoutBytes)
	}
	var exitErr *exec.ExitError
	if errors.As(waitErr, &exitErr) {
		return exitErr.ExitCode(), truncateUTF8Tail(output, MaxReceiptStdoutBytes)
	}
	return 1, truncateUTF8Tail(fmt.Sprintf("%s\n%v", output, waitErr), MaxReceiptStdoutBytes)
}

func truncateUTF8Tail(text string, maxBytes int) string {
	if len(text) <= maxBytes {
		return text
	}
	start := len(text) - maxBytes
	for start < len(text) && !utf8.RuneStart(text[start]) {
		start++
	}
	return text[start:]
}

type argvScanner struct {
	args     []string
	cur      strings.Builder
	inSingle bool
	inDouble bool
	escaped  bool
	hasToken bool
}

func (sc *argvScanner) flush() {
	if !sc.hasToken {
		return
	}
	sc.args = append(sc.args, sc.cur.String())
	sc.cur.Reset()
	sc.hasToken = false
}

func (sc *argvScanner) step(cmd string, idx int) {
	ch := cmd[idx]
	if sc.escaped {
		sc.cur.WriteByte(ch)
		sc.escaped = false
		sc.hasToken = true
		return
	}
	if sc.inSingle {
		sc.stepSingle(ch)
		return
	}
	if sc.inDouble {
		sc.stepDouble(cmd, idx)
		return
	}
	sc.stepUnquoted(ch)
}

func (sc *argvScanner) stepSingle(ch byte) {
	if ch == '\'' {
		sc.inSingle = false
	} else {
		sc.cur.WriteByte(ch)
	}
	sc.hasToken = true
}

func (sc *argvScanner) stepDouble(cmd string, idx int) {
	ch := cmd[idx]
	if ch == '\\' && idx+1 < len(cmd) && isDoubleQuoteEscapable(cmd[idx+1]) {
		sc.escaped = true
		return
	}
	if ch == '"' {
		sc.inDouble = false
	} else {
		sc.cur.WriteByte(ch)
	}
	sc.hasToken = true
}

func (sc *argvScanner) stepUnquoted(ch byte) {
	switch ch {
	case '\\':
		sc.escaped = true
		sc.hasToken = true
	case '\'':
		sc.inSingle = true
		sc.hasToken = true
	case '"':
		sc.inDouble = true
		sc.hasToken = true
	case ' ', '\t', '\r', '\n':
		sc.flush()
	default:
		sc.cur.WriteByte(ch)
		sc.hasToken = true
	}
}

func isDoubleQuoteEscapable(ch byte) bool {
	return ch == '"' || ch == '\\' || ch == '$' || ch == '`'
}

func splitPOSIXArgv(cmd string) ([]string, error) {
	var sc argvScanner
	for i := 0; i < len(cmd); i++ {
		sc.step(cmd, i)
	}
	if sc.escaped || sc.inSingle || sc.inDouble {
		return nil, errors.New("unterminated quote or escape sequence")
	}
	sc.flush()
	return sc.args, nil
}
