import { useEffect, useState } from 'react';

const FULLSCREEN_MEDIA = '(display-mode: fullscreen)';

function readIsFullscreen(): boolean {
  if (typeof document !== 'undefined' && document.fullscreenElement !== null) {
    return true;
  }
  if (typeof matchMedia === 'function') {
    return matchMedia(FULLSCREEN_MEDIA).matches;
  }
  return false;
}

/**
 * 严格门控 macOS Electron 红绿灯安全区：
 * `isElectron && platform === 'darwin' && !isFullscreen`。
 * Storybook 可传 `simulateMacTrafficLights` 显式模拟。
 */
export function useMacTrafficLightInset(
  simulateMacTrafficLights?: boolean,
): boolean {
  const [isFullscreen, setIsFullscreen] = useState(readIsFullscreen);

  useEffect(() => {
    if (typeof simulateMacTrafficLights === 'boolean') return;
    const update = () => {
      setIsFullscreen(readIsFullscreen());
    };
    document.addEventListener('fullscreenchange', update);
    const mq =
      typeof matchMedia === 'function' ? matchMedia(FULLSCREEN_MEDIA) : null;
    mq?.addEventListener('change', update);
    return () => {
      document.removeEventListener('fullscreenchange', update);
      mq?.removeEventListener('change', update);
    };
  }, [simulateMacTrafficLights]);

  if (typeof simulateMacTrafficLights === 'boolean') {
    return simulateMacTrafficLights;
  }

  const desktop =
    typeof window !== 'undefined' ? window.elloDesktop : undefined;
  const isElectron = Boolean(desktop?.isElectron);
  const platform = desktop?.platform ?? '';
  return isElectron && platform === 'darwin' && !isFullscreen;
}
