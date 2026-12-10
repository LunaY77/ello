/**
 * Electron `sandbox: true` Preload 源码入口（经 `scripts/finalize-preload.mjs` 内联 `@ello/desktop-contract`
 * 为零外链单文件产物 `dist/preload-entry.cjs`，运行时仅保留唯一 `require('electron')`）。
 */
import { createElloDesktopBridge } from '@ello/desktop-contract';
import { contextBridge, ipcRenderer, webFrame } from 'electron';

const api = createElloDesktopBridge({
  ipcRenderer,
  platform: process.platform,
  webFrame,
});

contextBridge.exposeInMainWorld('elloDesktop', api);
