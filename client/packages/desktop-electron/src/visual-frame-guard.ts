import type { ElectronWebContents } from './electron-types.js';

/** `::ello-visual` 沙箱 iframe 的 frame name 前缀，用于主进程拦截一切二次跳转。 */
export const ELLO_VISUAL_FRAME_NAME_PREFIX = 'ello-visual:';

interface ElectronFrameNavigateDetails {
  preventDefault?: () => void;
  url?: string;
  frame?: { name?: string } | null;
}

/**
 * 在 Electron 主进程监听 `will-frame-navigate`，拦截 `ello-visual:*` 沙箱 iframe 的一切二次跳转。
 * 兼容 Electron 40 事件对象签名 `(details)` 及旧式 `(event, url, ...)` 签名。
 */
export function attachElloVisualFrameGuard(
  webContents: Pick<ElectronWebContents, 'on' | 'removeListener'>,
): () => void {
  const handleWillFrameNavigate = (rawDetails: unknown) => {
    if (!rawDetails || typeof rawDetails !== 'object') return;
    const details = rawDetails as ElectronFrameNavigateDetails;
    const frameName =
      typeof details.frame?.name === 'string' ? details.frame.name : '';
    if (frameName.startsWith(ELLO_VISUAL_FRAME_NAME_PREFIX)) {
      details.preventDefault?.();
    }
  };

  webContents.on('will-frame-navigate', handleWillFrameNavigate);

  return () => {
    webContents.removeListener('will-frame-navigate', handleWillFrameNavigate);
  };
}
