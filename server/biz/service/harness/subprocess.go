package harness

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"sync"
	"time"

	"github.com/bytedance/gopkg/util/gopool"

	"github.com/LunaY77/ello/server/pkg/proc"
)

const (
	defaultStopGrace     = 4 * time.Second
	maxStderrBufferBytes = 64 * 1024
	maxStreamLineBytes   = 31 * 1024 * 1024
)

// managedProcess binds a started child *exec.Cmd with its OS-level
// proc.TreeGuard (Windows Job Object / POSIX PGID) and stdio pipes.
type managedProcess struct {
	cmd    *exec.Cmd
	guard  proc.TreeGuard
	stdin  io.WriteCloser
	stdout io.ReadCloser
	stderr io.ReadCloser
	pid    int

	stdinMu sync.Mutex
	closed  bool
	stderrB *boundedBuffer
}

type boundedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
	max int
}

func newBoundedBuffer(maxBytes int) *boundedBuffer {
	return &boundedBuffer{max: maxBytes}
}

func (b *boundedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	rem := b.max - b.buf.Len()
	if rem > 0 {
		if len(p) <= rem {
			_, _ = b.buf.Write(p)
		} else {
			_, _ = b.buf.Write(p[:rem])
		}
	}
	return len(p), nil
}

func (b *boundedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func startManagedProcess(
	ctx context.Context,
	factory CommandFactory,
	binary string,
	args []string,
	cwd string,
	env []string,
) (*managedProcess, error) {
	guard, err := proc.NewTreeGuard()
	if err != nil {
		return nil, fmt.Errorf("create process tree guard: %w", err)
	}
	cmd := defaultCmdFactory(factory)(ctx, binary, args...)
	if cwd != "" {
		cmd.Dir = cwd
	}
	if len(env) > 0 {
		if len(cmd.Env) > 0 {
			cmd.Env = append(append([]string(nil), env...), cmd.Env...)
		} else {
			cmd.Env = env
		}
	}
	guard.ConfigureCmd(cmd)

	stdin, err := cmd.StdinPipe()
	if err != nil {
		_ = guard.CloseWithoutKill()
		return nil, fmt.Errorf("create stdin pipe: %w", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		_ = guard.CloseWithoutKill()
		return nil, fmt.Errorf("create stdout pipe: %w", err)
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		_ = stdin.Close()
		_ = stdout.Close()
		_ = guard.CloseWithoutKill()
		return nil, fmt.Errorf("create stderr pipe: %w", err)
	}
	if err := cmd.Start(); err != nil {
		_ = guard.CloseWithoutKill()
		return nil, fmt.Errorf("start subprocess %q: %w", binary, err)
	}
	pid := 0
	if cmd.Process != nil {
		pid = cmd.Process.Pid
		if attachErr := guard.Attach(pid); attachErr != nil {
			// Best effort: process may have exited instantaneously before Attach.
			if proc.IsProcessAlive(pid) {
				_, _ = guard.Terminate(ctx, defaultStopGrace)
				return nil, fmt.Errorf("attach process %d to tree guard: %w", pid, attachErr)
			}
		}
	}

	mp := &managedProcess{
		cmd:     cmd,
		guard:   guard,
		stdin:   stdin,
		stdout:  stdout,
		stderr:  stderr,
		pid:     pid,
		stderrB: newBoundedBuffer(maxStderrBufferBytes),
	}
	gopool.CtxGo(ctx, func() {
		_, _ = io.Copy(mp.stderrB, stderr)
	})
	return mp, nil
}

func (p *managedProcess) writeLine(raw []byte) error {
	p.stdinMu.Lock()
	defer p.stdinMu.Unlock()
	if p.closed || p.stdin == nil {
		return errors.New("subprocess stdin is closed")
	}
	if _, err := p.stdin.Write(raw); err != nil {
		return err
	}
	if len(raw) == 0 || raw[len(raw)-1] != '\n' {
		if _, err := p.stdin.Write([]byte("\n")); err != nil {
			return err
		}
	}
	return nil
}

func (p *managedProcess) closeStdin() {
	p.stdinMu.Lock()
	defer p.stdinMu.Unlock()
	if !p.closed && p.stdin != nil {
		p.closed = true
		_ = p.stdin.Close()
	}
}

func (p *managedProcess) terminate(ctx context.Context, grace time.Duration) error {
	p.closeStdin()
	if p.guard != nil {
		_, err := p.guard.Terminate(ctx, grace)
		return err
	}
	return nil
}

func (p *managedProcess) forceKill() error {
	p.closeStdin()
	if p.guard != nil {
		return p.guard.Close()
	}
	return nil
}

func (p *managedProcess) wait() (int, error) {
	err := p.cmd.Wait()
	if p.guard != nil {
		_ = p.guard.Close()
	}
	if err == nil {
		return 0, nil
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return exitErr.ExitCode(), err
	}
	return -1, err
}

func (p *managedProcess) stderrText() string {
	return p.stderrB.String()
}

// readNDJSONLines reads arbitrarily long UTF-8 newline-delimited JSON lines
// up to maxStreamLineBytes without truncating on bufio.Scanner's 64 KiB cap.
func readNDJSONLines(r io.Reader, onLine func(line []byte) error) error {
	br := bufio.NewReaderSize(r, 64*1024)
	var acc bytes.Buffer
	for {
		chunk, isPrefix, err := br.ReadLine()
		if err := appendNDJSONChunk(&acc, chunk); err != nil {
			return err
		}
		if isPrefix {
			continue
		}
		if cbErr := flushNDJSONBuffer(&acc, onLine); cbErr != nil {
			return cbErr
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		}
	}
}

func appendNDJSONChunk(acc *bytes.Buffer, chunk []byte) error {
	if len(chunk) == 0 {
		return nil
	}
	if acc.Len()+len(chunk) > maxStreamLineBytes {
		return fmt.Errorf("ndjson line exceeds %d byte limit", maxStreamLineBytes)
	}
	_, _ = acc.Write(chunk)
	return nil
}

func flushNDJSONBuffer(acc *bytes.Buffer, onLine func(line []byte) error) error {
	if acc.Len() == 0 {
		return nil
	}
	line := bytes.TrimSpace(acc.Bytes())
	acc.Reset()
	if len(line) == 0 {
		return nil
	}
	return onLine(line)
}
