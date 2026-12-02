import { desktopOpenExternalUrl } from './desktop';

/** 桌面版用系统浏览器打开；Web 版以新标签页打开（noopener）。只接受 http(s)。 */
export async function openLink(url: string): Promise<void> {
  await desktopOpenExternalUrl(url);
}
