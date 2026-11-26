import { useSyncExternalStore } from 'react';

import { usePrefsStore } from '@/store/prefs';

const DARK_QUERY = '(prefers-color-scheme: dark)';

function systemDark(): boolean {
  return typeof matchMedia === 'function' && matchMedia(DARK_QUERY).matches;
}

function subscribeSystem(listener: () => void): () => void {
  if (typeof matchMedia !== 'function') return () => undefined;
  const query = matchMedia(DARK_QUERY);
  query.addEventListener('change', listener);
  return () => {
    query.removeEventListener('change', listener);
  };
}

/** 生效主题：偏好为“跟随系统”时取系统设置。 */
export function useResolvedTheme(): 'light' | 'dark' {
  const theme = usePrefsStore((state) => state.theme);
  const dark = useSyncExternalStore(subscribeSystem, systemDark, () => false);
  return theme === 'system' ? (dark ? 'dark' : 'light') : theme;
}
