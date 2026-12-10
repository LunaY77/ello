import { useEffect, useRef } from 'react';

import { getOverlaysActions } from '@/store/overlays';

/**
 * 统一维护 Electron 原生 `WebContentsView` 遮罩避让计数（`nativeBrowserOccludedCount`）。
 *
 * 生命周期约定：
 * - 通过 `occludedRef` 记录当前 Hook 实例是否持有一次遮罩引用，严格保证 `push` / `pop` 一一对称；
 * - 重复传入相同的 `active` 值（包括 `true -> true` 或 `false -> false` 重渲染）不会造成计数漂移；
 * - 若组件在 `active === true` 时卸载（或 React StrictMode 模拟卸载），cleanup 会自动 `pop`，
 *   杜绝因遗漏清理导致 Electron 原生浏览器视图永久不可见。
 */
export function useNativeBrowserOcclusion(active: boolean): void {
  const occludedRef = useRef(false);

  useEffect(() => {
    if (active && !occludedRef.current) {
      occludedRef.current = true;
      getOverlaysActions().pushNativeBrowserOcclusion();
    } else if (!active && occludedRef.current) {
      occludedRef.current = false;
      getOverlaysActions().popNativeBrowserOcclusion();
    }
  }, [active]);

  useEffect(() => {
    return () => {
      if (occludedRef.current) {
        occludedRef.current = false;
        getOverlaysActions().popNativeBrowserOcclusion();
      }
    };
  }, []);
}
