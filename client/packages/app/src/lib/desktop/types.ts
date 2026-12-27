import type {
  BrowserHandoffEvent,
  ElloDesktopBridge,
  OpenInTarget,
} from '@ello/desktop-contract';

export type {
  BrowserAgentCursorEvent,
  BrowserCaptureFreezeFrameResult,
  BrowserCreateTabOptions,
  BrowserElementCommentDeletedEvent,
  BrowserElementCommentEvent,
  BrowserElementCommentUpdatedEvent,
  BrowserHandoffEvent,
  BrowserHandoffReason,
  BrowserInspectLabels,
  BrowserScreenshotRect,
  BrowserScreenshotResult,
  BrowserSyncedCommentPin,
  BrowserTabBounds,
  BrowserTabLoadError,
  BrowserTabSnapshot,
  DesktopBrowserDownloadDecision,
  DesktopDeepLinkEvent,
  DesktopEventChannel,
  DesktopEventKey,
  DesktopEventMap,
  DesktopInvokeChannel,
  DesktopInvokeKey,
  DesktopInvokeMap,
  DesktopIpcChannel,
  DesktopLocale,
  DesktopLogLevel,
  DesktopNotificationClickEvent,
  DesktopQuitHoldPromptEvent,
  DesktopReadLocalTextFileRequest,
  DesktopReadLocalTextFileResult,
  DesktopRect,
  DesktopResolveBrowserDownloadResult,
  DesktopThemeSource,
  DesktopThemeState,
  DesktopTitlebarDoubleClickResult,
  DesktopUnreadBadgeRequest,
  DesktopUnreadBadgeResult,
  DesktopUpdateStatus,
  DesktopWindowFocusResult,
  ElloDesktopBridge,
  OpenInTarget,
  ProxyHttpRequest,
  ProxyHttpResponse,
  ProxySseEventPayload,
  ProxySseRequest,
  ProxySseStartResponse,
  ProxyTokenSource,
} from '@ello/desktop-contract';

export type OpenInOutcome =
  | {
      ok: true;
      mode: 'desktop' | 'clipboard';
      target: OpenInTarget;
      path: string;
    }
  | {
      ok: false;
      error: string;
    };

export interface BrowserProfile {
  id: string;
  name: string;
  partitionKey: string;
  isDefault?: boolean;
}

export interface BrowserDevServer {
  port: number;
  host: string;
  url: string;
  processName: string;
  worktreeId?: string;
}

/** 浏览器人工接管与 Agent 触发文件下载的跨端归属元数据（不改动冻结的 `@ello/desktop-contract`）。 */
export interface BrowserHandoffAttribution {
  category?: string | null;
  reason_label?: string | null;
  trigger_action?: string | null;
  trigger_selector?: string | null;
  initiated_by_bot_id?: string | null;
  initiated_by_bot_name?: string | null;
  domain?: string | null;
  filename?: string | null;
  size_bytes?: number | null;
  download_id?: string | null;
}

/** 携带可选来源归属与下载元数据的浏览器接管事件。 */
export type AttributedBrowserHandoffEvent = BrowserHandoffEvent &
  BrowserHandoffAttribution;

declare global {
  interface Window {
    elloDesktop?: ElloDesktopBridge;
  }
}
