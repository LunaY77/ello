package hostbridge

import (
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"sync"
	"time"

	"github.com/bytedance/gopkg/util/gopool"

	"github.com/LunaY77/ello/server/pkg/proc"
)

// ChunkEmitter sends a single host.exec.chunk frame back to the control plane.
type ChunkEmitter func(ctx context.Context, chunk ExecChunkParams) error

// FinishEmitter sends a terminal host.exec.finish frame back to the control plane.
type FinishEmitter func(ctx context.Context, finish ExecFinishParams) error

// NodeExecutorConfig configures NodeExecutor behavior.
type NodeExecutorConfig struct {
	EnabledCapabilities []Capability
	WorkspaceRoot       string
	LedgerPath          string
	ArtifactUploader    ArtifactUploader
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
	capability     Capability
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
	finalStatus  ExecStatus
	exitCode     *int
	finalResult  json.RawMessage
	artifacts    []ExecArtifactRef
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

// NodeExecutor runs remote commands and local_fs operations on an execution node
// with bidirectional policy enforcement, idempotency deduplication & concurrent
// alias finish replay, atomic spawn-failure rollback, and process-tree isolation
// via server/pkg/proc.
type NodeExecutor struct {
	enabled       map[Capability]struct{}
	workspaceRoot string
	ledgerPath    string
	uploader      ArtifactUploader

	mu            sync.Mutex
	jobs          map[string]*managedNodeJob
	idemToCallID  map[string]string
	ledgerEntries map[string]nodeLedgerEntry
}

// NewNodeExecutor constructs a NodeExecutor with the given configuration.
func NewNodeExecutor(cfg NodeExecutorConfig) *NodeExecutor {
	enabled := make(map[Capability]struct{}, len(cfg.EnabledCapabilities))
	for _, c := range cfg.EnabledCapabilities {
		enabled[c] = struct{}{}
	}
	return &NodeExecutor{
		enabled:       enabled,
		workspaceRoot: cfg.WorkspaceRoot,
		ledgerPath:    cfg.LedgerPath,
		uploader:      cfg.ArtifactUploader,
		jobs:          make(map[string]*managedNodeJob),
		idemToCallID:  make(map[string]string),
		ledgerEntries: make(map[string]nodeLedgerEntry),
	}
}

// EnabledCapabilities returns a copy of the enabled capabilities.
func (e *NodeExecutor) EnabledCapabilities() []Capability {
	out := make([]Capability, 0, len(e.enabled))
	for c := range e.enabled {
		out = append(out, c)
	}
	return out
}

// ActiveJobCount returns the number of currently unfinished local jobs.
func (e *NodeExecutor) ActiveJobCount() int {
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

// StartExec validates capability and command/env policy, deduplicates by
// idempotency_key (recording alias call_ids while in flight and replaying
// finish when done), and starts the job asynchronously. Any spawn failure rolls
// back active job tracking and idempotency_key atomically.
func (e *NodeExecutor) StartExec(
	ctx context.Context,
	params ExecStartParams,
	leaseEpoch int64,
	emitChunk ChunkEmitter,
	emitFinish FinishEmitter,
) (ExecStartResult, error) {
	if _, ok := e.enabled[params.Capability]; !ok {
		return ExecStartResult{}, fmt.Errorf("capability %q is not enabled on this execution node", params.Capability)
	}
	if err := ValidateExecPolicy(params); err != nil {
		return ExecStartResult{}, err
	}

	e.mu.Lock()
	if existingCallID, exists := e.idemToCallID[params.IdempotencyKey]; exists {
		if existingJob, ok := e.jobs[existingCallID]; ok {
			res := e.handleIdempotentReentryLocked(ctx, existingJob, params, leaseEpoch, emitFinish)
			e.mu.Unlock()
			return res, nil
		}
	}

	job := &managedNodeJob{
		callID:         params.CallID,
		idempotencyKey: params.IdempotencyKey,
		leaseEpoch:     leaseEpoch,
		capability:     params.Capability,
		action:         params.Action,
		startedAt:      time.Now(),
		finalStatus:    ExecStatusOK,
		doneCh:         make(chan struct{}),
	}
	e.jobs[params.CallID] = job
	e.idemToCallID[params.IdempotencyKey] = params.CallID
	e.mu.Unlock()

	if params.Capability == CapabilityLocalFS {
		gopool.CtxGo(context.WithoutCancel(ctx), func() {
			e.runLocalFSJob(context.WithoutCancel(ctx), job, params, emitChunk, emitFinish)
		})
		return ExecStartResult{Accepted: true, Deduplicated: false}, nil
	}

	cmd, guard, stdoutPipe, stderrPipe, err := e.spawnSubprocess(params)
	if err != nil {
		e.rollbackFailedStart(params.CallID, params.IdempotencyKey)
		return ExecStartResult{}, err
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
	return ExecStartResult{Accepted: true, PIDGroup: &pidCopy, Deduplicated: false}, nil
}

func (e *NodeExecutor) handleIdempotentReentryLocked(
	ctx context.Context,
	existing *managedNodeJob,
	params ExecStartParams,
	leaseEpoch int64,
	emitFinish FinishEmitter,
) ExecStartResult {
	existing.mu.Lock()
	finished := existing.finished
	var pidGroup *int
	if existing.pidGroup != nil {
		p := *existing.pidGroup
		pidGroup = &p
	}
	if finished {
		replay := ExecFinishParams{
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
				_ = emitFinish(context.WithoutCancel(ctx), replay)
			})
		}
		return ExecStartResult{Accepted: true, PIDGroup: pidGroup, Deduplicated: true}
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
	return ExecStartResult{Accepted: true, PIDGroup: pidGroup, Deduplicated: true}
}

func (e *NodeExecutor) rollbackFailedStart(callID, idemKey string) {
	e.mu.Lock()
	delete(e.jobs, callID)
	if e.idemToCallID[idemKey] == callID {
		delete(e.idemToCallID, idemKey)
	}
	e.mu.Unlock()
}

// CancelExec idempotently cancels callID: terminates its process tree when
// running, or returns the recorded terminal status if already finished.
func (e *NodeExecutor) CancelExec(ctx context.Context, params ExecCancelParams) ExecCancelResult {
	e.mu.Lock()
	job, ok := e.jobs[params.CallID]
	e.mu.Unlock()
	if !ok {
		return ExecCancelResult{
			CallID:          params.CallID,
			Status:          ExecCancelNotFound,
			AlreadyFinished: true,
		}
	}

	job.mu.Lock()
	if job.finished {
		res := ExecCancelResult{
			CallID:          params.CallID,
			Status:          ExecCancelStatus(job.finalStatus),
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
		_, _ = guard.Terminate(termCtx, 150*time.Millisecond)
		cancel()
	}
	return ExecCancelResult{
		CallID:          params.CallID,
		Status:          ExecCancelCancelled,
		AlreadyFinished: false,
	}
}

// CancelAll terminates all unfinished local jobs and waits for them to exit.
func (e *NodeExecutor) CancelAll(ctx context.Context, reason string) {
	e.mu.Lock()
	jobs := make([]*managedNodeJob, 0, len(e.jobs))
	for _, j := range e.jobs {
		jobs = append(jobs, j)
	}
	e.mu.Unlock()

	for _, j := range jobs {
		e.CancelExec(ctx, ExecCancelParams{CallID: j.callID, Reason: reason})
	}
	for _, j := range jobs {
		select {
		case <-j.doneCh:
		case <-ctx.Done():
			return
		}
	}
}

func (e *NodeExecutor) completeJob(
	ctx context.Context,
	job *managedNodeJob,
	status ExecStatus,
	exitCode *int,
	resJSON json.RawMessage,
	artifacts []ExecArtifactRef,
	primaryFinish FinishEmitter,
) {
	durationMs := max(int64(0), time.Since(job.startedAt).Milliseconds())

	job.mu.Lock()
	job.finalStatus = status
	job.exitCode = exitCode
	job.finalResult = resJSON
	job.artifacts = artifacts
	job.durationMs = durationMs
	job.finished = true
	aliases := append([]aliasFinishTarget(nil), job.aliases...)
	if !job.finishClosed {
		job.finishClosed = true
		close(job.doneCh)
	}
	job.mu.Unlock()

	if primaryFinish != nil {
		_ = primaryFinish(ctx, ExecFinishParams{
			CallID:     job.callID,
			LeaseEpoch: job.leaseEpoch,
			Status:     status,
			ExitCode:   exitCode,
			Result:     resJSON,
			Artifacts:  artifacts,
			DurationMs: durationMs,
		})
	}
	for _, alias := range aliases {
		if alias.emitFinish == nil {
			continue
		}
		_ = alias.emitFinish(ctx, ExecFinishParams{
			CallID:     alias.callID,
			LeaseEpoch: alias.leaseEpoch,
			Status:     status,
			ExitCode:   exitCode,
			Result:     resJSON,
			Artifacts:  artifacts,
			DurationMs: durationMs,
		})
	}
}
