package provider

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"math"
	"strings"
	"time"

	"github.com/LunaY77/ello/server/pkg/agent"
)

const (
	defaultRequestMaxRetries = 5
	defaultStreamMaxRetries  = 3
	defaultMaxDelay          = 75 * time.Second
	defaultBaseDelay         = 500 * time.Millisecond
)

// RetryPolicy controls exponential backoff and retry budgets for model calls.
// RequestMaxRetries applies before any stream event arrives; StreamMaxRetries
// applies after a stream has already started emitting chunks.
type RetryPolicy struct {
	RequestMaxRetries int
	StreamMaxRetries  int
	MaxDelay          time.Duration
	BaseDelay         time.Duration
	// JitterFn optionally overrides [0.5, 1.0] jitter factor (useful for tests).
	JitterFn func() float64
}

// DefaultRetryPolicy returns the default production retry policy.
func DefaultRetryPolicy() RetryPolicy {
	return RetryPolicy{
		RequestMaxRetries: defaultRequestMaxRetries,
		StreamMaxRetries:  defaultStreamMaxRetries,
		MaxDelay:          defaultMaxDelay,
		BaseDelay:         defaultBaseDelay,
	}
}

// Delay computes the wait duration before retry attempt (1-indexed). It returns
// (0, false) when the error should not be retried or budgets are exhausted.
func (p RetryPolicy) Delay(err error, attempt int, streamed bool) (time.Duration, bool) {
	if attempt < 1 || err == nil {
		return 0, false
	}
	budget := p.RequestMaxRetries
	if streamed {
		budget = p.StreamMaxRetries
	}
	if attempt > budget || !IsRetryable(err) {
		return 0, false
	}

	maxDelay := p.MaxDelay
	if maxDelay <= 0 {
		maxDelay = defaultMaxDelay
	}
	classified := ClassifyError(err)
	if classified != nil && classified.RetryAfter > 0 {
		if classified.RetryAfter > maxDelay {
			return 0, false
		}
		return classified.RetryAfter, true
	}

	base := p.BaseDelay
	if base <= 0 {
		base = defaultBaseDelay
	}
	exp := math.Pow(2, float64(attempt-1))
	capped := time.Duration(math.Min(float64(maxDelay), float64(base)*exp))
	jitter := p.jitter()
	return time.Duration(float64(capped) * jitter), true
}

func (p RetryPolicy) jitter() float64 {
	if p.JitterFn != nil {
		j := p.JitterFn()
		if j < 0 {
			return 0
		}
		if j > 1 {
			return 1
		}
		return j
	}
	var buf [8]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return 0.75
	}
	// Uniformly distributed in [0.5, 1.0].
	fraction := float64(binary.LittleEndian.Uint64(buf[:])>>11) / float64(1<<53)
	return 0.5 + 0.5*fraction
}

// WaitDelay sleeps for d or exits immediately when ctx is cancelled.
func WaitDelay(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// RetryEvent describes a scheduled retry attempt emitted to optional callbacks.
type RetryEvent struct {
	Attempt  int
	Streamed bool
	Delay    time.Duration
	Err      *agent.RuntimeError
}

// StreamTurn accumulates a single completed streaming provider turn.
type StreamTurn struct {
	Message    agent.Message
	StopReason agent.StopReason
}

// CollectStreamWithRetry executes req against p using policy, forwarding every
// incremental delta to onDelta and retrying transient failures cleanly.
func CollectStreamWithRetry(
	ctx context.Context,
	p agent.Provider,
	req agent.StreamRequest,
	policy RetryPolicy,
	onDelta func(agent.StreamDelta),
	onRetry func(RetryEvent),
) (StreamTurn, error) {
	reqAttempts := 0
	streamAttempts := 0
	for {
		turn, streamed, err := collectOnce(ctx, p, req, onDelta)
		if err == nil {
			return turn, nil
		}
		if ctx.Err() != nil {
			return StreamTurn{}, agent.WrapError(agent.ErrKindCancelled, "stream cancelled", ctx.Err())
		}
		attempt := 0
		if streamed {
			streamAttempts++
			attempt = streamAttempts
		} else {
			reqAttempts++
			attempt = reqAttempts
		}
		delay, ok := policy.Delay(err, attempt, streamed)
		classified := ClassifyError(err)
		if !ok {
			return StreamTurn{}, classified
		}
		if onRetry != nil {
			onRetry(RetryEvent{Attempt: attempt, Streamed: streamed, Delay: delay, Err: classified})
		}
		if waitErr := WaitDelay(ctx, delay); waitErr != nil {
			return StreamTurn{}, agent.WrapError(agent.ErrKindCancelled, "retry wait cancelled", waitErr)
		}
	}
}

func collectOnce(
	ctx context.Context,
	p agent.Provider,
	req agent.StreamRequest,
	onDelta func(agent.StreamDelta),
) (StreamTurn, bool, error) {
	ch, err := p.Stream(ctx, req)
	if err != nil {
		return StreamTurn{}, false, err
	}
	acc := newTurnAccumulator()
	streamed := false
	for {
		select {
		case <-ctx.Done():
			return StreamTurn{}, streamed, ctx.Err()
		case delta, ok := <-ch:
			if !ok {
				return finishClosedStream(acc, streamed)
			}
			done, dErr := processStreamDelta(acc, delta, &streamed, onDelta)
			if dErr != nil {
				return StreamTurn{}, streamed, dErr
			}
			if done {
				return acc.build(), streamed, nil
			}
		}
	}
}

func finishClosedStream(acc *turnAccumulator, streamed bool) (StreamTurn, bool, error) {
	if !acc.done {
		return StreamTurn{}, streamed, &agent.RuntimeError{
			Kind:      agent.ErrKindIncompleteResponse,
			Message:   "provider stream ended without completion signal",
			Retryable: true,
		}
	}
	return acc.build(), streamed, nil
}

func processStreamDelta(
	acc *turnAccumulator,
	delta agent.StreamDelta,
	streamed *bool,
	onDelta func(agent.StreamDelta),
) (bool, error) {
	if delta.Err != nil {
		return false, delta.Err
	}
	if delta.TextDelta != "" || delta.ThinkingDelta != "" || delta.ToolCallDelta != nil {
		*streamed = true
	}
	acc.apply(delta)
	if onDelta != nil {
		onDelta(delta)
	}
	return delta.Done, nil
}

type callAccumulator struct {
	id   string
	name string
	args strings.Builder
}

type turnAccumulator struct {
	text       strings.Builder
	thinking   strings.Builder
	calls      map[int]*callAccumulator
	callOrder  []int
	usage      *agent.Usage
	stopReason agent.StopReason
	responseID string
	model      string
	done       bool
}

func newTurnAccumulator() *turnAccumulator {
	return &turnAccumulator{calls: make(map[int]*callAccumulator, 4)}
}

func (a *turnAccumulator) apply(d agent.StreamDelta) {
	if d.TextDelta != "" {
		a.text.WriteString(d.TextDelta)
	}
	if d.ThinkingDelta != "" {
		a.thinking.WriteString(d.ThinkingDelta)
	}
	if d.ToolCallDelta != nil {
		tc, ok := a.calls[d.ToolCallDelta.Index]
		if !ok {
			tc = &callAccumulator{}
			a.calls[d.ToolCallDelta.Index] = tc
			a.callOrder = append(a.callOrder, d.ToolCallDelta.Index)
		}
		if d.ToolCallDelta.ID != "" {
			tc.id = d.ToolCallDelta.ID
		}
		if d.ToolCallDelta.Name != "" {
			tc.name = d.ToolCallDelta.Name
		}
		if d.ToolCallDelta.ArgumentsDelta != "" {
			tc.args.WriteString(d.ToolCallDelta.ArgumentsDelta)
		}
	}
	if d.Usage != nil {
		u := *d.Usage
		a.usage = &u
	}
	if d.StopReason != "" {
		a.stopReason = d.StopReason
	}
	if d.ResponseID != "" {
		a.responseID = d.ResponseID
	}
	if d.Model != "" {
		a.model = d.Model
	}
	if d.Done {
		a.done = true
	}
}

func (a *turnAccumulator) build() StreamTurn {
	calls := make([]agent.ToolCall, 0, len(a.callOrder))
	for _, idx := range a.callOrder {
		if tc := a.calls[idx]; tc != nil {
			calls = append(calls, agent.ToolCall{
				ID:        tc.id,
				Name:      tc.name,
				Arguments: tc.args.String(),
			})
		}
	}
	msg := agent.Message{
		Role:       agent.RoleAssistant,
		Content:    a.text.String(),
		Reasoning:  a.thinking.String(),
		ToolCalls:  calls,
		ResponseID: a.responseID,
		Model:      a.model,
		Usage:      a.usage,
	}
	reason := a.stopReason
	if reason == "" {
		if len(calls) > 0 {
			reason = agent.StopReasonToolUse
		} else {
			reason = agent.StopReasonEndTurn
		}
	}
	return StreamTurn{Message: msg, StopReason: reason}
}
