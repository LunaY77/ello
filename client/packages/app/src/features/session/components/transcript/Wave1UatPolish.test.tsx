import { act, fireEvent, screen, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { useState } from 'react';
import { beforeEach, describe, expect, it, vi } from 'vitest';

import { parseUnifiedDiffPatch } from '../../model/diff';
import { buildSteps } from '../../model/steps';
import {
  normalizeToolName,
  toolView,
  type ToolCall,
} from '../../model/tool-view';
import { Composer } from '../composer/Composer';
import { ComposerQuoteChipsBar } from '../composer/ComposerQuoteChip';
import { DiffView } from '../tools/DiffView';

import { parseWorkspaceFileRef } from './assistant-refs';
import { RunStart } from './Blocks';
import { ChangedFilesCard } from './ChangedFilesCard';
import { Markdown } from './Markdown';
import { ProcessTrace } from './ProcessTrace';
import { computeSelectionToolbarPosition } from './selection-toolbar-position';
import { SelectionActionToolbarPill } from './SelectionActionToolbar';
import { Transcript } from './Transcript';
import { TurnRail } from './TurnRail';
import { UserMessage } from './UserMessage';

import { HarnessIcon } from '@/components/bot-avatar';
import type { RecordLine } from '@/lib/api';
import {
  composeTextWithQuotes,
  draftKey,
  getComposerDraftsActions,
  getComposerDraftsState,
  resetComposerDraftsState,
} from '@/store/composer-drafts';
import { getPrefsActions } from '@/store/prefs';
import { FakeBackend } from '@/testing/fake-backend';
import {
  createTestShell,
  renderWithProviders,
} from '@/testing/RenderWithProviders';

describe('Wave 1 UAT Polish (13-item regression suite)', () => {
  beforeEach(() => {
    getPrefsActions().setLocale('zh-CN');
    resetComposerDraftsState();
  });

  it('UAT #2 & #3: keeps normal Python blocks on Streamdown and defaults complete HTML blocks to preview with zero sandbox jargon', async () => {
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

    // Python 代码块走原生 @streamdown/code Shiki 卡片
    expect(
      container.querySelectorAll('[data-streamdown="code-block"]'),
    ).toHaveLength(1);
    // 仅 HTML 块走 HtmlCodeBlockPreview，且默认处于预览态、无“零脚本沙箱”标签
    const htmlCards = screen.getAllByTestId('html-code-block-wrapper');
    expect(htmlCards).toHaveLength(1);
    expect(htmlCards[0]).toHaveAttribute('data-mode', 'preview');
    expect(
      screen.getByTestId('html-code-block-preview-iframe'),
    ).toBeInTheDocument();
    expect(screen.queryByText(/零脚本沙箱/)).toBeNull();

    // 切到源码态可看到 HTML 源码
    await user.click(screen.getByTestId('html-block-tab-code'));
    expect(screen.queryByTestId('html-code-block-preview-iframe')).toBeNull();
    expect(screen.getByText(/Live Preview/)).toBeInTheDocument();
  });

  it('UAT #5: TurnRail hides on <2 turns and renders 2-tier hover card without vertical counter on >=2 turns', async () => {
    const user = userEvent.setup();
    const first = renderWithProviders(
      <TurnRail
        items={[{ key: 't1', entryIndex: 0, turnNumber: 1, preview: '单轮' }]}
        activeIndex={0}
        onJump={() => undefined}
      />,
    );
    expect(screen.queryByTestId('turn-rail')).toBeNull();
    first.unmount();

    const onJump = vi.fn();
    renderWithProviders(
      <TurnRail
        items={[
          {
            key: 't1',
            entryIndex: 0,
            turnNumber: 1,
            preview: '第一轮问题',
            assistantSummary: '这是第一轮的助手摘要文本',
          },
          {
            key: 't2',
            entryIndex: 1,
            turnNumber: 2,
            preview: '第二轮问题',
            assistantSummary: '这是第二轮的助手摘要文本',
          },
        ]}
        activeIndex={0}
        onJump={onJump}
      />,
    );

    const rail = screen.getByTestId('turn-rail');
    expect(rail).not.toHaveTextContent('第 1 / 2 轮');
    const secondTick = screen.getByTestId('turn-rail-tick-1');
    await user.hover(secondTick);
    const card = screen.getByTestId('turn-rail-preview-card');
    expect(card).toHaveTextContent('第二轮问题');
    expect(card).toHaveTextContent('这是第二轮的助手摘要文本');
    await user.click(secondTick);
    expect(onJump).toHaveBeenCalledWith(
      expect.objectContaining({ key: 't2', turnNumber: 2 }),
    );
  });

  it('UAT #6: ChangedFilesCard summarizes counts, folds beyond 5 rows, and opens clicked file', async () => {
    const user = userEvent.setup();
    const onOpenFile = vi.fn();
    const files = Array.from({ length: 7 }, (_, i) => ({
      path: `client/packages/app/src/file-${i + 1}.tsx`,
      added: 10 + i,
      deleted: i,
    }));

    renderWithProviders(
      <ChangedFilesCard files={files} onOpenFile={onOpenFile} />,
    );

    const card = screen.getByTestId('changed-files-card');
    expect(card).toHaveTextContent('7 个已修改文件');
    expect(screen.getAllByTestId('changed-file-row')).toHaveLength(5);

    await user.click(screen.getByTestId('changed-files-show-more'));
    expect(screen.getAllByTestId('changed-file-row')).toHaveLength(7);

    const firstRow = screen.getAllByTestId('changed-file-row')[0];
    expect(firstRow).toBeDefined();
    if (firstRow) {
      await user.click(firstRow);
    }
    expect(onOpenFile).toHaveBeenCalledWith(
      'client/packages/app/src/file-1.tsx',
    );
  });

  it('UAT #7 & #12: parses absolute path :line, absorbs adjacent :26 text sibling, and turns inline `@bot` code into bot ref chip', () => {
    expect(parseWorkspaceFileRef('/private/tmp/demo/SKILL.md:1')).toEqual({
      path: '/private/tmp/demo/SKILL.md',
      isDir: false,
      startLine: 1,
      endLine: 1,
    });

    const backend = new FakeBackend();
    const shell = createTestShell(backend);
    const md =
      '请检查 `client/packages/app/src/App.tsx` :26 并让 `@dev-lead` 核对 `/private/tmp/demo/SKILL.md:1`。';
    const { container } = renderWithProviders(
      <Markdown text={md} streaming={false} />,
      { shell },
    );

    const fileButtons = container.querySelectorAll<HTMLButtonElement>(
      '[data-assistant-ref="file"]',
    );
    expect(fileButtons).toHaveLength(2);
    expect(fileButtons[0]?.dataset.refPath).toBe(
      'client/packages/app/src/App.tsx',
    );
    expect(fileButtons[0]?.dataset.refLines).toBe('26');
    expect(fileButtons[1]?.dataset.refPath).toBe('/private/tmp/demo/SKILL.md');
    expect(fileButtons[1]?.dataset.refLines).toBe('1');

    const botButtons = container.querySelectorAll<HTMLButtonElement>(
      '[data-assistant-ref="bot"]',
    );
    expect(botButtons).toHaveLength(1);
    expect(botButtons[0]?.dataset.refBot).toBe('dev-lead');
  });

  it('UAT #8: normalizes 4-engine tool names and defaults completed ProcessTrace collapsed with bash exit badge', async () => {
    expect(normalizeToolName('Bash')).toBe('bash');
    expect(normalizeToolName('run_command')).toBe('bash');
    expect(normalizeToolName('Read')).toBe('read');
    expect(normalizeToolName('read_file')).toBe('read');
    expect(normalizeToolName('Edit')).toBe('edit');
    expect(normalizeToolName('apply_patch')).toBe('edit');
    expect(normalizeToolName('Write')).toBe('write');
    expect(normalizeToolName('create_file')).toBe('write');

    const bashCall: ToolCall = {
      callId: 'c1',
      name: 'Bash',
      arguments: JSON.stringify({ command: 'echo hello' }),
      output: 'hello',
      outcome: 'success',
      metadata: {},
    };
    const view = toolView(bashCall);
    expect(view.builtin?.name).toBe('bash');
    expect(view.subject).toBe('echo hello');

    const user = userEvent.setup();
    renderWithProviders(
      <ProcessTrace
        sessionId="s-trace"
        traceKey="trace-1"
        noiseLevel="show_all"
        durationMs={12_000}
        live={false}
        steps={[
          {
            kind: 'tools',
            key: 't1',
            turn: false,
            calls: [bashCall],
          },
        ]}
      />,
    );

    const toggle = within(screen.getByTestId('process-trace')).getByRole(
      'button',
    );
    expect(toggle).toHaveAttribute('aria-expanded', 'false');
    await user.click(toggle);
    expect(screen.getByText('exit 0')).toBeInTheDocument();
  });

  it('UAT #11 & #12: shrinks short UserMessage bubble with w-fit and renders Markdown in body and quoted excerpt', () => {
    const { container } = renderWithProviders(
      <UserMessage text="hi" at="2026-12-11T10:00:00.000Z" />,
    );
    const bubble = container.querySelector('[data-slot="user-message-bubble"]');
    const footer = screen.getByTestId('user-message-footer-row');
    expect(bubble?.className).toContain('w-fit');
    // footer 是独立兄弟行，不嵌套在气泡内
    expect(bubble?.contains(footer)).toBe(false);

    const mdMessage = [
      '> **Verifying** `foo.ts` quote',
      '',
      '请确认 **加粗重点** 与 `inline_code` 的渲染：',
      '- 第一项',
      '- 第二项',
    ].join('\n');
    renderWithProviders(
      <UserMessage text={mdMessage} at="2026-12-11T10:01:00.000Z" />,
    );
    const quoteBlock = screen.getByTestId('user-message-quote-block');
    expect(quoteBlock.querySelector('strong')?.textContent).toBe('Verifying');
    expect(quoteBlock.querySelector('code')?.textContent).toBe('foo.ts');
    expect(quoteBlock.textContent).not.toContain('**');
    expect(screen.getByText('加粗重点').tagName).toBe('STRONG');
    expect(screen.getByText('inline_code').tagName).toBe('CODE');
  });

  it('UAT #13: positions SelectionActionToolbar inside viewport, keeps selection on mousedown, manages ComposerQuoteChips & Backspace removal, and prepends quotes on submit', async () => {
    // 1. 定位算法：靠近底边自动翻到选区上方，水平严格钳制在视口内
    const flipped = computeSelectionToolbarPosition(
      { left: 10, top: 760, bottom: 785, width: 40 },
      1280,
      800,
      220,
    );
    expect(flipped.placement).toBe('top');
    expect(flipped.top).toBeLessThan(760);
    expect(flipped.left).toBe(12);

    const normal = computeSelectionToolbarPosition(
      { left: 400, top: 200, bottom: 220, width: 100 },
      1280,
      800,
      220,
    );
    expect(normal.placement).toBe('bottom');
    expect(normal.top).toBe(228);

    // 2. SelectionActionToolbarPill 按钮 mousedown 阻止默认清空选区
    const onQuote = vi.fn();
    const onSideQuestion = vi.fn();
    renderWithProviders(
      <SelectionActionToolbarPill
        onQuote={onQuote}
        onSideQuestion={onSideQuestion}
      />,
    );
    const quoteBtn = screen.getByTestId('selection-action-quote');
    const mdEvent = new MouseEvent('mousedown', {
      bubbles: true,
      cancelable: true,
    });
    quoteBtn.dispatchEvent(mdEvent);
    expect(mdEvent.defaultPrevented).toBe(true);
    fireEvent.click(quoteBtn);
    expect(onQuote).toHaveBeenCalledTimes(1);

    // 3. composeTextWithQuotes 与 Composer 顶部引用胶囊 + Backspace 删除 + 提交拼接
    expect(
      composeTextWithQuotes('帮我解释这一段', [
        { id: 'q1', text: '第一行\n第二行' },
      ]),
    ).toBe('> 第一行\n> 第二行\n\n帮我解释这一段');

    const user = userEvent.setup();
    const onSubmit = vi.fn();
    const backend = new FakeBackend();
    renderWithProviders(
      <Composer
        sessionId="s-quote"
        onSubmit={onSubmit}
        onStop={() => undefined}
      />,
      { shell: createTestShell(backend) },
    );

    act(() => {
      getComposerDraftsActions().addQuote(draftKey('s-quote'), {
        id: 'q-1',
        text: '这是第一条引用的正文内容',
      });
      getComposerDraftsActions().addQuote(draftKey('s-quote'), {
        id: 'q-2',
        text: '这是第二条引用的正文内容',
      });
    });

    expect(screen.getAllByTestId('composer-quote-chip')).toHaveLength(2);

    // 空编辑器首位按 Backspace 删除最后一个引用胶囊
    const editor = screen.getByTestId('composer-editor');
    await user.click(editor);
    await user.keyboard('{Backspace}');
    expect(screen.getAllByTestId('composer-quote-chip')).toHaveLength(1);
    expect(
      getComposerDraftsState().drafts[draftKey('s-quote')]?.quotes,
    ).toHaveLength(1);

    // 输入正文并回车发送 -> 自动前置 Markdown blockquote 且发送后清空
    await user.type(editor, '请展开说明{Enter}');
    expect(onSubmit).toHaveBeenCalledTimes(1);
    expect(onSubmit.mock.calls[0]?.[0]).toBe(
      '> 这是第一条引用的正文内容\n\n请展开说明',
    );
    expect(screen.queryByTestId('composer-quote-chips')).toBeNull();
  });

  it('UAT #13: ComposerQuoteChipsBar renders hover popover preview and removes on × click', async () => {
    const user = userEvent.setup();
    const onRemove = vi.fn();
    renderWithProviders(
      <ComposerQuoteChipsBar
        quotes={[
          { id: 'q-pop', text: '完整引用原文第一行\n完整引用原文第二行' },
        ]}
        onRemove={onRemove}
        defaultPreviewOpen
      />,
    );
    expect(screen.getByTestId('composer-quote-popover')).toHaveTextContent(
      '完整引用原文第一行',
    );
    await user.click(screen.getByTestId('composer-quote-chip-remove'));
    expect(onRemove).toHaveBeenCalledWith('q-pop');
  });

  it('UAT #3 regression: HTML code block survives DraftView(streaming=true) -> StepView(streaming=false) remount via process-level MODULE_RENDER_NONCE', () => {
    const fullHtmlFence = [
      '```html',
      '<!doctype html><html><body><section>Remounted HTML Card</section></body></html>',
      '```',
    ].join('\n');

    // 1. 模拟 DraftView 挂载第 1 个 <Markdown streaming={true} /> 填充 Streamdown 块级缓存
    const first = renderWithProviders(
      <Markdown text={fullHtmlFence} streaming={true} />,
    );
    expect(screen.getByTestId('html-code-block-wrapper')).toBeInTheDocument();
    first.unmount();

    // 2. 模拟 run.ended 后 StepView 挂载全新 <Markdown streaming={false} /> 实例
    renderWithProviders(<Markdown text={fullHtmlFence} streaming={false} />);
    const wrapper = screen.getByTestId('html-code-block-wrapper');
    expect(wrapper).toHaveAttribute('data-mode', 'preview');
    expect(
      screen.getByTestId('html-code-block-preview-iframe'),
    ).toBeInTheDocument();
  });

  it('UAT #7 regression: parses unquoted prose paths (/private/tmp/...:1, (skills.py :26), src/app.ts:10-20) without false positives on URLs or domains', () => {
    const backend = new FakeBackend();
    const shell = createTestShell(backend);
    const md =
      '位置：/private/tmp/repo/SKILL.md:1，详见 (skills.py :26) 与 src/app.ts:10-20；忽略 Node.js、github.com、https://example.com/a/b.ts 与 alice@example.com。';
    const { container } = renderWithProviders(
      <Markdown text={md} streaming={false} />,
      { shell },
    );

    const fileButtons = container.querySelectorAll<HTMLButtonElement>(
      '[data-assistant-ref="file"]',
    );
    const summary = Array.from(fileButtons).map((btn) => ({
      path: btn.dataset.refPath,
      lines: btn.dataset.refLines,
    }));
    expect(summary).toEqual([
      { path: '/private/tmp/repo/SKILL.md', lines: '1' },
      { path: 'skills.py', lines: '26' },
      { path: 'src/app.ts', lines: '10-20' },
    ]);
  });

  it('UAT #8 regression: formats ProcessTrace duration in human-readable seconds/minutes with 工作了 copy', () => {
    const bashCall: ToolCall = {
      callId: 'c-dur',
      name: 'Bash',
      arguments: JSON.stringify({ command: 'echo ok' }),
      output: 'ok',
      outcome: 'success',
      metadata: {},
    };

    const first = renderWithProviders(
      <ProcessTrace
        sessionId="s-dur"
        traceKey="trace-dur-1"
        noiseLevel="show_all"
        durationMs={18_000}
        live={false}
        steps={[
          { kind: 'tools', key: 't-dur-1', turn: false, calls: [bashCall] },
        ]}
      />,
    );
    expect(
      screen.getByRole('button', { name: '工作了 18s' }),
    ).toBeInTheDocument();
    first.unmount();

    const second = renderWithProviders(
      <ProcessTrace
        sessionId="s-dur"
        traceKey="trace-dur-2"
        noiseLevel="show_all"
        durationMs={72_000}
        live={false}
        steps={[
          { kind: 'tools', key: 't-dur-2', turn: false, calls: [bashCall] },
        ]}
      />,
    );
    expect(
      screen.getByRole('button', { name: '工作了 1m 12s' }),
    ).toBeInTheDocument();
    second.unmount();

    renderWithProviders(
      <ProcessTrace
        sessionId="s-dur"
        traceKey="trace-dur-3"
        noiseLevel="show_all"
        durationMs={420}
        live={false}
        steps={[
          { kind: 'tools', key: 't-dur-3', turn: false, calls: [bashCall] },
        ]}
      />,
    );
    expect(
      screen.getByRole('button', { name: '工作了 <1s' }),
    ).toBeInTheDocument();
  });

  it('Wave 1 R2 UAT #7/#8/#9/#10/#11/#13: turn-scoped ChangedFilesCard with inline DiffView, zero RunStart row, TurnRail gray AI summary after owner->run.started, and official brand HarnessIcon SVGs', async () => {
    const user = userEvent.setup();

    // 1. UAT #9: RunStart always returns null (even when open=true)
    const runStartView = renderWithProviders(
      <RunStart at="2026-12-12T10:00:00.000Z" open={true} />,
    );
    expect(runStartView.container.firstChild).toBeNull();
    runStartView.unmount();

    // 2. UAT #13: Brand SVG icons render cleanly with unique mask/filter IDs for multi-instance Antigravity
    const iconsView = renderWithProviders(
      <div>
        <HarnessIcon engine="claude" size={16} />
        <HarnessIcon engine="codex" size={16} />
        <HarnessIcon engine="agy" size={16} />
        <HarnessIcon engine="agy" size={16} />
      </div>,
    );
    expect(
      iconsView.container.querySelector('[data-harness-icon="claude"]'),
    ).not.toBeNull();
    expect(
      iconsView.container.querySelector('[data-harness-icon="codex"]'),
    ).not.toBeNull();
    const agyMasks = iconsView.container.querySelectorAll(
      '[data-harness-icon="agy"] mask',
    );
    expect(agyMasks).toHaveLength(2);
    expect(agyMasks[0]?.id).not.toBe(agyMasks[1]?.id);
    iconsView.unmount();

    // 3. UAT #11: DiffView uses min-w-full w-max table + full-row semantic tokens + sticky gutters
    const parsed = parseUnifiedDiffPatch(
      '--- a/app.ts\n+++ b/app.ts\n@@ -1,2 +1,2 @@\n-const oldVal = 1;\n+const newVal = 2;\n export {};',
    );
    expect(parsed).toHaveLength(1);
    const diffView = renderWithProviders(
      <DiffView path="app.ts" hunks={parsed} />,
    );
    const table = diffView.container.querySelector('table');
    expect(table?.className).toContain('min-w-full');
    expect(table?.className).toContain('w-max');
    const addRow = diffView.container.querySelector('[data-diff-line="add"]');
    const delRow = diffView.container.querySelector('[data-diff-line="del"]');
    expect(addRow?.className).toContain('bg-diff-add-bg');
    expect(delRow?.className).toContain('bg-diff-del-bg');
    diffView.unmount();

    // 4. UAT #7 & #10: owner -> run.started -> text -> run.ended(changed_files) merges into one Turn,
    // produces gray assistantSummary on TurnRail hover, and mounts turn-scoped ChangedFilesCard with inline patch toggle
    const records: RecordLine[] = [
      {
        seq: 1,
        kind: 'item',
        data: {
          item: {
            type: 'message',
            role: 'user',
            content: [{ type: 'input_text', text: '第一轮请创建 hello.ts' }],
          },
          meta: { at: '2026-12-12T10:00:00.000Z', run_id: 'r1' },
        },
      },
      {
        seq: 2,
        kind: 'run.started',
        data: { run_id: 'r1', at: '2026-12-12T10:00:01.000Z' },
      },
      {
        seq: 3,
        kind: 'item',
        data: {
          item: {
            type: 'message',
            role: 'assistant',
            content: [
              {
                type: 'output_text',
                text: '已完成创建 `hello.ts`，并补齐导出函数。\n\n```ts\nexport const hi = () => "hello";\n```',
              },
            ],
          },
          meta: { at: '2026-12-12T10:00:03.000Z', run_id: 'r1' },
        },
      },
      {
        seq: 4,
        kind: 'run.ended',
        data: {
          run_id: 'r1',
          at: '2026-12-12T10:00:04.000Z',
          status: 'completed',
          changed_files: [
            {
              path: 'src/hello.ts',
              change_type: 'added',
              additions: 1,
              deletions: 0,
              patch:
                '--- a/src/hello.ts\n+++ b/src/hello.ts\n@@ -0,0 +1,1 @@\n+export const hi = () => "hello";',
            },
          ],
        } as Extract<RecordLine, { kind: 'run.ended' }>['data'],
      },
      {
        seq: 5,
        kind: 'item',
        data: {
          item: {
            type: 'message',
            role: 'user',
            content: [{ type: 'input_text', text: '第二轮仅问答不改文件' }],
          },
          meta: { at: '2026-12-12T10:01:00.000Z', run_id: 'r2' },
        },
      },
      {
        seq: 6,
        kind: 'run.started',
        data: { run_id: 'r2', at: '2026-12-12T10:01:01.000Z' },
      },
      {
        seq: 7,
        kind: 'item',
        data: {
          item: {
            type: 'message',
            role: 'assistant',
            content: [
              {
                type: 'output_text',
                text: '第二轮纯文本回复摘要，不涉及任何文件修改。',
              },
            ],
          },
          meta: { at: '2026-12-12T10:01:02.000Z', run_id: 'r2' },
        },
      },
      {
        seq: 8,
        kind: 'run.ended',
        data: {
          run_id: 'r2',
          at: '2026-12-12T10:01:03.000Z',
          status: 'completed',
        },
      },
    ];

    const built = buildSteps(records);
    const runEnded1 = built.steps.find(
      (s): s is Extract<(typeof built.steps)[number], { kind: 'run.ended' }> =>
        s.kind === 'run.ended' && s.runId === 'r1',
    );
    expect(runEnded1?.changedFiles).toHaveLength(1);
    expect(runEnded1?.changedFiles[0]?.path).toBe('src/hello.ts');

    const transcriptView = renderWithProviders(
      <Transcript
        sessionId="s-wave1-r2-b2"
        transcript={{
          records,
          firstSeq: 1,
          lastSeq: 8,
          status: 'ready',
          error: null,
          hasMoreBefore: false,
          loadingOlder: false,
          olderError: null,
          loadOlder: () => Promise.resolve(),
          reload: () => undefined,
        }}
        outgoing={[]}
        runningRunId={null}
      />,
    );

    // Only Turn 1 renders a ChangedFilesCard (Turn 2 has zero file changes)
    expect(screen.getAllByTestId('changed-files-card')).toHaveLength(1);
    const patchToggle = screen.getByTestId('changed-file-patch-toggle');
    await user.click(patchToggle);
    expect(screen.getByTestId('changed-file-patch-panel')).toBeInTheDocument();

    // Hover TurnRail tick 0 -> shows user prompt AND gray AI reply summary (with fenced code stripped)
    await user.hover(screen.getByTestId('turn-rail-tick-0'));
    const railCard = screen.getByTestId('turn-rail-preview-card');
    expect(railCard).toHaveTextContent('第一轮请创建 hello.ts');
    expect(screen.getByTestId('turn-rail-assistant-summary')).toHaveTextContent(
      '已完成创建 hello.ts，并补齐导出函数。',
    );
    expect(
      screen.getByTestId('turn-rail-assistant-summary'),
    ).not.toHaveTextContent('export const hi');

    // Hover TurnRail tick 1 -> shows Turn 2 gray AI summary
    await user.hover(screen.getByTestId('turn-rail-tick-1'));
    expect(screen.getByTestId('turn-rail-assistant-summary')).toHaveTextContent(
      '第二轮纯文本回复摘要，不涉及任何文件修改。',
    );
    transcriptView.unmount();
  });

  it('Wave 1 R2 B2 P1-1: parseUnifiedDiffPatch skips subsequent ---/+++ headers while preserving genuine -- code deletions', () => {
    const concatenatedPatch = [
      '--- a/src/demo.sql',
      '+++ b/src/demo.sql',
      '@@ -1,3 +1,3 @@',
      ' SELECT 1;',
      '--- old comment',
      '+-- new comment',
      ' SELECT 2;',
      'diff --git a/src/demo.sql b/src/demo.sql',
      'index 1111111..2222222 100644',
      '--- a/src/demo.sql',
      '+++ b/src/demo.sql',
      '@@ -10,2 +10,2 @@',
      '-SELECT 3;',
      '+SELECT 4;',
      ' SELECT 5;',
    ].join('\n');

    const hunks = parseUnifiedDiffPatch(concatenatedPatch);
    expect(hunks).toHaveLength(2);
    expect(hunks[0]?.lines).toEqual([
      ' SELECT 1;',
      '--- old comment',
      '+-- new comment',
      ' SELECT 2;',
    ]);
    expect(hunks[1]?.lines).toEqual(['-SELECT 3;', '+SELECT 4;', ' SELECT 5;']);
    const allLines = hunks.flatMap((h) => h.lines);
    expect(allLines.some((l) => l.includes('--- a/'))).toBe(false);
    expect(allLines.some((l) => l.includes('+++ b/'))).toBe(false);
  });

  it('Wave 1 R2 B2 P2-4: ChangedFilesCard auto-collapses when defaultExpanded transitions true -> false while keeping manual toggle', async () => {
    const user = userEvent.setup();
    const files = [
      {
        path: 'src/a.ts',
        changeType: 'modified' as const,
        added: 1,
        deleted: 1,
      },
    ];
    function Harness() {
      const [isLatest, setIsLatest] = useState(true);
      const [, setTick] = useState(0);
      return (
        <div>
          <button
            type="button"
            data-testid="simulate-next-turn"
            onClick={() => {
              setIsLatest(false);
            }}
          >
            next
          </button>
          <button
            type="button"
            data-testid="simulate-noop-rerender"
            onClick={() => {
              setTick((n) => n + 1);
            }}
          >
            tick
          </button>
          <ChangedFilesCard files={files} defaultExpanded={isLatest} />
        </div>
      );
    }

    renderWithProviders(<Harness />);
    const toggle = screen.getByTestId('changed-files-toggle');
    expect(toggle).toHaveAttribute('aria-expanded', 'true');
    expect(screen.getByTestId('changed-file-row')).toBeInTheDocument();

    // New turn arrives: defaultExpanded flips true -> false -> auto-collapses
    await user.click(screen.getByTestId('simulate-next-turn'));
    expect(toggle).toHaveAttribute('aria-expanded', 'false');
    expect(
      screen.getByTestId('changed-file-row').closest('.grid')?.className,
    ).toContain('grid-rows-[0fr]');

    // User can still manually re-open historical card and it stays open across re-renders
    await user.click(toggle);
    expect(toggle).toHaveAttribute('aria-expanded', 'true');
    expect(
      screen.getByTestId('changed-file-row').closest('.grid')?.className,
    ).toContain('grid-rows-[1fr]');
    await user.click(screen.getByTestId('simulate-noop-rerender'));
    expect(toggle).toHaveAttribute('aria-expanded', 'true');
  });
});
