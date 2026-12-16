package journal_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"

	"github.com/LunaY77/ello/server/biz/dal/journal"
	"github.com/LunaY77/ello/server/biz/dal/model"
	"github.com/LunaY77/ello/server/pkg/constants"
)

func TestAppendAndReadBatchOutOfOrderAndNormalizeLine(t *testing.T) {
	ctx := context.Background()
	store, err := journal.NewStore(journal.Options{BaseDir: t.TempDir()})
	if err != nil {
		t.Fatalf("NewStore failed: %v", err)
	}

	sessionID := constants.MustNewPrefixedID(constants.PrefixSession)
	inputRecords := []journal.Record{
		{
			V:         journal.FormatVersionV4,
			NodeID:    constants.MustNewPrefixedID(constants.PrefixSessionNode),
			Seq:       0,
			Kind:      journal.KindSessionCreated,
			CreatedAt: "2026-12-15T08:00:00.000Z",
			Data:      json.RawMessage("{\n  \"id\": \"" + sessionID + "\",\n  \"model\": \"k3.1-pro\"\n}"),
		},
		{
			NodeID:    constants.MustNewPrefixedID(constants.PrefixSessionNode),
			Seq:       1,
			Kind:      journal.KindItem,
			CreatedAt: "2026-12-15T08:00:01.000Z",
			Data:      json.RawMessage(`{"role":"user","text":"你好，验证中文与 Emoji 🚀 偏移"}`),
		},
		{
			NodeID:    constants.MustNewPrefixedID(constants.PrefixSessionNode),
			Seq:       2,
			Kind:      journal.KindItem,
			CreatedAt: "2026-12-15T08:00:02.000Z",
			Data:      json.RawMessage(`{"role":"assistant","text":"line1\nline2"}`),
		},
		{
			NodeID:    constants.MustNewPrefixedID(constants.PrefixSessionNode),
			Seq:       3,
			Kind:      journal.KindSystemNotice,
			CreatedAt: "2026-12-15T08:00:03.000Z",
			Data:      json.RawMessage(`{"code":"handover","text":"completed"}`),
		},
	}

	locs, err := store.AppendBatch(ctx, sessionID, inputRecords)
	if err != nil {
		t.Fatalf("AppendBatch failed: %v", err)
	}
	if len(locs) != len(inputRecords) {
		t.Fatalf("expected %d locations, got %d", len(inputRecords), len(locs))
	}
	for i := 1; i < len(locs); i++ {
		wantOffset := locs[i-1].ByteOffset + locs[i-1].ByteLength
		if locs[i].ByteOffset != wantOffset {
			t.Fatalf("loc[%d].ByteOffset=%d, want %d", i, locs[i].ByteOffset, wantOffset)
		}
	}

	// Read out-of-order and with duplicate location to prove ReadAt independence.
	order := []int{3, 0, 2, 1, 0}
	reqLocs := make([]journal.Location, 0, len(order))
	nodes := make([]*model.SessionNode, 0, len(order))
	for _, idx := range order {
		reqLocs = append(reqLocs, locs[idx])
		nodes = append(nodes, &model.SessionNode{
			NodeID:     locs[idx].NodeID,
			ByteOffset: locs[idx].ByteOffset,
			ByteLength: locs[idx].ByteLength,
		})
	}

	gotBatch, err := store.ReadBatch(ctx, sessionID, reqLocs)
	if err != nil {
		t.Fatalf("ReadBatch failed: %v", err)
	}
	gotNodes, err := store.ReadNodes(ctx, sessionID, nodes)
	if err != nil {
		t.Fatalf("ReadNodes failed: %v", err)
	}
	for i, idx := range order {
		if gotBatch[i].NodeID != inputRecords[idx].NodeID || gotBatch[i].Seq != inputRecords[idx].Seq {
			t.Fatalf("batch[%d] mismatch: got (%q, %d), want (%q, %d)",
				i, gotBatch[i].NodeID, gotBatch[i].Seq, inputRecords[idx].NodeID, inputRecords[idx].Seq)
		}
		if gotNodes[i].NodeID != inputRecords[idx].NodeID {
			t.Fatalf("nodes[%d] mismatch: got %q, want %q", i, gotNodes[i].NodeID, inputRecords[idx].NodeID)
		}
	}

	// Verify NormalizeLine canonicalizes CRLF to single LF and rejects embedded newlines.
	norm, err := journal.NormalizeLine([]byte("{\"ok\":true}\r\n\r\n"))
	if err != nil || string(norm) != "{\"ok\":true}\n" {
		t.Fatalf("NormalizeLine CRLF failed: got %q err=%v", string(norm), err)
	}
	if _, err := journal.NormalizeLine([]byte("{\"a\":1}\n{\"b\":2}\n")); !errors.Is(err, journal.ErrCorruptRecord) {
		t.Fatalf("expected ErrCorruptRecord for embedded newline, got: %v", err)
	}
}

func TestReadAtBoundsCorruptionAndSessionIDGuards(t *testing.T) {
	ctx := context.Background()
	store, err := journal.NewStore(journal.Options{
		BaseDir:        t.TempDir(),
		MaxRecordBytes: 4096,
	})
	if err != nil {
		t.Fatalf("NewStore failed: %v", err)
	}

	sessionID := constants.MustNewPrefixedID(constants.PrefixSession)
	loc1, err := store.Append(ctx, sessionID, journal.Record{
		V:         journal.FormatVersionV4,
		NodeID:    constants.MustNewPrefixedID(constants.PrefixSessionNode),
		Seq:       0,
		Kind:      journal.KindSessionCreated,
		CreatedAt: "2026-12-15T08:00:00.000Z",
		Data:      json.RawMessage(`{"ok":true}`),
	})
	if err != nil {
		t.Fatalf("Append loc1 failed: %v", err)
	}
	loc2, err := store.Append(ctx, sessionID, journal.Record{
		V:         journal.FormatVersionV4,
		NodeID:    constants.MustNewPrefixedID(constants.PrefixSessionNode),
		Seq:       1,
		Kind:      journal.KindItem,
		CreatedAt: "2026-12-15T08:00:01.000Z",
		Data:      json.RawMessage(`{"msg":"second"}`),
	})
	if err != nil {
		t.Fatalf("Append loc2 failed: %v", err)
	}
	fileSize := loc2.ByteOffset + loc2.ByteLength

	cases := []struct {
		name    string
		loc     journal.Location
		wantErr error
	}{
		{
			name:    "negative offset",
			loc:     journal.Location{NodeID: "bad1", ByteOffset: -1, ByteLength: 10},
			wantErr: journal.ErrInvalidBounds,
		},
		{
			name:    "zero length",
			loc:     journal.Location{NodeID: "bad2", ByteOffset: 0, ByteLength: 0},
			wantErr: journal.ErrInvalidBounds,
		},
		{
			name:    "negative length",
			loc:     journal.Location{NodeID: "bad3", ByteOffset: 0, ByteLength: -5},
			wantErr: journal.ErrInvalidBounds,
		},
		{
			name:    "length exceeds maxRecordBytes",
			loc:     journal.Location{NodeID: "bad4", ByteOffset: 0, ByteLength: 4097},
			wantErr: journal.ErrInvalidBounds,
		},
		{
			name:    "offset plus length overflow",
			loc:     journal.Location{NodeID: "bad5", ByteOffset: math.MaxInt64 - 5, ByteLength: 10},
			wantErr: journal.ErrInvalidBounds,
		},
		{
			name:    "offset at EOF",
			loc:     journal.Location{NodeID: "eof1", ByteOffset: fileSize, ByteLength: 1},
			wantErr: journal.ErrShortRead,
		},
		{
			name:    "slice crosses EOF",
			loc:     journal.Location{NodeID: "eof2", ByteOffset: loc2.ByteOffset, ByteLength: loc2.ByteLength + 1},
			wantErr: journal.ErrShortRead,
		},
		{
			name:    "slice spans two lines",
			loc:     journal.Location{NodeID: "span", ByteOffset: 0, ByteLength: fileSize},
			wantErr: journal.ErrCorruptRecord,
		},
		{
			name:    "misaligned corrupt json slice",
			loc:     journal.Location{NodeID: "corrupt", ByteOffset: 1, ByteLength: loc1.ByteLength - 2},
			wantErr: journal.ErrCorruptRecord,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, readErr := store.ReadAt(ctx, sessionID, tc.loc); !errors.Is(readErr, tc.wantErr) {
				t.Fatalf("ReadAt(%+v) err = %v, want %v", tc.loc, readErr, tc.wantErr)
			}
		})
	}

	// Corrupt JSON line written directly to disk must return ErrCorruptRecord.
	corruptPath := filepath.Join(t.TempDir(), "corrupt.v4.jsonl")
	rawBad := []byte(`{"v":3,"node_id":"nd_1","seq":0,"kind":"item","data":{}}` + "\n")
	if err := os.WriteFile(corruptPath, rawBad, 0o600); err != nil {
		t.Fatalf("write corrupt file: %v", err)
	}
	if _, err := journal.ReadAtLocations(ctx, corruptPath, []journal.Location{
		{NodeID: "nd_1", ByteOffset: 0, ByteLength: int64(len(rawBad))},
	}, 0); !errors.Is(err, journal.ErrCorruptRecord) {
		t.Fatalf("expected ErrCorruptRecord for wrong v=3 envelope, got: %v", err)
	}

	// Path traversal & Windows reserved device names must be rejected.
	badSessionIDs := []string{
		"",
		"../escape",
		`sub\path`,
		"sess:ads",
		"sess_dot.",
		"CON",
		"nul",
		"COM1",
		"LPT9",
	}
	for _, badID := range badSessionIDs {
		if _, err := store.SessionPath(badID); !errors.Is(err, journal.ErrInvalidSessionID) {
			t.Fatalf("SessionPath(%q) err = %v, want ErrInvalidSessionID", badID, err)
		}
	}
}

func TestConcurrentAppendAndReadAtRaceFree(t *testing.T) {
	ctx := context.Background()
	noSync := false
	store, err := journal.NewStore(journal.Options{
		BaseDir:     t.TempDir(),
		SyncOnWrite: &noSync,
	})
	if err != nil {
		t.Fatalf("NewStore failed: %v", err)
	}

	sessionID := constants.MustNewPrefixedID(constants.PrefixSession)
	var (
		mu        sync.RWMutex
		committed []journal.Location
	)

	const (
		writerWorkers = 4
		writesEach    = 25
		readerWorkers = 8
		readsEach     = 30
	)

	// Seed 1 initial record so readers immediately have committed offsets.
	seedLoc, err := store.Append(ctx, sessionID, journal.Record{
		V:         journal.FormatVersionV4,
		NodeID:    "nd_seed",
		Seq:       0,
		Kind:      journal.KindSessionCreated,
		CreatedAt: "2026-12-15T08:00:00.000Z",
		Data:      json.RawMessage(`{"seed":true}`),
	})
	if err != nil {
		t.Fatalf("seed append failed: %v", err)
	}
	committed = append(committed, seedLoc)

	var wg sync.WaitGroup
	errCh := make(chan error, writerWorkers*writesEach+readerWorkers*readsEach)

	for w := 0; w < writerWorkers; w++ {
		wIdx := w
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < writesEach; i++ {
				nodeID := fmt.Sprintf("nd_%02d_%02d", wIdx, i)
				loc, appErr := store.Append(ctx, sessionID, journal.Record{
					V:         journal.FormatVersionV4,
					NodeID:    nodeID,
					Seq:       int64(wIdx*writesEach + i + 1),
					Kind:      journal.KindItem,
					CreatedAt: "2026-12-15T08:00:01.000Z",
					Data:      json.RawMessage(fmt.Sprintf(`{"worker":%d,"i":%d}`, wIdx, i)),
				})
				if appErr != nil {
					errCh <- fmt.Errorf("writer %d/%d: %w", wIdx, i, appErr)
					return
				}
				mu.Lock()
				committed = append(committed, loc)
				mu.Unlock()
			}
		}()
	}

	for r := 0; r < readerWorkers; r++ {
		rIdx := r
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < readsEach; i++ {
				mu.RLock()
				n := len(committed)
				batch := []journal.Location{
					committed[n-1],
					committed[0],
					committed[n/2],
				}
				mu.RUnlock()

				recs, readErr := store.ReadBatch(ctx, sessionID, batch)
				if readErr != nil {
					errCh <- fmt.Errorf("reader %d/%d: %w", rIdx, i, readErr)
					return
				}
				if len(recs) != len(batch) {
					errCh <- fmt.Errorf("reader %d/%d: got %d records, want %d", rIdx, i, len(recs), len(batch))
					return
				}
				for j := range batch {
					if recs[j].NodeID != batch[j].NodeID {
						errCh <- fmt.Errorf("reader %d/%d idx %d: got node %q, want %q",
							rIdx, i, j, recs[j].NodeID, batch[j].NodeID)
						return
					}
				}
			}
		}()
	}

	wg.Wait()
	close(errCh)

	for e := range errCh {
		t.Fatalf("concurrent journal error: %v", e)
	}
	if len(committed) != 1+writerWorkers*writesEach {
		t.Fatalf("expected %d committed locations, got %d", 1+writerWorkers*writesEach, len(committed))
	}
}

func TestRecordValidationStrictKindAndCreatedAt(t *testing.T) {
	badKind := journal.Record{
		V:         journal.FormatVersionV4,
		NodeID:    "nd_1",
		Seq:       0,
		Kind:      "totally.bogus.kind",
		CreatedAt: "2026-12-15T08:00:00.000Z",
		Data:      json.RawMessage(`{"ok":true}`),
	}
	if _, err := journal.EncodeLine(badKind); !errors.Is(err, journal.ErrCorruptRecord) {
		t.Fatalf("EncodeLine(badKind) err = %v, want ErrCorruptRecord", err)
	}
	rawBadKind := []byte(`{"v":4,"node_id":"nd_1","seq":0,"kind":"totally.bogus.kind","created_at":"2026-12-15T08:00:00.000Z","data":{"ok":true}}` + "\n")
	if _, err := journal.DecodeLine(rawBadKind); !errors.Is(err, journal.ErrCorruptRecord) {
		t.Fatalf("DecodeLine(badKind) err = %v, want ErrCorruptRecord", err)
	}

	missingCreatedAt := journal.Record{
		V:         journal.FormatVersionV4,
		NodeID:    "nd_2",
		Seq:       0,
		Kind:      journal.KindItem,
		CreatedAt: "   ",
		Data:      json.RawMessage(`{"ok":true}`),
	}
	if _, err := journal.EncodeLine(missingCreatedAt); !errors.Is(err, journal.ErrCorruptRecord) {
		t.Fatalf("EncodeLine(missingCreatedAt) err = %v, want ErrCorruptRecord", err)
	}
	rawMissingCreatedAt := []byte(`{"v":4,"node_id":"nd_2","seq":0,"kind":"item","created_at":"","data":{"ok":true}}` + "\n")
	if _, err := journal.DecodeLine(rawMissingCreatedAt); !errors.Is(err, journal.ErrCorruptRecord) {
		t.Fatalf("DecodeLine(missingCreatedAt) err = %v, want ErrCorruptRecord", err)
	}
}

func TestOpenRootRejectsSymlinkEscape(t *testing.T) {
	ctx := context.Background()
	baseDir := t.TempDir()
	outsideDir := t.TempDir()

	outsideFile := filepath.Join(outsideDir, "outside.v4.jsonl")
	seedLine, err := journal.EncodeLine(journal.Record{
		V:         journal.FormatVersionV4,
		NodeID:    "nd_outside",
		Seq:       0,
		Kind:      journal.KindSessionCreated,
		CreatedAt: "2026-12-15T08:00:00.000Z",
		Data:      json.RawMessage(`{"secret":true}`),
	})
	if err != nil {
		t.Fatalf("EncodeLine seed failed: %v", err)
	}
	if err := os.WriteFile(outsideFile, seedLine, 0o600); err != nil {
		t.Fatalf("write outside file: %v", err)
	}

	store, err := journal.NewStore(journal.Options{BaseDir: baseDir})
	if err != nil {
		t.Fatalf("NewStore failed: %v", err)
	}
	sessionID := constants.MustNewPrefixedID(constants.PrefixSession)
	linkPath := filepath.Join(baseDir, sessionID+".v4.jsonl")
	if err := os.Symlink(outsideFile, linkPath); err != nil {
		if runtime.GOOS == "windows" {
			t.Skipf("skipping symlink escape test on Windows without symlink privilege: %v", err)
		}
		t.Fatalf("os.Symlink failed: %v", err)
	}

	if _, readErr := store.ReadAt(ctx, sessionID, journal.Location{
		NodeID:     "nd_outside",
		ByteOffset: 0,
		ByteLength: int64(len(seedLine)),
	}); readErr == nil {
		t.Fatal("expected os.OpenRoot to block ReadAt through symlink escaping baseDir, got nil")
	}

	if _, appendErr := store.Append(ctx, sessionID, journal.Record{
		V:         journal.FormatVersionV4,
		NodeID:    "nd_inject",
		Seq:       1,
		Kind:      journal.KindItem,
		CreatedAt: "2026-12-15T08:00:01.000Z",
		Data:      json.RawMessage(`{"injected":true}`),
	}); appendErr == nil {
		t.Fatal("expected os.OpenRoot to block Append through symlink escaping baseDir, got nil")
	}

	afterBytes, err := os.ReadFile(outsideFile)
	if err != nil {
		t.Fatalf("read outside file after blocked append: %v", err)
	}
	if string(afterBytes) != string(seedLine) {
		t.Fatalf("outside file was modified despite os.OpenRoot confinement: got %q", string(afterBytes))
	}
}
