import {
  act,
  fireEvent,
  render,
  screen,
  waitFor,
} from '@testing-library/react';
import { useLayoutEffect, type ReactNode } from 'react';
import { afterEach, describe, expect, it, vi } from 'vitest';

import {
  buildElloVisualDocument,
  generateRandomHex,
} from './ello-visual-security';
import { ElloVisualCard } from './ElloVisualCard';
import { HtmlCodeBlockPreview } from './HtmlCodeBlockPreview';

import { ConnectionProvider } from '@/features/connection';
import { getPrefsActions } from '@/store/prefs';
import { createTestShell } from '@/testing/RenderWithProviders';

interface ThemeMessagePayload {
  type: string;
  channel: string;
  dark: boolean;
  vars: Record<string, string>;
}

function TestWrapper({ children }: { children: ReactNode }) {
  const shell = createTestShell();
  return (
    <ConnectionProvider
      credentials={shell.credentials}
      shellOptions={shell.shellOptions}
    >
      {children}
    </ConnectionProvider>
  );
}

/** 模拟 Storybook ThemeRoot / 应用 ThemeEffect：在 useLayoutEffect 才切入 .dark。 */
function DeferredDarkThemeRoot({
  dark,
  children,
}: {
  dark: boolean;
  children: ReactNode;
}) {
  useLayoutEffect(() => {
    document.documentElement.classList.toggle('dark', dark);
  }, [dark]);
  return <>{children}</>;
}

describe('ElloVisualCard theme sync, source verification & security hardening', () => {
  afterEach(() => {
    document.documentElement.classList.remove('dark');
    document.documentElement.style.removeProperty('--card');
    document.documentElement.style.removeProperty('--foreground');
    getPrefsActions().setLocale('zh-CN');
  });

  it('pushes dark theme via postMessage on load, ready handshake, MutationObserver, and rejects spoofed message sources', async () => {
    // 初始 render 阶段 documentElement 尚未挂载 .dark（复现 ThemeRoot useLayoutEffect 晚于 useMemo 竞态）
    document.documentElement.classList.remove('dark');
    document.documentElement.style.setProperty('--card', '#141416');
    document.documentElement.style.setProperty('--foreground', '#ededef');

    render(
      <TestWrapper>
        <DeferredDarkThemeRoot dark>
          <ElloVisualCard
            file="extremely_long_visual_card_filename_2026.html"
            title="延迟对比"
            htmlOverride="<!doctype html><html><head></head><body><p>Chart</p></body></html>"
          />
        </DeferredDarkThemeRoot>
      </TestWrapper>,
    );

    const iframe = screen.getByTitle<HTMLIFrameElement>('延迟对比');
    const channelMatch = /^ello-visual:([0-9a-f]+)$/.exec(
      iframe.getAttribute('name') ?? '',
    );
    expect(channelMatch?.[1]).toBeTruthy();
    const channel = channelMatch?.[1] ?? '';

    const postMessageSpy =
      vi.fn<(message: ThemeMessagePayload, targetOrigin: string) => void>();
    const fakeIframeWindow = {
      postMessage: postMessageSpy,
    } as unknown as Window;
    Object.defineProperty(iframe, 'contentWindow', {
      configurable: true,
      value: fakeIframeWindow,
    });

    // 1. iframe onLoad 主动推送最新暗黑主题，覆盖首帧亮色 srcDoc
    fireEvent.load(iframe);
    const loadCall = postMessageSpy.mock.calls.at(-1);
    expect(loadCall?.[1]).toBe('*');
    expect(loadCall?.[0].type).toBe('ello-visual:theme');
    expect(loadCall?.[0].channel).toBe(channel);
    expect(loadCall?.[0].dark).toBe(true);
    expect(loadCall?.[0].vars['--card']).toBe('#141416');
    expect(loadCall?.[0].vars['--foreground']).toBe('#ededef');

    // 2. 伪造来源（event.source !== iframe.contentWindow）的消息即使 channel 匹配也必须被拒绝
    postMessageSpy.mockClear();
    act(() => {
      window.dispatchEvent(
        new MessageEvent('message', {
          data: { type: 'ello-visual:height', channel, height: 999 },
          source: window,
        }),
      );
    });
    expect(iframe.style.height).not.toBe('999px');

    // 3. 合法来源（event.source === iframe.contentWindow）的 ready 握手与高度上报生效
    act(() => {
      window.dispatchEvent(
        new MessageEvent('message', {
          data: { type: 'ello-visual:ready', channel },
          source: fakeIframeWindow,
        }),
      );
      window.dispatchEvent(
        new MessageEvent('message', {
          data: { type: 'ello-visual:height', channel, height: 108 },
          source: fakeIframeWindow,
        }),
      );
    });
    expect(postMessageSpy.mock.calls.at(-1)?.[0].dark).toBe(true);
    expect(iframe.style.height).toBe('108px');

    // 4. 运行期切回浅色模式，MutationObserver 实时推送 dark: false
    postMessageSpy.mockClear();
    act(() => {
      document.documentElement.classList.remove('dark');
    });
    await waitFor(() => {
      expect(postMessageSpy.mock.calls.at(-1)?.[0].dark).toBe(false);
    });

    // 5. 底栏窄宽防挤压：标题 flex-1 truncate，文件名限宽 max-w-[40%] truncate
    const titleSpan = screen.getByText('延迟对比');
    const fileSpan = screen.getByText(
      'extremely_long_visual_card_filename_2026.html',
    );
    expect(titleSpan.className).toContain('flex-1');
    expect(titleSpan.className).toContain('truncate');
    expect(fileSpan.className).toContain('max-w-[40%]');
    expect(fileSpan.className).toContain('truncate');
  });

  it('pushes latest dark theme immediately upon MutationObserver effect mount', () => {
    document.documentElement.classList.add('dark');
    const postMessageSpy =
      vi.fn<(message: ThemeMessagePayload, targetOrigin: string) => void>();
    const originalDescriptor = Object.getOwnPropertyDescriptor(
      HTMLIFrameElement.prototype,
      'contentWindow',
    );

    Object.defineProperty(HTMLIFrameElement.prototype, 'contentWindow', {
      configurable: true,
      get: () => ({ postMessage: postMessageSpy }),
    });

    try {
      render(
        <TestWrapper>
          <ElloVisualCard
            file="boot-sync.html"
            title="首帧同步"
            htmlOverride="<div>OK</div>"
          />
        </TestWrapper>,
      );

      expect(postMessageSpy.mock.calls.at(-1)?.[0].type).toBe(
        'ello-visual:theme',
      );
      expect(postMessageSpy.mock.calls.at(-1)?.[0].dark).toBe(true);
    } finally {
      if (originalDescriptor) {
        Object.defineProperty(
          HTMLIFrameElement.prototype,
          'contentWindow',
          originalDescriptor,
        );
      }
    }
  });

  it('measures real content bounding box instead of viewport-inflated scrollHeight and fails closed without crypto', () => {
    const doc = buildElloVisualDocument({
      html: '<!doctype html><html><head></head><body><div>Short card</div></body></html>',
      channel: 'chan-height',
      hasLocalImages: false,
      dark: true,
      themeVars: { '--card': '#141416' },
      bootstrapNonce: 'a'.repeat(32),
    });
    expect(doc).toContain('measureContentHeight');
    expect(doc).not.toContain('documentElement.scrollHeight');

    vi.stubGlobal('crypto', undefined);
    try {
      expect(() => generateRandomHex(8)).toThrow(/crypto\.getRandomValues/i);
    } finally {
      vi.unstubAllGlobals();
    }
  });

  it('renders bilingual labels in HtmlCodeBlockPreview for ZH and EN locales', () => {
    getPrefsActions().setLocale('zh-CN');
    const { rerender } = render(
      <TestWrapper>
        <HtmlCodeBlockPreview codeText="<!doctype html><h1>Hi</h1>">
          <pre>code</pre>
        </HtmlCodeBlockPreview>
      </TestWrapper>,
    );
    expect(screen.getByTestId('html-block-tab-code')).toHaveTextContent('源码');
    expect(screen.getByTestId('html-block-tab-preview')).toHaveTextContent(
      '预览',
    );

    act(() => {
      getPrefsActions().setLocale('en');
    });
    rerender(
      <TestWrapper>
        <HtmlCodeBlockPreview codeText="<!doctype html><h1>Hi</h1>">
          <pre>code</pre>
        </HtmlCodeBlockPreview>
      </TestWrapper>,
    );
    expect(screen.getByTestId('html-block-tab-code')).toHaveTextContent(
      'Source',
    );
    expect(screen.getByTestId('html-block-tab-preview')).toHaveTextContent(
      'Preview',
    );
  });
});
