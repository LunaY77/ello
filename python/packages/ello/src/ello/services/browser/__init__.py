# pyright: strict
"""浏览器能力包：直接复用 `vercel-labs/agent-browser`、PageLedger、人工接管与内聚仓储。"""

from __future__ import annotations

from .devtools_mcp import (
    READONLY_DEVTOOLS_TOOLS,
    DevToolsMcpConfig,
    build_chrome_devtools_mcp_config,
    redact_cdp_ws_url,
)
from .driver import (
    AgentBrowserDriver,
    AsyncSubprocessCommandRunner,
    CommandRunner,
    DriverBatchStepOutput,
    DriverOutput,
    SubprocessResult,
    driver_output_to_effects,
)
from .errors import (
    BrowserDriverError,
    BrowserDriverUnavailableError,
    BrowserHandoffActiveError,
    BrowserServiceError,
    ExpectUrlMismatchError,
    InvalidProfileIdError,
    SecretResolutionError,
    TabOwnershipError,
)
from .handoff import HANDOFF_CATEGORIES, HandoffDetector, extract_origin
from .headless_pool import HeadlessBrowserPool, HeadlessBrowserPoolConfig, validate_profile_dir_id
from .ledger import PageLedger, PageLedgerEntry
from .models import (
    BrowserActionEffects,
    BrowserActionKind,
    BrowserActionRequest,
    BrowserActionResult,
    BrowserBatchRequest,
    BrowserBatchResult,
    BrowserBatchStepResult,
    BrowserExecutionContext,
    BrowserProfileView,
    BrowserSnapshotResult,
    BrowserTabView,
    CursorPosition,
    HandoffCategory,
    HandoffDetection,
    RealtimeHandoffReason,
    reject_browser_page_id,
    validate_browser_tab_id,
    validate_opened_by,
)
from .repository import (
    BrowserProfileRepository,
    BrowserTabRepository,
    PageAnnotationRepository,
)
from .service import BrowserService, HandoffResumedHook
from .snapshot import (
    FIXED_PASSWORD_MASK,
    SnapshotDeltaTracker,
    SnapshotDiff,
    compact_snapshot_text,
    normalize_password_masks,
)

__all__ = [
    "FIXED_PASSWORD_MASK",
    "HANDOFF_CATEGORIES",
    "READONLY_DEVTOOLS_TOOLS",
    "AgentBrowserDriver",
    "AsyncSubprocessCommandRunner",
    "BrowserActionEffects",
    "BrowserActionKind",
    "BrowserActionRequest",
    "BrowserActionResult",
    "BrowserBatchRequest",
    "BrowserBatchResult",
    "BrowserBatchStepResult",
    "BrowserDriverError",
    "BrowserDriverUnavailableError",
    "BrowserExecutionContext",
    "BrowserHandoffActiveError",
    "BrowserProfileRepository",
    "BrowserProfileView",
    "BrowserService",
    "BrowserServiceError",
    "BrowserSnapshotResult",
    "BrowserTabRepository",
    "BrowserTabView",
    "CommandRunner",
    "CursorPosition",
    "DevToolsMcpConfig",
    "DriverBatchStepOutput",
    "DriverOutput",
    "ExpectUrlMismatchError",
    "HandoffCategory",
    "HandoffDetection",
    "HandoffDetector",
    "HandoffResumedHook",
    "HeadlessBrowserPool",
    "HeadlessBrowserPoolConfig",
    "InvalidProfileIdError",
    "PageAnnotationRepository",
    "PageLedger",
    "PageLedgerEntry",
    "RealtimeHandoffReason",
    "SecretResolutionError",
    "SnapshotDeltaTracker",
    "SnapshotDiff",
    "SubprocessResult",
    "TabOwnershipError",
    "build_chrome_devtools_mcp_config",
    "compact_snapshot_text",
    "driver_output_to_effects",
    "extract_origin",
    "normalize_password_masks",
    "redact_cdp_ws_url",
    "reject_browser_page_id",
    "validate_browser_tab_id",
    "validate_opened_by",
    "validate_profile_dir_id",
]
