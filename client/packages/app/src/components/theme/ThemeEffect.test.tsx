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

  it('syncs theme preference (light / dark / system) to Electron nativeTheme via setThemeSource', () => {
    const setThemeSource = vi.fn((themeSource: 'system' | 'light' | 'dark') =>
      Promise.resolve({
        themeSource,
        shouldUseDarkColors: themeSource === 'dark',
        backgroundColor: themeSource === 'dark' ? '#0a0a0b' : '#ffffff',
      }),
    );
    window.elloDesktop = {
      isElectron: true,
      platform: 'darwin',
      setThemeSource,
    } as unknown as ElloDesktopBridge;

    render(<ThemeEffect />);
    expect(setThemeSource).toHaveBeenLastCalledWith('light');

    act(() => {
      getPrefsActions().setTheme('dark');
    });
    expect(setThemeSource).toHaveBeenLastCalledWith('dark');

    act(() => {
      getPrefsActions().setTheme('system');
    });
    expect(setThemeSource).toHaveBeenLastCalledWith('system');
  });

  it('syncs data-bot-floor, --bot-hue, and --bot-chroma to documentElement and zeroes chroma when disabled', () => {
    getPrefsActions().setBotFloorEnabled(true);
    getPrefsActions().setBotFloorHue(192, 0.85);

    render(<ThemeEffect />);
    expect(document.documentElement.hasAttribute('data-bot-floor')).toBe(true);
    expect(document.documentElement.style.getPropertyValue('--bot-hue')).toBe(
      '192',
    );
    expect(
      document.documentElement.style.getPropertyValue('--bot-chroma'),
    ).toBe('0.85');

    act(() => {
      getPrefsActions().setBotFloorEnabled(false);
    });
    expect(
      document.documentElement.style.getPropertyValue('--bot-chroma'),
    ).toBe('0');

    act(() => {
      getPrefsActions().setBotFloorEnabled(true);
    });
    expect(
      document.documentElement.style.getPropertyValue('--bot-chroma'),
    ).toBe('0.85');
  });
});
