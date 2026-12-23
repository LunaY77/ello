import {
  MAX_ZOOM_FACTOR,
  MIN_ZOOM_FACTOR,
  clampZoomFactor,
  createElloDesktopBridge,
  type BrowserAgentCursorEvent,
  type BrowserCaptureFreezeFrameResult,
  type BrowserHandoffEvent,
  type ElloDesktopBridge,
} from '@ello/desktop-contract';

import type {
  ElectronContextBridge,
  ElectronIpcRenderer,
  ElectronWebFrame,
} from './electron-types.js';

export type DesktopAgentCursorPayload = BrowserAgentCursorEvent;
export type DesktopHandoffPayload = BrowserHandoffEvent;
export type ElloDesktopPreloadApi = ElloDesktopBridge;
export type { BrowserCaptureFreezeFrameResult };

export { MAX_ZOOM_FACTOR, MIN_ZOOM_FACTOR, clampZoomFactor };

/** 基于共享 `@ello/desktop-contract` 构造冻结的 `window.elloDesktop` 桥接对象。 */
export function createPreloadApi(
  ipcRenderer: ElectronIpcRenderer,
  platform: string = process.platform,
  webFrame?: ElectronWebFrame,
): Required<ElloDesktopPreloadApi> {
  return createElloDesktopBridge({
    ipcRenderer,
    platform,
    webFrame,
  });
}

/** 在 Electron Preload 隔离世界中向渲染器注册 `window.elloDesktop`。 */
export function exposeDesktopBridge(
  contextBridge: ElectronContextBridge,
  ipcRenderer: ElectronIpcRenderer,
  platform: string = process.platform,
  webFrame?: ElectronWebFrame,
): Required<ElloDesktopPreloadApi> {
  const api = createPreloadApi(ipcRenderer, platform, webFrame);
  contextBridge.exposeInMainWorld('elloDesktop', api);
  return api;
}
