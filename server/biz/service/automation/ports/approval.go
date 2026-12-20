package ports

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/LunaY77/ello/server/biz/service/bot/inbox"
	"github.com/LunaY77/ello/server/pkg/constants"
)

const (
	approvalScanPageLimit = 200
	approvalScanMaxPages  = 5
)

// ApprovalRequest describes an approval Inbox card evaluated by
// ApprovalCoordinator after permission.Engine returns ActionAsk.
type ApprovalRequest struct {
	Kind            inbox.Kind
	BotID           string
	SessionID       *string
	RunID           *string
	Title           string
	Summary         string
	Payload         json.RawMessage
	DenyReason      string
	WaitForApproval bool
	WaitTimeout     time.Duration
}

// ApprovalOutcome reports the fail-closed outcome of an approval gate check.
// When Allowed is false, ApprovalRequired distinguishes a pending/timed-out
// approval card (APPROVAL_REQUIRED) from an explicit rejection or missing store
// (PERMISSION_DENIED).
type ApprovalOutcome struct {
	Allowed             bool
	ApprovalRequired    bool
	ApprovalInboxItemID *string
	Reason              string
}

// ApprovalCoordinator coordinates single-use consumption of previously
// approved cards, pending-card deduplication, and race-free inline blocking
// through inbox.AskWaiterRegistry for automation write/foreground gates.
//
// Concurrency and security invariants:
//   - Consumed item IDs are recorded atomically under mu so each approved card
//     satisfies at most one action execution ("once" semantics), blocking
//     replay across retries or concurrent callers.
//   - Waiter channels are registered in AskWaiterRegistry BEFORE creating a new
//     Inbox card or re-reading a reused pending card's live state, eliminating
//     lost-wakeup races when a human approves immediately.
//   - On ctx.Done() while awaiting human input, the waiter is discarded cleanly
//     without marking the item consumed, leaving the pending card intact for
//     later resolution and single-use retry consumption.
type ApprovalCoordinator struct {
	mu       sync.Mutex
	consumed map[string]struct{}
	clock    func() time.Time
}

// NewApprovalCoordinator constructs an ApprovalCoordinator with an optional clock.
func NewApprovalCoordinator(clock func() time.Time) *ApprovalCoordinator {
	if clock == nil {
		clock = func() time.Time { return time.Now().UTC() }
	}
	return &ApprovalCoordinator{
		consumed: make(map[string]struct{}),
		clock:    clock,
	}
}

// TryConsume atomically marks itemID as consumed and returns true only on the
// first call for that itemID.
func (c *ApprovalCoordinator) TryConsume(itemID string) bool {
	trimmed := strings.TrimSpace(itemID)
	if trimmed == "" {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, exists := c.consumed[trimmed]; exists {
		return false
	}
	c.consumed[trimmed] = struct{}{}
	return true
}

// Evaluate enforces single-use approval consumption, pending-card reuse, and
// optional inline blocking on AskWaiterRegistry for a high-risk automation gate.
func (c *ApprovalCoordinator) Evaluate(
	ctx context.Context,
	store InboxStore,
	waiters *inbox.AskWaiterRegistry,
	req ApprovalRequest,
) (ApprovalOutcome, error) {
	if store == nil {
		return ApprovalOutcome{
			Allowed:          false,
			ApprovalRequired: false,
			Reason:           req.DenyReason,
		}, nil
	}

	normalizedPayload, err := inbox.ValidatePayload(req.Kind, req.Payload)
	if err != nil {
		return ApprovalOutcome{}, err
	}
	argsHash, err := inbox.ComputeArgsHash(req.Kind, normalizedPayload)
	if err != nil {
		return ApprovalOutcome{}, fmt.Errorf("compute approval args_hash: %w", err)
	}

	// 1. Timeout-retry fallback: consume an existing approved card for this exact
	//    (bot, session, kind, args_hash) at most once.
	if consumedID, err := c.tryConsumeExistingApproved(ctx, store, req.Kind, req.BotID, req.SessionID, argsHash); err != nil {
		return ApprovalOutcome{}, err
	} else if consumedID != "" {
		id := consumedID
		return ApprovalOutcome{Allowed: true, ApprovalInboxItemID: &id}, nil
	}

	// 2. Pending deduplication: reuse an existing non-expired pending card for the
	//    same (bot, session, kind, args_hash) instead of spamming duplicate cards.
	existingPendingID, err := c.findReusablePending(ctx, store, req.Kind, req.BotID, req.SessionID, argsHash)
	if err != nil {
		return ApprovalOutcome{}, err
	}
	if existingPendingID != "" {
		handled, outcome, err := c.reusePendingCard(ctx, store, waiters, existingPendingID, req)
		if err != nil {
			return ApprovalOutcome{}, err
		}
		if handled {
			return outcome, nil
		}
	}

	// 3. No reusable card exists: allocate an ID and pre-register the inline waiter
	//    BEFORE persisting the pending card so an immediate Resolve never loses wakeup.
	itemID, err := constants.NewPrefixedID(constants.PrefixInboxItem)
	if err != nil {
		return ApprovalOutcome{}, fmt.Errorf("allocate approval inbox item id: %w", err)
	}
	var ch <-chan *inbox.ResolutionResult
	if req.WaitForApproval && waiters != nil {
		ch = waiters.Register(itemID)
		defer waiters.Discard(itemID)
	}

	item, err := store.CreateItem(ctx, inbox.CreateItemInput{
		ID:        itemID,
		Kind:      req.Kind,
		BotID:     req.BotID,
		SessionID: req.SessionID,
		RunID:     req.RunID,
		Title:     req.Title,
		Summary:   req.Summary,
		Payload:   normalizedPayload,
	})
	if err != nil {
		return ApprovalOutcome{}, err
	}
	createdID := item.ID
	if ch == nil {
		return ApprovalOutcome{
			Allowed:             false,
			ApprovalRequired:    true,
			ApprovalInboxItemID: &createdID,
			Reason:              req.DenyReason,
		}, nil
	}
	return c.awaitWaiter(ctx, createdID, ch, req.DenyReason, req.WaitTimeout), nil
}

func (c *ApprovalCoordinator) reusePendingCard(
	ctx context.Context,
	store InboxStore,
	waiters *inbox.AskWaiterRegistry,
	existingID string,
	req ApprovalRequest,
) (bool, ApprovalOutcome, error) {
	id := existingID
	if !req.WaitForApproval || waiters == nil {
		return true, ApprovalOutcome{
			Allowed:             false,
			ApprovalRequired:    true,
			ApprovalInboxItemID: &id,
			Reason:              req.DenyReason,
		}, nil
	}

	// Register BEFORE re-checking live DB state so any Resolve racing with reuse
	// either lands in ch or is observed directly via GetItem below.
	ch := waiters.Register(existingID)
	defer waiters.Discard(existingID)

	live, err := store.GetItem(ctx, existingID)
	if err != nil {
		return false, ApprovalOutcome{}, err
	}
	switch live.State {
	case inbox.StatePending:
		if c.isExpired(live.ExpiresAt) {
			return false, ApprovalOutcome{}, nil
		}
		return true, c.awaitWaiter(ctx, existingID, ch, req.DenyReason, req.WaitTimeout), nil
	case inbox.StateResolved:
		if live.Outcome != nil && *live.Outcome == inbox.OutcomeApproved && c.TryConsume(existingID) {
			return true, ApprovalOutcome{Allowed: true, ApprovalInboxItemID: &id}, nil
		}
		return false, ApprovalOutcome{}, nil
	case inbox.StateRejected:
		return true, ApprovalOutcome{
			Allowed:             false,
			ApprovalRequired:    false,
			ApprovalInboxItemID: &id,
			Reason:              approvalDenialMessage(live.Outcome),
		}, nil
	default:
		// Ignored or expired card is no longer actionable; fall through to create a fresh card.
		return false, ApprovalOutcome{}, nil
	}
}

func (c *ApprovalCoordinator) awaitWaiter(
	ctx context.Context,
	itemID string,
	ch <-chan *inbox.ResolutionResult,
	pendingReason string,
	waitTimeout time.Duration,
) ApprovalOutcome {
	waitCtx := ctx
	var cancel context.CancelFunc
	if waitTimeout > 0 {
		waitCtx, cancel = context.WithTimeout(ctx, waitTimeout)
		defer cancel()
	}
	id := itemID
	select {
	case res := <-ch:
		if res != nil && res.Outcome == inbox.OutcomeApproved {
			if ctx.Err() != nil {
				// Caller cancelled right as approval arrived: do not consume the
				// single-use record on a dead request so an immediate retry can use it once.
				return ApprovalOutcome{
					Allowed:             false,
					ApprovalRequired:    true,
					ApprovalInboxItemID: &id,
					Reason:              FirstNonEmpty(pendingReason, "Approval request timed out waiting for user decision."),
				}
			}
			if c.TryConsume(itemID) {
				return ApprovalOutcome{Allowed: true, ApprovalInboxItemID: &id}
			}
			return ApprovalOutcome{
				Allowed:             false,
				ApprovalRequired:    false,
				ApprovalInboxItemID: &id,
				Reason:              "Approval was already consumed by another request.",
			}
		}
		var outcome *inbox.ResolutionOutcome
		if res != nil && res.Outcome != "" {
			o := res.Outcome
			outcome = &o
		}
		return ApprovalOutcome{
			Allowed:             false,
			ApprovalRequired:    false,
			ApprovalInboxItemID: &id,
			Reason:              approvalDenialMessage(outcome),
		}
	case <-waitCtx.Done():
		return ApprovalOutcome{
			Allowed:             false,
			ApprovalRequired:    true,
			ApprovalInboxItemID: &id,
			Reason:              FirstNonEmpty(pendingReason, "Approval request timed out waiting for user decision."),
		}
	}
}

func (c *ApprovalCoordinator) tryConsumeExistingApproved(
	ctx context.Context,
	store InboxStore,
	kind inbox.Kind,
	botID string,
	sessionID *string,
	argsHash string,
) (string, error) {
	resolvedState := inbox.StateResolved
	return c.scanMatchingItem(ctx, store, resolvedState, kind, botID, sessionID, argsHash, func(item inbox.ItemView) bool {
		if item.State != inbox.StateResolved || item.Outcome == nil || *item.Outcome != inbox.OutcomeApproved {
			return false
		}
		return c.TryConsume(item.ID)
	})
}

func (c *ApprovalCoordinator) findReusablePending(
	ctx context.Context,
	store InboxStore,
	kind inbox.Kind,
	botID string,
	sessionID *string,
	argsHash string,
) (string, error) {
	pendingState := inbox.StatePending
	return c.scanMatchingItem(ctx, store, pendingState, kind, botID, sessionID, argsHash, func(item inbox.ItemView) bool {
		return item.State == inbox.StatePending && !c.isExpired(item.ExpiresAt)
	})
}

func (c *ApprovalCoordinator) scanMatchingItem(
	ctx context.Context,
	store InboxStore,
	state inbox.State,
	kind inbox.Kind,
	botID string,
	sessionID *string,
	argsHash string,
	accept func(inbox.ItemView) bool,
) (string, error) {
	st := state
	kd := kind
	bid := botID
	opts := inbox.ListOptions{
		State: &st,
		Kind:  &kd,
		BotID: &bid,
		Limit: approvalScanPageLimit,
	}
	if sessionID != nil && strings.TrimSpace(*sessionID) != "" {
		sid := strings.TrimSpace(*sessionID)
		opts.SessionID = &sid
	}
	for pageNum := 0; pageNum < approvalScanMaxPages; pageNum++ {
		page, err := store.ListItems(ctx, opts)
		if err != nil {
			return "", err
		}
		for _, item := range page.Items {
			if !matchesApprovalScope(item, botID, sessionID) {
				continue
			}
			if item.ArgsHash == nil || !inbox.VerifyArgsHash(*item.ArgsHash, argsHash) {
				continue
			}
			if accept(item) {
				return item.ID, nil
			}
		}
		if !page.HasMore || page.NextCursor == nil || strings.TrimSpace(*page.NextCursor) == "" {
			break
		}
		opts.Cursor = *page.NextCursor
	}
	return "", nil
}

func (c *ApprovalCoordinator) isExpired(expiresAt *string) bool {
	if expiresAt == nil || strings.TrimSpace(*expiresAt) == "" {
		return false
	}
	raw := strings.TrimSpace(*expiresAt)
	parsed, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil {
		parsed, err = time.Parse(time.RFC3339, raw)
		if err != nil {
			return false
		}
	}
	return !parsed.UTC().After(c.clock().UTC())
}

func matchesApprovalScope(item inbox.ItemView, botID string, sessionID *string) bool {
	if item.BotID != botID {
		return false
	}
	wantSess := ""
	if sessionID != nil {
		wantSess = strings.TrimSpace(*sessionID)
	}
	gotSess := ""
	if item.SessionID != nil {
		gotSess = strings.TrimSpace(*item.SessionID)
	}
	return gotSess == wantSess
}

func approvalDenialMessage(outcome *inbox.ResolutionOutcome) string {
	if outcome != nil && *outcome != "" {
		return fmt.Sprintf("Approval request was %s by user.", *outcome)
	}
	return "Approval request was denied or dismissed."
}
