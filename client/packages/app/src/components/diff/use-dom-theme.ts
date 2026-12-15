import { useSyncExternalStore } from 'react';

function readDomTheme(): 'light' | 'dark' {
  if (typeof document === 'undefined') return 'light';
  return document.documentElement.classList.contains('dark') ? 'dark' : 'light';
}

function subscribeDomTheme(onStoreChange: () => void): () => void {
  if (
    typeof document === 'undefined' ||
    typeof MutationObserver === 'undefined'
  ) {
    return () => undefined;
  }
  const observer = new MutationObserver(() => {
    onStoreChange();
  });
  observer.observe(document.documentElement, {
    attributes: true,
    attributeFilter: ['class'],
  });
  return () => {
    observer.disconnect();
  };
}

/**
 * 实时订阅 `document.documentElement.classList.contains('dark')`：
 * 同时兼容应用内 `ThemeEffect` 与 Storybook `verify-storybook` 同页亮暗切换，
 * 保证 `@pierre/diffs` Shadow DOM 与 Shiki 主题 0 延迟同步。
 */
export function useDomTheme(): 'light' | 'dark' {
  return useSyncExternalStore(subscribeDomTheme, readDomTheme, () => 'light');
}
