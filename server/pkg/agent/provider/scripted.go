package provider

import (
	"context"
	"sync"

	"github.com/LunaY77/ello/server/pkg/agent"
)

// ScriptTurn defines a single deterministic response returned by ScriptedProvider.
type ScriptTurn struct {
	Deltas []agent.StreamDelta
	Err    error
	// WaitForCancel blocks emission until ctx is cancelled when true.
	WaitForCancel bool
}

// ScriptedProvider replays a scripted sequence of streaming turns offline for
// deterministic unit and integration testing without network calls.
type ScriptedProvider struct {
	mu       sync.Mutex
	turns    []ScriptTurn
	cursor   int
	requests []agent.StreamRequest
}

// NewScriptedProvider constructs a ScriptedProvider with the ordered turn script.
func NewScriptedProvider(turns ...ScriptTurn) *ScriptedProvider {
	cp := make([]ScriptTurn, len(turns))
	copy(cp, turns)
	return &ScriptedProvider{turns: cp}
}

// Requests returns a snapshot copy of all StreamRequests observed so far.
func (s *ScriptedProvider) Requests() []agent.StreamRequest {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]agent.StreamRequest, len(s.requests))
	copy(out, s.requests)
	return out
}

// Stream replays the next scripted turn on a buffered channel without
// borrowing global worker-pool goroutines, keeping testing/synctest bubbles
// strictly isolated.
func (s *ScriptedProvider) Stream(ctx context.Context, req agent.StreamRequest) (<-chan agent.StreamDelta, error) {
	s.mu.Lock()
	s.requests = append(s.requests, req)
	if s.cursor >= len(s.turns) {
		s.mu.Unlock()
		return nil, agent.NewError(agent.ErrKindProvider, "scripted provider exhausted")
	}
	turn := s.turns[s.cursor]
	s.cursor++
	s.mu.Unlock()

	if turn.Err != nil && len(turn.Deltas) == 0 {
		return nil, turn.Err
	}

	if turn.WaitForCancel {
		ch := make(chan agent.StreamDelta, 1)
		if err := ctx.Err(); err != nil {
			ch <- agent.StreamDelta{Err: err}
			close(ch)
			return ch, nil
		}
		context.AfterFunc(ctx, func() {
			ch <- agent.StreamDelta{Err: ctx.Err()}
			close(ch)
		})
		return ch, nil
	}

	ch := make(chan agent.StreamDelta, max(1, len(turn.Deltas)+1))
	if ctx.Err() == nil {
		for _, delta := range turn.Deltas {
			if ctx.Err() != nil {
				break
			}
			ch <- delta
		}
		if turn.Err != nil && ctx.Err() == nil {
			ch <- agent.StreamDelta{Err: turn.Err}
		}
	}
	close(ch)
	return ch, nil
}
