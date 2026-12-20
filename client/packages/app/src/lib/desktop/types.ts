import type { ElloDesktopBridge, OpenInTarget } from '@ello/desktop-contract';

export type {
  BrowserAgentCursorEvent,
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
  DesktopEventChannel,
  DesktopEventKey,
  DesktopEventMap,
  DesktopInvokeChannel,
  DesktopInvokeKey,
  DesktopInvokeMap,
  DesktopIpcChannel,
  DesktopLogLevel,
  DesktopNotificationClickEvent,
  DesktopQuitHoldPromptEvent,
  DesktopReadLocalTextFileRequest,
  DesktopReadLocalTextFileResult,
  DesktopRect,
  DesktopShellState,
  DesktopThemeSource,
  DesktopThemeState,
  DesktopTitlebarDoubleClickResult,
  DesktopUnreadBadgeRequest,
  DesktopUnreadBadgeResult,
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

declare global {
  interface Window {
    elloDesktop?: ElloDesktopBridge;
  }
}
