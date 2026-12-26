import {
  act,
  fireEvent,
  render,
  screen,
  waitFor,
} from '@testing-library/react';
import { type ReactNode } from 'react';
import { afterEach, describe, expect, it, vi } from 'vitest';

import { parseSimpleMermaidFlow } from './markdown-preview-helpers';
import { MarkdownRichPreview } from './MarkdownRichPreview';

import { ConnectionProvider } from '@/features/connection';
import { getPrefsActions } from '@/store/prefs';
import { FakeBackend } from '@/testing/fake-backend';
import {
  createTestShell,
  renderWithProviders,
} from '@/testing/RenderWithProviders';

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

describe('parseSimpleMermaidFlow & MarkdownRichPreview', () => {
  afterEach(() => {
    vi.unstubAllGlobals();
    getPrefsActions().setLocale('zh-CN');
  });

  it('parses labels with spaces without leaking prefix IDs and preserves edges across bare ID references', () => {
    const parsed = parseSimpleMermaidFlow(`flowchart LR
  Agent[Agent CLI] --> Bridge[Internal Bridge]
  Bridge --> SSE[RealtimeHub SSE]
  SSE --> Workbench[Bot Spaces v2]`);

    expect(parsed.nodes).toEqual([
      { id: 'Agent', label: 'Agent CLI' },
      { id: 'Bridge', label: 'Internal Bridge' },
      { id: 'SSE', label: 'RealtimeHub SSE' },
      { id: 'Workbench', label: 'Bot Spaces v2' },
    ]);
    expect(parsed.edges).toEqual([
      { from: 'Agent', to: 'Bridge' },
      { from: 'Bridge', to: 'SSE' },
      { from: 'SSE', to: 'Workbench' },
    ]);
  });

  it('handles quoted parenthesized labels, chained edges, edge labels, and alternate shapes', () => {
    const parsed = parseSimpleMermaidFlow(`flowchart TD
  %% comment line
  start_node["Quoted (info)"] -->|init| mid_node;
  mid_node(Round Step) -- HTTP --> end_node{Final Decision} --> done((Done))`);

    expect(parsed.nodes).toEqual([
      { id: 'start_node', label: 'Quoted (info)' },
      { id: 'mid_node', label: 'Round Step' },
      { id: 'end_node', label: 'Final Decision' },
      { id: 'done', label: 'Done' },
    ]);
    expect(parsed.edges).toEqual([
      { from: 'start_node', to: 'mid_node', label: 'init' },
      { from: 'mid_node', to: 'end_node', label: 'HTTP' },
      { from: 'end_node', to: 'done' },
    ]);
  });

  it('renders unbroken SVG chain, injects deterministic heading IDs, and jumps smoothly on TOC click', () => {
    const md = `# 架构总览

\`\`\`mermaid
flowchart LR
  Agent[Agent CLI] --> Bridge[Internal Bridge]
  Bridge --> SSE[RealtimeHub SSE]
  SSE --> Workbench[Bot Spaces v2]
\`\`\`

## 焦点礼仪

内容说明
`;

    render(
      <TestWrapper>
        <MarkdownRichPreview
          filePath="docs/arch.md"
          contentOverride={md}
          viewMode="preview"
          onViewModeChange={() => undefined}
        />
      </TestWrapper>,
    );

    const svg = screen.getByRole('img', { name: 'Mermaid diagram' });
    const nodeGroups = svg.querySelectorAll('[data-mermaid-node-id]');
    expect(nodeGroups).toHaveLength(4);
    expect(
      Array.from(nodeGroups).map((g) => g.querySelector('text')?.textContent),
    ).toEqual([
      'Agent CLI',
      'Internal Bridge',
      'RealtimeHub SSE',
      'Bot Spaces v2',
    ]);

    const edgeGroups = svg.querySelectorAll('[data-mermaid-edge]');
    expect(
      Array.from(edgeGroups).map((g) => g.getAttribute('data-mermaid-edge')),
    ).toEqual(['Agent->Bridge', 'Bridge->SSE', 'SSE->Workbench']);

    // 标题已注入确定性 id，点击 TOC 按钮真实触发平滑滚动跳转
    const targetHeading = screen.getByRole('heading', { name: '焦点礼仪' });
    expect(targetHeading.id).toBe('焦点礼仪');
    const scrollIntoViewSpy = vi.fn();
    targetHeading.scrollIntoView = scrollIntoViewSpy;

    const tocButton = screen.getByRole('button', { name: '焦点礼仪' });
    fireEvent.click(tocButton);
    expect(scrollIntoViewSpy).toHaveBeenCalledWith({
      behavior: 'smooth',
      block: 'start',
    });
  });

  it('collapses TOC by default under < 560px narrow split and opens as non-squeezing overlay', () => {
    let resizeCallback: ResizeObserverCallback | null = null;
    class FakeResizeObserver implements ResizeObserver {
      constructor(cb: ResizeObserverCallback) {
        resizeCallback = cb;
      }
      observe() {
        // Trigger narrow width < 560px immediately in test below
      }
      unobserve() {}
      disconnect() {}
    }
    vi.stubGlobal('ResizeObserver', FakeResizeObserver);

    render(
      <TestWrapper>
        <MarkdownRichPreview
          filePath="docs/narrow.md"
          contentOverride={`# Narrow Heading\n\n## Section A`}
          viewMode="preview"
          onViewModeChange={() => undefined}
        />
      </TestWrapper>,
    );

    act(() => {
      resizeCallback?.(
        [
          {
            contentRect: { width: 380 } as DOMRectReadOnly,
          } as ResizeObserverEntry,
        ],
        {} as ResizeObserver,
      );
    });

    // < 560px 默认折叠 TOC
    expect(screen.queryByTestId('markdown-toc')).not.toBeInTheDocument();

    // 展开后走浮层模式（不挤压正文宽度）
    fireEvent.click(screen.getByRole('button', { name: '切换大纲目录' }));
    const toc = screen.getByTestId('markdown-toc');
    expect(toc.getAttribute('data-toc-layout')).toBe('overlay');
  });

  it('UAT #1: opens Mermaid fullscreen dialog at near-full viewport with zoom controls', async () => {
    render(
      <TestWrapper>
        <MarkdownRichPreview
          worktreeId={null}
          filePath="docs/arch.md"
          viewMode="preview"
          onViewModeChange={() => undefined}
          contentOverride={[
            '# 架构图',
            '',
            '```mermaid',
            'graph LR',
            '  Agent[Agent CLI] --> Bridge[Internal Bridge]',
            '  Bridge --> Kernel[Ello Kernel]',
            '```',
          ].join('\n')}
        />
      </TestWrapper>,
    );

    fireEvent.click(screen.getByRole('button', { name: '全屏查看图表' }));
    const dialog = await screen.findByTestId('mermaid-fullscreen-dialog');
    expect(dialog.className).toContain('w-[calc(100vw-32px)]');
    expect(dialog.className).toContain('h-[calc(100vh-32px)]');
    expect(dialog.textContent).toContain('100%');
  });

  it('distinguishes all 4 remote states: loading, missing worktreeId, request error with retry, and genuinely empty file', async () => {
    // 1) Missing worktreeId + no contentOverride -> explicit unbound workspace message (NOT "文档为空")
    const unboundView = renderWithProviders(
      <MarkdownRichPreview
        worktreeId={null}
        filePath="AGENTS.md"
        viewMode="preview"
        onViewModeChange={() => undefined}
      />,
      { shell: createTestShell() },
    );
    expect(
      screen.getByTestId('markdown-preview-no-workspace'),
    ).toHaveTextContent('未绑定工作区');
    expect(screen.queryByTestId('markdown-preview-empty')).toBeNull();
    unboundView.unmount();

    // 2) Loading state -> "正在加载文档…" while fetch is in flight (NOT "文档为空")
    const backendLoading = new FakeBackend();
    const loadingShell = createTestShell(backendLoading);
    loadingShell.shellOptions.fetch = (input, init) => {
      const url =
        typeof input === 'string'
          ? input
          : input instanceof URL
            ? input.toString()
            : input.url;
      if (url.includes('/files/content')) {
        return new Promise<Response>(() => {});
      }
      return backendLoading.fetch(input, init);
    };
    const loadingView = renderWithProviders(
      <MarkdownRichPreview
        worktreeId="wt_1"
        filePath="AGENTS.md"
        viewMode="preview"
        onViewModeChange={() => undefined}
      />,
      { shell: loadingShell },
    );
    expect(screen.getByTestId('markdown-preview-loading')).toHaveTextContent(
      '正在加载文档…',
    );
    expect(screen.queryByTestId('markdown-preview-empty')).toBeNull();
    loadingView.unmount();

    // 3) Request error -> displays concrete error + Retry button, and recovers when retry succeeds
    let attempts = 0;
    const backendError = new FakeBackend();
    const errorShell = createTestShell(backendError);
    errorShell.shellOptions.fetch = (input, init) => {
      const url =
        typeof input === 'string'
          ? input
          : input instanceof URL
            ? input.toString()
            : input.url;
      if (url.includes('/files/content')) {
        attempts += 1;
        if (attempts === 1) {
          return Promise.resolve(
            new Response(
              JSON.stringify({
                type: 'urn:ello:error:common.not_found',
                title: 'Not Found',
                status: 404,
                code: 'common.not_found',
                detail: 'AGENTS.md not found',
                origin: 'client',
                retryable: false,
              }),
              {
                status: 404,
                headers: {
                  'Content-Type': 'application/problem+json; charset=utf-8',
                },
              },
            ),
          );
        }
        return Promise.resolve(
          new Response(
            JSON.stringify({
              path: 'AGENTS.md',
              content: '# Agents Handbook\n\nLoaded after retry.',
              etag: 'etag-1',
              is_binary: false,
              language: 'markdown',
              size_bytes: 38,
              truncated: false,
            }),
            {
              status: 200,
              headers: { 'Content-Type': 'application/json' },
            },
          ),
        );
      }
      if (url.includes('/search')) {
        return Promise.resolve(
          new Response(JSON.stringify({ items: [] }), {
            status: 200,
            headers: { 'Content-Type': 'application/json' },
          }),
        );
      }
      return backendError.fetch(input, init);
    };
    const errorView = renderWithProviders(
      <MarkdownRichPreview
        worktreeId="wt_1"
        filePath="AGENTS.md"
        viewMode="preview"
        onViewModeChange={() => undefined}
      />,
      { shell: errorShell },
    );
    const errorBox = await screen.findByTestId('markdown-preview-error');
    expect(errorBox).toHaveTextContent('未找到请求的资源');
    expect(screen.queryByTestId('markdown-preview-empty')).toBeNull();

    fireEvent.click(screen.getByRole('button', { name: '重试' }));
    await waitFor(() => {
      expect(screen.getByText('Loaded after retry.')).toBeInTheDocument();
    });
    errorView.unmount();

    // 4) Genuine empty file (HTTP 200 with content === "") -> displays "文档为空"
    const backendEmpty = new FakeBackend();
    const emptyShell = createTestShell(backendEmpty);
    emptyShell.shellOptions.fetch = (input, init) => {
      const url =
        typeof input === 'string'
          ? input
          : input instanceof URL
            ? input.toString()
            : input.url;
      if (url.includes('/files/content')) {
        return Promise.resolve(
          new Response(
            JSON.stringify({
              path: 'EMPTY.md',
              content: '',
              etag: 'etag-empty',
              is_binary: false,
              language: 'markdown',
              size_bytes: 0,
              truncated: false,
            }),
            {
              status: 200,
              headers: { 'Content-Type': 'application/json' },
            },
          ),
        );
      }
      return backendEmpty.fetch(input, init);
    };
    const emptyView = renderWithProviders(
      <MarkdownRichPreview
        worktreeId="wt_1"
        filePath="EMPTY.md"
        viewMode="preview"
        onViewModeChange={() => undefined}
      />,
      { shell: emptyShell },
    );
    const emptyEl = await screen.findByTestId('markdown-preview-empty');
    expect(emptyEl).toHaveTextContent('文档为空');
    emptyView.unmount();
  });
});
