package hostbridge

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"time"

	"github.com/LunaY77/ello/server/pkg/proc"
)

type nodeLedgerFile struct {
	Version int                        `json:"version"`
	Jobs    map[string]nodeLedgerEntry `json:"jobs"`
}

type nodeLedgerEntry struct {
	PID       int    `json:"pid"`
	PGID      int    `json:"pgid,omitempty"`
	StartedAt string `json:"started_at"`
}

func (e *NodeExecutor) persistLedgerLocked() {
	if e.ledgerPath == "" {
		return
	}
	snapshot := make(map[string]nodeLedgerEntry, len(e.ledgerEntries))
	for k, v := range e.ledgerEntries {
		snapshot[k] = v
	}
	raw, err := json.MarshalIndent(nodeLedgerFile{
		Version: 1,
		Jobs:    snapshot,
	}, "", "  ")
	if err != nil {
		return
	}
	raw = append(raw, '\n')
	_ = WriteSecretFileAtomic(e.ledgerPath, raw)
}

func (e *NodeExecutor) recordPIDInLedger(callID string, pid, pgid int) {
	e.mu.Lock()
	e.ledgerEntries[callID] = nodeLedgerEntry{
		PID:       pid,
		PGID:      pgid,
		StartedAt: formatUTCISO(time.Now().UTC()),
	}
	e.persistLedgerLocked()
	e.mu.Unlock()
}

func (e *NodeExecutor) removePIDFromLedger(callID string) {
	e.mu.Lock()
	if _, exists := e.ledgerEntries[callID]; exists {
		delete(e.ledgerEntries, callID)
		e.persistLedgerLocked()
	}
	e.mu.Unlock()
}

// CleanupOrphans reads the stateless node-jobs.json ledger (verifying reparse
// safety), terminates surviving orphan subprocess trees through server/pkg/proc
// guards without ever targeting pid <= 1, the node's own PID, or the node's
// own process group, and clears the ledger.
func (e *NodeExecutor) CleanupOrphans(ctx context.Context) int {
	if e.ledgerPath == "" {
		return 0
	}
	raw, err := ReadSecretFile(e.ledgerPath)
	if err != nil {
		return 0
	}
	var ledger nodeLedgerFile
	if err := json.Unmarshal(raw, &ledger); err != nil || len(ledger.Jobs) == 0 {
		return 0
	}

	ownPID := os.Getpid()
	cleaned := 0
	for _, entry := range ledger.Jobs {
		if terminateOrphanEntry(ctx, entry, ownPID) {
			cleaned++
		}
	}

	e.mu.Lock()
	clear(e.ledgerEntries)
	e.persistLedgerLocked()
	e.mu.Unlock()
	return cleaned
}

func terminateOrphanEntry(ctx context.Context, entry nodeLedgerEntry, ownPID int) bool {
	if entry.PID <= 1 || entry.PID == ownPID {
		return false
	}
	if !proc.IsProcessAlive(entry.PID) {
		return false
	}
	guard, err := proc.NewTreeGuard()
	if err != nil {
		return false
	}
	if attachErr := guard.Attach(entry.PID); attachErr != nil {
		_ = guard.CloseWithoutKill()
		return !errors.Is(attachErr, proc.ErrInvalidPID) && false
	}
	sig, _ := guard.Terminate(ctx, 150*time.Millisecond)
	return sig != proc.StopSignalNone || !proc.IsProcessAlive(entry.PID)
}
