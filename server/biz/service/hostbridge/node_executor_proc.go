package hostbridge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"sync"
	"time"

	"github.com/bytedance/gopkg/util/gopool"

	"github.com/LunaY77/ello/server/pkg/proc"
)

func (e *NodeExecutor) runLocalFSJob(
	ctx context.Context,
	job *managedNodeJob,
	params ExecStartParams,
	emitChunk ChunkEmitter,
	emitFinish FinishEmitter,
) {
	resJSON, artifacts, err := e.executeLocalFSAction(ctx, params)
	exitCode := 0
	status := ExecStatusOK
	if err != nil {
		status = ExecStatusError
		exitCode = 1
		resJSON, _ = json.Marshal(struct {
			Error string `json:"error"`
		}{Error: err.Error()})
	} else if params.ShouldStream() && emitChunk != nil {
		_ = emitChunk(ctx, ExecChunkParams{
			CallID:     job.callID,
			LeaseEpoch: job.leaseEpoch,
			Seq:        job.nextSeq(),
			Stream:     ExecStreamProgress,
			Data:       fmt.Sprintf("local_fs.%s completed", params.Action),
		})
	}
	e.completeJob(ctx, job, status, &exitCode, resJSON, artifacts, emitFinish)
}

func (e *NodeExecutor) spawnSubprocess(params ExecStartParams) (*exec.Cmd, proc.TreeGuard, io.ReadCloser, io.ReadCloser, error) {
	spec, err := BuildCommandSpec(params)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	cwd := params.Cwd
	if cwd == "" && e.workspaceRoot != "" {
		cwd = e.workspaceRoot
	} else if cwd != "" {
		validatedCwd, cwdErr := ValidateFSPath(cwd, e.workspaceRoot)
		if cwdErr != nil {
			return nil, nil, nil, nil, cwdErr
		}
		cwd = validatedCwd
	}

	var cmd *exec.Cmd
	if len(spec.Argv) > 0 {
		cmd = exec.Command(spec.Argv[0], spec.Argv[1:]...)
	} else {
		cmd = buildShellCommand(spec.ShellCommand)
	}
	cmd.Dir = cwd
	if len(params.EnvOverrides) > 0 {
		env := append([]string(nil), os.Environ()...)
		for k, v := range params.EnvOverrides {
			env = append(env, k+"="+v)
		}
		cmd.Env = env
	}

	guard, err := proc.NewTreeGuard()
	if err != nil {
		return nil, nil, nil, nil, fmt.Errorf("create process tree guard: %w", err)
	}
	guard.ConfigureCmd(cmd)

	stdoutPipe, err := cmd.StdoutPipe()
	if err != nil {
		_ = guard.CloseWithoutKill()
		return nil, nil, nil, nil, fmt.Errorf("stdout pipe: %w", err)
	}
	stderrPipe, err := cmd.StderrPipe()
	if err != nil {
		_ = guard.CloseWithoutKill()
		return nil, nil, nil, nil, fmt.Errorf("stderr pipe: %w", err)
	}

	if err := cmd.Start(); err != nil {
		_ = guard.CloseWithoutKill()
		return nil, nil, nil, nil, err
	}
	if err := guard.Attach(cmd.Process.Pid); err != nil {
		_ = guard.CloseWithoutKill()
		_ = cmd.Process.Kill()
		_, _ = cmd.Process.Wait()
		return nil, nil, nil, nil, fmt.Errorf("attach process tree guard: %w", err)
	}
	return cmd, guard, stdoutPipe, stderrPipe, nil
}

func buildShellCommand(shellCmd string) *exec.Cmd {
	if runtime.GOOS == "windows" {
		return exec.Command("cmd.exe", "/C", shellCmd)
	}
	return exec.Command("/bin/sh", "-c", shellCmd)
}

func (e *NodeExecutor) superviseSubprocessJob(
	ctx context.Context,
	job *managedNodeJob,
	params ExecStartParams,
	stdoutPipe io.ReadCloser,
	stderrPipe io.ReadCloser,
	emitChunk ChunkEmitter,
	emitFinish FinishEmitter,
) {
	var pumpWG sync.WaitGroup
	pumpWG.Add(2)
	gopool.CtxGo(ctx, func() {
		defer pumpWG.Done()
		pumpJobStream(ctx, job, stdoutPipe, ExecStreamStdout, params.ShouldStream(), emitChunk)
	})
	gopool.CtxGo(ctx, func() {
		defer pumpWG.Done()
		pumpJobStream(ctx, job, stderrPipe, ExecStreamStderr, params.ShouldStream(), emitChunk)
	})

	waitDone := make(chan error, 1)
	gopool.CtxGo(ctx, func() {
		pumpWG.Wait()
		waitDone <- job.cmd.Wait()
	})

	timer := time.NewTimer(params.EffectiveTimeout())
	defer timer.Stop()

	var waitErr error
	select {
	case waitErr = <-waitDone:
	case <-timer.C:
		job.mu.Lock()
		job.timedOut = true
		guard := job.guard
		job.mu.Unlock()
		if guard != nil {
			termCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
			_, _ = guard.Terminate(termCtx, 150*time.Millisecond)
			cancel()
		}
		waitErr = <-waitDone
	}

	job.mu.Lock()
	guard := job.guard
	cancelled := job.cancelled
	timedOut := job.timedOut
	job.mu.Unlock()

	if guard != nil && guard.IsOpen() {
		_ = guard.CloseWithoutKill()
	}
	e.removePIDFromLedger(job.callID)

	exitCode := extractExitCode(waitErr)
	status := resolveSubprocessStatus(cancelled, timedOut, exitCode)
	e.completeJob(ctx, job, status, exitCode, nil, nil, emitFinish)
}

func pumpJobStream(
	ctx context.Context,
	job *managedNodeJob,
	reader io.ReadCloser,
	kind ExecStreamKind,
	shouldStream bool,
	emitChunk ChunkEmitter,
) {
	defer func() {
		_ = reader.Close()
	}()
	buf := make([]byte, 4096)
	for {
		n, err := reader.Read(buf)
		if n > 0 && shouldStream && emitChunk != nil {
			_ = emitChunk(ctx, ExecChunkParams{
				CallID:     job.callID,
				LeaseEpoch: job.leaseEpoch,
				Seq:        job.nextSeq(),
				Stream:     kind,
				Data:       string(buf[:n]),
			})
		}
		if err != nil {
			return
		}
	}
}

func extractExitCode(waitErr error) *int {
	if waitErr == nil {
		zero := 0
		return &zero
	}
	var exitErr *exec.ExitError
	if errors.As(waitErr, &exitErr) {
		code := exitErr.ExitCode()
		return &code
	}
	one := 1
	return &one
}

func resolveSubprocessStatus(cancelled, timedOut bool, exitCode *int) ExecStatus {
	if cancelled {
		return ExecStatusCancelled
	}
	if timedOut {
		return ExecStatusTimeout
	}
	if exitCode != nil && *exitCode == 0 {
		return ExecStatusOK
	}
	return ExecStatusError
}
