import { fireEvent, render, screen } from '@testing-library/react';
import type { ReactNode } from 'react';
import { MemoryRouter } from 'react-router';
import { beforeEach, describe, expect, it, vi } from 'vitest';

import { buildSteps } from '../../model/steps';

import { CleanupReceipt } from './CleanupReceipt';
import { DeliverablePillsBar } from './DeliverablePillsBar';
import { extractDeliverables } from './deliverables';
import {
  createRemarkElloVisual,
  parseElloVisualDirectiveLine,
} from './ello-visual-plugin';
import {
  buildElloVisualCsp,
  buildElloVisualDocument,
  ELLO_VISUAL_ALLOWED_CDNS,
  holdIncompleteVisualDirective,
  validateElloVisualFilename,
  VisualHeightGovernor,
} from './ello-visual-security';
import { ElloVisualCard } from './ElloVisualCard';
import {
  isCompleteHtmlDocument,
  sanitizeStaticHtmlPreview,
} from './html-preview-sanitize';
import { HtmlCodeBlockPreview } from './HtmlCodeBlockPreview';
import { Markdown } from './Markdown';
import { StepView } from './StepView';

import { TooltipProvider } from '@/components/ui/tooltip';
import { ConnectionProvider } from '@/features/connection';
import type { RecordLine } from '@/lib/api';
import { errorText } from '@/lib/errors';
import { getPrefsActions } from '@/store/prefs';
import {
  botSpaceKey,
  getWorkbenchActions,
  getWorkbenchState,
  resetWorkbenchState,
  selectSpaceAllTabs,
  selectSpaceTabsByKind,
} from '@/store/workbench';
import { createTestShell } from '@/testing/RenderWithProviders';

function TestWrapper({ children }: { children: ReactNode }) {
  const shell = createTestShell();
  return (
    <MemoryRouter>
      <ConnectionProvider
        credentials={shell.credentials}
        shellOptions={shell.shellOptions}
      >
        {children}
      </ConnectionProvider>
    </MemoryRouter>
  );
}

describe('RFC-1D Stage-Setting Proactive UX (::ello-visual, Deliverable Pills, HTML Preview, Errors)', () => {
  beforeEach(() => {
    resetWorkbenchState();
    getPrefsActions().setLocale('zh-CN');
  });

  describe('dual-mode mutually exclusive CSP & visual security', () => {
    it('allows only 6 static CDNs and blocks connect-src/form-action when no local images', () => {
      const csp = buildElloVisualCsp({
        hasLocalImages: false,
        bootstrapNonce: 'a'.repeat(32),
      });
      for (const cdn of ELLO_VISUAL_ALLOWED_CDNS) {
        expect(csp).toContain(cdn);
      }
      expect(csp).toContain("connect-src 'none'");
      expect(csp).toContain("form-action 'none'");
      expect(csp).toContain("frame-src 'none'");
      expect(csp).toContain("base-uri 'none'");
    });

    it('switches to strict nonce-only script-src and bans all external CDNs when local images are present', () => {
      const nonce = '0123456789abcdef0123456789abcdef';
      const csp = buildElloVisualCsp({
        hasLocalImages: true,
        bootstrapNonce: nonce,
      });
      expect(csp).toContain(`script-src 'nonce-${nonce}'`);
      expect(csp).not.toContain("script-src 'unsafe-inline'");
      for (const cdn of ELLO_VISUAL_ALLOWED_CDNS) {
        expect(csp).not.toContain(cdn);
      }
      expect(csp).toContain("connect-src 'none'");
      expect(csp).toContain('img-src data: blob:');
    });

    it('validates bare HTML filenames and rejects path traversal and Windows reserved names', () => {
      expect(validateElloVisualFilename('latency-compare-a3f1.html')).toBe(
        true,
      );
      expect(validateElloVisualFilename('报告_v2.html')).toBe(true);
      expect(validateElloVisualFilename('../escape.html')).toBe(false);
      expect(validateElloVisualFilename('sub/chart.html')).toBe(false);
      expect(validateElloVisualFilename('CON.html')).toBe(false);
      expect(validateElloVisualFilename('NUL.html')).toBe(false);
      expect(validateElloVisualFilename('script.js')).toBe(false);
    });

    it('withholds incomplete ::ello-visual{ tail line during streaming', () => {
      const partial = '分析完成如下：\n::ello-visual{file="chart.html"';
      expect(holdIncompleteVisualDirective(partial, true)).toBe(
        '分析完成如下：',
      );
      expect(holdIncompleteVisualDirective(partial, false)).toBe(partial);

      const closed =
        '分析完成如下：\n::ello-visual{file="chart.html" title="图"}';
      expect(holdIncompleteVisualDirective(closed, true)).toBe(closed);
    });

    it('injects renderNonce only for top-level directive and rejects hand-written HTML spoofing', () => {
      expect(
        parseElloVisualDirectiveLine(
          '::ello-visual{file="demo.html" title="Demo"}',
        ),
      ).toEqual({ file: 'demo.html', title: 'Demo' });

      const plugin = createRemarkElloVisual('secret-nonce-16b')();
      const tree: {
        type: string;
        children: Array<{
          type: string;
          value?: string;
          children?: Array<{
            type: string;
            value?: string;
            children?: Array<{ type: string; value?: string }>;
          }>;
          data?: { hName?: string; hProperties?: Record<string, string> };
        }>;
      } = {
        type: 'root',
        children: [
          {
            type: 'paragraph',
            children: [
              {
                type: 'text',
                value: '::ello-visual{file="demo.html" title="Demo"}',
              },
            ],
          },
          {
            type: 'blockquote',
            children: [
              {
                type: 'paragraph',
                children: [
                  {
                    type: 'text',
                    value: '::ello-visual{file="nested.html" title="Nested"}',
                  },
                ],
              },
            ],
          },
        ],
      };
      plugin(tree);
      expect(tree.children[0]?.data?.hName).toBe('ello-visual-card');
      expect(
        tree.children[0]?.data?.hProperties?.['data-ello-visual-nonce'],
      ).toBe('secret-nonce-16b');
      // 嵌套在 blockquote 内的不被转换
      expect(tree.children[1]?.type).toBe('blockquote');

      // 伪造的原始 HTML 节点不带匹配 renderNonce，Markdown 渲染器绝不渲染 ElloVisualCard
      const { unmount } = render(
        <TestWrapper>
          <Markdown
            text={
              '<ello-visual-card data-ello-visual-file="evil.html" data-ello-visual-nonce="forged"></ello-visual-card>'
            }
            streaming={false}
          />
        </TestWrapper>,
      );
      expect(screen.queryByTestId('ello-visual-card')).not.toBeInTheDocument();
      unmount();

      // 合法顶层 ::ello-visual 段落必须绕过 rehype-sanitize 正常渲染为 ElloVisualCard
      const { unmount: unmountValid } = render(
        <TestWrapper>
          <Markdown
            text={
              '摘要说明\n\n::ello-visual{file="stage-card.html" title="真实视觉卡"}'
            }
            streaming={false}
          />
        </TestWrapper>,
      );
      expect(screen.getByTestId('ello-visual-card')).toBeInTheDocument();
      expect(screen.getByText('真实视觉卡')).toBeInTheDocument();
      unmountValid();

      // title 含 @bot 与文件路径时，ELLO_VISUAL_PLUGIN 必须在 transcript refs 之前执行，绝不被提前拆分破坏
      const { unmount: unmountRefs } = render(
        <TestWrapper>
          <Markdown
            text={
              '说明\n\n::ello-visual{file="arch.html" title="Review @designer src/app.tsx"}'
            }
            streaming={false}
          />
        </TestWrapper>,
      );
      expect(screen.getByTestId('ello-visual-card')).toBeInTheDocument();
      expect(
        screen.getByText('Review @designer src/app.tsx'),
      ).toBeInTheDocument();
      unmountRefs();

      // 10 段空行分隔的 ::ello-visual 在 Streamdown 分块渲染下仍严格受整条消息最多 8 张上限约束
      const tenCardsMarkdown = Array.from(
        { length: 10 },
        (_, idx) =>
          `::ello-visual{file="card-${idx + 1}.html" title="Card ${idx + 1}"}`,
      ).join('\n\n');
      render(
        <TestWrapper>
          <Markdown text={tenCardsMarkdown} streaming={false} />
        </TestWrapper>,
      );
      expect(screen.getAllByTestId('ello-visual-card')).toHaveLength(8);
    });

    it('renders ElloVisualCard iframe with sandbox="allow-scripts" (no allow-same-origin) and ello-visual: name', () => {
      const onOpenInRightSplit = vi.fn();
      render(
        <TestWrapper>
          <ElloVisualCard
            file="latency.html"
            title="延迟对比"
            htmlOverride="<div>Latency Chart</div>"
            onOpenInRightSplit={onOpenInRightSplit}
          />
        </TestWrapper>,
      );

      const iframe = screen.getByTitle('延迟对比');
      expect(iframe.getAttribute('sandbox')).toBe('allow-scripts');
      expect(iframe.getAttribute('sandbox')).not.toContain('allow-same-origin');
      expect(iframe.getAttribute('name')).toMatch(/^ello-visual:[0-9a-f]+$/);
      expect(iframe.getAttribute('referrerpolicy')).toBe('no-referrer');

      fireEvent.click(screen.getByTestId('ello-visual-open-split'));
      expect(onOpenInRightSplit).toHaveBeenCalledWith({
        file: 'latency.html',
        title: '延迟对比',
        html: '<div>Latency Chart</div>',
      });
    });

    it('injects theme variables and CSP into srcDoc document', () => {
      const doc = buildElloVisualDocument({
        html: '<!doctype html><html><head></head><body><p>Hi</p></body></html>',
        channel: 'chan1',
        hasLocalImages: false,
        dark: true,
        themeVars: { '--background': '#0a0a0b', '--foreground': '#ededef' },
        bootstrapNonce: 'b'.repeat(32),
      });
      expect(doc).toContain('id="ello-visual-theme"');
      expect(doc).toContain('--background: #0a0a0b;');
      expect(doc).toContain('Content-Security-Policy');
    });

    it('clamps visual height to 80..4000 and trips circuit-breaker on 10 consecutive equal-step increments', () => {
      const gov = new VisualHeightGovernor(100);
      expect(gov.update(10, 1000).height).toBe(80);
      expect(gov.update(9999, 2000).height).toBe(4000);

      const loopGov = new VisualHeightGovernor(200);
      let now = 10_000;
      let res = { height: 200, tripped: false };
      for (let i = 1; i <= 12; i += 1) {
        now += 100; // < 500ms
        res = loopGov.update(200 + i * 20, now);
      }
      expect(res.tripped).toBe(true);
      expect(loopGov.isTripped).toBe(true);
      const lockedHeight = res.height;
      // 熔断后继续增长不再改变高度
      expect(loopGov.update(lockedHeight + 500, now + 1000)).toEqual({
        height: lockedHeight,
        tripped: true,
      });
    });
  });

  describe('DeliverablePillsBar sorting, noise filtering, folding, right-split & i18n', () => {
    it('filters noise files and prioritizes .html > .md > image > data > code', () => {
      const items = extractDeliverables({
        metadataDeliverables: [
          'node_modules/pkg/index.js',
          'pnpm-lock.yaml.lock',
          'src/app.tsx',
          'docs/spec.md',
          'screenshots/hero.png',
          'prototypes/demo.html',
          'data/metrics.json',
        ],
      });
      expect(items.map((i) => i.path)).toEqual([
        'prototypes/demo.html',
        'docs/spec.md',
        'screenshots/hero.png',
        'data/metrics.json',
        'src/app.tsx',
      ]);
    });

    it('normalizes Windows and POSIX file:/// URLs without leaving a leading slash before drive letters', () => {
      const items = extractDeliverables({
        metadataDeliverables: [
          'file:///C:/Users/alice/My%20Docs/report.html',
          'file://localhost/D:/work/spec.md',
          'file:///Users/alice/My%20Docs/notes.md',
          'file://fileserver/share/chart.png',
        ],
        text: '产物已写入 file:///E:/code/ello/output.json 与 file:///c%3A/temp/app.tsx',
      });
      expect(items.map((i) => i.path)).toEqual([
        'C:/Users/alice/My Docs/report.html',
        '/Users/alice/My Docs/notes.md',
        'D:/work/spec.md',
        '//fileserver/share/chart.png',
        'E:/code/ello/output.json',
        'c:/temp/app.tsx',
      ]);
    });

    it('folds overflow beyond 4 pills with ZH/EN labels and opens right split on click', () => {
      getWorkbenchActions().activateBotSpace('bot_1', 'Home');
      const items = extractDeliverables({
        metadataDeliverables: [
          'a.html',
          'b.md',
          'c.md',
          'd.json',
          'e.ts',
          'f.ts',
        ],
      });

      const { rerender } = render(
        <TestWrapper>
          <DeliverablePillsBar items={items} />
        </TestWrapper>,
      );

      expect(screen.getAllByTestId('deliverable-pill')).toHaveLength(4);
      const toggle = screen.getByTestId('deliverable-pills-toggle');
      expect(toggle).toHaveTextContent('+2 个文件');

      fireEvent.click(toggle);
      expect(screen.getAllByTestId('deliverable-pill')).toHaveLength(6);
      expect(toggle).toHaveTextContent('收起');

      // 点击 .html 胶囊直开右分屏内置浏览器标签
      const firstPill = screen.getAllByTestId('deliverable-pill')[0];
      expect(firstPill).toBeDefined();
      if (firstPill) fireEvent.click(firstPill);
      const space = getWorkbenchState().spacesByKey[botSpaceKey('bot_1')];
      expect(
        selectSpaceTabsByKind(space, 'browser').some(
          (t) => t.filePath === 'a.html',
        ),
      ).toBe(true);

      // 切换英文验证零中文渗漏
      getPrefsActions().setLocale('en');
      rerender(
        <TestWrapper>
          <DeliverablePillsBar items={items} />
        </TestWrapper>,
      );
      expect(screen.getByTestId('deliverable-pills-toggle')).toHaveTextContent(
        'Show less',
      );
    });
  });

  describe('HTML code block Code | Preview & CleanupReceipt & error messages', () => {
    it('sanitizes HTML preview and toggles Code | Preview with sandbox=""', () => {
      expect(isCompleteHtmlDocument('html', '<!doctype html><h1>Hi</h1>')).toBe(
        true,
      );
      expect(isCompleteHtmlDocument('ts', 'const x = 1;')).toBe(false);

      const cleaned = sanitizeStaticHtmlPreview(
        '<!doctype html><html><body><script>alert(1)</script><img src="x" onerror="alert(2)"><a href="javascript:evil()">x</a></body></html>',
      );
      expect(cleaned).not.toContain('<script');
      expect(cleaned).not.toContain('onerror');
      expect(cleaned).not.toContain('javascript:');

      render(
        <TestWrapper>
          <HtmlCodeBlockPreview codeText="<!doctype html><h1>Preview</h1>">
            <pre>code content</pre>
          </HtmlCodeBlockPreview>
        </TestWrapper>,
      );

      // 默认直接展示渲染预览（UAT #3）
      const iframe = screen.getByTestId('html-code-block-preview-iframe');
      expect(iframe.getAttribute('sandbox')).toBe('');
      fireEvent.click(screen.getByTestId('html-block-tab-code'));
      expect(screen.getByText('code content')).toBeInTheDocument();
    });

    it('renders quiet CleanupReceipt and exposes force kill for stubborn processes', () => {
      const onForceKill = vi.fn();
      render(
        <TestWrapper>
          <CleanupReceipt
            processes={[
              { label: 'Vite', ports: [5173], stopped: true },
              {
                label: 'Fake Backend',
                terminalId: 'term_99',
                ports: [8787],
                stopped: false,
              },
            ]}
            onForceKill={onForceKill}
          />
        </TestWrapper>,
      );

      expect(screen.getByTestId('cleanup-receipt')).toHaveTextContent(
        '已停止 1 个进程，仍有 1 个未退出',
      );
      fireEvent.click(screen.getByRole('button', { name: '强制终止' }));
      expect(onForceKill).toHaveBeenCalledWith('term_99');
    });

    it('provides bilingual error messages for common.policy_blocked and common.timeout', () => {
      expect(errorText('common.policy_blocked', 'fallback', 'zh-CN')).toContain(
        '安全策略',
      );
      expect(errorText('common.policy_blocked', 'fallback', 'en')).toContain(
        'blocked by security policy',
      );
      expect(errorText('common.timeout', 'fallback', 'zh-CN')).toContain(
        '超时',
      );
      expect(errorText('common.timeout', 'fallback', 'en')).toContain(
        'timed out',
      );
    });
  });

  describe('Transcript live wiring (steps.ts -> StepView)', () => {
    it('extracts metadata.deliverables and workbench.lease_reclaimed in buildSteps and mounts DeliverablePillsBar & CleanupReceipt in StepView', () => {
      const records: RecordLine[] = [
        {
          seq: 1,
          kind: 'item',
          data: {
            item: {
              type: 'message',
              role: 'assistant',
              content: [
                {
                  type: 'output_text',
                  text: '已生成报告与视觉卡。\n\n::ello-visual{file="stage-card.html" title="阶段视觉卡"}',
                },
              ],
            },
            meta: {
              at: '2026-12-13T02:00:00Z',
              run_id: 'run_wire_1',
              metadata: {
                deliverables: [
                  {
                    path: '/tmp/ello-home/chat-scratch/64d9edd0f8f8b5edf4f171cea12dcdf2/stage-card.html',
                    label: 'stage-card.html',
                    category: 'html',
                    source: 'tool',
                    embedded_visual: true,
                  },
                  {
                    path: '/tmp/ello-home/chat-scratch/64d9edd0f8f8b5edf4f171cea12dcdf2/unembedded-temp.html',
                    label: 'unembedded-temp.html',
                    category: 'html',
                    source: 'scratch',
                  },
                  {
                    path: 'docs/stage-report.md',
                    label: 'stage-report.md',
                    category: 'markdown',
                    source: 'tool',
                  },
                ],
              },
            },
          },
        },
        {
          seq: 2,
          kind: 'system.notice',
          data: {
            code: 'workbench.lease_reclaimed',
            text: '已自动清场：停止 1 个临时进程（run-demo），释放端口 56583',
            metadata: {
              reason: 'run_completed',
              stopped_count: 1,
              failed_count: 0,
              released_ports: [56583],
              verdicts: [
                {
                  terminal_id: 'term_wire_1',
                  name: 'run-demo',
                  pgid: 44412,
                  stopped: true,
                  signal_used: 'SIGTERM',
                  released_ports: [56583],
                  error: null,
                },
              ],
            },
          },
        },
      ];

      const { steps } = buildSteps(records);
      const textStep = steps.find((s) => s.kind === 'text');
      const cleanupStep = steps.find((s) => s.kind === 'cleanup.receipt');
      expect(textStep?.kind).toBe('text');
      expect(cleanupStep?.kind).toBe('cleanup.receipt');
      if (
        textStep?.kind !== 'text' ||
        cleanupStep?.kind !== 'cleanup.receipt'
      ) {
        throw new Error('Expected text and cleanup.receipt steps');
      }

      // 未内嵌的 scratch 临时文件被过滤，仅保留已内嵌视觉卡与工作区报告
      expect(textStep.deliverables?.map((d) => d.label)).toEqual([
        'stage-card.html',
        'stage-report.md',
      ]);
      expect(cleanupStep.processes).toHaveLength(1);
      expect(cleanupStep.processes[0]?.label).toBe('run-demo');
      expect(cleanupStep.processes[0]?.ports).toEqual([56583]);

      getWorkbenchActions().activateBotSpace('bot-wire', 'Home');
      render(
        <TestWrapper>
          <TooltipProvider>
            <StepView step={textStep} sessionId="sess-wire" open={false} />
            <StepView step={cleanupStep} sessionId="sess-wire" open={false} />
          </TooltipProvider>
        </TestWrapper>,
      );

      // 1. DeliverablePillsBar 挂载在对话流中且点击已内嵌 scratch 视觉卡平滑聚焦而非打开 file:// 浏览器
      const pillsBar = screen.getByTestId('deliverable-pills-bar');
      expect(pillsBar).toBeInTheDocument();
      const visualCard = screen.getByTestId('ello-visual-card');
      const scrollSpy = vi.fn();
      visualCard.scrollIntoView = scrollSpy;
      fireEvent.click(screen.getByRole('button', { name: 'stage-card.html' }));
      expect(scrollSpy).toHaveBeenCalledTimes(1);
      const space = getWorkbenchState().spacesByKey[botSpaceKey('bot-wire')];
      expect(
        selectSpaceAllTabs(space).filter((t) => t.kind !== 'home'),
      ).toHaveLength(0);

      // 2. CleanupReceipt 挂载在对话流中并渲染已释放端口信息
      const receipt = screen.getByTestId('cleanup-receipt');
      expect(receipt).toBeInTheDocument();
      expect(receipt).toHaveTextContent('run-demo');
      expect(receipt).toHaveTextContent('56583');
    });
  });
});
