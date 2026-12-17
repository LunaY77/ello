package safefs

import (
	"crypto/sha256"
	"encoding/hex"
	"path/filepath"
	"strings"
)

const scratchDirHashHexLen = 32

// ScratchDirFor computes the canonical isolated per-session visual/workbench
// scratch directory `<elloHome>/chat-scratch/<sha256(sessionID)[:32]>`.
//
// Hashing sessionID with SHA-256 (truncated to 32 lowercase hex characters /
// 128 bits) ensures the leaf directory name is always a safe, flat,
// cross-platform ASCII segment immune to path traversal, case-folding
// collisions, and Windows reserved device names regardless of session ID
// format. Returns an empty string when elloHome or sessionID is blank.
func ScratchDirFor(elloHome, sessionID string) string {
	home := strings.TrimSpace(elloHome)
	cleanID := strings.TrimSpace(sessionID)
	if home == "" || cleanID == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(cleanID))
	digest := hex.EncodeToString(sum[:])[:scratchDirHashHexLen]
	return filepath.Join(filepath.Clean(home), "chat-scratch", digest)
}
