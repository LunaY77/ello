package errno

import "net/http"

// Full 96-entry control-plane error code registry aligned 1:1 with
// server/docs/parity-manifest.json (ERR-001 through ERR-096).
var (
	// ERR-001..ERR-026: Core control-plane, auth, and memory error codes.
	InvalidRequest      = New(40001, "INVALID_REQUEST", http.StatusBadRequest, false, "Invalid request.")
	ValidationError     = New(42201, "VALIDATION_ERROR", http.StatusUnprocessableEntity, false, "Request validation failed.")
	Unauthorized        = New(40101, "UNAUTHORIZED", http.StatusUnauthorized, false, "Unauthorized.")
	MissingAuth         = New(40102, "MISSING_AUTH", http.StatusUnauthorized, false, "Missing authentication credentials.")
	PairingCodeInvalid  = New(40103, "PAIRING_CODE_INVALID", http.StatusUnauthorized, false, "Pairing code is invalid or expired.")
	Forbidden           = New(40301, "FORBIDDEN", http.StatusForbidden, false, "Operation is forbidden.")
	Conflict            = New(40901, "CONFLICT", http.StatusConflict, false, "Resource state conflict.")
	PayloadTooLarge     = New(41301, "PAYLOAD_TOO_LARGE", http.StatusRequestEntityTooLarge, false, "Request payload exceeds allowed limit.")
	RateLimited         = New(42901, "RATE_LIMITED", http.StatusTooManyRequests, true, "Too many requests; retry later.")
	ServiceUnavailable  = New(50301, "SERVICE_UNAVAILABLE", http.StatusServiceUnavailable, true, "Service is temporarily unavailable.")
	InternalError       = New(50001, "INTERNAL_ERROR", http.StatusInternalServerError, false, "Internal server error.")
	RevisionConflict    = New(40902, "REVISION_CONFLICT", http.StatusConflict, true, "Resource was modified concurrently; refresh and retry.")
	EtagConflict        = New(40904, "ETAG_CONFLICT", http.StatusConflict, true, "File was modified concurrently; reload and retry.")
	ModelUnavailable    = New(50303, "MODEL_UNAVAILABLE", http.StatusServiceUnavailable, true, "Requested model is currently unavailable.")
	TosViolation        = New(40303, "TOS_VIOLATION", http.StatusForbidden, false, "Operation blocked by provider terms-of-service policy.")
	HardBlockedL3       = New(40302, "HARD_BLOCKED_L3", http.StatusForbidden, false, "Operation is hard-blocked by L3 security guardrail.")
	IdempotencyConflict = New(40903, "IDEMPOTENCY_CONFLICT", http.StatusConflict, false, "Idempotency-Key was reused with conflicting parameters.")
	RunActive           = New(40905, "RUN_ACTIVE", http.StatusConflict, true, "Session already has an active run.")
	ServerDraining      = New(50302, "SERVER_DRAINING", http.StatusServiceUnavailable, true, "Server is draining and not accepting new work.")
	ResourceNotFound    = New(40401, "RESOURCE_NOT_FOUND", http.StatusNotFound, false, "Requested resource was not found.")
	InvalidURI          = New(40002, "INVALID_URI", http.StatusBadRequest, false, "Invalid ello:// resource URI.")
	MemoryNotFound      = New(40402, "MEMORY_NOT_FOUND", http.StatusNotFound, false, "Requested memory entry or file was not found.")
	MemoryConflict      = New(40906, "MEMORY_CONFLICT", http.StatusConflict, true, "Memory write conflict; reload and retry.")
	MemoryLimit         = New(40003, "MEMORY_LIMIT", http.StatusBadRequest, false, "Memory entry or size limit exceeded.")
	MemoryInvalid       = New(40004, "MEMORY_INVALID", http.StatusBadRequest, false, "Invalid memory content or topic format.")
	InvalidParameter    = New(40005, "INVALID_PARAMETER", http.StatusBadRequest, false, "Invalid parameter.")

	// ERR-027..ERR-032: Bot management and pagination error codes.
	InvalidBotName           = New(40006, "INVALID_BOT_NAME", http.StatusBadRequest, false, "Bot name does not satisfy naming constraints.")
	BotNameConflict          = New(40907, "BOT_NAME_CONFLICT", http.StatusConflict, false, "Bot name is already in use.")
	BotDeletePolicyViolation = New(40007, "BOT_DELETE_POLICY_VIOLATION", http.StatusBadRequest, false, "Bot cannot be deleted due to active or protected references.")
	BotProjectForbidden      = New(40304, "BOT_PROJECT_FORBIDDEN", http.StatusForbidden, false, "Bot is not authorized to access the target project.")
	BotArchived              = New(40908, "BOT_ARCHIVED", http.StatusConflict, false, "Bot is archived and cannot be modified.")
	InvalidCursor            = New(40008, "INVALID_CURSOR", http.StatusBadRequest, false, "Invalid or tampered pagination cursor.")

	// ERR-033..ERR-038: Browser control error codes.
	TabOwnershipForbidden      = New(40305, "TAB_OWNERSHIP_FORBIDDEN", http.StatusForbidden, false, "Caller does not own the target browser tab.")
	BrowserDriverError         = New(50201, "BROWSER_DRIVER_ERROR", http.StatusBadGateway, true, "Browser driver execution failed.")
	BrowserExpectedURLMismatch = New(40909, "BROWSER_EXPECTED_URL_MISMATCH", http.StatusConflict, false, "Browser tab URL does not match expected URL.")
	SecretRefResolutionFailed  = New(40009, "SECRET_REF_RESOLUTION_FAILED", http.StatusBadRequest, false, "Failed to resolve secret reference.")
	InvalidProfileID           = New(40010, "INVALID_PROFILE_ID", http.StatusBadRequest, false, "Invalid browser profile identifier.")
	BrowserHandoffActive       = New(40910, "BROWSER_HANDOFF_ACTIVE", http.StatusConflict, false, "Browser tab is currently under human handoff control.")

	// ERR-039..ERR-043: Connector error codes.
	ConnectorAdapterNotRegistered = New(40011, "CONNECTOR_ADAPTER_NOT_REGISTERED", http.StatusBadRequest, false, "Connector adapter is not registered.")
	ConnectorInvalidConfig        = New(40012, "CONNECTOR_INVALID_CONFIG", http.StatusBadRequest, false, "Connector configuration is invalid.")
	ConnectorSecretError          = New(40013, "CONNECTOR_SECRET_ERROR", http.StatusBadRequest, false, "Connector secret is missing or cannot be decrypted.")
	ConnectorStateError           = New(40911, "CONNECTOR_STATE_ERROR", http.StatusConflict, true, "Connector lifecycle state does not allow this transition.")
	DeliveryFailed                = New(50202, "DELIVERY_FAILED", http.StatusBadGateway, true, "Outbound connector delivery failed.")

	// ERR-044..ERR-048: GitHub integration error codes.
	GitHubValidationError         = New(40014, "GITHUB_VALIDATION_ERROR", http.StatusBadRequest, false, "Invalid GitHub parameters or repository coordinates.")
	GitHubAuthError               = New(40104, "GITHUB_AUTH_ERROR", http.StatusUnauthorized, false, "GitHub authentication is missing or expired.")
	GitHubWebhookSignatureInvalid = New(40105, "GITHUB_WEBHOOK_SIGNATURE_INVALID", http.StatusUnauthorized, false, "GitHub webhook HMAC signature verification failed.")
	GitHubForbiddenOperation      = New(40306, "GITHUB_FORBIDDEN_OPERATION", http.StatusForbidden, false, "GitHub operation is forbidden by policy.")
	GitHubRateLimited             = New(42902, "GITHUB_RATE_LIMITED", http.StatusTooManyRequests, true, "GitHub API rate limit exceeded.")

	// ERR-049..ERR-054: Harness and HostBridge error codes.
	HarnessAuthRequired        = New(40106, "HARNESS_AUTH_REQUIRED", http.StatusUnauthorized, false, "External harness requires authentication.")
	HarnessQuotaExceeded       = New(42903, "HARNESS_QUOTA_EXCEEDED", http.StatusTooManyRequests, true, "External harness quota exceeded.")
	HarnessTosSuspended        = New(40307, "HARNESS_TOS_SUSPENDED", http.StatusForbidden, false, "External harness account is restricted by terms of service.")
	HarnessProcessError        = New(50203, "HARNESS_PROCESS_ERROR", http.StatusBadGateway, false, "External harness subprocess exited unexpectedly.")
	HarnessFullAccessForbidden = New(40308, "HARNESS_FULL_ACCESS_FORBIDDEN", http.StatusForbidden, false, "Full-access harness mode is forbidden by policy.")
	DesktopHostUnavailable     = New(50304, "DESKTOP_HOST_UNAVAILABLE", http.StatusServiceUnavailable, true, "Target execution host is offline or missing required capabilities.")

	// ERR-055..ERR-064: Inbox and work-item error codes.
	InboxAlreadyResolved      = New(40912, "INBOX_ALREADY_RESOLVED", http.StatusConflict, false, "Inbox approval item has already been resolved.")
	InboxHashMismatch         = New(40913, "INBOX_HASH_MISMATCH", http.StatusConflict, false, "Inbox confirmation hash does not match pending payload.")
	InboxInvalidPayload       = New(40015, "INBOX_INVALID_PAYLOAD", http.StatusBadRequest, false, "Invalid inbox item payload.")
	InboxInvalidResolution    = New(40016, "INBOX_INVALID_RESOLUTION", http.StatusBadRequest, false, "Invalid inbox resolution decision.")
	ItemTreeDepthExceeded     = New(40017, "ITEM_TREE_DEPTH_EXCEEDED", http.StatusBadRequest, false, "Work-item hierarchy depth limit exceeded.")
	ItemDependencyCycle       = New(40914, "ITEM_DEPENDENCY_CYCLE", http.StatusConflict, false, "Work-item dependency graph contains a cycle.")
	ItemHierarchyCycle        = New(40915, "ITEM_HIERARCHY_CYCLE", http.StatusConflict, false, "Work-item parent-child hierarchy contains a cycle.")
	WorkItemScopeForbidden    = New(40309, "WORK_ITEM_SCOPE_FORBIDDEN", http.StatusForbidden, false, "Caller is not permitted to access this work item.")
	WorkItemGateFailed        = New(40916, "WORK_ITEM_GATE_FAILED", http.StatusConflict, false, "Work-item close gate check failed.")
	WorkItemIllegalTransition = New(40917, "WORK_ITEM_ILLEGAL_TRANSITION", http.StatusConflict, false, "Work-item state transition is not permitted.")

	// ERR-065..ERR-068: Memory filesystem and tidy error codes.
	InvalidPathSegment   = New(40018, "INVALID_PATH_SEGMENT", http.StatusBadRequest, false, "Memory path segment is invalid or escapes boundary.")
	SymlinkNotAllowed    = New(40019, "SYMLINK_NOT_ALLOWED", http.StatusBadRequest, false, "Symbolic links and NTFS junctions are not allowed.")
	TidyRunStateConflict = New(40918, "TIDY_RUN_STATE_CONFLICT", http.StatusConflict, false, "Memory tidy run state conflict.")
	TidySnapshotMissing  = New(40919, "TIDY_SNAPSHOT_MISSING", http.StatusConflict, false, "Memory tidy rollback snapshot is missing.")

	// ERR-069..ERR-072: Swarm orchestration error codes.
	StaleDispatch       = New(40920, "STALE_DISPATCH", http.StatusConflict, false, "Stale dispatch rejected by fencing check.")
	SwarmScopeForbidden = New(40310, "SWARM_SCOPE_FORBIDDEN", http.StatusForbidden, false, "Cross-swarm access is forbidden.")
	SwarmTargetNotFound = New(40403, "SWARM_TARGET_NOT_FOUND", http.StatusNotFound, false, "Swarm task or bot target was not found.")
	SwarmInvalidState   = New(40921, "SWARM_INVALID_STATE", http.StatusConflict, false, "Invalid swarm task state transition.")

	// ERR-073..ERR-078: Workbench and visual evidence error codes.
	WorkbenchScopeForbidden = New(40311, "WORKBENCH_SCOPE_FORBIDDEN", http.StatusForbidden, false, "Workbench scope access is forbidden.")
	WorkbenchPathForbidden  = New(40312, "WORKBENCH_PATH_FORBIDDEN", http.StatusForbidden, false, "Workbench path escapes sandbox.")
	WorkbenchProbeFailed    = New(50204, "WORKBENCH_PROBE_FAILED", http.StatusBadGateway, true, "Workbench service port probe failed.")
	VisualInvalidRequest    = New(40020, "VISUAL_INVALID_REQUEST", http.StatusBadRequest, false, "Invalid visual artifact upload request.")
	VisualPayloadTooLarge   = New(41302, "VISUAL_PAYLOAD_TOO_LARGE", http.StatusRequestEntityTooLarge, false, "Visual artifact payload exceeds size limit.")
	VisualUnsupportedMedia  = New(41501, "VISUAL_UNSUPPORTED_MEDIA", http.StatusUnsupportedMediaType, false, "Unsupported visual artifact media type.")

	// ERR-079..ERR-082 & ERR-096: Workflow error codes.
	WorkflowInvalidSchedule        = New(42202, "WORKFLOW_INVALID_SCHEDULE", http.StatusUnprocessableEntity, false, "Invalid workflow cron expression or schedule configuration.")
	WorkflowValidationError        = New(42203, "WORKFLOW_VALIDATION_ERROR", http.StatusUnprocessableEntity, false, "Workflow definition validation failed.")
	WorkflowCLIComplianceViolation = New(42204, "WORKFLOW_CLI_COMPLIANCE_VIOLATION", http.StatusUnprocessableEntity, false, "Workflow command violates CLI compliance allowlist.")
	WorkflowOverlapSkipped         = New(40922, "WORKFLOW_OVERLAP_SKIPPED", http.StatusConflict, true, "Workflow run skipped due to active overlapping run.")
	WorkflowInvalidCursor          = New(40030, "WORKFLOW_INVALID_CURSOR", http.StatusBadRequest, false, "Invalid workflow pagination cursor.")

	// ERR-083..ERR-095: Workspace, Git, search, and code-comment error codes.
	InvalidPath          = New(40021, "INVALID_PATH", http.StatusBadRequest, false, "Invalid file path syntax.")
	InvalidWorkspacePath = New(40022, "INVALID_WORKSPACE_PATH", http.StatusBadRequest, false, "Invalid workspace root or relative path.")
	PathAccessDenied     = New(40313, "PATH_ACCESS_DENIED", http.StatusForbidden, false, "Path access denied by sandbox or security policy.")
	WorkspaceConflict    = New(40923, "WORKSPACE_CONFLICT", http.StatusConflict, false, "Workspace resource conflict.")
	WorktreeDirty        = New(40924, "WORKTREE_DIRTY", http.StatusConflict, false, "Git worktree has uncommitted changes.")
	NotAGitRepo          = New(40023, "NOT_A_GIT_REPO", http.StatusBadRequest, false, "Target path is not a valid Git repository.")
	GitError             = New(40024, "GIT_ERROR", http.StatusBadRequest, false, "Git subprocess command failed.")
	DiffStale            = New(40925, "DIFF_STALE", http.StatusConflict, false, "Diff baseline is stale; refresh and retry.")
	InvalidPathKind      = New(40025, "INVALID_PATH_KIND", http.StatusBadRequest, false, "Path kind does not match expected file or directory type.")
	FileTooLarge         = New(41303, "FILE_TOO_LARGE", http.StatusRequestEntityTooLarge, false, "File size exceeds maximum limit.")
	SearchTimeout        = New(50401, "SEARCH_TIMEOUT", http.StatusGatewayTimeout, true, "Workspace search timed out.")
	InvalidSearchQuery   = New(40026, "INVALID_SEARCH_QUERY", http.StatusBadRequest, false, "Invalid search regex or query filter.")
	InvalidCodeComment   = New(40027, "INVALID_CODE_COMMENT", http.StatusBadRequest, false, "Invalid code review comment anchor or body.")
)

// allRegisteredErrors preserves the canonical ERR-001..ERR-096 order from
// server/docs/parity-manifest.json.
var allRegisteredErrors = []ErrNo{
	InvalidRequest,
	ValidationError,
	Unauthorized,
	MissingAuth,
	PairingCodeInvalid,
	Forbidden,
	Conflict,
	PayloadTooLarge,
	RateLimited,
	ServiceUnavailable,
	InternalError,
	RevisionConflict,
	EtagConflict,
	ModelUnavailable,
	TosViolation,
	HardBlockedL3,
	IdempotencyConflict,
	RunActive,
	ServerDraining,
	ResourceNotFound,
	InvalidURI,
	MemoryNotFound,
	MemoryConflict,
	MemoryLimit,
	MemoryInvalid,
	InvalidParameter,
	InvalidBotName,
	BotNameConflict,
	BotDeletePolicyViolation,
	BotProjectForbidden,
	BotArchived,
	InvalidCursor,
	TabOwnershipForbidden,
	BrowserDriverError,
	BrowserExpectedURLMismatch,
	SecretRefResolutionFailed,
	InvalidProfileID,
	BrowserHandoffActive,
	ConnectorAdapterNotRegistered,
	ConnectorInvalidConfig,
	ConnectorSecretError,
	ConnectorStateError,
	DeliveryFailed,
	GitHubValidationError,
	GitHubAuthError,
	GitHubWebhookSignatureInvalid,
	GitHubForbiddenOperation,
	GitHubRateLimited,
	HarnessAuthRequired,
	HarnessQuotaExceeded,
	HarnessTosSuspended,
	HarnessProcessError,
	HarnessFullAccessForbidden,
	DesktopHostUnavailable,
	InboxAlreadyResolved,
	InboxHashMismatch,
	InboxInvalidPayload,
	InboxInvalidResolution,
	ItemTreeDepthExceeded,
	ItemDependencyCycle,
	ItemHierarchyCycle,
	WorkItemScopeForbidden,
	WorkItemGateFailed,
	WorkItemIllegalTransition,
	InvalidPathSegment,
	SymlinkNotAllowed,
	TidyRunStateConflict,
	TidySnapshotMissing,
	StaleDispatch,
	SwarmScopeForbidden,
	SwarmTargetNotFound,
	SwarmInvalidState,
	WorkbenchScopeForbidden,
	WorkbenchPathForbidden,
	WorkbenchProbeFailed,
	VisualInvalidRequest,
	VisualPayloadTooLarge,
	VisualUnsupportedMedia,
	WorkflowInvalidSchedule,
	WorkflowValidationError,
	WorkflowCLIComplianceViolation,
	WorkflowOverlapSkipped,
	InvalidPath,
	InvalidWorkspacePath,
	PathAccessDenied,
	WorkspaceConflict,
	WorktreeDirty,
	NotAGitRepo,
	GitError,
	DiffStale,
	InvalidPathKind,
	FileTooLarge,
	SearchTimeout,
	InvalidSearchQuery,
	InvalidCodeComment,
	WorkflowInvalidCursor,
}

var registryByKey = func() map[string]ErrNo {
	m := make(map[string]ErrNo, len(allRegisteredErrors))
	for _, e := range allRegisteredErrors {
		m[e.Key] = e
	}
	return m
}()

// Lookup resolves a canonical control-plane ErrNo by its wire string key.
func Lookup(key string) (ErrNo, bool) {
	e, ok := registryByKey[key]
	return e, ok
}

// All returns a defensive copy of all registered canonical ErrNo entries.
func All() []ErrNo {
	out := make([]ErrNo, len(allRegisteredErrors))
	copy(out, allRegisteredErrors)
	return out
}
