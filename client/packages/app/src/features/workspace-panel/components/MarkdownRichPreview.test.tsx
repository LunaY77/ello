import { act, fireEvent, render, screen } from '@testing-library/react';
import { type ReactNode } from 'react';
import { afterEach, describe, expect, it, vi } from 'vitest';

import { HtmlPreviewTab } from './HtmlPreviewTab';
import { parseSimpleMermaidFlow } from './markdown-preview-helpers';
import { MarkdownRichPreview } from './MarkdownRichPreview';

import { ConnectionProvider } from '@/features/connection';
import { getPrefsActions } from '@/store/prefs';
import { createTestShell } from '@/testing/RenderWithProviders';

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

  it('injects strict connect-src/form-action CSP into HtmlPreviewTab srcDoc and displays user-friendly badge text', () => {
    const { container, rerender } = render(
      <TestWrapper>
        <HtmlPreviewTab
          title="Demo"
          filePath="demo.html"
          htmlOverride="<!doctype html><html><head><title>Demo</title></head><body>Hi</body></html>"
        />
      </TestWrapper>,
    );
    const iframe = container.querySelector('iframe');
    expect(iframe).not.toBeNull();
    const srcDoc = iframe?.getAttribute('srcdoc') ?? '';
    expect(srcDoc).toContain("connect-src 'none'");
    expect(srcDoc).toContain("form-action 'none'");
    expect(screen.getByText('沙箱预览')).toBeInTheDocument();

    rerender(
      <TestWrapper>
        <HtmlPreviewTab
          title="Demo"
          filePath="demo.html"
          previewProtocolUrl="ello-preview://tok/demo.html"
        />
      </TestWrapper>,
    );
    expect(screen.getByText('沙箱预览')).toBeInTheDocument();
    expect(screen.queryByText('ello-preview://')).not.toBeInTheDocument();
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
});
