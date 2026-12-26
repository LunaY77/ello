package claude

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/bytedance/gopkg/util/gopool"

	"github.com/LunaY77/ello/server/biz/service/harness/core"
	"github.com/LunaY77/ello/server/biz/service/session/scheduler"
	"github.com/LunaY77/ello/server/biz/service/session/sse"
	"github.com/LunaY77/ello/server/pkg/errno"
	"github.com/LunaY77/ello/server/pkg/eventbus"
)

type claudeImageSource struct {
	Type      string `json:"type"`
	MediaType string `json:"media_type"`
	Data      string `json:"data"`
}

type claudeUserContentBlock struct {
	Type   string             `json:"type"`
	Text   string             `json:"text,omitempty"`
	Source *claudeImageSource `json:"source,omitempty"`
}

type claudeUserMessage struct {
	Role    string `json:"role"`
	Content any    `json:"content"`
}

type claudeUserFrame struct {
	Type    string            `json:"type"`
	Message claudeUserMessage `json:"message"`
}

type claudeControlResponseBody struct {
	Behavior     string          `json:"behavior"`
	Message      string          `json:"message,omitempty"`
	UpdatedInput json.RawMessage `json:"updatedInput,omitempty"`
}

type claudeControlResponseOuter struct {
	Subtype   string                    `json:"subtype"`
	RequestID string                    `json:"request_id"`
	Response  claudeControlResponseBody `json:"response"`
}

type claudeControlResponseFrame struct {
	Type     string                     `json:"type"`
	Response claudeControlResponseOuter `json:"response"`
}

func formatClaudeUserFrame(text string, images []core.ResolvedImageInput) ([]byte, error) {
	if len(images) == 0 {
		return core.MarshalCanonicalJSON(claudeUserFrame{
			Type: "user",
			Message: claudeUserMessage{
				Role:    "user",
				Content: text,
			},
		})
	}
	blocks := make([]claudeUserContentBlock, 0, len(images)+1)
	for _, img := range images {
		blocks = append(blocks, claudeUserContentBlock{
			Type: "image",
			Source: &claudeImageSource{
				Type:      "base64",
				MediaType: img.MediaType,
				Data:      img.Base64,
			},
		})
	}
	if strings.TrimSpace(text) != "" {
		blocks = append(blocks, claudeUserContentBlock{
			Type: "text",
			Text: text,
		})
	}
	return core.MarshalCanonicalJSON(claudeUserFrame{
		Type: "user",
		Message: claudeUserMessage{
			Role:    "user",
			Content: blocks,
		},
	})
}

type claudeHandle struct {
	runID     string
	mp        *core.ManagedProcess
	req       core.RunRequest
	redactor  *eventbus.SecretRedactor
	state     *StreamState
	recorder  *core.ProcessJournalRecorder
	stopGrace time.Duration

	mu          sync.Mutex
	cancelled   bool
	approvalErr error
	outcome     scheduler.RunOutcome
	waitErr     error
	done        chan struct{}
}

// RunID returns the active run identifier.
func (h *claudeHandle) RunID() string { return h.runID }

// PID returns the OS process ID of the Claude CLI subprocess.
func (h *claudeHandle) PID() int { return h.mp.PID() }

// Steer injects a live user message frame into Claude CLI's stream-json stdin.
func (h *claudeHandle) Steer(_ context.Context, item scheduler.RunInputItem) (bool, error) {
	images := core.ExtractRunInputImages([]scheduler.RunInputItem{item}, h.req.ScratchDir)
	text := strings.TrimSpace(item.Text)
	if imgPaths := core.FormatAttachedImagesBlock(images); imgPaths != "" {
		text = strings.TrimSpace(text + "\n\n" + imgPaths)
	}
	if text == "" && len(images) == 0 {
		return false, nil
	}
	raw, err := formatClaudeUserFrame(text, images)
	if err != nil {
		return false, err
	}
	if err := h.mp.WriteLine(raw); err != nil {
		return false, err
	}
	return true, nil
}

// Cancel gracefully terminates the Claude CLI process tree.
func (h *claudeHandle) Cancel(ctx context.Context) error {
	h.mu.Lock()
	h.cancelled = true
	h.mu.Unlock()
	return h.mp.Terminate(ctx, h.stopGrace)
}

// ForceKill immediately destroys the Claude CLI process tree.
func (h *claudeHandle) ForceKill(_ context.Context) error {
	h.mu.Lock()
	h.cancelled = true
	h.mu.Unlock()
	return h.mp.ForceKill()
}

// Wait blocks until the Claude run completes or ctx is cancelled.
func (h *claudeHandle) Wait(ctx context.Context) (scheduler.RunOutcome, error) {
	select {
	case <-h.done:
		return h.outcome, h.waitErr
	case <-ctx.Done():
		_ = h.Cancel(context.WithoutCancel(ctx))
		<-h.done
		return h.outcome, ctx.Err()
	}
}

func (h *claudeHandle) runLoop(ctx context.Context) {
	defer close(h.done)
	defer h.recorder.Discard()

	// Dispatch inbound control_request approvals onto gopool workers so a
	// multi-minute HITL approval wait never blocks stdout draining and
	// backpressure-deadlocks the Claude CLI subprocess pipe.
	approvalCtx, cancelApprovals := context.WithCancel(ctx)
	var approvalWG sync.WaitGroup

	readErr := core.ReadNDJSONLines(h.mp.Stdout(), func(line []byte) error {
		raw := json.RawMessage(line)
		if !core.IsJSONObject(raw) {
			return nil
		}
		if ctrl := ExtractControlRequest(raw); ctrl != nil {
			reqCtrl := ctrl
			approvalWG.Add(1)
			gopool.CtxGo(approvalCtx, func() {
				defer approvalWG.Done()
				if err := h.handleApproval(approvalCtx, reqCtrl); err != nil {
					h.recordApprovalError(err)
				}
			})
			return nil
		}
		h.state.TranslateFrame(raw, h.req, h.redactor)
		if h.state.turnCompleted {
			h.mp.CloseStdin()
		}
		return nil
	})
	cancelApprovals()
	approvalWG.Wait()

	exitCode, waitErr := h.mp.Wait()
	h.outcome, h.waitErr = h.buildFinalOutcome(ctx, exitCode, readErr, waitErr)
}

func (h *claudeHandle) recordApprovalError(err error) {
	if err == nil {
		return
	}
	h.mu.Lock()
	if h.approvalErr == nil {
		h.approvalErr = err
	}
	h.mu.Unlock()
}

// handleApproval evaluates an inbound Claude `control_request` via the shared
// approval helper and writes the `control_response` frame back to stdin.
// If encoding or writing the response fails, the subprocess is force-killed and
// a non-nil error is returned so runLoop fails cleanly instead of deadlocking.
func (h *claudeHandle) handleApproval(ctx context.Context, ctrl *ControlRequest) error {
	decision := core.DecideApprovalWithEvents(
		ctx,
		h.req,
		h.redactor, sse.HarnessClaude, ctrl.RequestID,
		ctrl.ToolName,
		ctrl.Arguments,
		ctrl.RawArguments,
	)
	if ctx.Err() != nil {
		return nil
	}
	body := claudeControlResponseBody{
		Behavior: "deny",
		Message:  core.FirstNonEmpty(decision.Reason, "Denied by Ello approval policy"),
	}
	if decision.Approved {
		updated := ctrl.RawArguments
		if core.IsJSONObject(decision.ModifiedArguments) {
			updated = decision.ModifiedArguments
		}
		body = claudeControlResponseBody{
			Behavior:     "allow",
			UpdatedInput: core.NormalizeJSONObjectRaw(updated),
		}
	}
	respFrame := claudeControlResponseFrame{
		Type: "control_response",
		Response: claudeControlResponseOuter{
			Subtype:   "success",
			RequestID: ctrl.RequestID,
			Response:  body,
		},
	}
	raw, err := core.MarshalCanonicalJSON(respFrame)
	if err != nil {
		slog.ErrorContext(ctx, "failed to marshal Claude approval response",
			"run_id", h.runID,
			"request_id", ctrl.RequestID,
			"error", err,
		)
		appErr := errno.HarnessExecutionError.WithMessage("failed to encode Claude approval response").WithCause(err)
		_ = h.mp.ForceKill()
		return appErr
	}
	if err := h.mp.WriteLine(raw); err != nil {
		if ctx.Err() != nil {
			return nil
		}
		slog.ErrorContext(ctx, "failed to write Claude approval response to stdin",
			"run_id", h.runID,
			"request_id", ctrl.RequestID,
			"error", err,
		)
		appErr := errno.HarnessExecutionError.WithMessage("failed to deliver Claude approval response").WithCause(err)
		_ = h.mp.ForceKill()
		return appErr
	}
	return nil
}

func (h *claudeHandle) buildFinalOutcome(ctx context.Context, exitCode int, readErr, waitErr error) (scheduler.RunOutcome, error) {
	h.mu.Lock()
	cancelled := h.cancelled
	approvalErr := h.approvalErr
	h.mu.Unlock()

	usage := &scheduler.RunUsage{
		Model:            strings.TrimSpace(h.req.Model),
		InputTokens:      h.state.InputTokens(),
		OutputTokens:     h.state.OutputTokens(),
		CacheReadTokens:  h.state.CacheReadTokens(),
		CacheWriteTokens: h.state.CacheWriteTokens(),
	}
	assistantText := strings.Join(h.state.textChunks, "")
	journalRes, _ := h.recorder.FlushTerminal(ctx, usage, assistantText)
	costUSD, savingsUSD := core.EstimateRunCostUSD(sse.HarnessClaude, h.req.Model, usage)

	outcome := scheduler.RunOutcome{
		Status:             scheduler.RunStatusCompleted,
		AssistantText:      assistantText,
		AssistantPersisted: journalRes.AssistantPersisted,
		HarnessRef:         core.StrPtr(h.state.harnessRef),
		Usage:              usage,
		CostUSDEst:         costUSD,
		CacheSavingsUSDEst: savingsUSD,
		ContextTokens:      h.state.contextTokens,
		ContextWindow:      h.state.contextWindow,
		HasFileChanges:     journalRes.HasFileChanges,
		LastSuggestion:     core.StrPtr(h.state.suggestion),
	}
	if cancelled || ctx.Err() != nil {
		outcome.Status = scheduler.RunStatusCancelled
		return outcome, nil
	}
	terminalErr := h.state.terminalErr
	if terminalErr == nil {
		terminalErr = approvalErr
	}
	if terminalErr != nil {
		outcome.Status = scheduler.RunStatusFailed
		code := core.ExtractErrKey(terminalErr)
		msg := core.SafeErrorDetail(h.redactor, terminalErr, errno.HarnessExecutionError)
		outcome.ErrorCode = &code
		outcome.ErrorMessage = &msg
		return outcome, nil
	}
	if readErr != nil || (exitCode != 0 && !h.state.turnCompleted) {
		stderrClean := h.redactor.RedactText(strings.TrimSpace(h.mp.StderrText()))
		errText := core.FirstNonEmpty(stderrClean, fmt.Sprintf("claude exited with status %d", exitCode))
		if readErr != nil {
			errText = h.redactor.RedactText(readErr.Error())
		} else if waitErr != nil && stderrClean == "" {
			errText = h.redactor.RedactText(waitErr.Error())
		}
		classified := ClassifyErrorText(errText)
		code := errno.HarnessExecutionError.Code
		if classified != nil {
			code = classified.Code()
			errText = classified.Detail()
		}
		outcome.Status = scheduler.RunStatusFailed
		outcome.ErrorCode = &code
		outcome.ErrorMessage = &errText
		return outcome, nil
	}
	return outcome, nil
}
