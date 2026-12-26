import { render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { useState } from 'react';
import { beforeEach, describe, expect, it, vi } from 'vitest';

import {
  isAssistantBotHandle,
  parseMarkdownLinkToFileRef,
  parseWorkspaceFileRef,
} from './assistant-refs';
import { Markdown, MarkdownBoundary } from './Markdown';

import { paths } from '@/config/paths';
import { registerNavigator } from '@/lib/navigation';
import {
  botSpaceKey,
  getWorkbenchActions,
  getWorkbenchState,
  resetWorkbenchState,
  selectFocusedGroupAndTab,
} from '@/store/workbench';
import { FakeBackend } from '@/testing/fake-backend';
import { SEED_BOT_IDS } from '@/testing/fake-seed';
import {
  createTestShell,
  renderWithProviders,
} from '@/testing/RenderWithProviders';

describe('assistant-refs parsers', () => {
  it('recognizes workspace files, line ranges, root extensionless files, and explicit directories', () => {
    expect(parseWorkspaceFileRef('src/app.tsx')).toEqual({
      path: 'src/app.tsx',
      isDir: false,
      startLine: undefined,
      endLine: undefined,
    });
    expect(parseWorkspaceFileRef('client/packages/app/src/App.tsx:42')).toEqual(
      {
        path: 'client/packages/app/src/App.tsx',
        isDir: false,
        startLine: 42,
        endLine: 42,
      },
    );
    expect(
      parseWorkspaceFileRef('python/ello/agents/permissions.py:18-24'),
    ).toEqual({
      path: 'python/ello/agents/permissions.py',
      isDir: false,
      startLine: 18,
      endLine: 24,
    });
    expect(parseWorkspaceFileRef('Makefile')).toEqual({
      path: 'Makefile',
      isDir: false,
      startLine: undefined,
      endLine: undefined,
    });
    expect(parseWorkspaceFileRef('server/biz/service/')).toEqual({
      path: 'server/biz/service',
      isDir: true,
      startLine: undefined,
      endLine: undefined,
    });
    expect(parseWorkspaceFileRef('@src/foo.ts')).toEqual({
      path: 'src/foo.ts',
      isDir: false,
      startLine: undefined,
      endLine: undefined,
    });
  });

  it('rejects commands, flags, property access, versions, emails, URLs, globs, and plain slashes', () => {
    for (const sample of [
      'make check',
      'uv run pytest',
      '--json',
      'project.name',
      'run.ended',
      'AgentCatalog.resolve()',
      '>=3.12',
      'v2.0.1',
      'alice@example.com',
      'https://example.com/a/b',
      'foo/bar',
      'packages/*',
      '/usr/local/bin',
      'inbox',
      '$100',
    ]) {
      expect(parseWorkspaceFileRef(sample), sample).toBeNull();
    }
  });

  it('parses relative and file:// Markdown links while ignoring external URLs and dangerous schemes', () => {
    expect(
      parseMarkdownLinkToFileRef('src/App.tsx#L10-L20', 'App.tsx'),
    ).toEqual({
      path: 'src/App.tsx',
      isDir: false,
      startLine: 10,
      endLine: 20,
      label: 'App.tsx',
    });
    expect(
      parseMarkdownLinkToFileRef(
        'file:///Users/dev/ello/python/ello/agents/permissions.py#L18-L24',
        'permissions.py',
      ),
    ).toEqual({
      path: '/Users/dev/ello/python/ello/agents/permissions.py',
      isDir: false,
      startLine: 18,
      endLine: 24,
      label: 'permissions.py',
    });
    expect(parseMarkdownLinkToFileRef('https://example.com/a/b')).toBeNull();
    expect(parseMarkdownLinkToFileRef('javascript:alert(1)')).toBeNull();
    expect(parseMarkdownLinkToFileRef('#section-1')).toBeNull();
  });

  it('accepts lowercase bot handles and rejects decorators and annotations', () => {
    expect(isAssistantBotHandle('dev-lead')).toBe(true);
    expect(isAssistantBotHandle('coder')).toBe(true);
    expect(isAssistantBotHandle('qa-watch')).toBe(true);
    for (const nonBot of [
      'dataclass',
      'override',
      'property',
      'staticmethod',
      'media',
      'apply',
      'ts-ignore',
      'Override',
      'Component',
    ]) {
      expect(isAssistantBotHandle(nonBot), nonBot).toBe(false);
    }
  });
});

describe('Markdown interactive file, directory, and Bot reference chips', () => {
  beforeEach(() => {
    resetWorkbenchState();
    getWorkbenchActions().activateBotSpace(SEED_BOT_IDS.devLead);
    getWorkbenchActions().setCodeTreeOpen(false);
    getWorkbenchActions().setCodeFlash(null);
  });

  it('renders clickable file/dir/link/Bot chips, opens split CodeBrowser with line flash, navigates on Bot chip, and protects counterexamples', async () => {
    const backend = new FakeBackend();
    const shell = createTestShell(backend);
    const user = userEvent.setup();
    const navSpy = vi.fn();
    const unregister = registerNavigator(navSpy);

    try {
      const md = [
        '基于 `Makefile`、`python/ello/agents/permissions.py:18-24`、`python/ello/agents/` 与 [App.tsx](src/App.tsx#L10-L20) 以及 [permissions.py](file:///Users/dev/ello/python/ello/agents/permissions.py#L22) 和 @src/styles/tokens.css 的排查结果，请 @researcher 与 @coder 复核。',
        '',
        '常用命令 `make check`、`uv run pytest`、`--json`、`project.name`、`>=3.12`、`foo/bar` 不应被误判；邮箱 alice@example.com、链接 https://example.com/a/b、装饰器 @dataclass / @override 与金额 $100 均保留原文。',
        '',
        '```python',
        '@dataclass',
        '# src/app.tsx Makefile @dev-lead',
        'def check(): pass',
        '```',
      ].join('\n');

      const { container } = renderWithProviders(
        <Markdown text={md} streaming={false} />,
        { shell },
      );

      // Wait for workbench query to resolve so file/bot resolution works against fake-workbench
      const fileButtons = container.querySelectorAll<HTMLButtonElement>(
        '[data-assistant-ref="file"]',
      );
      expect(fileButtons).toHaveLength(6);

      const fileSummary = Array.from(fileButtons).map((btn) => ({
        path: btn.dataset.refPath,
        isDir: btn.dataset.refDir,
        lines: btn.dataset.refLines,
        text: btn.textContent,
      }));
      expect(fileSummary).toEqual([
        {
          path: 'Makefile',
          isDir: 'false',
          lines: undefined,
          text: 'Makefile',
        },
        {
          path: 'python/ello/agents/permissions.py',
          isDir: 'false',
          lines: '18-24',
          text: 'permissions.py:18-24',
        },
        {
          path: 'python/ello/agents',
          isDir: 'true',
          lines: undefined,
          text: 'agents',
        },
        {
          path: 'src/App.tsx',
          isDir: 'false',
          lines: '10-20',
          text: 'App.tsx:10-20',
        },
        {
          path: '/Users/dev/ello/python/ello/agents/permissions.py',
          isDir: 'false',
          lines: '22',
          text: 'permissions.py:22',
        },
        {
          path: 'src/styles/tokens.css',
          isDir: 'false',
          lines: undefined,
          text: 'tokens.css',
        },
      ]);

      const botButtons = container.querySelectorAll<HTMLButtonElement>(
        '[data-assistant-ref="bot"]',
      );
      expect(botButtons).toHaveLength(2);
      await waitFor(() => {
        expect(Array.from(botButtons).map((b) => b.textContent)).toEqual([
          'Researcher',
          'coder',
        ]);
      });

      // Fenced code block and counterexamples MUST NOT become chips
      const pre = container.querySelector('pre');
      expect(pre).not.toBeNull();
      expect(pre?.querySelectorAll('[data-assistant-ref]')).toHaveLength(0);
      expect(container).toHaveTextContent('make check');
      expect(container).toHaveTextContent('uv run pytest');
      expect(container).toHaveTextContent('project.name');
      expect(container).toHaveTextContent('>=3.12');
      expect(container).toHaveTextContent('alice@example.com');
      expect(container).toHaveTextContent('@dataclass');
      expect(container).toHaveTextContent('@override');
      expect(container).toHaveTextContent('$100');

      // Click permissions.py:18-24 -> opens code tab in split pane, flashes lines 18-24
      const permBtn = fileButtons[1];
      if (!permBtn) throw new Error('expected permissions.py chip');
      await user.click(permBtn);
      await waitFor(() => {
        expect(
          selectFocusedGroupAndTab(
            getWorkbenchState().spacesByKey[botSpaceKey(SEED_BOT_IDS.devLead)],
          )?.tab?.id,
        ).toBe('file:python/ello/agents/permissions.py');
        expect(getWorkbenchState().codeFlash).toEqual({
          file: 'python/ello/agents/permissions.py',
          start: 18,
          end: 24,
        });
      });

      // Click directory chip -> opens file tree in CodeBrowserPanel
      const dirBtn = fileButtons[2];
      if (!dirBtn) throw new Error('expected directory chip');
      await user.click(dirBtn);
      await waitFor(() => {
        expect(getWorkbenchState().codeTreeOpen).toBe(true);
      });

      // Click known @researcher bot chip -> navigates to /b/researcher
      const researcherBtn = botButtons[0];
      if (!researcherBtn) throw new Error('expected researcher bot chip');
      await user.click(researcherBtn);
      await waitFor(() => {
        expect(navSpy).toHaveBeenCalledWith(
          paths.bot.getHref(SEED_BOT_IDS.researcher),
          { replace: false, state: undefined },
        );
      });
    } finally {
      unregister();
    }
  });

  it('stays stable during streaming mode without losing chips', async () => {
    function StreamingHarness() {
      const [done, setDone] = useState(false);
      return (
        <div>
          <Markdown
            text={
              done
                ? '正在查看 `python/ello/agents/permissions.py:18`，已通知 @dev-lead。'
                : '正在查看 `python/ello/agents/permissions.py:18`'
            }
            streaming={!done}
          />
          <button
            type="button"
            onClick={() => {
              setDone(true);
            }}
          >
            finish
          </button>
        </div>
      );
    }

    const user = userEvent.setup();
    const { container } = renderWithProviders(<StreamingHarness />);
    expect(
      container.querySelector('[data-assistant-ref="file"]'),
    ).toHaveTextContent('permissions.py:18');

    await user.click(screen.getByRole('button', { name: 'finish' }));
    expect(
      screen.getByRole('button', {
        name: /python\/ello\/agents\/permissions\.py:18/,
      }),
    ).toBeVisible();
    expect(screen.getByRole('button', { name: /dev-lead/ })).toBeVisible();
  });

  it('does not hijack @架构师/spec.md, @src/index.ts, or @app.tsx as bot refs in assistant prose', async () => {
    const backend = new FakeBackend();
    const baseBot = backend.bots[0];
    if (!baseBot) throw new Error('expected seed bot');
    backend.bots.push(
      { ...baseBot, id: 'bot_arch_test', name: '架构师' },
      { ...baseBot, id: 'bot_src_test', name: 'src' },
      { ...baseBot, id: 'bot_app_test', name: 'app' },
    );

    const { container } = renderWithProviders(
      <Markdown
        text="请 @架构师 检查 @架构师/spec.md、@src/index.ts 和 @app.tsx。"
        streaming={false}
      />,
      { shell: createTestShell(backend) },
    );

    await screen.findByRole('button', { name: /架构师/ });
    const botRefs = Array.from(
      container.querySelectorAll<HTMLElement>('[data-assistant-ref="bot"]'),
    ).map((el) => el.textContent.trim());
    expect(botRefs).toEqual(['架构师']);

    const fileRefs = Array.from(
      container.querySelectorAll<HTMLElement>('[data-assistant-ref="file"]'),
    ).map((el) => el.textContent.trim());
    expect(fileRefs).toEqual(expect.arrayContaining(['index.ts', 'app.tsx']));
  });

  it('MarkdownBoundary resets failed state when text prop changes', () => {
    const consoleError = vi
      .spyOn(console, 'error')
      .mockImplementation(() => undefined);
    function Flaky({ text }: { text: string }) {
      if (text === 'bad') throw new Error('boom');
      return <span>{text}</span>;
    }

    const { rerender } = render(
      <MarkdownBoundary text="bad">
        <Flaky text="bad" />
      </MarkdownBoundary>,
    );
    expect(screen.getByText('bad').tagName).toBe('PRE');

    rerender(
      <MarkdownBoundary text="good">
        <Flaky text="good" />
      </MarkdownBoundary>,
    );
    expect(screen.getByText('good').tagName).toBe('SPAN');
    consoleError.mockRestore();
  });

  it('keeps normal Python blocks on Streamdown and defaults complete HTML blocks to preview with zero sandbox jargon', async () => {
    const user = userEvent.setup();
    const md = [
      '```python',
      'def greet(name: str) -> str:',
      '    return f"hi {name}"',
      '```',
      '',
      '```html',
      '<!doctype html><html><body><h1>Live Preview</h1></body></html>',
      '```',
    ].join('\n');

    const { container } = renderWithProviders(
      <Markdown text={md} streaming={false} />,
    );

    expect(
      container.querySelectorAll('[data-streamdown="code-block"]'),
    ).toHaveLength(1);
    const htmlCards = screen.getAllByTestId('html-code-block-wrapper');
    expect(htmlCards).toHaveLength(1);
    expect(htmlCards[0]).toHaveAttribute('data-mode', 'preview');
    expect(
      screen.getByTestId('html-code-block-preview-iframe'),
    ).toBeInTheDocument();
    expect(screen.queryByText(/零脚本沙箱/)).toBeNull();

    await user.click(screen.getByTestId('html-block-tab-code'));
    expect(screen.queryByTestId('html-code-block-preview-iframe')).toBeNull();
    expect(screen.getByText(/Live Preview/)).toBeInTheDocument();
  });

  it('HTML code block survives DraftView(streaming=true) -> StepView(streaming=false) remount via MODULE_RENDER_NONCE', () => {
    const fullHtmlFence = [
      '```html',
      '<!doctype html><html><body><section>Remounted HTML Card</section></body></html>',
      '```',
    ].join('\n');

    const first = renderWithProviders(
      <Markdown text={fullHtmlFence} streaming={true} />,
    );
    expect(screen.getByTestId('html-code-block-wrapper')).toBeInTheDocument();
    first.unmount();

    renderWithProviders(<Markdown text={fullHtmlFence} streaming={false} />);
    const wrapper = screen.getByTestId('html-code-block-wrapper');
    expect(wrapper).toHaveAttribute('data-mode', 'preview');
    expect(
      screen.getByTestId('html-code-block-preview-iframe'),
    ).toBeInTheDocument();
  });

  it('parses absolute path :line, absorbs adjacent :26 text sibling, turns inline `@bot` into bot ref chip, and handles unquoted prose paths without false positives', () => {
    expect(parseWorkspaceFileRef('/private/tmp/demo/SKILL.md:1')).toEqual({
      path: '/private/tmp/demo/SKILL.md',
      isDir: false,
      startLine: 1,
      endLine: 1,
    });

    const backend = new FakeBackend();
    const shell = createTestShell(backend);
    const first = renderWithProviders(
      <Markdown
        text="请检查 `client/packages/app/src/App.tsx` :26 并让 `@dev-lead` 核对 `/private/tmp/demo/SKILL.md:1`。"
        streaming={false}
      />,
      { shell },
    );

    const fileButtons = first.container.querySelectorAll<HTMLButtonElement>(
      '[data-assistant-ref="file"]',
    );
    expect(fileButtons).toHaveLength(2);
    expect(fileButtons[0]?.dataset.refPath).toBe(
      'client/packages/app/src/App.tsx',
    );
    expect(fileButtons[0]?.dataset.refLines).toBe('26');
    expect(fileButtons[1]?.dataset.refPath).toBe('/private/tmp/demo/SKILL.md');
    expect(fileButtons[1]?.dataset.refLines).toBe('1');

    const botButtons = first.container.querySelectorAll<HTMLButtonElement>(
      '[data-assistant-ref="bot"]',
    );
    expect(botButtons).toHaveLength(1);
    expect(botButtons[0]?.dataset.refBot).toBe('dev-lead');
    first.unmount();

    const prose = renderWithProviders(
      <Markdown
        text="位置：/private/tmp/repo/SKILL.md:1，详见 (skills.py :26) 与 src/app.ts:10-20；忽略 Node.js、github.com、https://example.com/a/b.ts 与 alice@example.com。"
        streaming={false}
      />,
      { shell },
    );
    const proseButtons = prose.container.querySelectorAll<HTMLButtonElement>(
      '[data-assistant-ref="file"]',
    );
    const summary = Array.from(proseButtons).map((btn) => ({
      path: btn.dataset.refPath,
      lines: btn.dataset.refLines,
    }));
    expect(summary).toEqual([
      { path: '/private/tmp/repo/SKILL.md', lines: '1' },
      { path: 'skills.py', lines: '26' },
      { path: 'src/app.ts', lines: '10-20' },
    ]);
  });

  it('wires onOpenInRightSplit for ::ello-visual cards so visuals open in right split browser tab', async () => {
    const backend = new FakeBackend();
    const session = backend.addSession({
      id: 'sess-visual-split',
      title: 'Visual Split',
    });
    const shell = createTestShell(backend);
    const baseFetch = shell.backend.fetch;
    shell.shellOptions = {
      ...shell.shellOptions,
      fetch: async (input, init) => {
        const url =
          typeof input === 'string'
            ? input
            : input instanceof URL
              ? input.toString()
              : input.url;
        if (url.includes(`/v1/sessions/${session.id}/visuals/chart.html`)) {
          return new Response(
            JSON.stringify({
              filename: 'chart.html',
              html: '<div>chart</div>',
              revision: 'rev1',
              has_local_images: false,
              local_images: {},
            }),
            {
              status: 200,
              headers: { 'Content-Type': 'application/json' },
            },
          );
        }
        return baseFetch(input, init);
      },
    };

    renderWithProviders(
      <Markdown
        text={'::ello-visual{file="chart.html" title="趋势图"}'}
        streaming={false}
        sessionId={session.id}
      />,
      { shell },
    );

    expect(
      await screen.findByTestId('ello-visual-open-split'),
    ).toBeInTheDocument();
  });
});
