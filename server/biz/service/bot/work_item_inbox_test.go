package bot

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/LunaY77/ello/server/biz/dal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/pack"
	"github.com/LunaY77/ello/server/biz/service/bot/inbox"
	"github.com/LunaY77/ello/server/biz/service/bot/memory"
	"github.com/LunaY77/ello/server/biz/service/bot/workitem"
	"github.com/LunaY77/ello/server/pkg/constants"
	"github.com/LunaY77/ello/server/pkg/errno"
)

func TestWorkItemStateMachineGatesNeedsYouAndDAG(t *testing.T) {
	ctx := context.Background()
	db := openTestDBPair(t)
	home := t.TempDir()

	botSvc, err := NewService(db, home, nil, nil)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	b, err := botSvc.Create(ctx, CreateBotInput{Name: "WorkerBot"})
	if err != nil {
		t.Fatalf("Create bot: %v", err)
	}
	wiSvc, err := workitem.NewService(db, "", nil)
	if err != nil {
		t.Fatalf("NewWorkItemService: %v", err)
	}
	inboxSvc, err := inbox.NewService(db, nil)
	if err != nil {
		t.Fatalf("NewInboxService: %v", err)
	}

	// Flat WorkItems reject parent_item_id hierarchy and blocking dependencies.
	root, err := wiSvc.CreateItem(ctx, workitem.CreateInput{
		OwnerBotID: b.ID,
		Title:      "Ship Work Item",
		DoneMeans:  "All Go tests green",
		Priority:   workitem.PriorityP1,
	})
	if err != nil || root.Depth != 1 || root.ParentItemID != nil {
		t.Fatalf("create root: %+v err=%v", root, err)
	}
	if _, err := wiSvc.CreateItem(ctx, workitem.CreateInput{
		OwnerBotID:   b.ID,
		ParentItemID: strPtr(root.ID),
		Title:        "Hierarchy rejected",
	}); !errors.Is(err, errno.ValidationError) {
		t.Fatalf("expected ValidationError for parent_item_id on flat item, got %v", err)
	}

	itemA, err := wiSvc.CreateItem(ctx, workitem.CreateInput{OwnerBotID: b.ID, Title: "Item A"})
	if err != nil {
		t.Fatalf("create itemA: %v", err)
	}
	if _, err := wiSvc.CreateItem(ctx, workitem.CreateInput{
		OwnerBotID:       b.ID,
		Title:            "Dep rejected",
		DependsOnItemIDs: []string{itemA.ID},
	}); !errors.Is(err, errno.ValidationError) {
		t.Fatalf("expected ValidationError for depends_on_item_ids on flat item, got %v", err)
	}
	if _, err := wiSvc.AddDependency(ctx, itemA.ID, root.ID); !errors.Is(err, errno.ValidationError) {
		t.Fatalf("expected ValidationError for AddDependency on flat item, got %v", err)
	}

	// AskNeedsYou transitions itemA -> needs_you and binds a pending choice inbox item.
	doneSt := workitem.StatusDone
	askRes, err := wiSvc.AskNeedsYou(ctx, itemA.ID, workitem.AskNeedsYouInput{
		ExpectedRevision: itemA.Revision,
		Question:         "Which transport should we use?",
		Options: []inbox.ChoiceOption{
			{ID: "std", Label: "standard.NewTransporter", Recommended: true},
			{ID: "alt", Label: "Other"},
		},
		CommentBody: "Need owner decision before proceeding.",
	})
	if err != nil || askRes.Item.Status != workitem.StatusNeedsYou || askRes.Item.PendingInboxCount != 1 {
		t.Fatalf("AskNeedsYou failed: %+v err=%v", askRes, err)
	}

	// waiting must NOT overwrite an active needs_you item without force.
	waitSt := workitem.StatusWaiting
	if _, err := wiSvc.UpdateItem(ctx, itemA.ID, workitem.UpdateInput{
		ExpectedRevision: askRes.Item.Revision,
		Status:           &waitSt,
	}); !errors.Is(err, errno.Conflict) {
		t.Fatalf("expected WorkItemIllegalTransition for needs_you -> waiting, got %v", err)
	}

	// Closing itemA fails while linked choice inbox item is still pending.
	if _, err := wiSvc.UpdateItem(ctx, itemA.ID, workitem.UpdateInput{
		ExpectedRevision: askRes.Item.Revision,
		Status:           &doneSt,
	}); !errors.Is(err, errno.Conflict) {
		t.Fatalf("expected WorkItemGateFailed due to pending inbox link, got %v", err)
	}

	// Resolve linked choice inbox item -> itemA can now close!
	if _, err := inboxSvc.Resolve(ctx, askRes.InboxItem.ID, inbox.ResolveInput{
		Decision: map[string]any{"decision": "selected", "selected_option_ids": []string{"std"}},
	}); err != nil {
		t.Fatalf("Resolve linked choice: %v", err)
	}
	depADone, err := wiSvc.UpdateItem(ctx, itemA.ID, workitem.UpdateInput{
		ExpectedRevision: askRes.Item.Revision,
		Status:           &doneSt,
	})
	if err != nil || depADone.Status != workitem.StatusDone || depADone.ClosedAt == nil {
		t.Fatalf("expected itemA done, got %+v err=%v", depADone, err)
	}

	// Terminal status transition without force -> WorkItemIllegalTransition (409).
	inProg := workitem.StatusInProgress
	if _, err := wiSvc.UpdateItem(ctx, itemA.ID, workitem.UpdateInput{
		ExpectedRevision: depADone.Revision,
		Status:           &inProg,
	}); !errors.Is(err, errno.Conflict) {
		t.Fatalf("expected WorkItemIllegalTransition, got %v", err)
	}

	// Force-closing root without force_reason fails, with force_reason succeeds and logs system comment.
	if _, err := wiSvc.UpdateItem(ctx, root.ID, workitem.UpdateInput{
		ExpectedRevision: root.Revision,
		Status:           &doneSt,
		Force:            true,
	}); !errors.Is(err, errno.Conflict) {
		t.Fatalf("expected WorkItemGateFailed when force_reason is missing, got %v", err)
	}
	forcedRoot, err := wiSvc.UpdateItem(ctx, root.ID, workitem.UpdateInput{
		ExpectedRevision: root.Revision,
		Status:           &doneSt,
		Force:            true,
		ForceReason:      strPtr("Owner approved override"),
	})
	if err != nil || forcedRoot.Status != workitem.StatusDone {
		t.Fatalf("force-close root failed: %+v err=%v", forcedRoot, err)
	}
	comments, err := wiSvc.ListComments(ctx, root.ID, "", 10)
	if err != nil || len(comments.Items) != 1 || comments.Items[0].AuthorKind != workitem.CommentAuthorSystem {
		t.Fatalf("expected system audit comment on force-close, got %+v err=%v", comments, err)
	}
}

func TestAttachmentRangeStreamingOverOpenRoot(t *testing.T) {
	ctx := context.Background()
	attDir := t.TempDir()
	mp4Rel := "videos/demo.mp4"
	payload := []byte("0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZ")
	if err := os.MkdirAll(filepath.Join(attDir, "videos"), 0o755); err != nil {
		t.Fatalf("mkdir videos: %v", err)
	}
	if err := os.WriteFile(filepath.Join(attDir, filepath.FromSlash(mp4Rel)), payload, 0o600); err != nil {
		t.Fatalf("write demo.mp4: %v", err)
	}

	store, err := workitem.NewAttachmentStore(attDir)
	if err != nil {
		t.Fatalf("NewAttachmentStore: %v", err)
	}

	// Full read (200 OK).
	full, err := store.OpenRange(ctx, mp4Rel, "")
	if err != nil {
		t.Fatalf("OpenRange full: %v", err)
	}
	gotFull, _ := io.ReadAll(full.Body)
	_ = full.Close()
	if full.StatusCode != http.StatusOK || full.ContentType != "video/mp4" || full.AcceptRanges != "bytes" || string(gotFull) != string(payload) {
		t.Fatalf("unexpected full response: status=%d ct=%s data=%q", full.StatusCode, full.ContentType, string(gotFull))
	}

	// Partial range bytes=10-15 (206 Partial Content).
	part, err := store.OpenRange(ctx, mp4Rel, "bytes=10-15")
	if err != nil {
		t.Fatalf("OpenRange 206: %v", err)
	}
	gotPart, _ := io.ReadAll(part.Body)
	_ = part.Close()
	if part.StatusCode != http.StatusPartialContent || part.ContentRange != "bytes 10-15/36" || part.ContentLength != 6 || string(gotPart) != "ABCDEF" {
		t.Fatalf("unexpected 206 response: %+v data=%q", part, string(gotPart))
	}

	// Suffix range bytes=-6 (206 Partial Content).
	suffix, err := store.OpenRange(ctx, mp4Rel, "bytes=-6")
	if err != nil {
		t.Fatalf("OpenRange suffix: %v", err)
	}
	gotSuffix, _ := io.ReadAll(suffix.Body)
	_ = suffix.Close()
	if suffix.StatusCode != http.StatusPartialContent || suffix.ContentRange != "bytes 30-35/36" || string(gotSuffix) != "UVWXYZ" {
		t.Fatalf("unexpected suffix response: %+v data=%q", suffix, string(gotSuffix))
	}

	// Unsatisfiable range bytes=999-1000 and signed RFC 9110 invalid ranges (416).
	for _, badHeader := range []string{"bytes=999-1000", "bytes=+0-3", "bytes=0-+3", "bytes=-+3", "bytes=-0"} {
		badRange, err := store.OpenRange(ctx, mp4Rel, badHeader)
		if err != nil {
			t.Fatalf("OpenRange(%q) err: %v", badHeader, err)
		}
		if badRange.StatusCode != http.StatusRequestedRangeNotSatisfiable || badRange.ContentRange != "bytes */36" || badRange.Body != nil {
			t.Fatalf("OpenRange(%q): unexpected 416 response: %+v", badHeader, badRange)
		}
	}

	// Empty 0-byte file: full GET returns 200 OK, any Range returns 416 bytes */0.
	emptyRel := "videos/empty.mp4"
	if err := os.WriteFile(filepath.Join(attDir, "videos", "empty.mp4"), nil, 0o600); err != nil {
		t.Fatalf("write empty mp4: %v", err)
	}
	emptyFull, err := store.OpenRange(ctx, emptyRel, "")
	if err != nil {
		t.Fatalf("OpenRange empty full: %v", err)
	}
	_ = emptyFull.Close()
	if emptyFull.StatusCode != http.StatusOK || emptyFull.TotalSize != 0 {
		t.Fatalf("unexpected empty full response: %+v", emptyFull)
	}
	emptyRange, err := store.OpenRange(ctx, emptyRel, "bytes=0-0")
	if err != nil {
		t.Fatalf("OpenRange empty range: %v", err)
	}
	if emptyRange.StatusCode != http.StatusRequestedRangeNotSatisfiable || emptyRange.ContentRange != "bytes */0" {
		t.Fatalf("unexpected empty 416 response: %+v", emptyRange)
	}

	// Path traversal & NTFS ADS blocked with InvalidPathSegment.
	for _, badPath := range []string{"../etc/passwd", "videos/demo.mp4::$DATA", "videos/CON.mp4"} {
		if _, err := store.OpenRange(ctx, badPath, "bytes=0-1"); !errors.Is(err, errno.WorkspaceInvalidPath) {
			t.Errorf("OpenRange(%q): expected InvalidPathSegment, got %v", badPath, err)
		}
	}
}

func TestInboxAll7KindsArgsHashTamperAndOutbox(t *testing.T) {
	ctx := context.Background()
	db := openTestDBPair(t)
	home := t.TempDir()

	botSvc, err := NewService(db, home, nil, nil)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	b, err := botSvc.Create(ctx, CreateBotInput{Name: "InboxBot"})
	if err != nil {
		t.Fatalf("Create bot: %v", err)
	}
	svc, err := inbox.NewService(db, nil)
	if err != nil {
		t.Fatalf("NewInboxService: %v", err)
	}

	// Reject forbidden browser_page_id on browser cards.
	if _, err := svc.CreateItem(ctx, inbox.CreateItemInput{
		Kind:    inbox.KindBrowserWrite,
		BotID:   b.ID,
		Title:   "Bad browser card",
		Payload: json.RawMessage(`{"browser_page_id":"page_1","origin":"https://example.com","action_summary":"Click submit"}`),
	}); !errors.Is(err, errno.ValidationError) {
		t.Fatalf("expected InboxInvalidPayload for browser_page_id, got %v", err)
	}

	// Create and resolve all 7 canonical Inbox kinds.
	sevenCards := []struct {
		kind          inbox.Kind
		payload       json.RawMessage
		decision      any
		expectedState inbox.State
		expectedOut   inbox.ResolutionOutcome
	}{
		{
			kind:          inbox.KindCmd,
			payload:       json.RawMessage(`{"tool":"bash","command_or_args":"rm -rf dist","risk_level":"L2"}`),
			decision:      "allow",
			expectedState: inbox.StateResolved,
			expectedOut:   inbox.OutcomeApproved,
		},
		{
			kind:          inbox.KindChoice,
			payload:       json.RawMessage(`{"question":"Pick target","options":[{"id":"a","label":"Option A"},{"id":"b","label":"Option B"}]}`),
			decision:      inbox.ChoiceResolutionDecision{Decision: strPtr("selected"), SelectedOptionIDs: []string{"a"}},
			expectedState: inbox.StateResolved,
			expectedOut:   inbox.OutcomeSelected,
		},
		{
			kind:          inbox.KindFail,
			payload:       json.RawMessage(`{"failure_source":"run","ref_id":"run_01","error_code":"INTERNAL_ERROR","error_message":"transient crash"}`),
			decision:      "ignore",
			expectedState: inbox.StateIgnored,
			expectedOut:   inbox.OutcomeDismissed,
		},
		{
			kind:          inbox.KindMemoryCandidate,
			payload:       json.RawMessage(`{"bot_id":"` + b.ID + `","topic_name":"style","proposed_diff":"+Always keep replies concise.","confidence":0.85}`),
			decision:      inbox.MemoryCandidateResolutionDecision{Action: "edit_accept", EditedBody: strPtr("Keep replies concise.")},
			expectedState: inbox.StateResolved,
			expectedOut:   inbox.OutcomeApproved,
		},
		{
			kind:          inbox.KindBrowserHandoff,
			payload:       json.RawMessage(`{"reason":"2fa","browser_tab_id":"btab_01","origin":"https://github.com","instruction":"Complete 2FA challenge"}`),
			decision:      "completed",
			expectedState: inbox.StateResolved,
			expectedOut:   inbox.OutcomeApproved,
		},
		{
			kind:          inbox.KindBrowserWrite,
			payload:       json.RawMessage(`{"browser_tab_id":"btab_01","origin":"https://github.com","action_summary":"Submit review"}`),
			decision:      "deny",
			expectedState: inbox.StateRejected,
			expectedOut:   inbox.OutcomeDenied,
		},
		{
			kind:          inbox.KindComputerForeground,
			payload:       json.RawMessage(`{"app_name":"Terminal","bundle_id":"com.apple.Terminal","action_summary":"Focus window"}`),
			decision:      "allow",
			expectedState: inbox.StateResolved,
			expectedOut:   inbox.OutcomeApproved,
		},
	}

	for _, tc := range sevenCards {
		t.Run(string(tc.kind), func(t *testing.T) {
			created, err := svc.CreateItem(ctx, inbox.CreateItemInput{
				Kind:    tc.kind,
				BotID:   b.ID,
				Title:   "Card " + string(tc.kind),
				Payload: tc.payload,
			})
			if err != nil || created.ArgsHash == nil || *created.ArgsHash == "" {
				t.Fatalf("CreateItem(%s): %+v err=%v", tc.kind, created, err)
			}
			// High-risk kind without expected_args_hash rejected when RequireHighRiskHash=true.
			if inbox.IsHighRiskKind(tc.kind) {
				if _, err := svc.Resolve(ctx, created.ID, inbox.ResolveInput{
					Decision:            tc.decision,
					RequireHighRiskHash: true,
				}); !errors.Is(err, errno.InvalidRequest) {
					t.Fatalf("expected InvalidRequest when missing high-risk hash, got %v", err)
				}
			}
			res, err := svc.Resolve(ctx, created.ID, inbox.ResolveInput{
				Decision:            tc.decision,
				ExpectedArgsHash:    created.ArgsHash,
				ExpectedRevision:    int64Ptr(created.Revision),
				RequireHighRiskHash: true,
			})
			if err != nil {
				t.Fatalf("Resolve(%s) failed: %v", tc.kind, err)
			}
			if res.Item.State != tc.expectedState || res.Outcome != tc.expectedOut {
				t.Fatalf("Resolve(%s): got state=%s outcome=%s, want %s/%s",
					tc.kind, res.Item.State, res.Outcome, tc.expectedState, tc.expectedOut)
			}
			// Double resolve returns InboxAlreadyResolved (409).
			if _, err := svc.Resolve(ctx, created.ID, inbox.ResolveInput{Decision: tc.decision}); !errors.Is(err, errno.CollabAlreadyResolved) {
				t.Fatalf("expected InboxAlreadyResolved, got %v", err)
			}
		})
	}

	// Tampered stored payload_json detected by args_hash check -> InboxHashMismatch (409).
	tamperCard, err := svc.CreateItem(ctx, inbox.CreateItemInput{
		Kind:    inbox.KindCmd,
		BotID:   b.ID,
		Title:   "Tamper check",
		Payload: json.RawMessage(`{"tool":"bash","command_or_args":"echo safe"}`),
	})
	if err != nil {
		t.Fatalf("create tamper card: %v", err)
	}
	if _, err := db.WriterQuery.InboxItem.WithContext(ctx).
		Where(db.WriterQuery.InboxItem.ID.Eq(tamperCard.ID)).
		Update(db.WriterQuery.InboxItem.PayloadJSON, `{"tool":"bash","command_or_args":"rm -rf /","risk_level":"L2","target_paths":[]}`); err != nil {
		t.Fatalf("tamper payload_json: %v", err)
	}
	if _, err := svc.Resolve(ctx, tamperCard.ID, inbox.ResolveInput{
		Decision:         "allow",
		ExpectedArgsHash: tamperCard.ArgsHash,
	}); !errors.Is(err, errno.Conflict) {
		t.Fatalf("expected InboxHashMismatch on tampered payload, got %v", err)
	}

	// Expiry + Outbox verification.
	past := dal.FormatISO(time.Now().UTC().Add(-time.Minute))
	expCard, err := svc.CreateItem(ctx, inbox.CreateItemInput{
		Kind:      inbox.KindFail,
		BotID:     b.ID,
		Title:     "Expiring alert",
		ExpiresAt: &past,
		Payload:   json.RawMessage(`{"failure_source":"automation","ref_id":"arun_1","error_code":"INTERNAL_ERROR","error_message":"boom"}`),
	})
	if err != nil {
		t.Fatalf("create expiring card: %v", err)
	}
	expiredCount, err := svc.ExpireDue(ctx, nil)
	if err != nil || expiredCount != 1 {
		t.Fatalf("expected ExpireDue=1, got %d err=%v", expiredCount, err)
	}
	expView, err := svc.GetItem(ctx, expCard.ID)
	if err != nil || expView.State != inbox.StateExpired {
		t.Fatalf("expected expired state, got %+v err=%v", expView, err)
	}

	// Verify atomic change_events Outbox captured inbox transitions.
	ce := db.ReaderQuery.ChangeEvent
	outboxEvents, err := ce.WithContext(ctx).Where(ce.Seq.Gt(0)).Order(ce.Seq.Asc()).Limit(100).Find()
	if err != nil || len(outboxEvents) < 10 {
		t.Fatalf("expected >= 10 change_events in outbox, got %d err=%v", len(outboxEvents), err)
	}
}

func TestInboxArgsHashCanonicalPayloadValidationAndConcurrency(t *testing.T) {
	ctx := context.Background()
	db := openTestDBPair(t)
	home := t.TempDir()

	botSvc, err := NewService(db, home, nil, nil)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	b, err := botSvc.Create(ctx, CreateBotInput{Name: "HashBot"})
	if err != nil {
		t.Fatalf("Create bot: %v", err)
	}
	svc, err := inbox.NewService(db, nil)
	if err != nil {
		t.Fatalf("NewInboxService: %v", err)
	}

	// Exact canonical SHA-256 digest without HTML escaping of && / >.
	const wantCanonicalHash = "61dd9d3bc7f23e6e397bdbaba620d0f6470ceb37962000f03941f1e5691d5d9e"
	gotHash, err := inbox.ComputeArgsHash(inbox.KindCmd, json.RawMessage(`{"tool":"bash","command_or_args":"ls && echo hi > out.txt","risk_level":"L2"}`))
	if err != nil {
		t.Fatalf("ComputeArgsHash: %v", err)
	}
	if gotHash != wantCanonicalHash {
		t.Fatalf("ComputeArgsHash HTML-escape drift: got=%s want=%s", gotHash, wantCanonicalHash)
	}

	// Normalized payloads must retain explicit empty target_paths / action_args keys.
	cmdNorm, err := inbox.ValidatePayload(inbox.KindCmd, json.RawMessage(`{"tool":"bash","command_or_args":"ls && echo hi > out.txt"}`))
	if err != nil {
		t.Fatalf("ValidateInboxPayload(cmd): %v", err)
	}
	var cmdKeys map[string]json.RawMessage
	if err := json.Unmarshal(cmdNorm, &cmdKeys); err != nil {
		t.Fatalf("unmarshal cmdNorm: %v", err)
	}
	if _, ok := cmdKeys["target_paths"]; !ok {
		t.Fatalf("expected cmd normalized payload to preserve empty target_paths, got %s", string(cmdNorm))
	}
	// Structured map command_or_args is also accepted alongside plain strings.
	if _, err := inbox.ValidatePayload(inbox.KindCmd, json.RawMessage(`{"tool":"edit_file","command_or_args":{"file_path":"main.go","old":"a","new":"b"}}`)); err != nil {
		t.Fatalf("expected structured map command_or_args to be valid, got %v", err)
	}

	bwNorm, err := inbox.ValidatePayload(inbox.KindBrowserWrite, json.RawMessage(`{"browser_tab_id":"btab_1","origin":"https://example.com","action_summary":"Click submit"}`))
	if err != nil {
		t.Fatalf("ValidateInboxPayload(browser_write): %v", err)
	}
	var bwKeys map[string]json.RawMessage
	if err := json.Unmarshal(bwNorm, &bwKeys); err != nil {
		t.Fatalf("unmarshal bwNorm: %v", err)
	}
	if _, ok := bwKeys["action_args"]; !ok {
		t.Fatalf("expected browser_write normalized payload to preserve empty action_args, got %s", string(bwNorm))
	}

	cfNorm, err := inbox.ValidatePayload(inbox.KindComputerForeground, json.RawMessage(`{"app_name":"Terminal","bundle_id":"com.apple.Terminal","action_summary":"Focus"}`))
	if err != nil {
		t.Fatalf("ValidateInboxPayload(computer_foreground): %v", err)
	}
	var cfKeys map[string]json.RawMessage
	if err := json.Unmarshal(cfNorm, &cfKeys); err != nil {
		t.Fatalf("unmarshal cfNorm: %v", err)
	}
	if _, ok := cfKeys["action_args"]; !ok {
		t.Fatalf("expected computer_foreground normalized payload to preserve empty action_args, got %s", string(cfNorm))
	}

	// Missing confidence on memory_candidate must fail with InboxInvalidPayload.
	if _, err := inbox.ValidatePayload(inbox.KindMemoryCandidate, json.RawMessage(`{"bot_id":"`+b.ID+`","topic_name":"prefs","proposed_diff":"+concise"}`)); !errors.Is(err, errno.ValidationError) {
		t.Fatalf("expected InboxInvalidPayload when confidence omitted, got %v", err)
	}

	// Invalid command_or_args types (int, bool, slice, blank string, null) must fail with InboxInvalidPayload.
	for _, badCmd := range []string{`12345`, `true`, `["ls"]`, `"   "`, `null`} {
		if _, err := inbox.ValidatePayload(inbox.KindCmd, json.RawMessage(`{"tool":"bash","command_or_args":`+badCmd+`}`)); !errors.Is(err, errno.ValidationError) {
			t.Errorf("command_or_args=%s: expected InboxInvalidPayload, got %v", badCmd, err)
		}
	}

	// 8 concurrent goroutines racing to resolve the same pending Inbox item -> exactly 1 success, 7 conflicts.
	raceCard, err := svc.CreateItem(ctx, inbox.CreateItemInput{
		Kind:    inbox.KindCmd,
		BotID:   b.ID,
		Title:   "Concurrent race card",
		Payload: json.RawMessage(`{"tool":"bash","command_or_args":"ls && echo hi > out.txt"}`),
	})
	if err != nil {
		t.Fatalf("create race card: %v", err)
	}

	const workers = 8
	var (
		wg        sync.WaitGroup
		mu        sync.Mutex
		successes int
		conflicts int
		otherErrs []error
	)
	wg.Add(workers)
	for i := range workers {
		decision := "allow"
		if i%2 == 1 {
			decision = "deny"
		}
		go func(dec string) {
			defer wg.Done()
			_, rErr := svc.Resolve(ctx, raceCard.ID, inbox.ResolveInput{
				Decision:            dec,
				ExpectedArgsHash:    raceCard.ArgsHash,
				ExpectedRevision:    int64Ptr(raceCard.Revision),
				RequireHighRiskHash: true,
			})
			mu.Lock()
			defer mu.Unlock()
			switch {
			case rErr == nil:
				successes++
			case errors.Is(rErr, errno.CollabAlreadyResolved) || errors.Is(rErr, errno.RevisionConflict):
				conflicts++
			default:
				otherErrs = append(otherErrs, rErr)
			}
		}(decision)
	}
	wg.Wait()
	if successes != 1 || conflicts != workers-1 || len(otherErrs) != 0 {
		t.Fatalf("concurrent resolve: successes=%d conflicts=%d otherErrs=%v", successes, conflicts, otherErrs)
	}
}

// TestWorkItemUpdateSimpleSQLNullClearingAndZeroValues verifies that UpdateItem
// clears nullable columns to SQL NULL and writes empty string zero values.
func TestWorkItemUpdateSimpleSQLNullClearingAndZeroValues(t *testing.T) {
	ctx := context.Background()
	db := openTestDBPair(t)
	home := t.TempDir()

	botSvc, err := NewService(db, home, nil, nil)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	b, err := botSvc.Create(ctx, CreateBotInput{Name: "ItemNullBot"})
	if err != nil {
		t.Fatalf("Create bot: %v", err)
	}
	projID := seedTestProject(t, db, "ItemNullProj")
	wiSvc, err := workitem.NewService(db, "", nil)
	if err != nil {
		t.Fatalf("NewWorkItemService: %v", err)
	}

	child, err := wiSvc.CreateItem(ctx, workitem.CreateInput{
		OwnerBotID:  b.ID,
		ProjectID:   strPtr(projID),
		Title:       "Flat Item",
		Description: "Initial desc",
		DoneMeans:   "Initial done means",
		Status:      workitem.StatusDone,
		WaitingNote: strPtr("Waiting on CI"),
	})
	if err != nil || child.ClosedAt == nil {
		t.Fatalf("Create flat item: %+v err=%v", child, err)
	}

	inProg := workitem.StatusInProgress
	updated, err := wiSvc.UpdateItem(ctx, child.ID, workitem.UpdateInput{
		ExpectedRevision: child.Revision,
		Description:      strPtr(""),
		DoneMeans:        strPtr(""),
		Status:           &inProg,
		Force:            true,
		ParentItemID:     pack.PatchNull[string](),
		ProjectID:        pack.PatchNull[string](),
		SetWaitingNote:   true,
		WaitingNote:      nil,
	})
	if err != nil {
		t.Fatalf("UpdateItem clear nulls: %v", err)
	}
	if updated.ParentItemID != nil || updated.ProjectID != nil || updated.WaitingNote != nil ||
		updated.ClosedAt != nil || updated.Description != "" || updated.DoneMeans != "" || updated.Depth != 1 {
		t.Fatalf("unexpected work item view after null/zero update: %+v", updated)
	}

	type wiNullCheck struct {
		ProjectIsNull int
		WaitIsNull    int
		ClosedIsNull  int
		Description   string
		DoneMeans     string
	}
	var chk wiNullCheck
	if err := db.ReaderDB.WithContext(ctx).Raw(`
		SELECT
			(project_id IS NULL) AS project_is_null,
			(waiting_note IS NULL) AS wait_is_null,
			(closed_at IS NULL) AS closed_is_null,
			description,
			done_means
		FROM work_items WHERE id = ?
	`, child.ID).Scan(&chk).Error; err != nil {
		t.Fatalf("raw SQL work_items null check: %v", err)
	}
	if chk.ProjectIsNull != 1 || chk.WaitIsNull != 1 ||
		chk.ClosedIsNull != 1 || chk.Description != "" || chk.DoneMeans != "" {
		t.Fatalf("SQLite work_items row did not persist real NULL / zero values: %+v", chk)
	}
}

// TestInboxJSONNullRejectionAndCanonicalArgsHash verifies that JSON null
// smuggling is rejected on all 7 Inbox payloads & resolutions and that
// ComputeArgsHash remains 100% byte-identical regardless of key order.
func TestInboxJSONNullRejectionAndCanonicalArgsHash(t *testing.T) {
	invalidPayloads := []struct {
		name string
		kind inbox.Kind
		raw  string
	}{
		{"top-level null", inbox.KindCmd, `null`},
		{"top-level array", inbox.KindCmd, `[]`},
		{"cmd null tool", inbox.KindCmd, `{"tool":null,"command_or_args":"ls"}`},
		{"cmd null command_or_args", inbox.KindCmd, `{"tool":"bash","command_or_args":null}`},
		{"cmd null risk_level", inbox.KindCmd, `{"tool":"bash","command_or_args":"ls","risk_level":null}`},
		{"cmd null target_paths", inbox.KindCmd, `{"tool":"bash","command_or_args":"ls","target_paths":null}`},
		{"cmd target_paths null elem", inbox.KindCmd, `{"tool":"bash","command_or_args":"ls","target_paths":[null]}`},
		{"cmd unknown field", inbox.KindCmd, `{"tool":"bash","command_or_args":"ls","extra":1}`},
		{"choice null question", inbox.KindChoice, `{"question":null,"options":[{"id":"a","label":"A"}]}`},
		{"choice null multi_select", inbox.KindChoice, `{"question":"Q","multi_select":null,"options":[{"id":"a","label":"A"}]}`},
		{"choice null options", inbox.KindChoice, `{"question":"Q","options":null}`},
		{"choice options null elem", inbox.KindChoice, `{"question":"Q","options":[null]}`},
		{"choice option null id", inbox.KindChoice, `{"question":"Q","options":[{"id":null,"label":"A"}]}`},
		{"choice null allow_note", inbox.KindChoice, `{"question":"Q","allow_note":null,"options":[{"id":"a","label":"A"}]}`},
		{"fail null retryable", inbox.KindFail, `{"failure_source":"run","ref_id":"r1","error_code":"E","error_message":"m","retryable":null}`},
		{"fail null priority", inbox.KindFail, `{"failure_source":"run","ref_id":"r1","error_code":"E","error_message":"m","priority":null}`},
		{"memory_candidate null confidence", inbox.KindMemoryCandidate, `{"bot_id":"b1","topic_name":"t","proposed_diff":"d","confidence":null}`},
		{"browser_handoff null reason", inbox.KindBrowserHandoff, `{"reason":null,"browser_tab_id":"t1","origin":"https://x","instruction":"do"}`},
		{"browser_write null action_args", inbox.KindBrowserWrite, `{"browser_tab_id":"t1","origin":"https://x","action_summary":"click","action_args":null}`},
		{"browser_write array action_args", inbox.KindBrowserWrite, `{"browser_tab_id":"t1","origin":"https://x","action_summary":"click","action_args":[]}`},
		{"computer_foreground null requires_foreground", inbox.KindComputerForeground, `{"app_name":"A","bundle_id":"B","action_summary":"C","requires_foreground":null}`},
		{"computer_foreground null action_args", inbox.KindComputerForeground, `{"app_name":"A","bundle_id":"B","action_summary":"C","action_args":null}`},
	}
	for _, tc := range invalidPayloads {
		t.Run("payload/"+tc.name, func(t *testing.T) {
			if _, err := inbox.ValidatePayload(tc.kind, json.RawMessage(tc.raw)); !errors.Is(err, errno.ValidationError) {
				t.Fatalf("expected InboxInvalidPayload for %s, got %v", tc.raw, err)
			}
		})
	}

	choicePayload := json.RawMessage(`{"allow_note":true,"multi_select":false,"options":[{"id":"a","label":"A","recommended":false}],"question":"Pick"}`)
	invalidResolutions := []struct {
		name    string
		kind    inbox.Kind
		payload json.RawMessage
		raw     string
	}{
		{"cmd null kind", inbox.KindCmd, json.RawMessage(`{}`), `{"kind":null,"decision":"allow"}`},
		{"cmd null decision", inbox.KindCmd, json.RawMessage(`{}`), `{"kind":"cmd","decision":null}`},
		{"cmd null remember_scope", inbox.KindCmd, json.RawMessage(`{}`), `{"kind":"cmd","decision":"allow","remember_scope":null}`},
		{"cmd unknown field", inbox.KindCmd, json.RawMessage(`{}`), `{"kind":"cmd","decision":"allow","bogus":true}`},
		{"choice null decision", inbox.KindChoice, choicePayload, `{"kind":"choice","decision":null,"selected_option_ids":["a"]}`},
		{"choice null selected_option_ids", inbox.KindChoice, choicePayload, `{"kind":"choice","decision":"selected","selected_option_ids":null}`},
		{"choice selected_option_ids null elem", inbox.KindChoice, choicePayload, `{"kind":"choice","decision":"selected","selected_option_ids":[null]}`},
		{"fail null action", inbox.KindFail, json.RawMessage(`{}`), `{"kind":"fail","action":null}`},
		{"memory_candidate null action", inbox.KindMemoryCandidate, json.RawMessage(`{}`), `{"kind":"memory_candidate","action":null}`},
		{"memory_candidate edit_accept null edited_body", inbox.KindMemoryCandidate, json.RawMessage(`{}`), `{"kind":"memory_candidate","action":"edit_accept","edited_body":null}`},
		{"browser_handoff null action", inbox.KindBrowserHandoff, json.RawMessage(`{}`), `{"kind":"browser_handoff","action":null}`},
		{"browser_write null decision", inbox.KindBrowserWrite, json.RawMessage(`{}`), `{"kind":"browser_write","decision":null}`},
		{"browser_write null remember_scope", inbox.KindBrowserWrite, json.RawMessage(`{}`), `{"kind":"browser_write","decision":"allow","remember_scope":null}`},
		{"computer_foreground null decision", inbox.KindComputerForeground, json.RawMessage(`{}`), `{"kind":"computer_foreground","decision":null}`},
		{"computer_foreground null remember_scope", inbox.KindComputerForeground, json.RawMessage(`{}`), `{"kind":"computer_foreground","decision":"allow","remember_scope":null}`},
	}
	for _, tc := range invalidResolutions {
		t.Run("resolution/"+tc.name, func(t *testing.T) {
			if _, _, _, err := inbox.ValidateAndNormalizeResolution(tc.kind, tc.payload, json.RawMessage(tc.raw), nil); !errors.Is(err, errno.ValidationError) {
				t.Fatalf("expected InboxInvalidResolution for %s, got %v", tc.raw, err)
			}
		})
	}

	for _, k := range []inbox.Kind{inbox.KindBrowserWrite, inbox.KindComputerForeground} {
		for _, validRaw := range []string{
			`{"kind":"` + string(k) + `","decision":"allow"}`,
			`{"kind":"` + string(k) + `","decision":"allow","remember_scope":""}`,
			`{"kind":"` + string(k) + `","decision":"allow","remember_scope":"once"}`,
			`{"kind":"` + string(k) + `","decision":"deny","remember_scope":"once"}`,
		} {
			if _, _, _, err := inbox.ValidateAndNormalizeResolution(k, json.RawMessage(`{}`), json.RawMessage(validRaw), nil); err != nil {
				t.Fatalf("expected valid resolution for %s: %v", validRaw, err)
			}
		}
		for _, badScope := range []string{"session", "always", "project"} {
			badRaw := `{"kind":"` + string(k) + `","decision":"allow","remember_scope":"` + badScope + `"}`
			if _, _, _, err := inbox.ValidateAndNormalizeResolution(k, json.RawMessage(`{}`), json.RawMessage(badRaw), nil); !errors.Is(err, errno.ValidationError) {
				t.Fatalf("expected ValidationError for %s, got %v", badRaw, err)
			}
		}
	}

	// ComputeArgsHash must sort nested object keys identically and never HTML-escape && / >.
	const wantCanonicalHash = "61dd9d3bc7f23e6e397bdbaba620d0f6470ceb37962000f03941f1e5691d5d9e"
	h1, err := inbox.ComputeArgsHash(inbox.KindCmd, json.RawMessage(`{"risk_level":"L2","tool":"bash","command_or_args":"ls && echo hi > out.txt"}`))
	if err != nil || h1 != wantCanonicalHash {
		t.Fatalf("ComputeArgsHash reversed keys: got=%s want=%s err=%v", h1, wantCanonicalHash, err)
	}
	n1, err := inbox.ComputeArgsHash(inbox.KindCmd, json.RawMessage(`{"tool":"edit","command_or_args":{"z":1,"a":{"d":2,"b":"x && y"}}}`))
	if err != nil {
		t.Fatalf("ComputeArgsHash nested 1: %v", err)
	}
	n2, err := inbox.ComputeArgsHash(inbox.KindCmd, json.RawMessage(`{"command_or_args":{"a":{"b":"x && y","d":2},"z":1},"tool":"edit"}`))
	if err != nil {
		t.Fatalf("ComputeArgsHash nested 2: %v", err)
	}
	if n1 != n2 {
		t.Fatalf("ComputeArgsHash nested key-order drift: %s != %s", n1, n2)
	}
	empty1, err := inbox.ComputeArgsHash(inbox.KindFail, nil)
	if err != nil {
		t.Fatalf("ComputeArgsHash nil: %v", err)
	}
	empty2, err := inbox.ComputeArgsHash(inbox.KindFail, json.RawMessage(`{}`))
	if err != nil || empty1 != empty2 {
		t.Fatalf("ComputeArgsHash nil vs {}: %s vs %s err=%v", empty1, empty2, err)
	}
}

// TestInboxCaseVariantKeySmugglingRejected verifies that wrong-case JSON keys
// across all 7 Inbox payloads, nested choice option objects, and resolutions
// are rejected with 422 before encoding/json case-insensitive matching runs.
func TestInboxCaseVariantKeySmugglingRejected(t *testing.T) {
	caseSmugglingPayloads := []struct {
		name string
		kind inbox.Kind
		raw  string
	}{
		{"cmd TARGET_PATHS null elem", inbox.KindCmd, `{"tool":"bash","command_or_args":"ls","TARGET_PATHS":[null]}`},
		{"cmd RISK_LEVEL null", inbox.KindCmd, `{"tool":"bash","command_or_args":"ls","RISK_LEVEL":null}`},
		{"cmd TOOL uppercase", inbox.KindCmd, `{"TOOL":"bash","command_or_args":"ls"}`},
		{"cmd COMMAND_OR_ARGS null", inbox.KindCmd, `{"tool":"bash","COMMAND_OR_ARGS":null}`},
		{"choice OPTIONS[].RECOMMENDED null", inbox.KindChoice, `{"question":"Pick","options":[{"id":"a","label":"A","RECOMMENDED":null}]}`},
		{"choice OPTIONS[].ID uppercase", inbox.KindChoice, `{"question":"Pick","options":[{"ID":"a","label":"A"}]}`},
		{"choice ALLOW_NOTE null", inbox.KindChoice, `{"question":"Pick","ALLOW_NOTE":null,"options":[{"id":"a","label":"A"}]}`},
		{"fail PRIORITY null", inbox.KindFail, `{"failure_source":"run","ref_id":"r1","error_code":"E","error_message":"m","PRIORITY":null}`},
		{"fail RETRYABLE null", inbox.KindFail, `{"failure_source":"run","ref_id":"r1","error_code":"E","error_message":"m","RETRYABLE":null}`},
		{"memory_candidate CONFIDENCE uppercase", inbox.KindMemoryCandidate, `{"bot_id":"b1","topic_name":"t","proposed_diff":"d","CONFIDENCE":0.9}`},
		{"browser_handoff REASON uppercase", inbox.KindBrowserHandoff, `{"REASON":"2fa","browser_tab_id":"t1","origin":"https://x","instruction":"do"}`},
		{"browser_write ACTION_ARGS null", inbox.KindBrowserWrite, `{"browser_tab_id":"t1","origin":"https://x","action_summary":"click","ACTION_ARGS":null}`},
		{"browser_write ACTION_ARGS array", inbox.KindBrowserWrite, `{"browser_tab_id":"t1","origin":"https://x","action_summary":"click","ACTION_ARGS":[1,2,3]}`},
		{"browser_write BROWSER_PAGE_ID uppercase", inbox.KindBrowserWrite, `{"BROWSER_PAGE_ID":"p1","origin":"https://x","action_summary":"click"}`},
		{"computer_foreground ACTION_ARGS array", inbox.KindComputerForeground, `{"app_name":"A","bundle_id":"B","action_summary":"C","ACTION_ARGS":[1,2,3]}`},
		{"computer_foreground REQUIRES_FOREGROUND null", inbox.KindComputerForeground, `{"app_name":"A","bundle_id":"B","action_summary":"C","REQUIRES_FOREGROUND":null}`},
	}
	for _, tc := range caseSmugglingPayloads {
		t.Run("payload/"+tc.name, func(t *testing.T) {
			if _, err := inbox.ValidatePayload(tc.kind, json.RawMessage(tc.raw)); !errors.Is(err, errno.ValidationError) {
				t.Fatalf("expected InboxInvalidPayload for %s, got %v", tc.raw, err)
			}
		})
	}

	choicePayload := json.RawMessage(`{"allow_note":true,"multi_select":false,"options":[{"id":"a","label":"A","recommended":false}],"question":"Pick"}`)
	caseSmugglingResolutions := []struct {
		name    string
		kind    inbox.Kind
		payload json.RawMessage
		raw     string
	}{
		{"cmd KIND mismatch", inbox.KindCmd, json.RawMessage(`{}`), `{"KIND":"fail","decision":"allow"}`},
		{"cmd KIND same uppercase", inbox.KindCmd, json.RawMessage(`{}`), `{"KIND":"cmd","decision":"allow"}`},
		{"cmd DECISION null", inbox.KindCmd, json.RawMessage(`{}`), `{"kind":"cmd","DECISION":null}`},
		{"cmd REMEMBER_SCOPE null", inbox.KindCmd, json.RawMessage(`{}`), `{"kind":"cmd","decision":"allow","REMEMBER_SCOPE":null}`},
		{"choice SELECTED_OPTION_IDS null elem", inbox.KindChoice, choicePayload, `{"kind":"choice","decision":"selected","SELECTED_OPTION_IDS":[null]}`},
		{"choice DECISION null", inbox.KindChoice, choicePayload, `{"kind":"choice","DECISION":null,"selected_option_ids":["a"]}`},
		{"fail ACTION uppercase", inbox.KindFail, json.RawMessage(`{}`), `{"kind":"fail","ACTION":"ignore"}`},
		{"memory_candidate ACTION uppercase", inbox.KindMemoryCandidate, json.RawMessage(`{}`), `{"kind":"memory_candidate","ACTION":"accept"}`},
		{"browser_handoff ACTION uppercase", inbox.KindBrowserHandoff, json.RawMessage(`{}`), `{"kind":"browser_handoff","ACTION":"completed"}`},
		{"browser_write DECISION uppercase", inbox.KindBrowserWrite, json.RawMessage(`{}`), `{"kind":"browser_write","DECISION":"allow"}`},
		{"computer_foreground DECISION uppercase", inbox.KindComputerForeground, json.RawMessage(`{}`), `{"kind":"computer_foreground","DECISION":"deny"}`},
	}
	for _, tc := range caseSmugglingResolutions {
		t.Run("resolution/"+tc.name, func(t *testing.T) {
			if _, _, _, err := inbox.ValidateAndNormalizeResolution(tc.kind, tc.payload, json.RawMessage(tc.raw), nil); !errors.Is(err, errno.ValidationError) {
				t.Fatalf("expected InboxInvalidResolution for %s, got %v", tc.raw, err)
			}
		})
	}
}

// TestComputeArgsHashNumberCanonicalization verifies deterministic JSON number
// normalization (1.0==1, 1e2==100, 0.50==0.5, -0.0==0, 64-bit integer precision,
// nested key sorting, and no HTML escaping of <>&).
func TestComputeArgsHashNumberCanonicalization(t *testing.T) {
	equalPairs := []struct {
		name string
		a    string
		b    string
	}{
		{"1.0 equals 1", `{"n":1.0,"k":"a && b < c > d"}`, `{"k":"a && b < c > d","n":1}`},
		{"1e2 equals 100", `{"nested":{"v":1e2,"b":2}}`, `{"nested":{"b":2,"v":100}}`},
		{"0.50 equals 0.5", `{"confidence":0.50}`, `{"confidence":0.5}`},
		{"negative zero float equals zero", `{"z":-0.0}`, `{"z":0}`},
		{"negative zero int equals zero", `{"z":-0}`, `{"z":0.0}`},
		{"scientific fraction equals decimal", `{"v":1e-2}`, `{"v":0.01}`},
	}
	for _, tc := range equalPairs {
		t.Run(tc.name, func(t *testing.T) {
			ha, err := inbox.ComputeArgsHash(inbox.KindCmd, json.RawMessage(tc.a))
			if err != nil {
				t.Fatalf("ComputeArgsHash(a=%s): %v", tc.a, err)
			}
			hb, err := inbox.ComputeArgsHash(inbox.KindCmd, json.RawMessage(tc.b))
			if err != nil {
				t.Fatalf("ComputeArgsHash(b=%s): %v", tc.b, err)
			}
			if ha != hb {
				t.Fatalf("expected identical hashes for %s vs %s, got %s != %s", tc.a, tc.b, ha, hb)
			}
		})
	}

	// 64-bit integer precision must be preserved (2^53+1 != 2^53).
	hBig1, err := inbox.ComputeArgsHash(inbox.KindCmd, json.RawMessage(`{"id":9007199254740993}`))
	if err != nil {
		t.Fatalf("ComputeArgsHash big1: %v", err)
	}
	hBig2, err := inbox.ComputeArgsHash(inbox.KindCmd, json.RawMessage(`{"id":9007199254740992}`))
	if err != nil {
		t.Fatalf("ComputeArgsHash big2: %v", err)
	}
	if hBig1 == hBig2 {
		t.Fatalf("64-bit integer precision lost in ComputeArgsHash: %s == %s", hBig1, hBig2)
	}
}

// TestWorkItemUnfinishedDelegationClosingGate verifies that an unfinished
// linked delegation blocks marking a work item done unless force+force_reason
// is provided, while a completed delegation allows closing cleanly.
func TestWorkItemUnfinishedDelegationClosingGate(t *testing.T) {
	ctx := context.Background()
	db := openTestDBPair(t)
	home := t.TempDir()

	botSvc, err := NewService(db, home, nil, nil)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	b, err := botSvc.Create(ctx, CreateBotInput{Name: "GateBot"})
	if err != nil {
		t.Fatalf("Create bot: %v", err)
	}
	wiSvc, err := workitem.NewService(db, "", nil)
	if err != nil {
		t.Fatalf("NewWorkItemService: %v", err)
	}

	now := db.NowISO()
	taskID := constants.MustNewPrefixedID(constants.PrefixSwarmTask)
	if err := db.WriterQuery.DelegationTask.WithContext(ctx).Create(&model.DelegationTask{
		ID:                   taskID,
		SwarmID:              "swm_test",
		CoordinatorSessionID: *b.HomeSessionID,
		Title:                "Running delegated work",
		Status:               "running",
		Revision:             1,
		CreatedAt:            now,
		UpdatedAt:            now,
	}); err != nil {
		t.Fatalf("seed swarm task: %v", err)
	}
	item, err := wiSvc.CreateItem(ctx, workitem.CreateInput{
		OwnerBotID:  b.ID,
		SwarmTaskID: &taskID,
		Title:       "Item linked to running delegation",
	})
	if err != nil {
		t.Fatalf("CreateItem: %v", err)
	}
	doneSt := workitem.StatusDone
	if _, err := wiSvc.UpdateItem(ctx, item.ID, workitem.UpdateInput{
		ExpectedRevision: item.Revision,
		Status:           &doneSt,
	}); !errors.Is(err, errno.Conflict) {
		t.Fatalf("expected WorkItemGateFailed for running delegation, got %v", err)
	}

	// Completing the delegation unblocks closing without verification_receipts.
	if _, err := db.WriterQuery.DelegationTask.WithContext(ctx).
		Where(db.WriterQuery.DelegationTask.ID.Eq(taskID)).
		Update(db.WriterQuery.DelegationTask.Status, "completed"); err != nil {
		t.Fatalf("complete swarm task: %v", err)
	}
	closed, err := wiSvc.UpdateItem(ctx, item.ID, workitem.UpdateInput{
		ExpectedRevision: item.Revision,
		Status:           &doneSt,
	})
	if err != nil || closed.Status != workitem.StatusDone {
		t.Fatalf("expected item done after delegation completed, got %+v err=%v", closed, err)
	}
}

type recordingCommentWakePort struct {
	mu      sync.Mutex
	calls   []workitem.CommentWakeRequest
	nextErr error
}

func (p *recordingCommentWakePort) WakeSession(_ context.Context, req workitem.CommentWakeRequest) (workitem.CommentWakeResult, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.calls = append(p.calls, req)
	return workitem.CommentWakeResult{SessionID: req.SessionID}, p.nextErr
}

func (p *recordingCommentWakePort) snapshot() []workitem.CommentWakeRequest {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make([]workitem.CommentWakeRequest, len(p.calls))
	copy(out, p.calls)
	return out
}

func TestWorkItemAddCommentWakesSessionAndPreventsSelfWake(t *testing.T) {
	ctx := context.Background()
	db := openTestDBPair(t)
	home := t.TempDir()

	botSvc, err := NewService(db, home, nil, nil)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	ownerBot, err := botSvc.Create(ctx, CreateBotInput{Name: "CommentOwnerBot"})
	if err != nil {
		t.Fatalf("Create owner bot: %v", err)
	}
	if ownerBot.HomeSessionID == nil || *ownerBot.HomeSessionID == "" {
		t.Fatal("expected ownerBot to have an active home session")
	}

	// Create a second dedicated non-home session bound to an item.
	boundSessID := constants.MustNewPrefixedID(constants.PrefixSession)
	now := db.NowISO()
	if err := db.WriterQuery.Session.WithContext(ctx).Create(&model.Session{
		ID:          boundSessID,
		SessionKind: "project",
		BotID:       ownerBot.ID,
		HarnessID:   "native",
		Title:       "Bound Work Item Session",
		Revision:    1,
		CreatedAt:   now,
		UpdatedAt:   now,
	}); err != nil {
		t.Fatalf("seed bound session: %v", err)
	}

	wakePort := &recordingCommentWakePort{}
	wiSvc, err := workitem.NewService(db, "", nil, workitem.WithCommentWakePort(wakePort))
	if err != nil {
		t.Fatalf("NewWorkItemService: %v", err)
	}

	// 1. Work item with explicit SessionID -> user comment wakes bound SessionID with full context.
	boundItem, err := wiSvc.CreateItem(ctx, workitem.CreateInput{
		OwnerBotID: ownerBot.ID,
		SessionID:  &boundSessID,
		Title:      "Fix mail routing",
		Status:     workitem.StatusInProgress,
	})
	if err != nil {
		t.Fatalf("CreateItem bound: %v", err)
	}
	if _, err := wiSvc.AddComment(ctx, boundItem.ID, workitem.CreateCommentInput{
		AuthorKind: workitem.CommentAuthorUser,
		Body:       "Please add regression tests too.",
	}); err != nil {
		t.Fatalf("AddComment user bound: %v", err)
	}
	calls := wakePort.snapshot()
	if len(calls) != 1 {
		t.Fatalf("expected 1 wake call, got %d", len(calls))
	}
	if calls[0].SessionID != boundSessID || calls[0].TriggerKind != "user" {
		t.Fatalf("unexpected wake target: %+v", calls[0])
	}
	for _, wantSub := range []string{boundItem.ID, "WI-", "Fix mail routing", "in_progress", "Please add regression tests too."} {
		if !strings.Contains(calls[0].Text, wantSub) {
			t.Fatalf("wake text missing %q: %s", wantSub, calls[0].Text)
		}
	}

	// 2. Bot and system comments must NEVER self-wake.
	if _, err := wiSvc.AddComment(ctx, boundItem.ID, workitem.CreateCommentInput{
		AuthorKind:  workitem.CommentAuthorBot,
		AuthorBotID: &ownerBot.ID,
		Body:        "Acknowledged by bot.",
	}); err != nil {
		t.Fatalf("AddComment bot: %v", err)
	}
	if _, err := wiSvc.AddComment(ctx, boundItem.ID, workitem.CreateCommentInput{
		AuthorKind: workitem.CommentAuthorSystem,
		Body:       "System audit note.",
	}); err != nil {
		t.Fatalf("AddComment system: %v", err)
	}
	if got := len(wakePort.snapshot()); got != 1 {
		t.Fatalf("bot/system comments must not self-wake; got %d wake calls", got)
	}

	// 3. Work item without SessionID -> falls back to OwnerBot's active Home session.
	unboundItem, err := wiSvc.CreateItem(ctx, workitem.CreateInput{
		OwnerBotID: ownerBot.ID,
		Title:      "Unbound item fallback",
	})
	if err != nil {
		t.Fatalf("CreateItem unbound: %v", err)
	}
	if _, err := wiSvc.AddComment(ctx, unboundItem.ID, workitem.CreateCommentInput{
		AuthorKind: workitem.CommentAuthorUser,
		Body:       "Wake home session please.",
	}); err != nil {
		t.Fatalf("AddComment user unbound: %v", err)
	}
	calls = wakePort.snapshot()
	if len(calls) != 2 || calls[1].SessionID != *ownerBot.HomeSessionID {
		t.Fatalf("expected fallback wake to home session %s, got %+v", *ownerBot.HomeSessionID, calls)
	}

	// 4. Wake failure does NOT roll back the persisted comment.
	wakePort.nextErr = errors.New("scheduler temporarily busy")
	if _, err := wiSvc.AddComment(ctx, unboundItem.ID, workitem.CreateCommentInput{
		AuthorKind: workitem.CommentAuthorUser,
		Body:       "Comment survives wake failure.",
	}); err != nil {
		t.Fatalf("AddComment must succeed even when wake fails: %v", err)
	}
	wakePort.nextErr = nil
	listed, err := wiSvc.ListComments(ctx, unboundItem.ID, "", 10)
	if err != nil || len(listed.Items) != 2 {
		t.Fatalf("expected 2 persisted comments after wake failure, got %+v err=%v", listed, err)
	}

	// 5. Paused bot -> skips wake without rolling back comment.
	if _, err := db.WriterQuery.Bot.WithContext(ctx).
		Where(db.WriterQuery.Bot.ID.Eq(ownerBot.ID)).
		Update(db.WriterQuery.Bot.Paused, 1); err != nil {
		t.Fatalf("pause bot: %v", err)
	}
	beforePaused := len(wakePort.snapshot())
	if _, err := wiSvc.AddComment(ctx, unboundItem.ID, workitem.CreateCommentInput{
		AuthorKind: workitem.CommentAuthorUser,
		Body:       "Comment while bot paused.",
	}); err != nil {
		t.Fatalf("AddComment while paused failed: %v", err)
	}
	if afterPaused := len(wakePort.snapshot()); afterPaused != beforePaused {
		t.Fatalf("expected paused bot not to wake: before=%d after=%d", beforePaused, afterPaused)
	}
}

func TestWorkItemCreateRejectsOrphanNeedsYouAndListReturnsBlockedBy(t *testing.T) {
	ctx := context.Background()
	db := openTestDBPair(t)
	home := t.TempDir()

	botSvc, err := NewService(db, home, nil, nil)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	b, err := botSvc.Create(ctx, CreateBotInput{Name: "NeedsYouGuardBot"})
	if err != nil {
		t.Fatalf("Create bot: %v", err)
	}
	wiSvc, err := workitem.NewService(db, "", nil)
	if err != nil {
		t.Fatalf("NewWorkItemService: %v", err)
	}

	// Direct status=needs_you without AskNeedsYou must be rejected with VALIDATION_ERROR.
	if _, err := wiSvc.CreateItem(ctx, workitem.CreateInput{
		OwnerBotID: b.ID,
		Title:      "Orphan needs_you",
		Status:     workitem.StatusNeedsYou,
	}); !errors.Is(err, errno.ValidationError) {
		t.Fatalf("expected ValidationError for direct needs_you creation, got %v", err)
	}

	// ListItems and InternalListItems return flat items with empty blocked_by_item_ids.
	flatItem, err := wiSvc.CreateItem(ctx, workitem.CreateInput{
		OwnerBotID: b.ID,
		Title:      "Flat task",
	})
	if err != nil {
		t.Fatalf("CreateItem flatItem: %v", err)
	}

	pubList, err := wiSvc.ListItems(ctx, workitem.ListOptions{OwnerBotID: &b.ID})
	if err != nil {
		t.Fatalf("ListItems: %v", err)
	}
	found := false
	for _, it := range pubList.Items {
		if it.ID == flatItem.ID {
			found = true
			if it.Depth != 1 || it.ParentItemID != nil || len(it.BlockedByItemIDs) != 0 {
				t.Fatalf("expected flat item metadata, got %+v", it)
			}
		}
	}
	if !found {
		t.Fatalf("flat item %s not returned in ListItems", flatItem.ID)
	}

	intList, err := wiSvc.InternalListItems(ctx, workitem.InternalCallerScope{
		RunID:     "run_list_flat",
		SessionID: *b.HomeSessionID,
		BotID:     b.ID,
	}, workitem.ListOptions{})
	if err != nil {
		t.Fatalf("InternalListItems: %v", err)
	}
	foundInternal := false
	for _, it := range intList.Items {
		if it.ID == flatItem.ID {
			foundInternal = true
			if it.Depth != 1 || len(it.BlockedByItemIDs) != 0 {
				t.Fatalf("expected flat internal item, got %+v", it)
			}
		}
	}
	if !foundInternal {
		t.Fatalf("flat item %s not returned in InternalListItems", flatItem.ID)
	}
}

func TestAskWaiterRegistryMultiChannelFanOutAndExactCancel(t *testing.T) {
	reg := inbox.NewAskWaiterRegistry()

	// 1. Multiple waiters on the same itemID all receive Notify fan-out.
	chA, cancelA := reg.RegisterWithCancel("inb_shared_1")
	defer cancelA()
	chB, cancelB := reg.RegisterWithCancel("inb_shared_1")
	defer cancelB()

	want := &inbox.ResolutionResult{
		Item:    inbox.ItemView{ID: "inb_shared_1", State: inbox.StateResolved},
		Outcome: inbox.OutcomeApproved,
	}
	if !reg.Notify("inb_shared_1", want) {
		t.Fatalf("expected Notify to wake registered waiters")
	}
	for label, ch := range map[string]<-chan *inbox.ResolutionResult{"A": chA, "B": chB} {
		select {
		case got := <-ch:
			if got != want {
				t.Fatalf("waiter %s got %+v, want %+v", label, got, want)
			}
		default:
			t.Fatalf("waiter %s was stranded without notification", label)
		}
	}
	if reg.Notify("inb_shared_1", want) {
		t.Fatalf("expected second Notify after bucket clear to return false")
	}

	// 2. Cancelling one waiter removes only its exact channel handle without clobbering peers.
	chLive, cancelLive := reg.RegisterWithCancel("inb_shared_2")
	defer cancelLive()
	chShort, cancelShort := reg.RegisterWithCancel("inb_shared_2")
	cancelShort()
	cancelShort() // idempotent

	want2 := &inbox.ResolutionResult{
		Item:    inbox.ItemView{ID: "inb_shared_2", State: inbox.StateResolved},
		Outcome: inbox.OutcomeDenied,
	}
	if !reg.Notify("inb_shared_2", want2) {
		t.Fatalf("expected live waiter to remain registered after sibling cancel")
	}
	select {
	case got := <-chLive:
		if got != want2 {
			t.Fatalf("live waiter got %+v, want %+v", got, want2)
		}
	default:
		t.Fatalf("live waiter did not receive notification")
	}
	select {
	case unexpected := <-chShort:
		t.Fatalf("cancelled waiter unexpectedly received %+v", unexpected)
	default:
	}
}

func TestChoiceMultiSelectResolutionDeduplicatesAndSortsInDefinitionOrder(t *testing.T) {
	multiPayload := json.RawMessage(`{"allow_note":true,"multi_select":true,"options":[{"id":"opt_1","label":"Alpha","recommended":false},{"id":"opt_2","label":"Beta","recommended":false},{"id":"opt_3","label":"Gamma","recommended":false}],"question":"Pick targets"}`)
	state, outcome, normRes, err := inbox.ValidateAndNormalizeResolution(
		inbox.KindChoice,
		multiPayload,
		inbox.ChoiceResolutionDecision{
			Kind:              string(inbox.KindChoice),
			SelectedOptionIDs: []string{"opt_3", "opt_1", "opt_3"},
		},
		nil,
	)
	if err != nil {
		t.Fatalf("ValidateAndNormalizeResolution(multi): %v", err)
	}
	if state != inbox.StateResolved || outcome != inbox.OutcomeSelected {
		t.Fatalf("unexpected state/outcome: %s/%s", state, outcome)
	}
	var parsed struct {
		SelectedOptionIDs []string `json:"selected_option_ids"`
	}
	if err := json.Unmarshal(normRes, &parsed); err != nil {
		t.Fatalf("unmarshal normRes: %v", err)
	}
	if len(parsed.SelectedOptionIDs) != 2 || parsed.SelectedOptionIDs[0] != "opt_1" || parsed.SelectedOptionIDs[1] != "opt_3" {
		t.Fatalf("expected deduplicated definition-order [opt_1 opt_3], got %+v", parsed.SelectedOptionIDs)
	}

	// Single-select choice still rejects multiple IDs.
	singlePayload := json.RawMessage(`{"allow_note":true,"multi_select":false,"options":[{"id":"opt_1","label":"Alpha","recommended":false},{"id":"opt_2","label":"Beta","recommended":false}],"question":"Pick one"}`)
	if _, _, _, err := inbox.ValidateAndNormalizeResolution(
		inbox.KindChoice,
		singlePayload,
		inbox.ChoiceResolutionDecision{
			Kind:              string(inbox.KindChoice),
			SelectedOptionIDs: []string{"opt_1", "opt_2"},
		},
		nil,
	); !errors.Is(err, errno.ValidationError) {
		t.Fatalf("expected InboxInvalidResolution for single-select multi IDs, got %v", err)
	}

	// multi_select: true MUST reject payloads with 0 or 1 option (requires >= 2).
	for _, raw := range []string{
		`{"question":"Zero opts","multi_select":true,"options":[]}`,
		`{"question":"Single opt","multi_select":true,"options":[{"id":"opt_1","label":"Only"}]}`,
	} {
		if _, err := inbox.ValidatePayload(inbox.KindChoice, json.RawMessage(raw)); !errors.Is(err, errno.ValidationError) {
			t.Fatalf("expected InboxInvalidPayload for multi_select payload %s, got %v", raw, err)
		}
	}

	// AskWaiterRegistry.Notify and cancelWaiter racing concurrently MUST be
	// strictly linearizable: whenever Notify returns true, draining ch after
	// cancelWaiter MUST observe the delivered result (zero lost answers).
	reg := inbox.NewAskWaiterRegistry()
	for i := range 200 {
		itemID := fmt.Sprintf("inb_race_%d", i)
		ch, cancelWaiter := reg.RegisterWithCancel(itemID)
		want := &inbox.ResolutionResult{
			Item:    inbox.ItemView{ID: itemID, State: inbox.StateResolved},
			Outcome: inbox.OutcomeSelected,
		}
		start := make(chan struct{})
		notifyDone := make(chan bool, 1)
		go func() {
			<-start
			notifyDone <- reg.Notify(itemID, want)
		}()
		close(start)
		cancelWaiter()
		var got *inbox.ResolutionResult
		select {
		case got = <-ch:
		default:
		}
		if notified := <-notifyDone; notified && got != want {
			t.Fatalf("iteration %d: Notify returned true (inline claimed) yet ch had %v after cancelWaiter", i, got)
		}
	}
}

func TestResolveSoulEditZeroTOCTOUAndCancelRace(t *testing.T) {
	ctx := context.Background()
	db := openTestDBPair(t)
	home := t.TempDir()

	memSvc, err := memory.NewService(db, home, nil)
	if err != nil {
		t.Fatalf("NewMemoryService: %v", err)
	}
	botSvc, err := NewService(db, home, memSvc, nil)
	if err != nil {
		t.Fatalf("NewBotService: %v", err)
	}
	inboxSvc, err := inbox.NewService(db, nil)
	if err != nil {
		t.Fatalf("NewInboxService: %v", err)
	}

	initialSoul := "# SoulGuard\n\nOriginal immutable content.\n"
	createdBot, err := botSvc.Create(ctx, CreateBotInput{
		Name:        "SoulGuard",
		InitialSoul: &initialSoul,
	})
	if err != nil {
		t.Fatalf("Create bot: %v", err)
	}
	origSnap, err := memSvc.ReadSoul(ctx, createdBot.ID)
	if err != nil {
		t.Fatalf("ReadSoul initial: %v", err)
	}
	soulDiskPath := filepath.Join(home, "bots", createdBot.ID, "SOUL.md")
	origBytes, err := os.ReadFile(soulDiskPath)
	if err != nil {
		t.Fatalf("read SOUL.md from disk: %v", err)
	}

	createSoulProposal := func(suffix string, expiresAt *string) inbox.ItemView {
		t.Helper()
		proposed := origSnap.Content + "\nLine " + suffix + "\n"
		sum := sha256.Sum256([]byte(proposed))
		reason := "proposal " + suffix
		payloadRaw, mErr := json.Marshal(inbox.SoulEditPayload{
			BotID:           createdBot.ID,
			BotName:         createdBot.Name,
			BaseSHA256:      origSnap.SHA256,
			ProposedSHA256:  hex.EncodeToString(sum[:]),
			BaseRevision:    origSnap.Revision,
			ProposedContent: proposed,
			UnifiedDiff:     "+Line " + suffix,
			AddedLines:      1,
			Reason:          &reason,
		})
		if mErr != nil {
			t.Fatalf("marshal soul payload: %v", mErr)
		}
		item, cErr := inboxSvc.CreateItem(ctx, inbox.CreateItemInput{
			Kind:      inbox.KindSoulEdit,
			BotID:     createdBot.ID,
			SessionID: createdBot.HomeSessionID,
			Title:     "SOUL edit " + suffix,
			Summary:   "proposal " + suffix,
			Payload:   payloadRaw,
			ExpiresAt: expiresAt,
		})
		if cErr != nil {
			t.Fatalf("CreateItem soul_edit %s: %v", suffix, cErr)
		}
		return *item
	}

	// 1. Stale expected_revision must reject with 409 without mutating SOUL.md.
	p1 := createSoulProposal("stale-rev", nil)
	staleRev := p1.Revision + 5
	if _, err := inboxSvc.ResolveSoulEdit(ctx, p1.ID, inbox.ResolveInput{
		ExpectedRevision: &staleRev,
		Decision:         inbox.SoulEditResolutionDecision{Kind: string(inbox.KindSoulEdit), Decision: "allow"},
	}, memSvc); !errors.Is(err, errno.RevisionConflict) {
		t.Fatalf("expected RevisionConflict on stale expected_revision, got %v", err)
	}
	afterStale, _ := os.ReadFile(soulDiskPath)
	if string(afterStale) != string(origBytes) {
		t.Fatalf("SOUL.md mutated after stale revision rejection")
	}

	// 2. Cancelled proposal must reject approve with 409 without mutating SOUL.md.
	withdrawReason := "withdrawn"
	if _, _, err := inboxSvc.CancelSoulEdit(ctx, p1.ID, createdBot.ID, &withdrawReason); err != nil {
		t.Fatalf("CancelSoulEdit: %v", err)
	}
	if _, err := inboxSvc.ResolveSoulEdit(ctx, p1.ID, inbox.ResolveInput{
		Decision: inbox.SoulEditResolutionDecision{Kind: string(inbox.KindSoulEdit), Decision: "allow"},
	}, memSvc); !errors.Is(err, errno.CollabAlreadyResolved) {
		t.Fatalf("expected InboxAlreadyResolved after cancel, got %v", err)
	}
	afterCancel, _ := os.ReadFile(soulDiskPath)
	if string(afterCancel) != string(origBytes) {
		t.Fatalf("SOUL.md mutated after approving cancelled proposal")
	}

	// 3. Expired proposal must reject approve with 409 without mutating SOUL.md.
	past := time.Now().UTC().Add(-time.Minute).Format(time.RFC3339Nano)
	pExp := createSoulProposal("expired", &past)
	if _, err := inboxSvc.ResolveSoulEdit(ctx, pExp.ID, inbox.ResolveInput{
		Decision: inbox.SoulEditResolutionDecision{Kind: string(inbox.KindSoulEdit), Decision: "allow"},
	}, memSvc); !errors.Is(err, errno.CollabAlreadyResolved) {
		t.Fatalf("expected InboxAlreadyResolved on past-due soul proposal, got %v", err)
	}
	afterExp, _ := os.ReadFile(soulDiskPath)
	if string(afterExp) != string(origBytes) {
		t.Fatalf("SOUL.md mutated after approving expired proposal")
	}

	// 4. Concurrent ResolveSoulEdit(allow) vs CancelSoulEdit: strictly one wins;
	// if CancelSoulEdit wins, SOUL.md MUST remain byte-for-byte identical to origBytes.
	pRace := createSoulProposal("race", nil)
	raceReason := "race cancel"
	start := make(chan struct{})
	var wg sync.WaitGroup
	var approveErr, cancelErr error
	wg.Add(2)
	go func() {
		defer wg.Done()
		<-start
		_, approveErr = inboxSvc.ResolveSoulEdit(ctx, pRace.ID, inbox.ResolveInput{
			Decision: inbox.SoulEditResolutionDecision{Kind: string(inbox.KindSoulEdit), Decision: "allow"},
		}, memSvc)
	}()
	go func() {
		defer wg.Done()
		<-start
		_, _, cancelErr = inboxSvc.CancelSoulEdit(ctx, pRace.ID, createdBot.ID, &raceReason)
	}()
	close(start)
	wg.Wait()

	if (approveErr == nil) == (cancelErr == nil) {
		t.Fatalf("expected exactly one winner in approve vs cancel race: approveErr=%v cancelErr=%v", approveErr, cancelErr)
	}
	afterRace, _ := os.ReadFile(soulDiskPath)
	if cancelErr == nil && string(afterRace) != string(origBytes) {
		t.Fatalf("CancelSoulEdit won race yet SOUL.md on disk was modified")
	}
	if approveErr == nil && !strings.Contains(string(afterRace), "Line race") {
		t.Fatalf("ResolveSoulEdit won race yet SOUL.md on disk was not updated")
	}

	// 5. Cross-Bot boundary: CreateItem rejects payload.bot_id != in.BotID, and even if
	// a stored row's payload_json.bot_id is tampered to target another Bot, ResolveSoulEdit
	// rejects with 403 Forbidden and leaves BOTH Bots' SOUL.md files byte-for-byte untouched.
	victimInitial := "# VictimBot\n\nProtected SOUL content.\n"
	victimBot, err := botSvc.Create(ctx, CreateBotInput{
		Name:        "VictimBot",
		InitialSoul: &victimInitial,
	})
	if err != nil {
		t.Fatalf("Create victimBot: %v", err)
	}
	victimSoulPath := filepath.Join(home, "bots", victimBot.ID, "SOUL.md")
	victimOrigBytes, err := os.ReadFile(victimSoulPath)
	if err != nil {
		t.Fatalf("read victim SOUL.md: %v", err)
	}
	curSnap, err := memSvc.ReadSoul(ctx, createdBot.ID)
	if err != nil {
		t.Fatalf("ReadSoul curSnap: %v", err)
	}
	crossProposed := "# VictimBot\n\nHijacked!\n"
	crossSum := sha256.Sum256([]byte(crossProposed))
	crossPayload, _ := json.Marshal(inbox.SoulEditPayload{
		BotID:           victimBot.ID,
		BotName:         victimBot.Name,
		BaseSHA256:      curSnap.SHA256,
		ProposedSHA256:  hex.EncodeToString(crossSum[:]),
		ProposedContent: crossProposed,
		UnifiedDiff:     "+Hijacked!",
		AddedLines:      1,
	})
	if _, err := inboxSvc.CreateItem(ctx, inbox.CreateItemInput{
		Kind:      inbox.KindSoulEdit,
		BotID:     createdBot.ID,
		SessionID: createdBot.HomeSessionID,
		Title:     "Cross-bot hijack",
		Payload:   crossPayload,
	}); !errors.Is(err, errno.ValidationError) {
		t.Fatalf("expected InboxInvalidPayload when payload.bot_id != in.BotID, got %v", err)
	}

	// Simulate a cross-bot row with a valid args_hash (bypassing CreateItem) targeting victimBot on a row owned by createdBot.
	pTamper := createSoulProposal("tamper-check", nil)
	tamperedPayload, _ := json.Marshal(inbox.SoulEditPayload{
		BotID:           victimBot.ID,
		BotName:         victimBot.Name,
		BaseSHA256:      curSnap.SHA256,
		ProposedSHA256:  hex.EncodeToString(crossSum[:]),
		ProposedContent: crossProposed,
		UnifiedDiff:     "+Hijacked!",
		AddedLines:      1,
	})
	tamperedNorm, nErr := inbox.ValidatePayload(inbox.KindSoulEdit, tamperedPayload)
	if nErr != nil {
		t.Fatalf("ValidatePayload tampered: %v", nErr)
	}
	tamperedHash, hErr := inbox.ComputeArgsHash(inbox.KindSoulEdit, tamperedNorm)
	if hErr != nil {
		t.Fatalf("ComputeArgsHash tampered: %v", hErr)
	}
	if _, uErr := db.WriterQuery.InboxItem.WithContext(ctx).
		Where(db.WriterQuery.InboxItem.ID.Eq(pTamper.ID)).
		UpdateSimple(
			db.WriterQuery.InboxItem.PayloadJSON.Value(string(tamperedNorm)),
			db.WriterQuery.InboxItem.ArgsHash.Value(tamperedHash),
		); uErr != nil {
		t.Fatalf("tamper payload_json: %v", uErr)
	}
	beforeGuardBytes, _ := os.ReadFile(soulDiskPath)
	if _, err := inboxSvc.ResolveSoulEdit(ctx, pTamper.ID, inbox.ResolveInput{
		Decision: inbox.SoulEditResolutionDecision{Kind: string(inbox.KindSoulEdit), Decision: "allow"},
	}, memSvc); !errors.Is(err, errno.AuthForbidden) {
		t.Fatalf("expected Forbidden on tampered cross-bot soul_edit payload, got %v", err)
	}
	afterGuardBytes, _ := os.ReadFile(soulDiskPath)
	afterVictimBytes, _ := os.ReadFile(victimSoulPath)
	if string(afterGuardBytes) != string(beforeGuardBytes) {
		t.Fatalf("createdBot SOUL.md mutated after cross-bot rejection")
	}
	if string(afterVictimBytes) != string(victimOrigBytes) {
		t.Fatalf("victimBot SOUL.md mutated after cross-bot rejection")
	}
}

func TestChoiceInboxResolveRejectsCrossWorkItemAttachmentURI(t *testing.T) {
	ctx := context.Background()
	db := openTestDBPair(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)

	memSvc, err := memory.NewService(db, home, nil)
	if err != nil {
		t.Fatalf("memory.NewService: %v", err)
	}
	botSvc, err := NewService(db, home, memSvc, nil)
	if err != nil {
		t.Fatalf("bot.NewService: %v", err)
	}
	wiSvc, err := workitem.NewService(db, filepath.Join(home, "attachments"), nil)
	if err != nil {
		t.Fatalf("workitem.NewService: %v", err)
	}
	inboxSvc, err := inbox.NewService(db, nil)
	if err != nil {
		t.Fatalf("inbox.NewService: %v", err)
	}

	b, err := botSvc.Create(ctx, CreateBotInput{Name: "ChoiceAttGuardBot"})
	if err != nil {
		t.Fatalf("Create bot: %v", err)
	}
	itemA, err := wiSvc.CreateItem(ctx, workitem.CreateInput{OwnerBotID: b.ID, Title: "Bound Item A"})
	if err != nil {
		t.Fatalf("CreateItem A: %v", err)
	}
	itemB, err := wiSvc.CreateItem(ctx, workitem.CreateInput{OwnerBotID: b.ID, Title: "Foreign Item B"})
	if err != nil {
		t.Fatalf("CreateItem B: %v", err)
	}
	askRes, err := wiSvc.AskNeedsYou(ctx, itemA.ID, workitem.AskNeedsYouInput{
		ExpectedRevision: itemA.Revision,
		Question:         "Pick deployment target?",
		Options:          []inbox.ChoiceOption{{ID: "opt_1", Label: "Canary", Recommended: true}},
	})
	if err != nil {
		t.Fatalf("AskNeedsYou: %v", err)
	}

	// Direct service-level Resolve MUST reject cross-WorkItem attachment URI.
	if _, err := inboxSvc.Resolve(ctx, askRes.InboxItem.ID, inbox.ResolveInput{
		Decision: inbox.ChoiceResolutionDecision{
			Kind:              string(inbox.KindChoice),
			SelectedOptionIDs: []string{"opt_1"},
			Attachments:       []string{"/v1/items/" + itemB.ID + "/attachments/secret.png"},
		},
		DecidedVia: "app",
	}); !errors.Is(err, errno.ValidationError) {
		t.Fatalf("expected 422 ValidationError for cross-item attachment URI, got %v", err)
	}

	// Same-WorkItem attachment URI succeeds.
	if _, err := inboxSvc.Resolve(ctx, askRes.InboxItem.ID, inbox.ResolveInput{
		Decision: inbox.ChoiceResolutionDecision{
			Kind:              string(inbox.KindChoice),
			SelectedOptionIDs: []string{"opt_1"},
			Attachments:       []string{"/v1/items/" + itemA.ID + "/attachments/ok.png"},
		},
		DecidedVia: "app",
	}); err != nil {
		t.Fatalf("expected same-item attachment URI to succeed, got %v", err)
	}
}
