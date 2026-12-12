import { screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import axe from 'axe-core';
import { useState } from 'react';
import { beforeEach, describe, expect, it } from 'vitest';

import {
  isAssistantBotHandle,
  parseMarkdownLinkToFileRef,
  parseWorkspaceFileRef,
} from './assistant-refs';
import { Markdown } from './Markdown';

import { getPrefsActions, getPrefsState } from '@/store/prefs';
import { getWorkbenchActions, getWorkbenchState } from '@/store/workbench';
import { FakeBackend } from '@/testing/fake-backend';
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
    expect(parseWorkspaceFileRef('python/packages/ello/')).toEqual({
      path: 'python/packages/ello',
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
    getPrefsActions().setRightPanelOpen(false);
    getWorkbenchActions().setActiveTab('info');
    getWorkbenchActions().setCodeTreeOpen(false);
    getWorkbenchActions().setCodeFlash(null);
  });

  it('renders clickable file/dir/link/Bot chips, opens right panel CodeBrowser with line flash, and protects counterexamples', async () => {
    const backend = new FakeBackend();
    const shell = createTestShell(backend);
    const user = userEvent.setup();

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

    // Click permissions.py:18-24 -> expands right panel, opens code tab, flashes lines 18-24
    const permBtn = fileButtons[1];
    if (!permBtn) throw new Error('expected permissions.py chip');
    await user.click(permBtn);
    await waitFor(() => {
      expect(getPrefsState().rightPanel.open).toBe(true);
      expect(getWorkbenchState().activeTab).toBe(
        'file:python/ello/agents/permissions.py',
      );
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

    // Click known @dev-lead bot chip -> switches right panel to Bot info tab
    const devLeadBtn = botButtons[0];
    if (!devLeadBtn) throw new Error('expected dev-lead bot chip');
    await user.click(devLeadBtn);
    await waitFor(() => {
      expect(getPrefsState().rightPanel.open).toBe(true);
      expect(getWorkbenchState().activeTab).toBe('info');
    });

    const a11y = await axe.run(container, {
      rules: { 'color-contrast': { enabled: false } },
    });
    expect(a11y.violations).toEqual([]);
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
});
