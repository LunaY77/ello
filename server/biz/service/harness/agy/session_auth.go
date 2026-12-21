package agy

// Atomic per-session bridge credential publication and lifecycle revocation for
// long-lived pooled `agy acp` subprocesses.
//
// Security & concurrency invariants:
//   - Process-level `agy acp` launch env NEVER contains per-run ELLO_RUN_TOKEN,
//     ELLO_RUN_ID, ELLO_SESSION_ID, ELLO_BOT_ID, ELLO_PROJECT_ID, ELLO_SWARM_ID,
//     or ELLO_DISPATCH_ID when SessionEnvDir is configured; instead `agy acp`
//     inherits static ELLO_INTERNAL_URL, ELLO_URL, ELLO_ACP_SESSION_ENV_DIR,
//     and bundled `ello` CLI PATH.
//   - `agy acp` automatically exports ANTIGRAVITY_CONVERSATION_ID=<acpSessionId>
//     into every tool shell. This manager atomically publishes credentials to
//     `$ELLO_HOME/run/acp-sessions/<acpSessionId>.json` via 0600 temp file +
//     os.Rename serialized per acpSessionId.
//   - acpSessionId is strictly validated against [A-Za-z0-9._-]+ (rejecting
//     empty, `.`, `..`, trailing dots, path separators, ADS colons, and Windows
//     reserved device names) before any filesystem touch.
//   - On rotation (new Run or LiveSteer on an existing acpSessionId), the new
//     auth file is atomically renamed into place BEFORE revoking the previous
//     token so tool calls never observe a revoked token on disk.
//   - On StopSession, CancelDispatchRun, session archive/delete, bot pause/
//     disable/delete, ACPClient.Close, or server shutdown, tokens are revoked
//     immediately and `<acpSessionId>.json` is removed from disk.

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/LunaY77/ello/server/pkg/keylock"
	"github.com/LunaY77/ello/server/pkg/safefs"
)

// ACPSessionEnvDirEnvVar is the static environment variable passed to pooled
// `agy acp` subprocesses pointing to `$ELLO_HOME/run/acp-sessions`.
const ACPSessionEnvDirEnvVar = "ELLO_ACP_SESSION_ENV_DIR"

// perRunBridgeEnvKeys lists dynamic per-run/per-session bridge variables that
// must be stripped from pooled `agy acp` process launch environments and
// published out-of-band via `<acpSessionId>.json`.
var perRunBridgeEnvKeys = map[string]struct{}{
	"ELLO_RUN_TOKEN":     {},
	"ELLO_RUN_ID":        {},
	"ELLO_SESSION_ID":    {},
	"ELLO_BOT_ID":        {},
	"ELLO_PROJECT_ID":    {},
	"ELLO_SWARM_ID":      {},
	"ELLO_DISPATCH_ID":   {},
	"ELLO_RUN_AUTH_FILE": {},
}

// ACPSessionAuthPayload is the JSON credential file schema written to
// `$ELLO_HOME/run/acp-sessions/<acpSessionId>.json` and consumed by `ello` CLI.
type ACPSessionAuthPayload struct {
	InternalURL string `json:"internal_url,omitempty"`
	RunToken    string `json:"run_token,omitempty"`
	RunID       string `json:"run_id,omitempty"`
	SessionID   string `json:"session_id,omitempty"`
	BotID       string `json:"bot_id,omitempty"`
	ProjectID   string `json:"project_id,omitempty"`
	SwarmID     string `json:"swarm_id,omitempty"`
	DispatchID  string `json:"dispatch_id,omitempty"`
}

// ValidateACPSessionID verifies that id is a safe single-segment file stem
// matching `[A-Za-z0-9._-]+`, rejecting path traversal, trailing dots/spaces,
// and Windows reserved device names.
func ValidateACPSessionID(id string) error {
	if id == "" {
		return errors.New("acp session id must not be empty")
	}
	if len(id) > 128 {
		return fmt.Errorf("invalid acp session id %q: exceeds 128 characters", id)
	}
	if id == "." || id == ".." {
		return fmt.Errorf("invalid acp session id %q", id)
	}
	if strings.HasSuffix(id, ".") {
		return fmt.Errorf("invalid acp session id %q: trailing dot not allowed", id)
	}
	for i := range len(id) {
		b := id[i]
		isValid := (b >= 'A' && b <= 'Z') ||
			(b >= 'a' && b <= 'z') ||
			(b >= '0' && b <= '9') ||
			b == '.' || b == '_' || b == '-'
		if !isValid {
			return fmt.Errorf("invalid acp session id %q: disallowed character", id)
		}
	}
	if isWindowsReservedStem(id) {
		return fmt.Errorf("invalid acp session id %q: reserved device name", id)
	}
	return nil
}

func isWindowsReservedStem(seg string) bool {
	base := seg
	if dot := strings.IndexByte(base, '.'); dot >= 0 {
		base = base[:dot]
	}
	switch strings.ToUpper(base) {
	case "CON", "PRN", "AUX", "NUL",
		"COM1", "COM2", "COM3", "COM4", "COM5", "COM6", "COM7", "COM8", "COM9",
		"LPT1", "LPT2", "LPT3", "LPT4", "LPT5", "LPT6", "LPT7", "LPT8", "LPT9":
		return true
	default:
		return false
	}
}

// ExtractSessionAuthPayload extracts per-run bridge credentials from a run's
// minted env map. Returns ok=false when no ELLO_RUN_TOKEN is present.
func ExtractSessionAuthPayload(env map[string]string) (ACPSessionAuthPayload, bool) {
	if len(env) == 0 {
		return ACPSessionAuthPayload{}, false
	}
	tok := strings.TrimSpace(env["ELLO_RUN_TOKEN"])
	if tok == "" {
		return ACPSessionAuthPayload{}, false
	}
	return ACPSessionAuthPayload{
		InternalURL: strings.TrimSpace(env["ELLO_INTERNAL_URL"]),
		RunToken:    tok,
		RunID:       strings.TrimSpace(env["ELLO_RUN_ID"]),
		SessionID:   strings.TrimSpace(env["ELLO_SESSION_ID"]),
		BotID:       strings.TrimSpace(env["ELLO_BOT_ID"]),
		ProjectID:   strings.TrimSpace(env["ELLO_PROJECT_ID"]),
		SwarmID:     strings.TrimSpace(env["ELLO_SWARM_ID"]),
		DispatchID:  strings.TrimSpace(env["ELLO_DISPATCH_ID"]),
	}, true
}

// StripPerRunBridgeEnv returns a copy of env and extraPass with all per-run
// dynamic Ello bridge variables stripped and ELLO_ACP_SESSION_ENV_DIR injected
// so pooled `agy acp` subprocesses share one stable ACPPoolKey across turns.
func StripPerRunBridgeEnv(
	env map[string]string,
	extraPass map[string]struct{},
	sessionEnvDir string,
) (map[string]string, map[string]struct{}) {
	cleanEnv := make(map[string]string, len(env)+1)
	for k, v := range env {
		if _, strip := perRunBridgeEnvKeys[strings.ToUpper(strings.TrimSpace(k))]; strip {
			continue
		}
		cleanEnv[k] = v
	}
	if dir := strings.TrimSpace(sessionEnvDir); dir != "" {
		cleanEnv[ACPSessionEnvDirEnvVar] = dir
	}
	var cleanExtra map[string]struct{}
	if len(extraPass) > 0 {
		cleanExtra = make(map[string]struct{}, len(extraPass))
		for k := range extraPass {
			if _, strip := perRunBridgeEnvKeys[strings.ToUpper(strings.TrimSpace(k))]; strip {
				continue
			}
			cleanExtra[k] = struct{}{}
		}
	}
	return cleanEnv, cleanExtra
}

type publishedACPSessionAuth struct {
	acpSessionID  string
	elloSessionID string
	botID         string
	client        *ACPClient
	filePath      string
	revokeFn      func()
	generation    uint64
}

// ACPSessionAuthManager coordinates atomic publication, token rotation, and
// immediate revocation/deletion of `$ELLO_HOME/run/acp-sessions/<acpSessionId>.json`.
type ACPSessionAuthManager struct {
	dir       string
	fileLocks *keylock.Map[string]

	mu       sync.Mutex
	nextGen  uint64
	byACPSID map[string]*publishedACPSessionAuth
}

// NewACPSessionAuthManager constructs a manager rooted at dir and removes any
// stale session auth files left behind by a prior server process.
func NewACPSessionAuthManager(dir string) *ACPSessionAuthManager {
	trimmed := strings.TrimSpace(dir)
	if trimmed == "" {
		return nil
	}
	m := &ACPSessionAuthManager{
		dir:       filepath.Clean(trimmed),
		fileLocks: keylock.New[string](),
		byACPSID:  make(map[string]*publishedACPSessionAuth),
	}
	m.CleanStaleFiles()
	return m
}

// Dir returns the cleaned directory storing `<acpSessionId>.json` files.
func (m *ACPSessionAuthManager) Dir() string {
	if m == nil {
		return ""
	}
	return m.dir
}

// CleanStaleFiles removes orphaned `.json` / `.tmp` files inside m.dir on
// startup so credentials from a previously terminated server never linger.
func (m *ACPSessionAuthManager) CleanStaleFiles() {
	if m == nil || m.dir == "" {
		return
	}
	if err := safefs.AssertSafeParentDirChain(m.dir); err != nil {
		return
	}
	entries, err := os.ReadDir(m.dir)
	if err != nil {
		return
	}
	root, err := os.OpenRoot(m.dir)
	if err != nil {
		return
	}
	defer func() { _ = root.Close() }()
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if strings.HasSuffix(name, ".json") || strings.Contains(name, ".json.") {
			_ = root.Remove(name)
		}
	}
}

// Publish atomically writes payload to `<dir>/<acpSessionId>.json` with 0600
// permissions (temp file + os.Rename), updates ownership metadata, and revokes
// any prior token bound to acpSessionID only AFTER the new file is in place.
func (m *ACPSessionAuthManager) Publish(
	acpSessionID string,
	elloSessionID string,
	botID string,
	client *ACPClient,
	payload ACPSessionAuthPayload,
	revokeFn func(),
) error {
	if m == nil {
		return nil
	}
	if err := ValidateACPSessionID(acpSessionID); err != nil {
		return err
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("marshal acp session auth payload: %w", err)
	}

	unlock := m.fileLocks.Lock(acpSessionID)
	defer unlock()

	filePath, err := m.writeAtomicLocked(acpSessionID, raw)
	if err != nil {
		return err
	}

	m.mu.Lock()
	m.nextGen++
	gen := m.nextGen
	prev := m.byACPSID[acpSessionID]
	m.byACPSID[acpSessionID] = &publishedACPSessionAuth{
		acpSessionID:  acpSessionID,
		elloSessionID: strings.TrimSpace(elloSessionID),
		botID:         strings.TrimSpace(botID),
		client:        client,
		filePath:      filePath,
		revokeFn:      revokeFn,
		generation:    gen,
	}
	m.mu.Unlock()

	if prev != nil && prev.revokeFn != nil {
		prev.revokeFn()
	}
	return nil
}

// RevokeByACPSession revokes the active token and deletes `<acpSessionId>.json`.
func (m *ACPSessionAuthManager) RevokeByACPSession(acpSessionID string) {
	if m == nil || strings.TrimSpace(acpSessionID) == "" {
		return
	}
	m.revokeMatching(func(e *publishedACPSessionAuth) bool {
		return e.acpSessionID == acpSessionID
	})
}

// RevokeBySession revokes all published AGY auth entries for elloSessionID and
// returns the affected acpSessionIDs so callers can also detach idle routes.
func (m *ACPSessionAuthManager) RevokeBySession(elloSessionID string) []string {
	sid := strings.TrimSpace(elloSessionID)
	if m == nil || sid == "" {
		return nil
	}
	return m.revokeMatching(func(e *publishedACPSessionAuth) bool {
		return e.elloSessionID == sid
	})
}

// RevokeByBot revokes all published AGY auth entries for botID and returns the
// affected acpSessionIDs.
func (m *ACPSessionAuthManager) RevokeByBot(botID string) []string {
	bid := strings.TrimSpace(botID)
	if m == nil || bid == "" {
		return nil
	}
	return m.revokeMatching(func(e *publishedACPSessionAuth) bool {
		return e.botID == bid
	})
}

// RevokeByClient revokes all published AGY auth entries bound to client (called
// automatically when an ACPClient closes).
func (m *ACPSessionAuthManager) RevokeByClient(client *ACPClient) []string {
	if m == nil || client == nil {
		return nil
	}
	return m.revokeMatching(func(e *publishedACPSessionAuth) bool {
		return e.client == client
	})
}

// RevokeAll revokes every tracked token and deletes all session auth files.
func (m *ACPSessionAuthManager) RevokeAll() {
	if m == nil {
		return
	}
	m.revokeMatching(func(_ *publishedACPSessionAuth) bool { return true })
}

func (m *ACPSessionAuthManager) revokeMatching(match func(*publishedACPSessionAuth) bool) []string {
	m.mu.Lock()
	targets := make([]*publishedACPSessionAuth, 0)
	for _, entry := range m.byACPSID {
		if match(entry) {
			targets = append(targets, entry)
		}
	}
	m.mu.Unlock()

	revokedIDs := make([]string, 0, len(targets))
	for _, target := range targets {
		unlock := m.fileLocks.Lock(target.acpSessionID)
		m.mu.Lock()
		cur := m.byACPSID[target.acpSessionID]
		removed := false
		if cur != nil && cur.generation == target.generation {
			delete(m.byACPSID, target.acpSessionID)
			removed = true
		}
		m.mu.Unlock()

		if removed {
			_ = os.Remove(target.filePath)
			revokedIDs = append(revokedIDs, target.acpSessionID)
		}
		unlock()

		if removed && target.revokeFn != nil {
			target.revokeFn()
		}
	}
	return revokedIDs
}

func (m *ACPSessionAuthManager) writeAtomicLocked(acpSessionID string, data []byte) (string, error) {
	if err := safefs.AssertSafeParentDirChain(m.dir); err != nil {
		return "", fmt.Errorf("unsafe acp session env dir %q: %w", m.dir, err)
	}
	if err := os.MkdirAll(m.dir, 0o700); err != nil {
		return "", fmt.Errorf("create acp session env dir %q: %w", m.dir, err)
	}
	if err := safefs.AssertSafeParentDirChain(m.dir); err != nil {
		return "", fmt.Errorf("unsafe acp session env dir %q after mkdir: %w", m.dir, err)
	}
	finalPath := filepath.Join(m.dir, acpSessionID+".json")
	if fi, err := os.Lstat(finalPath); err == nil {
		if err := safefs.AssertSafeRegularFile(finalPath, fi); err != nil {
			return "", err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}

	var rnd [6]byte
	if _, err := rand.Read(rnd[:]); err != nil {
		return "", fmt.Errorf("generate acp auth temp suffix: %w", err)
	}
	tmpPath := fmt.Sprintf("%s.%s.tmp", finalPath, hex.EncodeToString(rnd[:]))
	f, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return "", fmt.Errorf("create staged acp auth file: %w", err)
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		_ = os.Remove(tmpPath)
		return "", fmt.Errorf("write staged acp auth file: %w", err)
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return "", fmt.Errorf("close staged acp auth file: %w", err)
	}
	if err := os.Rename(tmpPath, finalPath); err != nil {
		_ = os.Remove(tmpPath)
		return "", fmt.Errorf("rename staged acp auth file: %w", err)
	}
	return finalPath, nil
}
