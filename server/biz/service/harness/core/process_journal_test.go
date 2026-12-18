package core_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/LunaY77/ello/server/biz/dal"
	daljournal "github.com/LunaY77/ello/server/biz/dal/journal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/biz/service/harness/core"
	sessjournal "github.com/LunaY77/ello/server/biz/service/session/journal"
	"github.com/LunaY77/ello/server/biz/service/session/scheduler"
	"github.com/LunaY77/ello/server/biz/service/session/sse"
	"github.com/LunaY77/ello/server/pkg/eventbus"
)

type journalTestFixture struct {
	pair      *dal.DBPair
	store     *daljournal.Store
	coord     *sessjournal.Coordinator
	sessionID string
}

func newJournalTestFixture(t *testing.T, sessionID string) *journalTestFixture {
	t.Helper()
	ctx := context.Background()
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)

	pair, err := dal.Open(ctx, dal.Options{Path: filepath.Join(tmp, "test.db")})
	if err != nil {
		t.Fatalf("dal.Open: %v", err)
	}
	t.Cleanup(func() { _ = pair.Close() })

	store, err := daljournal.NewStore(daljournal.Options{BaseDir: filepath.Join(tmp, "sessions")})
	if err != nil {
		t.Fatalf("journal.NewStore: %v", err)
	}
	coord := sessjournal.NewCoordinator(pair, store)

	now := pair.NowISO()
	if err := pair.WriterDB.Create(&model.Bot{
		ID:               "bot_pj_1",
		Name:             "pj-bot",
		NameKey:          "pj-bot",
		DefaultHarnessID: "claude",
		Enabled:          1,
		Revision:         1,
		CreatedAt:        now,
		UpdatedAt:        now,
	}).Error; err != nil {
		t.Fatalf("seed bot: %v", err)
	}
	if err := pair.WriterDB.Create(&model.Session{
		ID:          sessionID,
		SessionKind: "home",
		BotID:       "bot_pj_1",
		HarnessID:   "claude",
		Title:       "Process Journal Test",
		Revision:    1,
		CreatedAt:   now,
		UpdatedAt:   now,
	}).Error; err != nil {
		t.Fatalf("seed session: %v", err)
	}
	if _, err := coord.InitSession(ctx, sessionID, tmp, "claude", "claude-sonnet-4-6", nil, nil); err != nil {
		t.Fatalf("InitSession: %v", err)
	}

	return &journalTestFixture{
		pair:      pair,
		store:     store,
		coord:     coord,
		sessionID: sessionID,
	}
}

type decodedJournalRecord struct {
	Seq            int64
	Role           string
	HasFileChanges bool
	ItemType       string
	Text           string
	CallID         string
	Name           string
	Arguments      string
	OutputRaw      json.RawMessage
	Outcome        string
	Usage          *sessjournal.ItemUsage
}

func readActiveDecodedItems(t *testing.T, coord *sessjournal.Coordinator, sessionID string) []decodedJournalRecord {
	t.Helper()
	nodes, recs, err := coord.ReadActiveRecords(context.Background(), sessionID)
	if err != nil {
		t.Fatalf("ReadActiveRecords: %v", err)
	}
	out := make([]decodedJournalRecord, 0, len(nodes))
	for i, n := range nodes {
		if n.Kind != daljournal.KindItem {
			continue
		}
		var env struct {
			Item struct {
				Type      string          `json:"type"`
				Role      string          `json:"role"`
				CallID    string          `json:"call_id"`
				Name      string          `json:"name"`
				Arguments string          `json:"arguments"`
				Output    json.RawMessage `json:"output"`
				Content   []struct {
					Type string `json:"type"`
					Text string `json:"text"`
				} `json:"content"`
				Summary []struct {
					Type string `json:"type"`
					Text string `json:"text"`
				} `json:"summary"`
			} `json:"item"`
			Meta struct {
				Outcome string                 `json:"outcome"`
				Usage   *sessjournal.ItemUsage `json:"usage"`
			} `json:"meta"`
		}
		if err := json.Unmarshal(recs[i].Data, &env); err != nil {
			t.Fatalf("unmarshal record seq=%d: %v", n.Seq, err)
		}
		rec := decodedJournalRecord{
			Seq:            n.Seq,
			HasFileChanges: n.HasFileChanges != 0,
			ItemType:       env.Item.Type,
			CallID:         env.Item.CallID,
			Name:           env.Item.Name,
			Arguments:      env.Item.Arguments,
			OutputRaw:      env.Item.Output,
			Outcome:        env.Meta.Outcome,
			Usage:          env.Meta.Usage,
		}
		if n.Role != nil {
			rec.Role = *n.Role
		}
		switch env.Item.Type {
		case "reasoning":
			if len(env.Item.Summary) > 0 {
				rec.Text = env.Item.Summary[0].Text
			}
		case "message":
			if len(env.Item.Content) > 0 {
				rec.Text = env.Item.Content[0].Text
			}
		}
		out = append(out, rec)
	}
	return out
}

func TestProcessJournalRecorderChronologicalTimelineAndRedaction(t *testing.T) {
	fx := newJournalTestFixture(t, "sess_pj_chrono")
	secretVal := "sk-proj-secret1234567890abcdef"
	redactor := eventbus.NewSecretRedactor(eventbus.WithRegistry(eventbus.NewInMemorySecretRegistry(8, 4, secretVal)))

	rec := core.NewProcessJournalRecorder(context.Background(), core.ProcessJournalConfig{
		Coordinator: fx.coord,
		SessionID:   fx.sessionID,
		RunID:       "run_chrono_1",
		Model:       "claude-sonnet-4-6",
		Redactor:    redactor,
		HarnessID:   sse.HarnessClaude,
	})

	// Phase 0: thinking + commentary -> Write tool (succeeds, mutates files)
	rec.RecordThinking("Step 0 thinking with " + secretVal)
	rec.RecordText("I will update main.go using ")
	rec.RecordText(secretVal)
	rec.RecordToolStarted("tc_1", "Write", json.RawMessage(`{"path":"main.go","token":"`+secretVal+`"}`))
	rec.RecordToolFinished("tc_1", "tool", "ok", json.RawMessage(`"wrote file with `+secretVal+`"`))

	// Phase 1: thinking -> bash tool (fails)
	rec.RecordThinking("Step 1 checking tests")
	rec.RecordToolStarted("tc_2", "bash", json.RawMessage(`{"command":"go test ./..."}`))
	rec.RecordToolFinished("tc_2", "bash", "failed", json.RawMessage(`{"stderr":"exit 1 token=`+secretVal+`"}`))

	// Phase 2: thinking + final answer
	rec.RecordThinking("Step 2 summarizing")
	rec.RecordText("Final summary without leaks: " + secretVal)

	usage := &scheduler.RunUsage{
		InputTokens:     320,
		OutputTokens:    95,
		CacheReadTokens: 40,
		ReasoningTokens: 12,
	}
	res, err := rec.FlushTerminal(context.Background(), usage, "fallback should be ignored")
	if err != nil {
		t.Fatalf("FlushTerminal: %v", err)
	}
	if !res.AssistantPersisted {
		t.Fatal("expected AssistantPersisted=true")
	}
	if !res.HasFileChanges {
		t.Fatal("expected HasFileChanges=true after successful Write tool")
	}

	// Idempotent second FlushTerminal must not duplicate records.
	res2, err2 := rec.FlushTerminal(context.Background(), usage, "ignored")
	if err2 != nil || res2 != res {
		t.Fatalf("second FlushTerminal = (%+v, %v), want (%+v, nil)", res2, err2, res)
	}

	items := readActiveDecodedItems(t, fx.coord, fx.sessionID)
	wantTypes := []string{
		"reasoning",            // phase 0 thinking
		"message",              // phase 0 commentary
		"function_call",        // tc_1 Write
		"function_call_output", // tc_1 ok (HasFileChanges=true)
		"reasoning",            // phase 1 thinking
		"function_call",        // tc_2 bash
		"function_call_output", // tc_2 failed (HasFileChanges=false)
		"reasoning",            // phase 2 thinking
		"message",              // phase 2 final answer (Usage + HasFileChanges=true)
	}
	if len(items) != len(wantTypes) {
		t.Fatalf("persisted item count = %d, want %d; items=%+v", len(items), len(wantTypes), items)
	}
	var prevSeq int64
	for i, wantType := range wantTypes {
		if items[i].Seq <= prevSeq {
			t.Fatalf("item[%d] seq=%d is not strictly > %d", i, items[i].Seq, prevSeq)
		}
		prevSeq = items[i].Seq
		if items[i].ItemType != wantType {
			t.Fatalf("item[%d].ItemType = %q, want %q", i, items[i].ItemType, wantType)
		}
	}

	if items[1].HasFileChanges {
		t.Fatal("commentary message before tool call must not set HasFileChanges")
	}
	if items[2].CallID != "tc_1" || items[2].Name != "Write" {
		t.Fatalf("unexpected function_call[2]: %+v", items[2])
	}
	if !items[3].HasFileChanges || items[3].Outcome != "success" {
		t.Fatalf("expected tc_1 output to have HasFileChanges=true and outcome=success, got %+v", items[3])
	}
	if items[6].HasFileChanges || items[6].Outcome != "failed" {
		t.Fatalf("expected tc_2 output to have HasFileChanges=false and outcome=failed, got %+v", items[6])
	}
	finalItem := items[8]
	if !finalItem.HasFileChanges {
		t.Fatal("expected final assistant message to carry HasFileChanges=true")
	}
	if finalItem.Usage == nil || finalItem.Usage.InputTokens != 320 || finalItem.Usage.OutputTokens != 95 || finalItem.Usage.CachedTokens != 40 || finalItem.Usage.ReasoningTokens != 12 {
		t.Fatalf("unexpected final item usage: %+v", finalItem.Usage)
	}

	// Verify zero raw secret persisted anywhere in the .v4.jsonl file.
	jPath, err := fx.store.SessionPath(fx.sessionID)
	if err != nil {
		t.Fatalf("SessionPath: %v", err)
	}
	rawJournal, err := os.ReadFile(jPath)
	if err != nil {
		t.Fatalf("ReadFile(.v4.jsonl): %v", err)
	}
	if strings.Contains(string(rawJournal), secretVal) {
		t.Fatalf("raw secret leaked into .v4.jsonl:\n%s", string(rawJournal))
	}
}

func TestProcessJournalRecorderCancelFlushesWithCancelledContext(t *testing.T) {
	fx := newJournalTestFixture(t, "sess_pj_cancel")
	rec := core.NewProcessJournalRecorder(context.Background(), core.ProcessJournalConfig{
		Coordinator: fx.coord,
		SessionID:   fx.sessionID,
		RunID:       "run_cancel_1",
		HarnessID:   sse.HarnessAgy,
	})

	rec.RecordThinking("partial thinking before cancel")
	rec.RecordText("partial answer before cancel")

	cancelledCtx, cancel := context.WithCancel(context.Background())
	cancel()

	res, err := rec.FlushTerminal(cancelledCtx, nil, "")
	if err != nil {
		t.Fatalf("FlushTerminal on cancelled ctx failed: %v", err)
	}
	if !res.AssistantPersisted {
		t.Fatal("expected partial assistant output to persist despite cancelled ctx")
	}

	items := readActiveDecodedItems(t, fx.coord, fx.sessionID)
	if len(items) != 2 || items[0].ItemType != "reasoning" || items[1].ItemType != "message" {
		t.Fatalf("expected [reasoning, message] on cancelled flush, got %+v", items)
	}
	if items[0].Text != "partial thinking before cancel" || items[1].Text != "partial answer before cancel" {
		t.Fatalf("unexpected cancelled items: %+v", items)
	}
}

func TestProcessJournalRecorderCommentaryOnlyNoDuplicateAndFallbackText(t *testing.T) {
	t.Run("commentary_only_marks_persisted_without_duplicate", func(t *testing.T) {
		fx := newJournalTestFixture(t, "sess_pj_comm_only")
		rec := core.NewProcessJournalRecorder(context.Background(), core.ProcessJournalConfig{
			Coordinator: fx.coord,
			SessionID:   fx.sessionID,
			RunID:       "run_comm_only",
			HarnessID:   sse.HarnessCodex,
		})
		rec.RecordText("Checking repository status...")
		rec.RecordToolStarted("cmd_1", "commandExecution", json.RawMessage(`{"cmd":"git status"}`))
		rec.RecordToolFinished("cmd_1", "commandExecution", "ok", json.RawMessage(`"clean"`))

		// Pass full joined AssistantText as fallbackText (as adapters do).
		res, err := rec.FlushTerminal(context.Background(), nil, "Checking repository status...")
		if err != nil {
			t.Fatalf("FlushTerminal: %v", err)
		}
		if !res.AssistantPersisted {
			t.Fatal("expected AssistantPersisted=true when commentary was already persisted and no post-tool text exists")
		}
		items := readActiveDecodedItems(t, fx.coord, fx.sessionID)
		if len(items) != 3 || items[0].ItemType != "message" || items[1].ItemType != "function_call" || items[2].ItemType != "function_call_output" {
			t.Fatalf("expected exactly 3 items without duplicate assistant message, got %+v", items)
		}
	})

	t.Run("fallback_text_used_when_no_streamed_text", func(t *testing.T) {
		fx := newJournalTestFixture(t, "sess_pj_fallback")
		rec := core.NewProcessJournalRecorder(context.Background(), core.ProcessJournalConfig{
			Coordinator: fx.coord,
			SessionID:   fx.sessionID,
			RunID:       "run_fallback",
			HarnessID:   sse.HarnessAgy,
		})
		res, err := rec.FlushTerminal(context.Background(), nil, "direct prompt result")
		if err != nil {
			t.Fatalf("FlushTerminal: %v", err)
		}
		if !res.AssistantPersisted {
			t.Fatal("expected fallbackText to be persisted")
		}
		items := readActiveDecodedItems(t, fx.coord, fx.sessionID)
		if len(items) != 1 || items[0].ItemType != "message" || items[0].Text != "direct prompt result" {
			t.Fatalf("unexpected fallback items: %+v", items)
		}
	})
}

func TestProcessJournalRecorderNilCoordinatorDegradesGracefully(t *testing.T) {
	rec := core.NewProcessJournalRecorder(context.Background(), core.ProcessJournalConfig{
		Coordinator: nil,
		SessionID:   "sess_nil",
		RunID:       "run_nil",
		HarnessID:   sse.HarnessClaude,
	})
	rec.RecordThinking("t")
	rec.RecordText("hello")
	rec.RecordToolStarted("c1", "apply_patch", json.RawMessage(`{"patch":"..."}`))
	rec.RecordToolFinished("c1", "apply_patch", "ok", json.RawMessage(`"applied"`))

	res, err := rec.FlushTerminal(context.Background(), nil, "hello")
	if err != nil {
		t.Fatalf("expected nil error for nil coordinator, got %v", err)
	}
	if res.AssistantPersisted {
		t.Fatal("expected AssistantPersisted=false when Coordinator is nil")
	}
	if !res.HasFileChanges {
		t.Fatal("expected HasFileChanges=true to still be tracked when Coordinator is nil")
	}
}

type faultJournalWriter struct {
	mu               sync.Mutex
	gate             <-chan struct{}
	ops              []string
	failOnItem       error
	failOnFuncCall   error
	appendCallsCount int
}

func (w *faultJournalWriter) waitGate() {
	if w.gate != nil {
		<-w.gate
	}
}

func (w *faultJournalWriter) AppendReasoning(_ context.Context, p sessjournal.AppendReasoningParams) (*model.SessionNode, error) {
	w.waitGate()
	w.mu.Lock()
	defer w.mu.Unlock()
	w.ops = append(w.ops, "reasoning:"+p.SummaryText)
	return &model.SessionNode{NodeID: "n_r"}, nil
}

func (w *faultJournalWriter) AppendItem(_ context.Context, p sessjournal.AppendItemParams) (*model.SessionNode, error) {
	w.waitGate()
	w.mu.Lock()
	defer w.mu.Unlock()
	w.appendCallsCount++
	if w.failOnItem != nil {
		return nil, w.failOnItem
	}
	w.ops = append(w.ops, "item:"+p.Role)
	return &model.SessionNode{NodeID: "n_i"}, nil
}

func (w *faultJournalWriter) AppendFunctionCall(_ context.Context, p sessjournal.AppendFunctionCallParams) (*model.SessionNode, error) {
	w.waitGate()
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.failOnFuncCall != nil {
		return nil, w.failOnFuncCall
	}
	w.ops = append(w.ops, "call:"+p.CallID)
	return &model.SessionNode{NodeID: "n_c"}, nil
}

func (w *faultJournalWriter) AppendFunctionCallOutput(_ context.Context, p sessjournal.AppendFunctionCallOutputParams) (*model.SessionNode, error) {
	w.waitGate()
	w.mu.Lock()
	defer w.mu.Unlock()
	w.ops = append(w.ops, "out:"+p.CallID)
	return &model.SessionNode{NodeID: "n_o"}, nil
}

type captureEventSink struct {
	mu     sync.Mutex
	events []sse.EventType
	codes  []string
}

func (s *captureEventSink) Emit(_ string, eventType sse.EventType, _ sse.HarnessID, _ *string, payload any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.events = append(s.events, eventType)
	if ep, ok := payload.(core.ErrorEventPayload); ok {
		s.codes = append(s.codes, ep.Code)
	}
}

func TestProcessJournalRecorderErrorVisibilityAndNonBlockingQueue(t *testing.T) {
	t.Run("final_write_error_sets_assistant_persisted_false_and_emits_error", func(t *testing.T) {
		sink := &captureEventSink{}
		writer := &faultJournalWriter{failOnItem: errors.New("sqlite disk full")}
		rec := core.NewProcessJournalRecorder(context.Background(), core.ProcessJournalConfig{
			Writer:    writer,
			SessionID: "sess_err",
			RunID:     "run_err",
			EventSink: sink,
			HarnessID: sse.HarnessCodex,
		})
		rec.RecordText("final text that fails")
		res, err := rec.FlushTerminal(context.Background(), nil, "")
		if err == nil {
			t.Fatal("expected non-nil error when AppendItem fails")
		}
		if res.AssistantPersisted {
			t.Fatal("expected AssistantPersisted=false when final AppendItem fails")
		}
		if len(sink.codes) != 1 || sink.codes[0] != "JOURNAL_PERSISTENCE_FAILED" {
			t.Fatalf("expected JOURNAL_PERSISTENCE_FAILED SSE event, got %v", sink.codes)
		}
	})

	t.Run("non_blocking_enqueue_and_strict_fifo_order_under_slow_io", func(t *testing.T) {
		gate := make(chan struct{})
		writer := &faultJournalWriter{gate: gate}
		rec := core.NewProcessJournalRecorder(context.Background(), core.ProcessJournalConfig{
			Writer:       writer,
			SessionID:    "sess_slow",
			RunID:        "run_slow",
			HarnessID:    sse.HarnessAgy,
			FlushTimeout: 5 * time.Second,
		})

		// Enqueue while writer I/O is blocked behind gate; must return immediately.
		enqueueDone := make(chan struct{})
		go func() {
			rec.RecordThinking("t0")
			rec.RecordText("c0")
			rec.RecordToolStarted("tc1", "read_file", json.RawMessage(`{"path":"a.go"}`))
			rec.RecordToolFinished("tc1", "read_file", "ok", json.RawMessage(`"ok"`))
			rec.RecordThinking("t1")
			rec.RecordText("final")
			close(enqueueDone)
		}()
		select {
		case <-enqueueDone:
		case <-time.After(500 * time.Millisecond):
			t.Fatal("RecordToolStarted/RecordToolFinished blocked on slow journal I/O")
		}

		// Launch two concurrent FlushTerminal calls and then release gate.
		var wg sync.WaitGroup
		results := make([]core.ProcessJournalResult, 2)
		errs := make([]error, 2)
		for i := range 2 {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				results[idx], errs[idx] = rec.FlushTerminal(context.Background(), nil, "")
			}(i)
		}
		close(gate)
		wg.Wait()

		for i := range 2 {
			if errs[i] != nil || !results[i].AssistantPersisted {
				t.Fatalf("FlushTerminal[%d] = (%+v, %v), want AssistantPersisted=true nil", i, results[i], errs[i])
			}
		}

		wantOps := []string{"reasoning:t0", "item:assistant", "call:tc1", "out:tc1", "reasoning:t1", "item:assistant"}
		writer.mu.Lock()
		gotOps := append([]string(nil), writer.ops...)
		writer.mu.Unlock()
		if len(gotOps) != len(wantOps) {
			t.Fatalf("FIFO ops = %v, want %v", gotOps, wantOps)
		}
		for i := range wantOps {
			if gotOps[i] != wantOps[i] {
				t.Fatalf("op[%d] = %q, want %q (all=%v)", i, gotOps[i], wantOps[i], gotOps)
			}
		}
	})
}
