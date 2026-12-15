// Package constants centralizes prefixed ID conventions, heartbeat periods,
// and WebSocket close codes shared across Ello server packages.
package constants

import "time"

// Prefixed ULID namespaces for control-plane entities.
const (
	PrefixBot        = "bot_"
	PrefixBotFolder  = "bf_"
	PrefixProject    = "prj_"
	PrefixWorktree   = "wt_"
	PrefixSession    = "ses_"
	PrefixRun        = "run_"
	PrefixWorkItem   = "itm_"
	PrefixInboxItem  = "inb_"
	PrefixDevice     = "dev_"
	PrefixBrowserTab = "tab_"
	PrefixSwarm      = "swm_"
	PrefixDispatch   = "dsp_"
	PrefixMessage    = "msg_"
	PrefixWorkflow   = "wf_"
)

// DefaultSSEHeartbeatInterval is the production SSE comment ping interval
// required for cross-platform (especially Windows) disconnect detection.
const DefaultSSEHeartbeatInterval = 15 * time.Second

// WebSocket close codes enforced across Terminal WS and HostBridge WS.
const (
	WSCloseNormal        = 1000
	WSCloseGoingAway     = 1001
	WSCloseDeviceRevoked = 4401
	WSCloseForbidden     = 4403
)
