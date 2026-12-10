import { renderHook } from '@testing-library/react';
import { beforeEach, describe, expect, it } from 'vitest';

import { useNativeBrowserOcclusion } from './use-native-browser-occlusion';

import { getUiState } from '@/store/ui';

function resetOcclusionCount(): void {
  while (getUiState().nativeBrowserOccludedCount > 0) {
    getUiState().popNativeBrowserOcclusion();
  }
}

describe('useNativeBrowserOcclusion', () => {
  beforeEach(() => {
    resetOcclusionCount();
  });

  it('pushes immediately when initial active is true and pops automatically on unmount', () => {
    expect(getUiState().nativeBrowserOccludedCount).toBe(0);

    const { unmount } = renderHook(
      ({ active }) => {
        useNativeBrowserOcclusion(active);
      },
      { initialProps: { active: true } },
    );

    expect(getUiState().nativeBrowserOccludedCount).toBe(1);

    unmount();
    expect(getUiState().nativeBrowserOccludedCount).toBe(0);
  });

  it('keeps push/pop symmetric across repeated toggles and redundant rerenders', () => {
    const { rerender, unmount } = renderHook(
      ({ active }) => {
        useNativeBrowserOcclusion(active);
      },
      { initialProps: { active: false } },
    );

    expect(getUiState().nativeBrowserOccludedCount).toBe(0);

    // 重复 false 不应下溢
    rerender({ active: false });
    expect(getUiState().nativeBrowserOccludedCount).toBe(0);

    // false -> true 仅 push 一次
    rerender({ active: true });
    expect(getUiState().nativeBrowserOccludedCount).toBe(1);

    // 重复 true 不应重复 push
    rerender({ active: true });
    expect(getUiState().nativeBrowserOccludedCount).toBe(1);

    // true -> false 仅 pop 一次
    rerender({ active: false });
    expect(getUiState().nativeBrowserOccludedCount).toBe(0);

    // 再次打开后直接卸载应自动 pop
    rerender({ active: true });
    expect(getUiState().nativeBrowserOccludedCount).toBe(1);

    unmount();
    expect(getUiState().nativeBrowserOccludedCount).toBe(0);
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

    expect(getUiState().nativeBrowserOccludedCount).toBe(2);

    first.unmount();
    expect(getUiState().nativeBrowserOccludedCount).toBe(1);

    second.rerender({ active: false });
    expect(getUiState().nativeBrowserOccludedCount).toBe(0);
    second.unmount();
    expect(getUiState().nativeBrowserOccludedCount).toBe(0);
  });
});
