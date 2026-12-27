package node

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/bytedance/gopkg/util/gopool"

	"github.com/LunaY77/ello/server/biz/service/hostbridge/protocol"
	"github.com/LunaY77/ello/server/pkg/netguard"
	"github.com/LunaY77/ello/server/pkg/proc"
	"github.com/LunaY77/ello/server/pkg/safefs"
)

const (
	// DefaultCompletedJobTTL bounds how long finished jobs remain cached for
	// idempotency replay before eviction prevents unbounded memory growth.
	DefaultCompletedJobTTL = 10 * time.Minute
	// DefaultMaxCompletedJobs caps the number of retained finished jobs in memory.
	DefaultMaxCompletedJobs = 1024
)

// ChunkEmitter sends a single host.exec.chunk frame back to the control plane.
type ChunkEmitter func(ctx context.Context, chunk protocol.ExecChunkParams) error

// FinishEmitter sends a terminal host.exec.finish frame back to the control plane.
type FinishEmitter func(ctx context.Context, finish protocol.ExecFinishParams) error

// ArtifactUploader uploads large artifacts (> 256 KiB) to the control plane
// over HTTP and returns the resulting ExecArtifactRef.
type ArtifactUploader func(ctx context.Context, data []byte, name, mimeType string) (protocol.ExecArtifactRef, error)

// ExecutorConfig configures Executor behavior.
type ExecutorConfig struct {
	EnabledCapabilities []protocol.Capability
	WorkspaceRoot       string
	LedgerPath          string
	ArtifactUploader    ArtifactUploader
	CompletedJobTTL     time.Duration
	MaxCompletedJobs    int
	NowFunc             func() time.Time
}

type aliasFinishTarget struct {
	callID     string
	leaseEpoch int64
	emitFinish FinishEmitter
}

type managedNodeJob struct {
	callID         string
	idempotencyKey string
	leaseEpoch     int64
	capability     protocol.Capability
	action         string
	startedAt      time.Time

	mu           sync.Mutex
	pidGroup     *int
	cmd          *exec.Cmd
	guard        proc.TreeGuard
	seq          int
	cancelled    bool
	timedOut     bool
	finished     bool
	finishedAt   time.Time
	finalStatus  protocol.ExecStatus
	exitCode     *int
	finalResult  json.RawMessage
	artifacts    []protocol.ExecArtifactRef
	durationMs   int64
	aliases      []aliasFinishTarget
	doneCh       chan struct{}
	finishClosed bool
}

func (j *managedNodeJob) nextSeq() int {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.seq++
	return j.seq
}

type nodeLedgerFile struct {
	Version int                        `json:"version"`
	Jobs    map[string]nodeLedgerEntry `json:"jobs"`
}

type nodeLedgerEntry struct {
	PID       int    `json:"pid"`
	PGID      int    `json:"pgid,omitempty"`
	StartedAt string `json:"started_at"`
}

type localFSStatResult struct {
	Path      string `json:"path"`
	IsFile    bool   `json:"is_file"`
	IsDir     bool   `json:"is_dir"`
	SizeBytes int64  `json:"size_bytes"`
}

type localFSListResult struct {
	Path    string   `json:"path"`
	Entries []string `json:"entries"`
}

type localFSReadResult struct {
	Path      string `json:"path"`
	SizeBytes int64  `json:"size_bytes"`
}

// Executor runs remote commands and local_fs operations on an execution node
// with bidirectional policy enforcement, idempotency deduplication & concurrent
// alias finish replay, bounded finished-job retention (TTL + capacity cap),
// atomic spawn-failure rollback, and process-tree isolation via server/pkg/proc.
//
// Concurrency invariants:
//   - Lock order is always e.mu -> job.mu; never acquire e.mu while holding job.mu.
//   - Active (unfinished) jobs are never evicted; only terminal jobs enter
//     completedOrder for TTL and capacity pruning.
type Executor struct {
	enabled          map[protocol.Capability]struct{}
	workspaceRoot    string
	ledgerPath       string
	uploader         ArtifactUploader
	completedJobTTL  time.Duration
	maxCompletedJobs int
	nowFunc          func() time.Time

	mu             sync.Mutex
	jobs           map[string]*managedNodeJob
	idemToCallID   map[string]string
	completedOrder []string
	ledgerEntries  map[string]nodeLedgerEntry
}

// NewNodeExecutor constructs a Executor with the given configuration.
func NewNodeExecutor(cfg ExecutorConfig) *Executor {
	enabled := make(map[protocol.Capability]struct{}, len(cfg.EnabledCapabilities))
	for _, c := range cfg.EnabledCapabilities {
		enabled[c] = struct{}{}
	}
	ttl := cfg.CompletedJobTTL
	if ttl <= 0 {
		ttl = DefaultCompletedJobTTL
	}
	maxCompleted := cfg.MaxCompletedJobs
	if maxCompleted <= 0 {
		maxCompleted = DefaultMaxCompletedJobs
	}
	nowFn := cfg.NowFunc
	if nowFn == nil {
		nowFn = time.Now
	}
	return &Executor{
		enabled:          enabled,
		workspaceRoot:    cfg.WorkspaceRoot,
		ledgerPath:       cfg.LedgerPath,
		uploader:         cfg.ArtifactUploader,
		completedJobTTL:  ttl,
		maxCompletedJobs: maxCompleted,
		nowFunc:          nowFn,
		jobs:             make(map[string]*managedNodeJob),
		idemToCallID:     make(map[string]string),
		ledgerEntries:    make(map[string]nodeLedgerEntry),
	}
}

// EnabledCapabilities returns a copy of the enabled capabilities.
func (e *Executor) EnabledCapabilities() []protocol.Capability {
	out := make([]protocol.Capability, 0, len(e.enabled))
	for c := range e.enabled {
		out = append(out, c)
	}
	return out
}

// ActiveJobCount returns the number of currently unfinished local jobs.
func (e *Executor) ActiveJobCount() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	count := 0
	for _, job := range e.jobs {
		job.mu.Lock()
		if !job.finished {
			count++
		}
		job.mu.Unlock()
	}
	return count
}

// TrackedJobCount returns the total number of retained jobs (active plus
// retained completed jobs) for diagnostics and memory-bound verification.
func (e *Executor) TrackedJobCount() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return len(e.jobs)
}

// StartExec validates capability and command/env policy, deduplicates by
// idempotency_key (recording alias call_ids while in flight and replaying
// finish when done), and starts the job asynchronously. Any spawn failure rolls
// back active job tracking and idempotency_key atomically.
func (e *Executor) StartExec(
	ctx context.Context,
	params protocol.ExecStartParams,
	leaseEpoch int64,
	emitChunk ChunkEmitter,
	emitFinish FinishEmitter,
) (protocol.ExecStartResult, error) {
	if _, ok := e.enabled[params.Capability]; !ok {
		return protocol.ExecStartResult{}, fmt.Errorf("capability %q is not enabled on this execution node", params.Capability)
	}
	if err := protocol.ValidateExecPolicy(params); err != nil {
		return protocol.ExecStartResult{}, err
	}

	now := e.nowFunc()
	e.mu.Lock()
	e.pruneCompletedJobsLocked(now)
	if existingCallID, exists := e.idemToCallID[params.IdempotencyKey]; exists {
		if existingJob, ok := e.jobs[existingCallID]; ok {
			res := e.handleIdempotentReentryLocked(ctx, existingJob, params, leaseEpoch, emitFinish)
			e.mu.Unlock()
			return res, nil
		}
		delete(e.idemToCallID, params.IdempotencyKey)
	}

	job := &managedNodeJob{
		callID:         params.CallID,
		idempotencyKey: params.IdempotencyKey,
		leaseEpoch:     leaseEpoch,
		capability:     params.Capability,
		action:         params.Action,
		startedAt:      now,
		finalStatus:    protocol.ExecStatusOK,
		doneCh:         make(chan struct{}),
	}
	e.jobs[params.CallID] = job
	e.idemToCallID[params.IdempotencyKey] = params.CallID
	e.mu.Unlock()

	if params.Capability == protocol.CapabilityLocalFS {
		gopool.CtxGo(context.WithoutCancel(ctx), func() {
			e.runLocalFSJob(context.WithoutCancel(ctx), job, params, emitChunk, emitFinish)
		})
		return protocol.ExecStartResult{Accepted: true, Deduplicated: false}, nil
	}

	cmd, guard, stdoutPipe, stderrPipe, err := e.spawnSubprocess(ctx, params)
	if err != nil {
		e.rollbackFailedStart(params.CallID, params.IdempotencyKey)
		return protocol.ExecStartResult{}, err
	}

	pid := cmd.Process.Pid
	pidCopy := pid
	job.mu.Lock()
	job.cmd = cmd
	job.guard = guard
	job.pidGroup = &pidCopy
	job.mu.Unlock()

	e.recordPIDInLedger(job.callID, pid, pid)

	gopool.CtxGo(context.WithoutCancel(ctx), func() {
		e.superviseSubprocessJob(context.WithoutCancel(ctx), job, params, stdoutPipe, stderrPipe, emitChunk, emitFinish)
	})
	return protocol.ExecStartResult{Accepted: true, PIDGroup: &pidCopy, Deduplicated: false}, nil
}

func (e *Executor) handleIdempotentReentryLocked(
	ctx context.Context,
	existing *managedNodeJob,
	params protocol.ExecStartParams,
	leaseEpoch int64,
	emitFinish FinishEmitter,
) protocol.ExecStartResult {
	existing.mu.Lock()
	finished := existing.finished
	var pidGroup *int
	if existing.pidGroup != nil {
		p := *existing.pidGroup
		pidGroup = &p
	}
	if finished {
		replay := protocol.ExecFinishParams{
			CallID:     params.CallID,
			LeaseEpoch: leaseEpoch,
			Status:     existing.finalStatus,
			ExitCode:   existing.exitCode,
			Result:     existing.finalResult,
			Artifacts:  existing.artifacts,
			DurationMs: existing.durationMs,
		}
		existing.mu.Unlock()
		if emitFinish != nil {
			gopool.CtxGo(context.WithoutCancel(ctx), func() {
				if err := emitFinish(context.WithoutCancel(ctx), replay); err != nil {
					slog.Warn("hostbridge node failed to replay idempotent finish",
						"call_id", replay.CallID,
						"err", err,
					)
				}
			})
		}
		return protocol.ExecStartResult{Accepted: true, PIDGroup: pidGroup, Deduplicated: true}
	}
	if params.CallID != existing.callID || leaseEpoch != existing.leaseEpoch {
		// Record alias call_id (or reconnected lease_epoch retry) while the
		// primary job is still running so finish is replayed upon completion.
		existing.aliases = append(existing.aliases, aliasFinishTarget{
			callID:     params.CallID,
			leaseEpoch: leaseEpoch,
			emitFinish: emitFinish,
		})
	}
	existing.mu.Unlock()
	return protocol.ExecStartResult{Accepted: true, PIDGroup: pidGroup, Deduplicated: true}
}

func (e *Executor) rollbackFailedStart(callID, idemKey string) {
	e.mu.Lock()
	delete(e.jobs, callID)
	if e.idemToCallID[idemKey] == callID {
		delete(e.idemToCallID, idemKey)
	}
	e.mu.Unlock()
}

// CancelExec idempotently cancels callID: terminates its process tree when
// running, or returns the recorded terminal status if already finished.
func (e *Executor) CancelExec(ctx context.Context, params protocol.ExecCancelParams) protocol.ExecCancelResult {
	e.mu.Lock()
	job, ok := e.jobs[params.CallID]
	e.mu.Unlock()
	if !ok {
		return protocol.ExecCancelResult{
			CallID:          params.CallID,
			Status:          protocol.ExecCancelNotFound,
			AlreadyFinished: true,
		}
	}

	job.mu.Lock()
	if job.finished {
		res := protocol.ExecCancelResult{
			CallID:          params.CallID,
			Status:          protocol.ExecCancelStatus(job.finalStatus),
			AlreadyFinished: true,
			ExitCode:        job.exitCode,
		}
		job.mu.Unlock()
		return res
	}
	job.cancelled = true
	guard := job.guard
	job.mu.Unlock()

	if guard != nil {
		termCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		if _, err := guard.Terminate(termCtx, 150*time.Millisecond); err != nil {
			slog.Warn("hostbridge node failed to terminate cancelled job tree",
				"call_id", params.CallID,
				"err", err,
			)
		}
		cancel()
	}
	return protocol.ExecCancelResult{
		CallID:          params.CallID,
		Status:          protocol.ExecCancelCancelled,
		AlreadyFinished: false,
	}
}

// CancelAll terminates all unfinished local jobs and waits for them to exit.
func (e *Executor) CancelAll(ctx context.Context, reason string) {
	e.mu.Lock()
	jobs := make([]*managedNodeJob, 0, len(e.jobs))
	for _, j := range e.jobs {
		jobs = append(jobs, j)
	}
	e.mu.Unlock()

	for _, j := range jobs {
		e.CancelExec(ctx, protocol.ExecCancelParams{CallID: j.callID, Reason: reason})
	}
	for _, j := range jobs {
		select {
		case <-j.doneCh:
		case <-ctx.Done():
			return
		}
	}
}

func (e *Executor) completeJob(
	ctx context.Context,
	job *managedNodeJob,
	status protocol.ExecStatus,
	exitCode *int,
	resJSON json.RawMessage,
	artifacts []protocol.ExecArtifactRef,
	primaryFinish FinishEmitter,
) {
	now := e.nowFunc()
	durationMs := max(int64(0), now.Sub(job.startedAt).Milliseconds())

	job.mu.Lock()
	job.finalStatus = status
	job.exitCode = exitCode
	job.finalResult = resJSON
	job.artifacts = artifacts
	job.durationMs = durationMs
	job.finished = true
	job.finishedAt = now
	aliases := append([]aliasFinishTarget(nil), job.aliases...)
	if !job.finishClosed {
		job.finishClosed = true
		close(job.doneCh)
	}
	job.mu.Unlock()

	// Register finished job in bounded eviction queue so long-lived nodes
	// never accumulate unbounded terminal job metadata or idempotency keys.
	e.mu.Lock()
	e.completedOrder = append(e.completedOrder, job.callID)
	e.pruneCompletedJobsLocked(now)
	e.mu.Unlock()

	if primaryFinish != nil {
		if err := primaryFinish(ctx, protocol.ExecFinishParams{
			CallID:     job.callID,
			LeaseEpoch: job.leaseEpoch,
			Status:     status,
			ExitCode:   exitCode,
			Result:     resJSON,
			Artifacts:  artifacts,
			DurationMs: durationMs,
		}); err != nil {
			slog.Error("hostbridge node primary finish emit failed",
				"call_id", job.callID,
				"status", status,
				"err", err,
			)
		}
	}
	for _, alias := range aliases {
		if alias.emitFinish == nil {
			continue
		}
		if err := alias.emitFinish(ctx, protocol.ExecFinishParams{
			CallID:     alias.callID,
			LeaseEpoch: alias.leaseEpoch,
			Status:     status,
			ExitCode:   exitCode,
			Result:     resJSON,
			Artifacts:  artifacts,
			DurationMs: durationMs,
		}); err != nil {
			slog.Warn("hostbridge node alias finish emit failed",
				"call_id", alias.callID,
				"primary_call_id", job.callID,
				"err", err,
			)
		}
	}
}

// pruneCompletedJobsLocked removes completed jobs that have exceeded
// completedJobTTL or overflowed maxCompletedJobs, preserving all in-flight jobs.
// Caller must hold e.mu.
func (e *Executor) pruneCompletedJobsLocked(now time.Time) {
	if len(e.completedOrder) == 0 {
		return
	}
	kept := e.completedOrder[:0]
	for _, callID := range e.completedOrder {
		job, exists := e.jobs[callID]
		if !exists {
			continue
		}
		job.mu.Lock()
		expired := job.finished && !job.finishedAt.IsZero() && now.Sub(job.finishedAt) >= e.completedJobTTL
		job.mu.Unlock()
		if expired {
			e.evictJobLocked(callID, job)
			continue
		}
		kept = append(kept, callID)
	}
	for len(kept) > e.maxCompletedJobs {
		oldestID := kept[0]
		kept = kept[1:]
		if job, exists := e.jobs[oldestID]; exists {
			e.evictJobLocked(oldestID, job)
		}
	}
	e.completedOrder = kept
}

func (e *Executor) evictJobLocked(callID string, job *managedNodeJob) {
	delete(e.jobs, callID)
	if e.idemToCallID[job.idempotencyKey] == callID {
		delete(e.idemToCallID, job.idempotencyKey)
	}
}

// --- Subprocess execution & stream pumping ---

func (e *Executor) runLocalFSJob(
	ctx context.Context,
	job *managedNodeJob,
	params protocol.ExecStartParams,
	emitChunk ChunkEmitter,
	emitFinish FinishEmitter,
) {
	resJSON, artifacts, err := e.executeLocalFSAction(ctx, params)
	exitCode := 0
	status := protocol.ExecStatusOK
	if err != nil {
		status = protocol.ExecStatusError
		exitCode = 1
		resJSON, _ = json.Marshal(struct {
			Error string `json:"error"`
		}{Error: err.Error()})
	} else if params.ShouldStream() && emitChunk != nil {
		if chunkErr := emitChunk(ctx, protocol.ExecChunkParams{
			CallID:     job.callID,
			LeaseEpoch: job.leaseEpoch,
			Seq:        job.nextSeq(),
			Stream:     protocol.ExecStreamProgress,
			Data:       fmt.Sprintf("local_fs.%s completed", params.Action),
		}); chunkErr != nil {
			slog.Warn("hostbridge node failed to emit local_fs progress chunk",
				"call_id", job.callID,
				"action", params.Action,
				"err", chunkErr,
			)
		}
	}
	e.completeJob(ctx, job, status, &exitCode, resJSON, artifacts, emitFinish)
}

func (e *Executor) spawnSubprocess(ctx context.Context, params protocol.ExecStartParams) (*exec.Cmd, proc.TreeGuard, io.ReadCloser, io.ReadCloser, error) {
	spec, err := protocol.BuildCommandSpec(params)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	cwd := params.Cwd
	if cwd == "" && e.workspaceRoot != "" {
		cwd = e.workspaceRoot
	} else if cwd != "" {
		validatedCwd, cwdErr := protocol.ValidateFSPath(cwd, e.workspaceRoot)
		if cwdErr != nil {
			return nil, nil, nil, nil, cwdErr
		}
		cwd = validatedCwd
	}

	// Detach from request cancellation so proc.TreeGuard.Terminate coordinates
	// graceful SIGTERM -> tree-wide kill instead of an uncoordinated root SIGKILL.
	procCtx := context.WithoutCancel(ctx)
	var cmd *exec.Cmd
	if len(spec.Argv) > 0 {
		cmd = exec.CommandContext(procCtx, spec.Argv[0], spec.Argv[1:]...)
	} else {
		cmd = buildShellCommand(procCtx, spec.ShellCommand)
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

func buildShellCommand(ctx context.Context, shellCmd string) *exec.Cmd {
	if runtime.GOOS == "windows" {
		return exec.CommandContext(ctx, "cmd.exe", "/C", shellCmd)
	}
	return exec.CommandContext(ctx, "/bin/sh", "-c", shellCmd)
}

func (e *Executor) superviseSubprocessJob(
	ctx context.Context,
	job *managedNodeJob,
	params protocol.ExecStartParams,
	stdoutPipe io.ReadCloser,
	stderrPipe io.ReadCloser,
	emitChunk ChunkEmitter,
	emitFinish FinishEmitter,
) {
	var pumpWG sync.WaitGroup
	pumpWG.Add(2)
	gopool.CtxGo(ctx, func() {
		defer pumpWG.Done()
		pumpJobStream(ctx, job, stdoutPipe, protocol.ExecStreamStdout, params.ShouldStream(), emitChunk)
	})
	gopool.CtxGo(ctx, func() {
		defer pumpWG.Done()
		pumpJobStream(ctx, job, stderrPipe, protocol.ExecStreamStderr, params.ShouldStream(), emitChunk)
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
			if _, err := guard.Terminate(termCtx, 150*time.Millisecond); err != nil {
				slog.Warn("hostbridge node failed to terminate timed-out job tree",
					"call_id", job.callID,
					"err", err,
				)
			}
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
	kind protocol.ExecStreamKind,
	shouldStream bool,
	emitChunk ChunkEmitter,
) {
	defer func() {
		_ = reader.Close()
	}()
	buf := make([]byte, 4096)
	streamFailedLogged := false
	for {
		n, err := reader.Read(buf)
		if n > 0 && shouldStream && emitChunk != nil {
			if emitErr := emitChunk(ctx, protocol.ExecChunkParams{
				CallID:     job.callID,
				LeaseEpoch: job.leaseEpoch,
				Seq:        job.nextSeq(),
				Stream:     kind,
				Data:       string(buf[:n]),
			}); emitErr != nil && !streamFailedLogged {
				streamFailedLogged = true
				slog.Warn("hostbridge node failed to emit exec stream chunk",
					"call_id", job.callID,
					"stream", kind,
					"err", emitErr,
				)
			}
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

func resolveSubprocessStatus(cancelled, timedOut bool, exitCode *int) protocol.ExecStatus {
	if cancelled {
		return protocol.ExecStatusCancelled
	}
	if timedOut {
		return protocol.ExecStatusTimeout
	}
	if exitCode != nil && *exitCode == 0 {
		return protocol.ExecStatusOK
	}
	return protocol.ExecStatusError
}

// --- Local filesystem execution & HTTP artifact upload ---

// NewHTTPArtifactUploader constructs an ArtifactUploader that streams bytes to
// POST /v1/hosts/{host_id}/artifacts using Authorization: Bearer authentication.
func NewHTTPArtifactUploader(endpoint, hostID, deviceToken string, client *http.Client) ArtifactUploader {
	baseURL := strings.TrimRight(strings.TrimSpace(endpoint), "/")
	targetURL := fmt.Sprintf("%s/v1/hosts/%s/artifacts", baseURL, hostID)
	httpClient := netguard.NewHTTPClient(netguard.HTTPClientOptions{
		Base:                       client,
		Policy:                     netguard.DialPolicy{AllowLoopback: true, AllowPrivate: true},
		Timeout:                    120 * time.Second,
		PreserveCustomRoundTripper: true,
	})
	return func(ctx context.Context, data []byte, name, mimeType string) (protocol.ExecArtifactRef, error) {
		normMime := protocol.NormalizeArtifactMimeType(mimeType)
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, targetURL, bytes.NewReader(data))
		if err != nil {
			return protocol.ExecArtifactRef{}, fmt.Errorf("build artifact upload request: %w", err)
		}
		req.Header.Set("Authorization", "Bearer "+deviceToken)
		req.Header.Set("Content-Type", normMime)

		resp, err := httpClient.Do(req)
		if err != nil {
			return protocol.ExecArtifactRef{}, fmt.Errorf("upload artifact: %w", err)
		}
		defer func() {
			_ = resp.Body.Close()
		}()
		raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		if err != nil {
			return protocol.ExecArtifactRef{}, fmt.Errorf("read artifact upload response: %w", err)
		}
		if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated {
			snippet := string(raw)
			if len(snippet) > 200 {
				snippet = snippet[:200]
			}
			return protocol.ExecArtifactRef{}, fmt.Errorf("artifact upload failed (HTTP %d): %s", resp.StatusCode, snippet)
		}
		var uploaded protocol.ArtifactUploadResponse
		if err := json.Unmarshal(raw, &uploaded); err != nil {
			return protocol.ExecArtifactRef{}, fmt.Errorf("decode artifact upload response: %w", err)
		}
		refMime := uploaded.MimeType
		if refMime == "" {
			refMime = normMime
		}
		return protocol.ExecArtifactRef{
			Name:       name,
			MimeType:   refMime,
			SizeBytes:  uploaded.SizeBytes,
			ArtifactID: uploaded.ArtifactID,
			SHA256:     uploaded.SHA256,
		}, nil
	}
}

func (e *Executor) executeLocalFSAction(ctx context.Context, params protocol.ExecStartParams) (json.RawMessage, []protocol.ExecArtifactRef, error) {
	target, err := protocol.ValidateFSPath(params.Args.Path, e.workspaceRoot)
	if err != nil {
		return nil, nil, err
	}
	switch params.Action {
	case "stat":
		fi, statErr := os.Lstat(target)
		if statErr != nil {
			return nil, nil, statErr
		}
		raw, mErr := json.Marshal(localFSStatResult{
			Path:      target,
			IsFile:    fi.Mode().IsRegular(),
			IsDir:     fi.IsDir(),
			SizeBytes: fi.Size(),
		})
		return raw, nil, mErr
	case "list":
		entries, listErr := readSafeDirEntries(target)
		if listErr != nil {
			return nil, nil, listErr
		}
		raw, mErr := json.Marshal(localFSListResult{
			Path:    target,
			Entries: entries,
		})
		return raw, nil, mErr
	case "read":
		return e.executeLocalFSRead(ctx, target, params)
	default:
		return nil, nil, fmt.Errorf("unsupported local_fs action %q", params.Action)
	}
}

func readSafeDirEntries(target string) ([]string, error) {
	fi, err := os.Lstat(target)
	if err != nil {
		return nil, err
	}
	if !fi.IsDir() {
		return nil, errors.New("local_fs.list target is not a directory")
	}
	dirEntries, err := os.ReadDir(target)
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(dirEntries))
	for _, entry := range dirEntries {
		names = append(names, entry.Name())
	}
	sort.Strings(names)
	return names, nil
}

func (e *Executor) executeLocalFSRead(
	ctx context.Context,
	target string,
	params protocol.ExecStartParams,
) (json.RawMessage, []protocol.ExecArtifactRef, error) {
	fi, err := os.Lstat(target)
	if err != nil {
		return nil, nil, err
	}
	isLink, linkErr := safefs.IsSymlinkOrReparsePoint(target)
	if linkErr != nil {
		return nil, nil, linkErr
	}
	if isLink {
		return nil, nil, errors.New("symlink or NTFS junction is forbidden in local_fs.read")
	}
	if !fi.Mode().IsRegular() {
		return nil, nil, errors.New("local_fs.read requires a regular file")
	}
	if fi.Size() > protocol.LocalFSReadMaxBytes {
		return nil, nil, fmt.Errorf("file size (%d bytes) exceeds maximum local_fs.read limit (%d bytes)", fi.Size(), protocol.LocalFSReadMaxBytes)
	}

	root, err := os.OpenRoot(filepath.Dir(target))
	if err != nil {
		return nil, nil, err
	}
	defer func() {
		_ = root.Close()
	}()
	f, err := root.Open(filepath.Base(target))
	if err != nil {
		return nil, nil, err
	}
	defer func() {
		_ = f.Close()
	}()

	data, err := io.ReadAll(io.LimitReader(f, protocol.LocalFSReadMaxBytes+1))
	if err != nil {
		return nil, nil, err
	}
	if int64(len(data)) > protocol.LocalFSReadMaxBytes {
		return nil, nil, fmt.Errorf("file exceeds maximum local_fs.read limit (%d bytes)", protocol.LocalFSReadMaxBytes)
	}

	mimeType := params.Args.MimeType
	if mimeType == "" {
		mimeType = "application/octet-stream"
	}
	artifactRef, err := e.packageArtifact(ctx, filepath.Base(target), data, mimeType, params.EffectiveMaxInlineBytes())
	if err != nil {
		return nil, nil, err
	}
	raw, err := json.Marshal(localFSReadResult{
		Path:      target,
		SizeBytes: int64(len(data)),
	})
	return raw, []protocol.ExecArtifactRef{artifactRef}, err
}

func (e *Executor) packageArtifact(
	ctx context.Context,
	name string,
	data []byte,
	mimeType string,
	maxInlineBytes int,
) (protocol.ExecArtifactRef, error) {
	if maxInlineBytes > protocol.DefaultMaxInlineArtifactBytes {
		maxInlineBytes = protocol.DefaultMaxInlineArtifactBytes
	}
	ok, err := protocol.ShouldInlineArtifact(len(data), maxInlineBytes)
	if err != nil {
		return protocol.ExecArtifactRef{}, err
	}
	if ok {
		return protocol.BuildInlineArtifactRef(name, data, mimeType, maxInlineBytes)
	}
	if e.uploader == nil {
		return protocol.ExecArtifactRef{}, fmt.Errorf(
			"artifact %q (%d bytes) exceeds inline cap (%d bytes) and no HTTP uploader is configured",
			name,
			len(data),
			maxInlineBytes,
		)
	}
	return e.uploader(ctx, data, name, mimeType)
}

// --- Stateless crash-recovery PID ledger ---

func (e *Executor) persistLedgerLocked() error {
	if e.ledgerPath == "" {
		return nil
	}
	snapshot := make(map[string]nodeLedgerEntry, len(e.ledgerEntries))
	for k, v := range e.ledgerEntries {
		snapshot[k] = v
	}
	raw, err := json.MarshalIndent(nodeLedgerFile{
		Version: 1,
		Jobs:    snapshot,
	}, "", "  ")
	if err != nil {
		slog.Error("hostbridge node failed to marshal PID ledger", "path", e.ledgerPath, "err", err)
		return fmt.Errorf("marshal node PID ledger: %w", err)
	}
	raw = append(raw, '\n')
	if err := WriteSecretFileAtomic(e.ledgerPath, raw); err != nil {
		slog.Error("hostbridge node failed to persist PID ledger", "path", e.ledgerPath, "err", err)
		return fmt.Errorf("persist node PID ledger: %w", err)
	}
	return nil
}

func (e *Executor) recordPIDInLedger(callID string, pid, pgid int) {
	e.mu.Lock()
	e.ledgerEntries[callID] = nodeLedgerEntry{
		PID:       pid,
		PGID:      pgid,
		StartedAt: protocol.FormatUTCISO(e.nowFunc().UTC()),
	}
	_ = e.persistLedgerLocked()
	e.mu.Unlock()
}

func (e *Executor) removePIDFromLedger(callID string) {
	e.mu.Lock()
	if _, exists := e.ledgerEntries[callID]; exists {
		delete(e.ledgerEntries, callID)
		_ = e.persistLedgerLocked()
	}
	e.mu.Unlock()
}

// CleanupOrphans reads the stateless node-jobs.json ledger (verifying reparse
// safety), terminates surviving orphan subprocess trees through server/pkg/proc
// guards without ever targeting pid <= 1 or the node's own PID, and clears the
// ledger. Any read, parse, termination, or write failure is logged explicitly.
func (e *Executor) CleanupOrphans(ctx context.Context) int {
	cleaned, err := e.CleanupOrphansWithErr(ctx)
	if err != nil {
		slog.Warn("hostbridge node orphan cleanup completed with errors", "path", e.ledgerPath, "cleaned", cleaned, "err", err)
	}
	return cleaned
}

// CleanupOrphansWithErr performs orphan process cleanup and returns both the
// count of terminated orphan processes and any aggregated read/terminate/write error.
func (e *Executor) CleanupOrphansWithErr(ctx context.Context) (int, error) {
	if e.ledgerPath == "" {
		return 0, nil
	}
	raw, err := ReadSecretFile(e.ledgerPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return 0, nil
		}
		return 0, fmt.Errorf("read node PID ledger: %w", err)
	}
	var ledger nodeLedgerFile
	if err := json.Unmarshal(raw, &ledger); err != nil {
		return 0, fmt.Errorf("decode node PID ledger: %w", err)
	}
	if len(ledger.Jobs) == 0 {
		return 0, nil
	}

	ownPID := os.Getpid()
	cleaned := 0
	var errs []error
	for callID, entry := range ledger.Jobs {
		terminated, termErr := terminateOrphanEntry(ctx, entry, ownPID)
		if termErr != nil {
			errs = append(errs, fmt.Errorf("orphan %s (pid=%d): %w", callID, entry.PID, termErr))
		}
		if terminated {
			cleaned++
		}
	}

	e.mu.Lock()
	clear(e.ledgerEntries)
	persistErr := e.persistLedgerLocked()
	e.mu.Unlock()
	if persistErr != nil {
		errs = append(errs, persistErr)
	}
	return cleaned, errors.Join(errs...)
}

func terminateOrphanEntry(ctx context.Context, entry nodeLedgerEntry, ownPID int) (bool, error) {
	if entry.PID <= 1 || entry.PID == ownPID {
		return false, nil
	}
	if !proc.IsProcessAlive(entry.PID) {
		return false, nil
	}
	guard, err := proc.NewTreeGuard()
	if err != nil {
		return false, fmt.Errorf("create process tree guard: %w", err)
	}
	if attachErr := guard.Attach(entry.PID); attachErr != nil {
		_ = guard.CloseWithoutKill()
		if errors.Is(attachErr, proc.ErrInvalidPID) {
			return false, nil
		}
		return false, fmt.Errorf("attach process tree guard: %w", attachErr)
	}
	sig, termErr := guard.Terminate(ctx, 150*time.Millisecond)
	terminated := sig != proc.StopSignalNone || !proc.IsProcessAlive(entry.PID)
	if termErr != nil && !terminated {
		return false, fmt.Errorf("terminate orphan process: %w", termErr)
	}
	return terminated, nil
}
