import { act, render } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import { ThemeEffect } from './ThemeEffect';

import type { ElloDesktopBridge } from '@/lib/desktop';
import { getPrefsActions } from '@/store/prefs';

describe('ThemeEffect', () => {
  beforeEach(() => {
    delete window.elloDesktop;
    document.documentElement.style.removeProperty('font-size');
    getPrefsActions().setFontSize(14);
    getPrefsActions().setLocale('zh-CN');
    getPrefsActions().setTheme('light');
  });

  afterEach(() => {
    delete window.elloDesktop;
    document.documentElement.style.removeProperty('font-size');
  });

  it('calls Electron setZoomFactor(fontSize / 14) across 12-18px without double-scaling root font-size', () => {
    const setZoomFactor = vi.fn((factor: number) =>
      Math.min(1.5, Math.max(0.75, factor)),
    );
    window.elloDesktop = {
      isElectron: true,
      platform: 'darwin',
      setZoomFactor,
    } as unknown as ElloDesktopBridge;

    render(<ThemeEffect />);
    expect(setZoomFactor).toHaveBeenLastCalledWith(1);
    expect(document.documentElement.style.fontSize).toBe('');

    act(() => {
      getPrefsActions().setFontSize(18);
    });
    expect(setZoomFactor).toHaveBeenLastCalledWith(18 / 14);
    expect(document.documentElement.style.fontSize).toBe('');

    act(() => {
      getPrefsActions().setFontSize(12);
    });
    expect(setZoomFactor).toHaveBeenLastCalledWith(12 / 14);
    expect(document.documentElement.style.fontSize).toBe('');
  });

  it('clears inline root font-size in pure Web mode', () => {
    document.documentElement.style.fontSize = '16px';
    render(<ThemeEffect />);
    expect(document.documentElement.style.fontSize).toBe('');
  });

  it('syncs locale to documentElement.lang and Electron desktop bridge', () => {
    const setLocale = vi.fn((locale: 'zh-CN' | 'en') =>
      Promise.resolve({ locale }),
    );
    window.elloDesktop = {
      isElectron: true,
      platform: 'darwin',
      setLocale,
    } as unknown as ElloDesktopBridge;

    render(<ThemeEffect />);
    expect(document.documentElement.lang).toBe('zh-CN');
    expect(setLocale).toHaveBeenLastCalledWith('zh-CN');

    act(() => {
      getPrefsActions().setLocale('en');
    });
    expect(document.documentElement.lang).toBe('en');
    expect(setLocale).toHaveBeenLastCalledWith('en');
  });
});
