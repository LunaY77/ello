package orchestrate

import (
	"context"
	"sync"
	"time"

	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/pkg/errno"
)

type mailboxWaitState struct {
	mu           sync.Mutex
	waiters      map[string]*peerWaiter
	waitingEdges map[string]map[string]int
	closed       bool
	closedCh     chan struct{}
}

func newMailboxWaitState() mailboxWaitState {
	return mailboxWaitState{
		waiters:      make(map[string]*peerWaiter),
		waitingEdges: make(map[string]map[string]int),
		closedCh:     make(chan struct{}),
	}
}

func (w *mailboxWaitState) count() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return len(w.waiters)
}

func (w *mailboxWaitState) close() {
	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		return
	}
	w.closed = true
	clear(w.waiters)
	clear(w.waitingEdges)
	close(w.closedCh)
	w.mu.Unlock()
}

func (w *mailboxWaitState) register(
	questionMsgID, swarmID, fromSID, targetSID string,
	callerRunID *string,
	maxPending int,
) (*peerWaiter, bool, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return nil, true, nil
	}
	if w.wouldCreateCycleLocked(fromSID, targetSID) {
		return nil, true, nil
	}
	if len(w.waiters) >= maxPending {
		return nil, false, errno.ServiceUnavailable.WithMessage("Mailbox hot waiter capacity reached.")
	}
	pw := &peerWaiter{
		questionMsgID:   questionMsgID,
		swarmID:         swarmID,
		callerSessionID: fromSID,
		callerRunID:     callerRunID,
		ch:              make(chan *model.BotMessage, 1),
	}
	w.waiters[questionMsgID] = pw
	edges, ok := w.waitingEdges[fromSID]
	if !ok {
		edges = make(map[string]int)
		w.waitingEdges[fromSID] = edges
	}
	edges[targetSID]++
	return pw, false, nil
}

func (w *mailboxWaitState) unregister(questionMsgID, fromSID, targetSID string) {
	w.mu.Lock()
	delete(w.waiters, questionMsgID)
	if edges, ok := w.waitingEdges[fromSID]; ok {
		edges[targetSID]--
		if edges[targetSID] <= 0 {
			delete(edges, targetSID)
		}
		if len(edges) == 0 {
			delete(w.waitingEdges, fromSID)
		}
	}
	w.mu.Unlock()
}

func (w *mailboxWaitState) wake(originalMsgID string, reply *model.BotMessage) (*string, bool) {
	w.mu.Lock()
	pw, ok := w.waiters[originalMsgID]
	if ok {
		delete(w.waiters, originalMsgID)
	}
	w.mu.Unlock()
	if !ok {
		return nil, false
	}
	select {
	case pw.ch <- reply:
		return pw.callerRunID, true
	default:
		return nil, false
	}
}

func (w *mailboxWaitState) wouldCreateCycleLocked(callerSID, targetSID string) bool {
	if callerSID == targetSID {
		return true
	}
	visited := make(map[string]struct{})
	stack := []string{targetSID}
	for len(stack) > 0 {
		cur := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if cur == callerSID {
			return true
		}
		if _, seen := visited[cur]; seen {
			continue
		}
		visited[cur] = struct{}{}
		for next := range w.waitingEdges[cur] {
			if _, seen := visited[next]; !seen {
				stack = append(stack, next)
			}
		}
	}
	return false
}

func (s *MailboxService) awaitHotReply(
	ctx context.Context,
	questionRow *model.BotMessage,
	waiter *peerWaiter,
	timeout time.Duration,
) (*MailAskResult, error) {
	effTimeout := timeout
	if effTimeout <= 0 {
		effTimeout = s.hotWaitDefault
	}

	slotReleased := false
	if s.scheduler != nil && waiter.callerRunID != nil && *waiter.callerRunID != "" && s.scheduler.IsRunActive(*waiter.callerRunID) {
		select {
		case reply := <-waiter.ch:
			return s.consumeAndReturnHotReply(ctx, questionRow, reply)
		default:
			if err := s.scheduler.ReleaseLLMSlot(ctx, *waiter.callerRunID, "waiting_for_peer", questionRow.ID, questionRow.ToBotID); err == nil {
				slotReleased = true
			}
		}
	}
	reacquireCount := 0
	defer func() {
		if slotReleased && s.scheduler != nil && waiter.callerRunID != nil && s.scheduler.IsRunActive(*waiter.callerRunID) {
			_ = s.scheduler.ReacquireLLMSlot(context.WithoutCancel(ctx), *waiter.callerRunID, questionRow.ID, reacquireCount)
		}
	}()

	timer := time.NewTimer(effTimeout)
	defer timer.Stop()

	select {
	case reply := <-waiter.ch:
		reacquireCount = 1
		return s.consumeAndReturnHotReply(ctx, questionRow, reply)
	case <-timer.C:
		return &MailAskResult{
			Message:  rowToBotMessageView(questionRow, s.redactor),
			Status:   MailAskTimeout,
			WakeMode: MailWakeColdFallback,
		}, nil
	case <-ctx.Done():
		return &MailAskResult{
			Message:  rowToBotMessageView(questionRow, s.redactor),
			Status:   MailAskCancelled,
			WakeMode: MailWakeColdFallback,
		}, nil
	case <-s.waitMu.closedCh:
		return &MailAskResult{
			Message:  rowToBotMessageView(questionRow, s.redactor),
			Status:   MailAskCancelled,
			WakeMode: MailWakeColdFallback,
		}, nil
	}
}

func (s *MailboxService) consumeAndReturnHotReply(ctx context.Context, questionRow, reply *model.BotMessage) (*MailAskResult, error) {
	consumed, err := s.markMessagesConsumed(ctx, []string{reply.ID})
	if err == nil && len(consumed) > 0 {
		reply = consumed[0]
		publishBotMessageEvent(s.events, s.redactor, reply, false)
	}
	rv := rowToBotMessageView(reply, s.redactor)
	return &MailAskResult{
		Message:  rowToBotMessageView(questionRow, s.redactor),
		Status:   MailAskReplied,
		Reply:    &rv,
		WakeMode: MailWakeHot,
	}, nil
}
