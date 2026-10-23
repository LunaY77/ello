import { isDesktop } from './platform';
import { openExternal } from './tauri';

/** 桌面版用系统浏览器打开；Web 版以新标签页打开（noopener）。只接受 http(s)。 */
export async function openLink(url: string): Promise<void> {
  if (!/^https?:\/\//i.test(url)) return;
  if (isDesktop()) {
    await openExternal(url);
    return;
  }
  window.open(url, '_blank', 'noopener,noreferrer');
}
