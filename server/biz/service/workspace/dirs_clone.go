package workspace

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/bytedance/gopkg/util/gopool"

	wsmodel "github.com/LunaY77/ello/server/biz/model/public/workspace"
	"github.com/LunaY77/ello/server/pkg/constants"
	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/proc"
)

func cloneJobCopy(src *wsmodel.CloneJob) *wsmodel.CloneJob {
	if src == nil {
		return nil
	}
	return &wsmodel.CloneJob{
		JobId:        src.JobId,
		GitUrl:       src.GitUrl,
		TargetPath:   src.TargetPath,
		Name:         src.Name,
		DefaultBotId: src.DefaultBotId,
		Status:       src.Status,
		Stage:        src.Stage,
		ProgressPct:  src.ProgressPct,
		ProjectId:    src.ProjectId,
		ErrorCode:    src.ErrorCode,
		ErrorMessage: src.ErrorMessage,
		CreatedAt:    src.CreatedAt,
		UpdatedAt:    src.UpdatedAt,
	}
}

// GetCloneJob returns a defensive copy of a clone job by ID, or nil if unknown.
func (b *DirectoryBrowser) GetCloneJob(jobID string) *wsmodel.CloneJob {
	b.mu.Lock()
	defer b.mu.Unlock()
	job, ok := b.jobs[jobID]
	if !ok {
		return nil
	}
	return cloneJobCopy(job)
}

// WaitCloneJob waits until an active clone job finishes or ctx expires.
func (b *DirectoryBrowser) WaitCloneJob(ctx context.Context, jobID string) (*wsmodel.CloneJob, error) {
	b.mu.Lock()
	doneCh := b.activeDone[jobID]
	b.mu.Unlock()

	if doneCh != nil {
		select {
		case <-doneCh:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	job := b.GetCloneJob(jobID)
	if job == nil {
		return nil, errno.ResourceNotFound.WithMessage("Clone job not found.").
			WithDetails(map[string]string{"entity": "clone_job", "entity_id": jobID})
	}
	return job, nil
}

// Close cancels all running async clone tasks and waits for cleanup.
func (b *DirectoryBrowser) Close() {
	b.mu.Lock()
	cancels := make([]context.CancelFunc, 0, len(b.activeCancels))
	dones := make([]chan struct{}, 0, len(b.activeDone))
	for _, fn := range b.activeCancels {
		cancels = append(cancels, fn)
	}
	for _, ch := range b.activeDone {
		dones = append(dones, ch)
	}
	b.mu.Unlock()

	for _, fn := range cancels {
		fn()
	}
	for _, ch := range dones {
		<-ch
	}
}

// StartClone validates clone inputs and dispatches an async `git clone --progress --`
// worker via gopool.CtxGo with TreeGuard protection.
func (b *DirectoryBrowser) StartClone(
	ctx context.Context,
	gitURL, parentDir string,
	name, defaultBotID *string,
	onCloned OnClonedFunc,
) (*wsmodel.CloneJob, error) {
	parentReal, err := b.NormalizeDirPath(parentDir)
	if err != nil {
		return nil, err
	}
	execURL, redactedURL, err := ValidateCloneURL(gitURL, b.allowedRoots)
	if err != nil {
		return nil, err
	}
	var safeName string
	if name != nil && strings.TrimSpace(*name) != "" {
		safeName, err = ValidateSingleName(*name, "name")
	} else {
		safeName, err = DeriveRepoNameFromURL(execURL)
	}
	if err != nil {
		return nil, err
	}

	targetJoined := filepath.Join(parentReal, safeName)
	if _, lErr := os.Lstat(targetJoined); lErr == nil {
		return nil, errno.WorkspaceConflict.WithMessage(
			fmt.Sprintf("Target clone directory already exists: %s", safeName),
		).WithDetails(map[string]string{"path": targetJoined})
	}
	targetReal, err := CanonicalizePath(targetJoined)
	if err != nil || !IsWithinRoots(targetReal, b.allowedRoots) {
		return nil, errno.PathAccessDenied.WithMessage("Target clone path is outside allowed browse roots.").
			WithDetails(map[string]string{"path": targetJoined})
	}

	jobID, err := constants.NewPrefixedID("clone_")
	if err != nil {
		return nil, errno.InternalError.WithCause(err)
	}
	now := FormatUTCNow()
	pct0 := int32(0)
	job := &wsmodel.CloneJob{
		JobId:        jobID,
		GitUrl:       redactedURL,
		TargetPath:   targetReal,
		Name:         safeName,
		DefaultBotId: defaultBotID,
		Status:       "queued",
		Stage:        "queued",
		ProgressPct:  &pct0,
		CreatedAt:    now,
		UpdatedAt:    now,
	}

	taskCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	doneCh := make(chan struct{})
	targetKey := normPathKey(targetReal)

	b.mu.Lock()
	if _, dup := b.pendingTargets[targetKey]; dup {
		b.mu.Unlock()
		cancel()
		return nil, errno.WorkspaceConflict.WithMessage(
			fmt.Sprintf("Another clone job is already targeting: %s", safeName),
		).WithDetails(map[string]string{"path": targetReal})
	}
	b.pendingTargets[targetKey] = struct{}{}
	b.activeCancels[jobID] = cancel
	b.activeDone[jobID] = doneCh
	b.storeJobLocked(job)
	b.mu.Unlock()

	gopool.CtxGo(taskCtx, func() {
		defer func() {
			cancel()
			b.mu.Lock()
			delete(b.pendingTargets, targetKey)
			delete(b.activeCancels, jobID)
			delete(b.activeDone, jobID)
			b.evictTerminalJobsLocked()
			b.mu.Unlock()
			close(doneCh)
		}()
		b.runCloneTask(taskCtx, jobID, execURL, targetJoined, safeName, defaultBotID, onCloned)
	})

	return cloneJobCopy(job), nil
}

func (b *DirectoryBrowser) storeJobLocked(job *wsmodel.CloneJob) {
	if _, exists := b.jobs[job.JobId]; !exists {
		b.jobOrder = append(b.jobOrder, job.JobId)
	}
	b.jobs[job.JobId] = cloneJobCopy(job)
	b.evictTerminalJobsLocked()
}

func (b *DirectoryBrowser) evictTerminalJobsLocked() {
	if len(b.jobs) <= b.maxRetainedJobs {
		return
	}
	kept := make([]string, 0, len(b.jobOrder))
	for _, id := range b.jobOrder {
		if len(b.jobs) > b.maxRetainedJobs && !b.isJobActiveLocked(id) {
			delete(b.jobs, id)
			continue
		}
		kept = append(kept, id)
	}
	b.jobOrder = kept
}

func (b *DirectoryBrowser) isJobActiveLocked(jobID string) bool {
	if _, active := b.activeCancels[jobID]; active {
		return true
	}
	oldJob := b.jobs[jobID]
	return oldJob != nil && (oldJob.Status == "queued" || oldJob.Status == "running")
}

func (b *DirectoryBrowser) updateJob(jobID string, mutate func(j *wsmodel.CloneJob), eventName string) *wsmodel.CloneJob {
	b.mu.Lock()
	cur, ok := b.jobs[jobID]
	if !ok {
		b.mu.Unlock()
		return nil
	}
	updated := cloneJobCopy(cur)
	mutate(updated)
	updated.UpdatedAt = FormatUTCNow()
	b.storeJobLocked(updated)
	b.mu.Unlock()

	if eventName != "" && b.onCloneEvent != nil {
		b.onCloneEvent(eventName, cloneJobCopy(updated))
	}
	return updated
}

func (b *DirectoryBrowser) runCloneTask(
	ctx context.Context,
	jobID, execURL, targetPath, safeName string,
	defaultBotID *string,
	onCloned OnClonedFunc,
) {
	pct0 := int32(0)
	b.updateJob(jobID, func(j *wsmodel.CloneJob) {
		j.Status = "running"
		j.Stage = "cloning"
		j.ProgressPct = &pct0
	}, "project.clone_progress")

	if _, lErr := os.Lstat(targetPath); lErr == nil {
		b.recordCloneFailure(jobID, "clone_failed", fmt.Sprintf("Target path already exists: %s", safeName))
		return
	}

	runCtx, cancel := context.WithTimeout(ctx, b.cloneTimeout)
	defer cancel()

	stderrText, exitCode, runErr := b.execCloneProcess(runCtx, jobID, execURL, targetPath)
	if runErr != nil {
		removeAllWithRetry(targetPath)
		switch {
		case errors.Is(runCtx.Err(), context.DeadlineExceeded):
			b.recordCloneFailure(jobID, "timeout", fmt.Sprintf("Git clone timed out after %.0fs.", b.cloneTimeout.Seconds()))
		case errors.Is(ctx.Err(), context.Canceled):
			b.recordCloneCancelled(jobID)
		default:
			b.recordCloneFailure(jobID, "clone_failed", runErr.Error())
		}
		return
	}
	if exitCode != 0 {
		removeAllWithRetry(targetPath)
		reason, msg := ClassifyCloneError(stderrText)
		b.recordCloneFailure(jobID, reason, msg)
		return
	}

	b.finalizeCloneSuccess(ctx, jobID, targetPath, safeName, defaultBotID, onCloned)
}

func (b *DirectoryBrowser) execCloneProcess(
	runCtx context.Context,
	jobID, execURL, targetPath string,
) (stderrText string, exitCode int, err error) {
	cmd := exec.CommandContext(runCtx, "git", "clone", "--progress", "--", execURL, targetPath)
	cmd.Env = BuildSafeSubprocessEnv(nil)

	stderrPipe, pipeErr := cmd.StderrPipe()
	if pipeErr != nil {
		return "", -1, pipeErr
	}
	guard, guardErr := proc.NewTreeGuard()
	if guardErr == nil {
		guard.ConfigureCmd(cmd)
		defer func() { _ = guard.Close() }()
	}
	if startErr := cmd.Start(); startErr != nil {
		return "", -1, startErr
	}
	if guardErr == nil && cmd.Process != nil {
		_ = guard.Attach(cmd.Process.Pid)
		stopWatch := context.AfterFunc(runCtx, func() {
			_ = guard.Close()
		})
		defer stopWatch()
	}

	stderrText = b.consumeCloneStderr(jobID, stderrPipe)
	waitErr := cmd.Wait()
	if runCtx.Err() != nil {
		return stderrText, -1, runCtx.Err()
	}
	if waitErr != nil {
		var exitErr *exec.ExitError
		if errors.As(waitErr, &exitErr) {
			return stderrText, exitErr.ExitCode(), nil
		}
		return stderrText, -1, waitErr
	}
	return stderrText, 0, nil
}

func (b *DirectoryBrowser) consumeCloneStderr(jobID string, r io.Reader) string {
	var tail bytes.Buffer
	reader := bufio.NewReader(r)
	var lastStage string
	lastPct := int32(-1)

	for {
		chunk, err := readCloneLine(reader)
		if len(chunk) > 0 {
			appendBoundedTail(&tail, chunk, maxCloneStderrTailBytes)
			if stage, pct, ok := ParseCloneProgressLine(string(chunk)); ok {
				if stage != lastStage || pct != lastPct {
					lastStage, lastPct = stage, pct
					p := pct
					b.updateJob(jobID, func(j *wsmodel.CloneJob) {
						j.Stage = stage
						j.ProgressPct = &p
					}, "project.clone_progress")
				}
			}
		}
		if err != nil {
			break
		}
	}
	return tail.String()
}

func readCloneLine(r *bufio.Reader) ([]byte, error) {
	var buf []byte
	for {
		ch, err := r.ReadByte()
		if err != nil {
			return buf, err
		}
		if ch == '\r' || ch == '\n' {
			return buf, nil
		}
		buf = append(buf, ch)
		if len(buf) >= 2048 {
			return buf, nil
		}
	}
}

func appendBoundedTail(buf *bytes.Buffer, chunk []byte, maxBytes int) {
	buf.Write(chunk)
	buf.WriteByte('\n')
	if buf.Len() > maxBytes {
		trimmed := append([]byte(nil), buf.Bytes()[buf.Len()-maxBytes:]...)
		buf.Reset()
		buf.Write(trimmed)
	}
}

func (b *DirectoryBrowser) finalizeCloneSuccess(
	ctx context.Context,
	jobID, targetPath, safeName string,
	defaultBotID *string,
	onCloned OnClonedFunc,
) {
	realCloned, err := CanonicalizePath(targetPath)
	if err != nil {
		realCloned = targetPath
	}
	var projectID *string
	if onCloned != nil {
		pct95 := int32(95)
		b.updateJob(jobID, func(j *wsmodel.CloneJob) {
			j.Stage = "registering"
			j.ProgressPct = &pct95
		}, "project.clone_progress")
		pid, regErr := onCloned(ctx, realCloned, safeName, defaultBotID)
		if regErr != nil {
			removeAllWithRetry(realCloned)
			b.recordCloneFailure(jobID, "clone_failed", regErr.Error())
			return
		}
		if pid != "" {
			projectID = &pid
		}
	}
	pct100 := int32(100)
	b.updateJob(jobID, func(j *wsmodel.CloneJob) {
		j.TargetPath = realCloned
		j.Status = "completed"
		j.Stage = "completed"
		j.ProgressPct = &pct100
		j.ProjectId = projectID
	}, "project.clone_completed")
}

func (b *DirectoryBrowser) recordCloneFailure(jobID, reason, message string) {
	r, m := reason, RedactURLCredentialsInText(message)
	b.updateJob(jobID, func(j *wsmodel.CloneJob) {
		j.Status = "failed"
		j.Stage = "failed"
		j.ErrorCode = &r
		j.ErrorMessage = &m
	}, "project.clone_failed")
}

func (b *DirectoryBrowser) recordCloneCancelled(jobID string) {
	r := "clone_failed"
	m := "Clone job was cancelled."
	b.updateJob(jobID, func(j *wsmodel.CloneJob) {
		j.Status = "cancelled"
		j.Stage = "cancelled"
		j.ErrorCode = &r
		j.ErrorMessage = &m
	}, "")
}
