// Package constants centralizes prefixed ULID namespaces, heartbeat periods,
// and WebSocket close codes shared across Ello server packages.
package constants

import "time"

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
	PrefixWorkflow            = "wf_"
	PrefixWorkflowRun         = "wfr_"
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

// Default network listening port and loopback endpoint shared across control-plane services.
const (
	DefaultListenPort       = 18421
	DefaultLoopbackEndpoint = "http://127.0.0.1:18421"
)

// WebSocket close codes enforced across Terminal WS and HostBridge WS.
const (
	WSCloseNormal        = 1000
	WSCloseGoingAway     = 1001
	WSCloseDeviceRevoked = 4401
	WSCloseForbidden     = 4403
)
