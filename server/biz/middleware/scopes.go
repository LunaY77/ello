package middleware

// Canonical permission scope identifiers enforced across public /v1/* routes.
const (
	ScopeAll                = "*"
	ScopeAPIRead            = "api:read"
	ScopeAPIWrite           = "api:write"
	ScopeHostBridge         = "host:bridge"
	ScopeHostArtifactUpload = "host:artifact_upload"

	// Fine-grained domain scopes shared across local_admin, ui_client, and
	// loopback-bound agent_run callers on unified /v1/* endpoints.
	ScopeAuthWhoAmI       = "auth:whoami"
	ScopeBotsRead         = "bots:read"
	ScopeBotsSoulRead     = "bots:soul:read"
	ScopeProjectsRead     = "projects:read"
	ScopeSessionsRead     = "sessions:read"
	ScopeItemsRead        = "items:read"
	ScopeItemsWrite       = "items:write"
	ScopeMemoryRead       = "memory:read"
	ScopeMemoryWrite      = "memory:write"
	ScopeAutomationsRead  = "automations:read"
	ScopeAutomationsWrite = "automations:write"
	ScopeWorktreesRead    = "worktrees:read"
	ScopeWorktreesWrite   = "worktrees:write"
	ScopeWorkbenchRead    = "workbench:read"
	ScopeWorkbenchWrite   = "workbench:write"
	ScopeWorkbenchFocus   = "workbench:focus"
	ScopeApprovalsRead    = "approvals:read"
	ScopeApprovalsWrite   = "approvals:write"
	ScopeBrowserRead      = "browser:read"
	ScopeBrowserWrite     = "browser:write"
	ScopeGitHubRead       = "github:read"
	ScopeGitHubWrite      = "github:write"
	ScopeMailAccess       = "collab:mail"
	ScopeDelegateAccess   = "collab:delegate"
	ScopeWaitAccess       = "collab:wait"
)

// apiReadImpliedScopes lists domain read scopes implicitly satisfied by a
// control-plane ui_client token carrying "api:read". Execution-node scopes
// ("host:*") and unknown prefixes are deliberately excluded.
var apiReadImpliedScopes = map[string]struct{}{
	ScopeAuthWhoAmI:      {},
	ScopeBotsRead:        {},
	ScopeBotsSoulRead:    {},
	ScopeProjectsRead:    {},
	ScopeSessionsRead:    {},
	ScopeItemsRead:       {},
	ScopeMemoryRead:      {},
	ScopeAutomationsRead: {},
	ScopeWorktreesRead:   {},
	ScopeWorkbenchRead:   {},
	ScopeApprovalsRead:   {},
	ScopeBrowserRead:     {},
	ScopeGitHubRead:      {},
}

// apiWriteImpliedScopes lists domain write and collaboration scopes implicitly
// satisfied by a control-plane ui_client token carrying "api:write".
var apiWriteImpliedScopes = map[string]struct{}{
	ScopeItemsWrite:       {},
	ScopeMemoryWrite:      {},
	ScopeAutomationsWrite: {},
	ScopeWorktreesWrite:   {},
	ScopeWorkbenchWrite:   {},
	ScopeWorkbenchFocus:   {},
	ScopeApprovalsWrite:   {},
	ScopeBrowserWrite:     {},
	ScopeGitHubWrite:      {},
	ScopeMailAccess:       {},
	ScopeDelegateAccess:   {},
	ScopeWaitAccess:       {},
}

// DefaultAgentRunScopes returns a fresh least-privilege scope list granted to
// single-run ert_ tokens on the unified /v1/* listener. Admin, pairing, device,
// settings, stream-ticket, global SSE, interactive PTY WS, browser profile
// management, and owner approval-resolution endpoints remain restricted by role.
func DefaultAgentRunScopes() []string {
	return []string{
		ScopeAuthWhoAmI,
		ScopeBotsRead,
		ScopeBotsSoulRead,
		ScopeProjectsRead,
		ScopeSessionsRead,
		ScopeItemsRead,
		ScopeItemsWrite,
		ScopeMemoryRead,
		ScopeMemoryWrite,
		ScopeAutomationsRead,
		ScopeAutomationsWrite,
		ScopeWorktreesRead,
		ScopeWorktreesWrite,
		ScopeWorkbenchRead,
		ScopeWorkbenchWrite,
		ScopeWorkbenchFocus,
		ScopeApprovalsRead,
		ScopeApprovalsWrite,
		ScopeBrowserRead,
		ScopeBrowserWrite,
		ScopeGitHubRead,
		ScopeGitHubWrite,
		ScopeMailAccess,
		ScopeDelegateAccess,
		ScopeWaitAccess,
	}
}

func scopeImpliedByGranted(granted, required string) bool {
	switch granted {
	case ScopeAPIRead:
		_, ok := apiReadImpliedScopes[required]
		return ok
	case ScopeAPIWrite:
		_, ok := apiWriteImpliedScopes[required]
		return ok
	default:
		return false
	}
}
