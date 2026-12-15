// @vitest-environment jsdom
import { renderHook } from '@testing-library/react';
import { StrictMode } from 'react';
import { beforeEach, describe, expect, it } from 'vitest';

import { useNativeBrowserOcclusion } from './use-native-browser-occlusion';

import {
  getOverlaysActions,
  getOverlaysState,
  resetOverlaysState,
} from '@/store/overlays';

describe('useNativeBrowserOcclusion', () => {
  beforeEach(() => {
    resetOverlaysState();
  });

  it('pushes immediately when initial active is true and pops automatically on unmount', () => {
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(0);

    const { unmount } = renderHook(
      ({ active }) => {
        useNativeBrowserOcclusion(active);
      },
      { initialProps: { active: true } },
    );

    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(1);

    unmount();
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(0);
  });

  it('keeps push/pop symmetric across repeated toggles and redundant rerenders', () => {
    const { rerender, unmount } = renderHook(
      ({ active }) => {
        useNativeBrowserOcclusion(active);
      },
      { initialProps: { active: false } },
    );

    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(0);

    // 重复 false 不应下溢
    rerender({ active: false });
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(0);

    // false -> true 仅 push 一次
    rerender({ active: true });
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(1);

    // 重复 true 不应重复 push
    rerender({ active: true });
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(1);

    // true -> false 仅 pop 一次
    rerender({ active: false });
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(0);

    // 再次打开后直接卸载应自动 pop
    rerender({ active: true });
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(1);

    unmount();
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(0);
  });

  it('stays symmetric under React.StrictMode double-mount and cleanup cycle', () => {
    const { rerender, unmount } = renderHook(
      ({ active }) => {
        useNativeBrowserOcclusion(active);
      },
      { initialProps: { active: true }, wrapper: StrictMode },
    );

    // StrictMode 经历 mount -> cleanup -> remount 后，引用计数仍应严格为 1
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(1);

    rerender({ active: false });
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(0);

    rerender({ active: true });
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(1);

    unmount();
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(0);
    // 防御性再 pop 不得下溢
    getOverlaysActions().popNativeBrowserOcclusion();
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(0);
  });

  it('tracks concurrent overlays independently without interfering with each other', () => {
    const first = renderHook(
      ({ active }) => {
        useNativeBrowserOcclusion(active);
      },
      { initialProps: { active: true } },
    );
    const second = renderHook(
      ({ active }) => {
        useNativeBrowserOcclusion(active);
      },
      { initialProps: { active: true } },
    );

    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(2);

    first.unmount();
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(1);

    second.rerender({ active: false });
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(0);
    second.unmount();
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(0);
  });
});
