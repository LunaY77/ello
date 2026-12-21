package agy

// Concurrent `session/prompt` live-steer execution pipeline for AGY ACP.
//
// Protocol & concurrency invariants:
//   - `agy acp` natively supports non-destructive prompt steering: sending a
//     second concurrent `session/prompt` RPC on the same sessionId (WITHOUT
//     sending `session/cancel`) causes `agy acp` to yield the active prompt at
//     the next safe step boundary (`stopReason: "end_turn"`) while keeping all
//     background tasks, subagents, and `schedule` timers alive, and then
//     immediately process the steered prompt.
//   - At most TWO `session/prompt` RPCs are in flight on the wire simultaneously
//     (`activeCall` + `nextCall`). Additional bursts wait in FIFO order inside
//     `pendingSteers` and dispatch as soon as `activeCall` yields.
//   - Out-of-order RPC replies (if `nextCall` finishes before `activeCall`) are
//     buffered and consumed in strict FIFO order once `activeCall` yields.
//   - Before returning (true, nil) from Steer, `recorder.FlushPhase` commits
//     prior prompt commentary/reasoning so `RunScheduler.tryLiveSteerLocked`
//     appends the steered user turn node in strict chronological order, and
//     `<acpSessionId>.json` rotates atomically to a fresh bridge token.
//   - On Cancel, unstarted `pendingSteers` are discarded immediately, while
//     `session/cancel` is propagated across `activeCall` and any already-sent
//     `nextCall`.

import (
	"context"
	"log/slog"
	"strings"

	"github.com/bytedance/gopkg/util/gopool"

	"github.com/LunaY77/ello/server/biz/service/harness/core"
	"github.com/LunaY77/ello/server/biz/service/session/scheduler"
)

type agySteerPrompt struct {
	text   string
	images []core.ResolvedImageInput
}

type agyPromptCallResult struct {
	res ACPPromptResult
	err error
}

type agyInFlightPrompt struct {
	doneCh chan agyPromptCallResult
}

// RetainsBridgeToken reports whether this handle transferred its bridge token
// lifecycle into ACPSessionAuthManager (true when SessionEnvDir is active and
// session auth was published) so SessionRunnerBridge keeps the token alive
// across normal `end_turn` idle periods.
func (h *agyHandle) RetainsBridgeToken() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.retainsBridgeToken
}

// Steer enqueues item for concurrent `session/prompt` delivery on the active
// AGY ACP session without issuing `session/cancel`. Returns (false, nil) when
// the ACP session is not yet ready, has already finished its prompt loop, was
// cancelled/revoked, or the underlying ACPClient is unhealthy so RunScheduler
// degrades cleanly to queuing.
//
// Token-leakage invariant: token minting, atomic file rotation, and
// pendingSteers enqueue execute under h.authMu; if Cancel/ForceKill/Revoke or
// promptFinished races at any point before enqueue commits, the freshly minted
// token and `<acpSessionId>.json` are immediately rolled back via
// RevokeByGeneration so zero unrevoked credentials can ever linger.
func (h *agyHandle) Steer(ctx context.Context, item scheduler.RunInputItem) (bool, error) {
	h.mu.Lock()
	if h.cancelled || h.revoked || h.promptFinished || h.acpSessionID == "" || !h.client.IsHealthy() {
		h.mu.Unlock()
		return false, nil
	}
	sid := h.acpSessionID
	h.mu.Unlock()
	if h.adapter.isHandleRevoked(h) {
		return false, nil
	}

	images := core.ExtractRunInputImages([]scheduler.RunInputItem{item}, h.req.ScratchDir)
	promptText := strings.TrimSpace(core.RenderRunInputs([]scheduler.RunInputItem{item}))
	if imgPaths := core.FormatAttachedImagesBlock(images); imgPaths != "" {
		promptText = strings.TrimSpace(promptText + "\n\n" + imgPaths)
	}
	if promptText == "" && len(images) == 0 {
		return false, nil
	}

	// Flush prior prompt text/reasoning into the journal BEFORE RunScheduler
	// appends the steered user turn node so transcript ordering stays intact.
	h.recorder.FlushPhase(ctx)

	h.authMu.Lock()
	h.mu.Lock()
	canSteer := !h.cancelled && !h.revoked && !h.promptFinished && h.acpSessionID == sid && h.client.IsHealthy()
	h.mu.Unlock()
	if !canSteer || h.adapter.isHandleRevoked(h) {
		h.authMu.Unlock()
		return false, nil
	}

	// Rotate the per-session bridge auth token atomically on Steer when a
	// minter is configured so the steered turn runs with a fresh scoped token
	// and the prior token is immediately revoked.
	rotatedGen, rotated := h.rotateSessionAuthOnSteer(ctx, sid)

	h.mu.Lock()
	stillValid := !h.cancelled && !h.revoked && !h.promptFinished && h.acpSessionID == sid && h.client.IsHealthy()
	revokedByAdapter := h.adapter.isHandleRevoked(h)
	if !stillValid || revokedByAdapter {
		h.mu.Unlock()
		if rotated && h.adapter.sessionAuth != nil {
			h.adapter.sessionAuth.RevokeByGeneration(sid, rotatedGen)
		}
		h.authMu.Unlock()
		return false, nil
	}
	h.pendingSteers = append(h.pendingSteers, agySteerPrompt{
		text:   promptText,
		images: images,
	})
	h.mu.Unlock()
	h.authMu.Unlock()

	select {
	case h.steerWakeCh <- struct{}{}:
	default:
	}
	return true, nil
}

func (h *agyHandle) rotateSessionAuthOnSteer(ctx context.Context, acpSessionID string) (uint64, bool) {
	if h.adapter.sessionAuth == nil || h.req.MintBridgeAuth == nil || acpSessionID == "" {
		return 0, false
	}
	env, cleanup, err := h.req.MintBridgeAuth(ctx)
	if err != nil {
		slog.WarnContext(ctx, "AGY ACP steer token rotation mint failed; retaining existing session token",
			"session_id", h.req.SessionID,
			"run_id", h.runID,
			"acp_session_id", acpSessionID,
			"error", err,
		)
		return 0, false
	}
	payload, ok := ExtractSessionAuthPayload(env)
	if !ok {
		if cleanup != nil {
			cleanup()
		}
		return 0, false
	}
	// Pre-publish abort if cancel/revoke/finish raced during MintBridgeAuth.
	h.mu.Lock()
	abort := h.cancelled || h.revoked || h.promptFinished || h.acpSessionID != acpSessionID || !h.client.IsHealthy()
	h.mu.Unlock()
	if abort || h.adapter.isHandleRevoked(h) {
		if cleanup != nil {
			cleanup()
		}
		return 0, false
	}
	gen, pubErr := h.adapter.sessionAuth.Publish(acpSessionID, h.req.SessionID, h.req.BotID, h.client, payload, cleanup)
	if pubErr != nil {
		if cleanup != nil {
			cleanup()
		}
		slog.WarnContext(ctx, "AGY ACP steer token rotation publish failed",
			"session_id", h.req.SessionID,
			"run_id", h.runID,
			"acp_session_id", acpSessionID,
			"error", pubErr,
		)
		return 0, false
	}
	return gen, true
}

func (h *agyHandle) launchPromptCall(
	ctx context.Context,
	sid string,
	text string,
	images []core.ResolvedImageInput,
) *agyInFlightPrompt {
	call := &agyInFlightPrompt{
		doneCh: make(chan agyPromptCallResult, 1),
	}
	gopool.CtxGo(ctx, func() {
		var (
			res ACPPromptResult
			err error
		)
		if len(images) > 0 {
			res, err = h.client.PromptBlocks(ctx, sid, buildAGYPromptBlocks(text, images))
		} else {
			res, err = h.client.Prompt(ctx, sid, text)
		}
		call.doneCh <- agyPromptCallResult{res: res, err: err}
	})
	return call
}

func (h *agyHandle) popNextPendingSteer() (agySteerPrompt, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.pendingSteers) == 0 {
		return agySteerPrompt{}, false
	}
	next := h.pendingSteers[0]
	h.pendingSteers = h.pendingSteers[1:]
	return next, true
}

func (h *agyHandle) markPromptFinishedOrPopSteer() (agySteerPrompt, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.pendingSteers) > 0 && !h.cancelled {
		next := h.pendingSteers[0]
		h.pendingSteers = h.pendingSteers[1:]
		return next, true
	}
	h.promptFinished = true
	return agySteerPrompt{}, false
}

func (h *agyHandle) clearPendingSteers() {
	h.mu.Lock()
	h.pendingSteers = nil
	h.mu.Unlock()
}

func (h *agyHandle) hasQueuedOrInFlightSteers(nextCall *agyInFlightPrompt) bool {
	if nextCall != nil {
		return true
	}
	h.mu.Lock()
	n := len(h.pendingSteers)
	h.mu.Unlock()
	return n > 0
}

// runPromptPipeline executes the initial prompt turn together with any
// concurrent LiveSteer turns arriving during execution. Returns (result,
// cancelled, err).
func (h *agyHandle) runPromptPipeline(
	ctx context.Context,
	sid string,
	initialPrompt string,
	initialImages []core.ResolvedImageInput,
) (ACPPromptResult, bool, error) {
	h.beginPromptAttempt()
	activeCall := h.launchPromptCall(ctx, sid, initialPrompt, initialImages)
	var (
		nextCall        *agyInFlightPrompt
		nextCallBuf     *agyPromptCallResult
		lastRes         ACPPromptResult
		continuations   int
		isInitialPrompt = true
	)

	maybeDispatchNextSteer := func() {
		if nextCall != nil || h.isCancelled(ctx) {
			return
		}
		if steered, ok := h.popNextPendingSteer(); ok {
			nextCall = h.launchPromptCall(ctx, sid, steered.text, steered.images)
		}
	}

	awaitActiveResult := func() agyPromptCallResult {
		for {
			maybeDispatchNextSteer()
			var nextDoneCh chan agyPromptCallResult
			if nextCall != nil && nextCallBuf == nil {
				nextDoneCh = nextCall.doneCh
			}
			select {
			case out := <-activeCall.doneCh:
				return out
			case nextOut := <-nextDoneCh:
				// Buffer out-of-order steer reply until activeCall yields.
				buf := nextOut
				nextCallBuf = &buf
			case <-h.steerWakeCh:
			}
		}
	}

	for {
		out := awaitActiveResult()
		if h.isCancelled(ctx) {
			h.clearPendingSteers()
			if !h.wasCancelledExplicitly() {
				_ = h.client.CancelSession(sid)
			}
			// Carry Stop across an already-sent concurrent steer prompt.
			if nextCall != nil && nextCallBuf == nil {
				_ = h.client.CancelSession(sid)
				select {
				case <-nextCall.doneCh:
				case <-ctx.Done():
				}
			}
			h.mu.Lock()
			h.promptFinished = true
			h.mu.Unlock()
			return lastRes, true, nil
		}

		res, err := out.res, out.err
		hasSteer := h.hasQueuedOrInFlightSteers(nextCall)
		if err != nil {
			denialInCall, _, lastDenial := h.snapshotDenialState()
			if hasSteer && h.client.IsHealthy() && isPeerDenialAbortError(err) {
				res = ACPPromptResult{}
			} else if !denialInCall || !h.client.IsHealthy() || !isPeerDenialAbortError(err) {
				h.clearPendingSteers()
				h.mu.Lock()
				h.promptFinished = true
				h.mu.Unlock()
				return lastRes, false, err
			} else {
				slog.WarnContext(ctx, "AGY ACP prompt aborted after permission denial; evaluating bounded continuation",
					"session_id", h.req.SessionID,
					"run_id", h.runID,
					"acp_session_id", sid,
					"tool_name", lastDenial.toolName,
					"reason_code", lastDenial.reasonCode,
					"continuations", continuations,
					"error", h.redactor.RedactText(err.Error()),
				)
				res = ACPPromptResult{}
			}
		}

		lastRes = mergeACPPromptResult(lastRes, res)
		denialInCall, textAfterDenial, lastDenial := h.snapshotDenialState()
		if strings.TrimSpace(res.Text) != "" {
			textAfterDenial = true
			if (continuations > 0 || !isInitialPrompt) && !h.hadStreamedTextInCall() {
				h.emitAssistantTextChunk(res.Text)
				lastRes.Text = ""
			}
		}

		// If a concurrent steer is already in flight or queued, promote it
		// directly instead of issuing a denial continuation for the yielded turn.
		if !hasSteer && denialInCall && !textAfterDenial {
			if continuations < maxDenialContinuations {
				continuations++
				slog.WarnContext(ctx, "AGY ACP ended silently after permission denial; issuing bounded continuation",
					"session_id", h.req.SessionID,
					"run_id", h.runID,
					"acp_session_id", sid,
					"tool_name", lastDenial.toolName,
					"reason_code", lastDenial.reasonCode,
					"continuation", continuations,
					"max_continuations", maxDenialContinuations,
				)
				h.beginPromptAttempt()
				activeCall = h.launchPromptCall(ctx, sid, buildDenialContinuationPrompt(lastDenial), nil)
				continue
			}
			slog.WarnContext(ctx, "AGY ACP reached denial continuation limit without assistant text; emitting fallback notice",
				"session_id", h.req.SessionID,
				"run_id", h.runID,
				"acp_session_id", sid,
				"tool_name", lastDenial.toolName,
				"reason_code", lastDenial.reasonCode,
				"continuations", continuations,
			)
			h.emitAssistantTextChunk(buildDenialFallbackNotice(lastDenial))
		} else if !hasSteer && continuations > 0 && !textAfterDenial {
			h.emitAssistantTextChunk(buildDenialFallbackNotice(lastDenial))
		}

		// Promote already-dispatched nextCall if present.
		if nextCall != nil {
			h.beginPromptAttempt()
			isInitialPrompt = false
			continuations = 0
			if nextCallBuf != nil {
				buffered := *nextCallBuf
				nextCallBuf = nil
				nextCall = nil
				preDone := &agyInFlightPrompt{doneCh: make(chan agyPromptCallResult, 1)}
				preDone.doneCh <- buffered
				activeCall = preDone
			} else {
				activeCall = nextCall
				nextCall = nil
			}
			continue
		}

		// Atomically either pop a newly arrived steer or mark promptFinished so
		// late Steer calls return (false, nil) and degrade to RunScheduler queue.
		if steered, ok := h.markPromptFinishedOrPopSteer(); ok {
			h.beginPromptAttempt()
			isInitialPrompt = false
			continuations = 0
			activeCall = h.launchPromptCall(ctx, sid, steered.text, steered.images)
			continue
		}
		return lastRes, false, nil
	}
}
