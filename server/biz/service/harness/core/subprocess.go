package core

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

// Default process-tree shutdown and stdio buffering limits.
const (
	DefaultStopGrace     = 4 * time.Second
	MaxStderrBufferBytes = 64 * 1024
	MaxStreamLineBytes   = 31 * 1024 * 1024
)

// ManagedProcess binds a started child *exec.Cmd with its OS-level
// proc.TreeGuard (Windows Job Object / POSIX PGID) and stdio pipes.
type ManagedProcess struct {
	cmd    *exec.Cmd
	guard  proc.TreeGuard
	stdin  io.WriteCloser
	stdout io.ReadCloser
	stderr io.ReadCloser
	pid    int

	stdinMu  sync.Mutex
	closed   bool
	stderrB  *BoundedBuffer
	stderrWG sync.WaitGroup
}

// BoundedBuffer is a concurrency-safe byte buffer capped at max bytes.
type BoundedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
	max int
}

// NewBoundedBuffer constructs a BoundedBuffer retaining at most maxBytes.
func NewBoundedBuffer(maxBytes int) *BoundedBuffer {
	return &BoundedBuffer{max: maxBytes}
}

// Write appends up to the remaining budget and always reports len(p), nil so
// io.Copy drains pipes completely without backpressure deadlocks.
func (b *BoundedBuffer) Write(p []byte) (int, error) {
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

// String returns the captured bounded text.
func (b *BoundedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// StartManagedProcess launches binary under proc.TreeGuard and drains stderr
// into a bounded buffer in the background.
func StartManagedProcess(
	ctx context.Context,
	factory CommandFactory,
	binary string,
	args []string,
	cwd string,
	env []string,
) (*ManagedProcess, error) {
	return StartManagedProcessWithMode(ctx, factory, binary, args, cwd, env, true)
}

// StartManagedProcessWithMode launches binary under proc.TreeGuard with
// configurable background stderr draining.
func StartManagedProcessWithMode(
	ctx context.Context,
	factory CommandFactory,
	binary string,
	args []string,
	cwd string,
	env []string,
	drainStderr bool,
) (*ManagedProcess, error) {
	guard, err := proc.NewTreeGuard()
	if err != nil {
		return nil, fmt.Errorf("create process tree guard: %w", err)
	}
	cmd := DefaultCmdFactory(factory)(ctx, binary, args...)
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
				_, _ = guard.Terminate(ctx, DefaultStopGrace)
				return nil, fmt.Errorf("attach process %d to tree guard: %w", pid, attachErr)
			}
		}
	}

	mp := &ManagedProcess{
		cmd:     cmd,
		guard:   guard,
		stdin:   stdin,
		stdout:  stdout,
		stderr:  stderr,
		pid:     pid,
		stderrB: NewBoundedBuffer(MaxStderrBufferBytes),
	}
	if drainStderr {
		mp.stderrWG.Add(1)
		gopool.CtxGo(ctx, func() {
			defer mp.stderrWG.Done()
			_, _ = io.Copy(mp.stderrB, stderr)
		})
	}
	return mp, nil
}

// PID returns the OS process identifier of the child process.
func (p *ManagedProcess) PID() int { return p.pid }

// Stdout returns the child stdout pipe.
func (p *ManagedProcess) Stdout() io.ReadCloser { return p.stdout }

// Stderr returns the child stderr pipe.
func (p *ManagedProcess) Stderr() io.ReadCloser { return p.stderr }

// StderrBuffer returns the bounded stderr capture buffer.
func (p *ManagedProcess) StderrBuffer() *BoundedBuffer { return p.stderrB }

// WriteLine writes one newline-delimited frame to child stdin under stdinMu.
func (p *ManagedProcess) WriteLine(raw []byte) error {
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

// CloseStdin closes child stdin idempotently.
func (p *ManagedProcess) CloseStdin() {
	p.stdinMu.Lock()
	defer p.stdinMu.Unlock()
	if !p.closed && p.stdin != nil {
		p.closed = true
		_ = p.stdin.Close()
	}
}

// Terminate gracefully stops the child process tree within grace.
func (p *ManagedProcess) Terminate(ctx context.Context, grace time.Duration) error {
	p.CloseStdin()
	if p.guard != nil {
		_, err := p.guard.Terminate(ctx, grace)
		return err
	}
	return nil
}

// ForceKill immediately destroys the child process tree.
func (p *ManagedProcess) ForceKill() error {
	p.CloseStdin()
	if p.guard != nil {
		return p.guard.Close()
	}
	return nil
}

// Wait drains background stderr capture, reaps the child process, and closes
// the TreeGuard handle.
func (p *ManagedProcess) Wait() (int, error) {
	p.stderrWG.Wait()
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

// StderrText returns captured bounded stderr text.
func (p *ManagedProcess) StderrText() string {
	return p.stderrB.String()
}

// RunGuardedCommandOutput runs a short-lived CLI probe under proc.TreeGuard
// with bounded stdout/stderr collection and strict pipe-sync before cmd.Wait().
func RunGuardedCommandOutput(
	ctx context.Context,
	factory CommandFactory,
	binary string,
	args []string,
	env []string,
	maxStdout int,
	maxStderr int,
) (stdoutBytes []byte, stderrBytes []byte, exitCode int, err error) {
	mp, err := StartManagedProcessWithMode(ctx, factory, binary, args, "", env, false)
	if err != nil {
		return nil, nil, -1, err
	}
	mp.CloseStdin()

	outBuf := NewBoundedBuffer(maxStdout)
	errBuf := NewBoundedBuffer(maxStderr)

	var wg sync.WaitGroup
	wg.Add(2)
	gopool.CtxGo(ctx, func() {
		defer wg.Done()
		_, _ = io.Copy(outBuf, mp.stdout)
	})
	gopool.CtxGo(ctx, func() {
		defer wg.Done()
		_, _ = io.Copy(errBuf, mp.stderr)
	})

	doneWatch := make(chan struct{})
	gopool.CtxGo(context.WithoutCancel(ctx), func() {
		select {
		case <-ctx.Done():
			_ = mp.ForceKill()
		case <-doneWatch:
		}
	})

	wg.Wait()
	close(doneWatch)
	code, waitErr := mp.Wait()
	if ctx.Err() != nil {
		return []byte(outBuf.String()), []byte(errBuf.String()), code, ctx.Err()
	}
	return []byte(outBuf.String()), []byte(errBuf.String()), code, waitErr
}

// ReadNDJSONLines reads arbitrarily long UTF-8 newline-delimited JSON lines
// up to MaxStreamLineBytes without truncating on bufio.Scanner's 64 KiB cap.
func ReadNDJSONLines(r io.Reader, onLine func(line []byte) error) error {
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
	if acc.Len()+len(chunk) > MaxStreamLineBytes {
		return fmt.Errorf("ndjson line exceeds %d byte limit", MaxStreamLineBytes)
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
