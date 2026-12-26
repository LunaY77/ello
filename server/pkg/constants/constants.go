// Package constants centralizes prefixed ULID namespaces, heartbeat periods,
// and WebSocket close codes shared across Ello server packages.
package constants

import (
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Prefixed ULID namespaces aligned 1:1 with Ello control-plane entities.
const (
	PrefixBot                 = "bot_"
	PrefixBotFolder           = "bfld_"
	PrefixProject             = "proj_"
	PrefixWorktree            = "wt_"
	PrefixSession             = "sess_"
	PrefixSessionNode         = "nd_"
	PrefixSessionRewind       = "rw_"
	PrefixRun                 = "run_"
	PrefixRunQueue            = "rq_"
	PrefixInboxItem           = "inb_"
	PrefixAutomation          = "auto_"
	PrefixAutomationRun       = "arun_"
	PrefixConnector           = "conn_"
	PrefixOutboxItem          = "obx_"
	PrefixCodeComment         = "cmt_"
	PrefixMemoryTidyRun       = "mtr_"
	PrefixBrowserProfile      = "bprof_"
	PrefixBrowserTab          = "btab_"
	PrefixPageAnnotation      = "pann_"
	PrefixSwarm               = "swarm_"
	PrefixSwarmTask           = "stask_"
	PrefixSwarmDispatch       = "sdsp_"
	PrefixVerificationReceipt = "vrc_"
	PrefixOnceWait            = "wait_"
	PrefixEventWait           = "ewait_"
	PrefixBotMessage          = "bmsg_"
	PrefixMailThread          = "mthd_"
	PrefixWorkItem            = "witem_"
	PrefixWorkItemComment     = "wicmt_"
	PrefixWorkItemLink        = "wilnk_"
	PrefixGitHubSnapshot      = "ghs_"
	PrefixDevice              = "dev_"
	PrefixPairingSession      = "pair_"
)

// DefaultSSEHeartbeatInterval is the production SSE comment ping interval
// required for cross-platform (especially Windows) disconnect detection.
const DefaultSSEHeartbeatInterval = 15 * time.Second

// Default network listening address, port, loopback endpoint, and user data
// directory constants shared across control-plane services.
const (
	DefaultListenPort       = 18421
	DefaultListenAddr       = "127.0.0.1:18421"
	DefaultLoopbackEndpoint = "http://127.0.0.1:18421"
	DefaultHomeDirName      = ".ello"
	DefaultDatabaseFileName = "ello.db"
	DefaultHomeDatabasePath = "~/.ello/ello.db"
)

// ResolveUserHomeDir resolves the current user's home directory across POSIX
// and Windows environments, returning "" only when no home directory is configured.
func ResolveUserHomeDir() string {
	if home, err := os.UserHomeDir(); err == nil {
		if trimmed := strings.TrimSpace(home); trimmed != "" {
			return trimmed
		}
	}
	for _, envKey := range []string{"HOME", "USERPROFILE"} {
		if val := strings.TrimSpace(os.Getenv(envKey)); val != "" {
			return val
		}
	}
	return ""
}

// ExpandHomePath expands a leading "~" or "~/..." ("~\\...") prefix against
// ResolveUserHomeDir() and normalizes non-memory file paths into clean
// OS-native separators across POSIX and Windows.
func ExpandHomePath(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || trimmed == ":memory:" {
		return trimmed
	}
	if trimmed == "~" {
		if home := ResolveUserHomeDir(); home != "" {
			return filepath.Clean(filepath.FromSlash(home))
		}
		return filepath.Clean(filepath.FromSlash(trimmed))
	}
	if strings.HasPrefix(trimmed, "~/") || strings.HasPrefix(trimmed, `~\`) {
		if home := ResolveUserHomeDir(); home != "" {
			subPath := strings.ReplaceAll(trimmed[2:], `\`, "/")
			return filepath.Join(
				filepath.Clean(filepath.FromSlash(home)),
				filepath.FromSlash(subPath),
			)
		}
	}
	return filepath.Clean(filepath.FromSlash(trimmed))
}

// DefaultDataDir resolves the default Ello runtime data directory, honoring
// ELLO_DATA_DIR and ELLO_HOME overrides before defaulting to ~/.ello.
func DefaultDataDir() string {
	for _, envKey := range []string{"ELLO_DATA_DIR", "ELLO_HOME"} {
		if dir := strings.TrimSpace(os.Getenv(envKey)); dir != "" {
			return ExpandHomePath(dir)
		}
	}
	if home := ResolveUserHomeDir(); home != "" {
		return filepath.Join(home, DefaultHomeDirName)
	}
	return filepath.Join(".", DefaultHomeDirName)
}

// DefaultDatabasePath resolves the default SQLite database file path (~/.ello/ello.db)
// under DefaultDataDir().
func DefaultDatabasePath() string {
	return filepath.Join(DefaultDataDir(), DefaultDatabaseFileName)
}

// WebSocket close codes enforced across Terminal WS and HostBridge WS.
const (
	WSCloseNormal        = 1000
	WSCloseGoingAway     = 1001
	WSCloseDeviceRevoked = 4401
	WSCloseForbidden     = 4403
)
