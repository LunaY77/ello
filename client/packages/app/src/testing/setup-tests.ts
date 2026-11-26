import '@testing-library/jest-dom/vitest';
import { cleanup } from '@testing-library/react';
import { afterEach } from 'vitest';

import { usePrefsStore } from '@/store/prefs';
import { useShellStore } from '@/store/shell';
import { useUiStore } from '@/store/ui';

// 测试之间不共享界面状态：store 是模块级单例。
afterEach(() => {
  cleanup();
  localStorage.clear();
  sessionStorage.clear();
  useUiStore.setState(useUiStore.getInitialState(), true);
  usePrefsStore.setState(usePrefsStore.getInitialState(), true);
  useShellStore.setState(useShellStore.getInitialState(), true);
});

// jsdom 缺少的浏览器 API。
if (typeof window.matchMedia !== 'function') {
  window.matchMedia = (query: string) =>
    ({
      matches: false,
      media: query,
      onchange: null,
      addEventListener: () => undefined,
      removeEventListener: () => undefined,
      dispatchEvent: () => false,
    }) as unknown as MediaQueryList;
}
if (!('ResizeObserver' in window)) {
  (window as unknown as { ResizeObserver: unknown }).ResizeObserver = class {
    observe() {}
    unobserve() {}
    disconnect() {}
  };
}
if (!('IntersectionObserver' in window)) {
  (
    window as unknown as { IntersectionObserver: unknown }
  ).IntersectionObserver = class {
    observe() {}
    unobserve() {}
    disconnect() {}
  };
}
if (typeof Element.prototype.scrollIntoView !== 'function') {
  Element.prototype.scrollIntoView = function scrollIntoView() {};
}
if (typeof Element.prototype.scrollTo !== 'function') {
  Element.prototype.scrollTo = function scrollTo() {};
}
