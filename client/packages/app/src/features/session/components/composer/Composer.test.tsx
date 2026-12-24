import { fireEvent, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { StrictMode } from 'react';
import { describe, expect, it, vi } from 'vitest';

import { IMAGE_MAX_BYTES } from '../../model/images';
import { NewSessionView } from '../NewSessionView';
import { getSideChatState } from '../transcript/side-chat-store';

import { Composer } from './Composer';

import {
  draftKey,
  getComposerDraftsActions,
  getComposerDraftsState,
} from '@/store/composer-drafts';
import { FakeBackend } from '@/testing/fake-backend';
import { SEED_BOT_IDS } from '@/testing/fake-seed';
import {
  createTestShell,
  renderWithProviders,
} from '@/testing/RenderWithProviders';

function setup(
  props: Partial<Parameters<typeof Composer>[0]> = {},
  backend = new FakeBackend(),
) {
  const onSubmit = vi.fn<Parameters<typeof Composer>[0]['onSubmit']>();
  const onStop = vi.fn();
  const user = userEvent.setup();
  const shell = createTestShell(backend);
  renderWithProviders(
    <Composer sessionId="s1" onSubmit={onSubmit} onStop={onStop} {...props} />,
    { shell },
  );
  const box = screen.getByRole('textbox', { name: '消息' });
  return { onSubmit, onStop, user, box, backend, shell };
}

describe('Composer (Tiptap Rich Editor)', () => {
  it('Enter sends, Shift+Enter inserts a newline, and the draft clears', async () => {
    const { onSubmit, user, box } = setup();
    await user.type(box, '第一行{Shift>}{Enter}{/Shift}第二行');
    expect(box.textContent).toContain('第一行');
    expect(box.textContent).toContain('第二行');

    await user.keyboard('{Enter}');
    expect(onSubmit).toHaveBeenCalledTimes(1);
    const [text, attachments, meta] = onSubmit.mock.calls[0] ?? [];
    expect(text).toBe('第一行\n第二行');
    expect(attachments).toEqual([]);
    expect(meta?.segments).toEqual([{ type: 'text', text: '第一行\n第二行' }]);
    expect(box.textContent.trim()).toBe('');
    expect(getComposerDraftsState().drafts[draftKey('s1')]).toBeUndefined();
  });

  it('interleaves multiple inline @bot mentions in exact user order with zero floating Bot bar above Composer', async () => {
    const backend = new FakeBackend();
    // 即使外部 store 中残留 bot 芯片，Composer 上方也绝不渲染悬浮 Bot 栏。
    getComposerDraftsActions().addComposerChip(draftKey('s1'), {
      id: 'bot:dev-lead',
      type: 'bot',
      label: '@dev-lead',
      botId: 'dev-lead',
    });
    const { onSubmit, user, box } = setup({}, backend);

    await waitFor(() => {
      expect(
        screen.queryByRole('button', { name: '移除 @dev-lead' }),
      ).toBeNull();
    });

    await user.type(box, 'Ask @dev');
    const botListbox = await screen.findByRole('listbox', { name: '选择 Bot' });
    expect(
      within(botListbox).getByRole('option', { name: /Dev Lead/ }),
    ).toBeInTheDocument();
    await user.keyboard('{Enter}');

    // 确认原子芯片渲染在编辑器内部、不含 `@` 符号且无上方悬浮 Bot 栏。
    const firstBotToken = box.querySelector(
      `[data-token-kind="bot_mention"][data-token-id="${SEED_BOT_IDS.devLead}"]`,
    );
    expect(firstBotToken).not.toBeNull();
    expect(firstBotToken).toHaveTextContent('Dev Lead');
    expect(firstBotToken?.textContent).not.toMatch(/^[@/$#]/);

    // 原子块插入后自动补一个空格，紧接打字无需手动敲空格也绝不粘连或产双空格。
    await user.keyboard('to check this then @res');
    const secondListbox = await screen.findByRole('listbox', {
      name: '选择 Bot',
    });
    expect(
      within(secondListbox).getByRole('option', { name: /Researcher/ }),
    ).toBeInTheDocument();
    await user.keyboard('{Enter}');
    const secondBotToken = box.querySelector(
      `[data-token-kind="bot_mention"][data-token-id="${SEED_BOT_IDS.researcher}"]`,
    );
    expect(secondBotToken).toHaveTextContent('Researcher');
    expect(secondBotToken?.textContent).not.toMatch(/^[@/$#]/);
    await user.keyboard('fix tests{Enter}');

    expect(onSubmit).toHaveBeenCalledTimes(1);
    const [plainText, _attachments, meta] = onSubmit.mock.calls[0] ?? [];
    expect(plainText).toBe(
      'Ask @Dev Lead to check this then @Researcher fix tests',
    );
    expect(meta?.mentionedBotIds).toEqual([
      SEED_BOT_IDS.devLead,
      SEED_BOT_IDS.researcher,
    ]);
    expect(meta?.segments).toEqual([
      { type: 'text', text: 'Ask ' },
      {
        type: 'bot_mention',
        bot_id: SEED_BOT_IDS.devLead,
        name: 'Dev Lead',
      },
      { type: 'text', text: ' to check this then ' },
      {
        type: 'bot_mention',
        bot_id: SEED_BOT_IDS.researcher,
        name: 'Researcher',
      },
      { type: 'text', text: ' fix tests' },
    ]);
  });

  it('inserts / command and / skill atomic chips and deletes each atomically in ONE Backspace or Delete keystroke', async () => {
    const { user, box } = setup();

    // 1. 文档首选择 /plan 变为行内原子块，然后一次 Backspace 整块删除。
    await user.type(box, '/plan');
    const slashList = await screen.findByRole('listbox', { name: '指令' });
    expect(
      within(slashList).getByRole('option', { name: /\/plan/ }),
    ).toBeInTheDocument();
    await user.keyboard('{Enter}');

    const planToken = box.querySelector(
      '[data-token-kind="slash_command"][data-token-id="/plan"]',
    );
    expect(planToken).not.toBeNull();
    expect(planToken).toHaveTextContent('plan');
    expect(planToken?.textContent).not.toContain('/');

    await user.keyboard('{Backspace}');
    expect(box.querySelector('[data-composer-token="true"]')).toBeNull();
    expect(box.textContent.trim()).toBe('');

    // 2. 句中敲 `/rev` 仅展示 Skills，选中变为无符号 `skill_ref` 原子块，左移后一次 Delete 整块删除。
    await user.type(box, 'run /rev');
    const skillList = await screen.findByRole('listbox', { name: '指令' });
    expect(
      within(skillList).getByRole('option', { name: /\/review/ }),
    ).toBeInTheDocument();
    await user.keyboard('{Enter}');

    const skillToken = box.querySelector(
      '[data-token-kind="skill_ref"][data-token-id="skill:review"]',
    );
    expect(skillToken).not.toBeNull();
    expect(skillToken).toHaveTextContent('review');
    expect(skillToken?.textContent).not.toContain('$');

    // 自动补空格后光标在空格右侧，左移两步越过空格与原子块至芯片前侧，再一次 Delete 整块删除。
    await user.keyboard('{ArrowLeft}{ArrowLeft}{Delete}');
    expect(box.querySelector('[data-composer-token="true"]')).toBeNull();

    // 3. 选择 @__init__.py 文件变为无 `@` 符号的行内原子块并单次 Backspace 整删。
    await user.type(box, '@__init__');
    const fileList = await screen.findByRole('listbox', { name: '选择 Bot' });
    expect(
      within(fileList).getByRole('option', { name: /__init__\.py/ }),
    ).toBeInTheDocument();
    await user.keyboard('{Enter}');

    const fileToken = box.querySelector('[data-token-kind="file_mention"]');
    expect(fileToken).not.toBeNull();
    expect(fileToken).toHaveTextContent('__init__.py');
    expect(fileToken?.textContent).not.toContain('@');

    await user.keyboard('{Backspace}');
    expect(box.querySelector('[data-composer-token="true"]')).toBeNull();
  });

  it('renders conditional footer description bar on / suggest without aria-live and hides it on @ file items', async () => {
    const { user, box } = setup();
    await user.type(box, 'run /');

    const descBar = await screen.findByTestId('suggest-description-bar');
    expect(descBar).not.toHaveAttribute('aria-live');
    expect(descBar.textContent.trim().length).toBeGreaterThan(0);

    await user.keyboard('{ArrowDown}');
    const secondDesc = screen.getByTestId(
      'suggest-description-bar',
    ).textContent;
    expect(secondDesc.trim().length).toBeGreaterThan(0);

    // 切换到 `@` 文件项（无描述）时隐藏底部描述条
    await user.keyboard('{Escape}');
    await user.type(box, ' @__init__');
    await screen.findByRole('listbox', { name: '选择 Bot' });
    expect(screen.queryByTestId('suggest-description-bar')).toBeNull();
  });

  it('supports progressive @bot > Chats ▸ drill-down (click or ArrowRight) to insert an optional session-scoped bot_mention chip without forcing session selection on default pick', async () => {
    const backend = new FakeBackend();
    const { onSubmit, user, box } = setup(
      {
        chatsByBotOverride: new Map([
          [
            SEED_BOT_IDS.devLead,
            [
              {
                sessionId: 's-acl',
                botId: SEED_BOT_IDS.devLead,
                title: 'AgentCatalog 权限审查',
                branch: 'refactor/acl',
              },
            ],
          ],
        ]),
      },
      backend,
    );

    // 1. 95% 默认路径：直接按 Enter 选中 Bot，不强迫选会话，自动补空格且不携带 session_id
    await user.type(box, '@dev');
    await screen.findByRole('listbox', { name: '选择 Bot' });
    expect(
      screen.getByTestId(`mention-chats-drill-${SEED_BOT_IDS.devLead}`),
    ).toBeInTheDocument();
    await user.keyboard('{Enter}');
    const defaultBotChip = box.querySelector(
      `[data-token-kind="bot_mention"][data-token-id="${SEED_BOT_IDS.devLead}"]`,
    );
    expect(defaultBotChip).not.toBeNull();
    expect(
      within(defaultBotChip as HTMLElement).queryByTestId(
        'token-session-scope',
      ),
    ).toBeNull();

    // 2. 5% 精准路径：紧接着输入 `@dev` 并点击行右侧 `会话 ▸` 钻取选中特定会话
    await user.keyboard('然后 @dev');
    await screen.findByRole('listbox', { name: '选择 Bot' });
    fireEvent.mouseDown(
      screen.getByTestId(`mention-chats-drill-${SEED_BOT_IDS.devLead}`),
    );

    const chatsList = await screen.findByRole('listbox', {
      name: /Dev Lead 其他对话/,
    });
    expect(
      within(chatsList).getByRole('option', { name: /AgentCatalog 权限审查/ }),
    ).toBeInTheDocument();

    // 按 ← 可返回，按 → 可再次进入
    await user.keyboard('{ArrowLeft}');
    await screen.findByRole('listbox', { name: '选择 Bot' });
    await user.keyboard('{ArrowRight}');
    await screen.findByRole('listbox', { name: /Dev Lead 其他对话/ });

    await user.keyboard('{Enter}');
    const scopedBotChip = box.querySelector(
      '[data-token-kind="bot_mention"][data-token-session-id="s-acl"]',
    );
    expect(scopedBotChip).not.toBeNull();
    expect(scopedBotChip).toHaveTextContent('Dev Lead');
    expect(
      within(scopedBotChip as HTMLElement).getByTestId('token-session-scope'),
    ).toHaveTextContent('· AgentCatalog 权限审查');

    await user.keyboard('检查回归{Enter}');
    expect(onSubmit).toHaveBeenCalledTimes(1);
    expect(onSubmit.mock.calls[0]?.[0]).toBe(
      '@Dev Lead 然后 @Dev Lead 检查回归',
    );
    expect(onSubmit.mock.calls[0]?.[2]?.mentionedBotIds).toEqual([
      SEED_BOT_IDS.devLead,
      SEED_BOT_IDS.devLead,
    ]);
    expect(onSubmit.mock.calls[0]?.[2]?.segments).toEqual([
      {
        type: 'bot_mention',
        bot_id: SEED_BOT_IDS.devLead,
        name: 'Dev Lead',
      },
      { type: 'text', text: ' 然后 ' },
      {
        type: 'bot_mention',
        bot_id: SEED_BOT_IDS.devLead,
        name: 'Dev Lead',
        session_id: 's-acl',
        session_title: 'AgentCatalog 权限审查',
      },
      { type: 'text', text: ' 检查回归' },
    ]);
  });

  it('auto-appends a single trailing space without double-spacing when replacing @bot before existing whitespace', async () => {
    const { onSubmit, user, box } = setup();
    await user.type(box, '先看 hello');
    // 将光标移到 `先看 ` 与 `hello` 之间，再输入 `@dev` 并选中（紧邻右侧已有空格或文字）
    await user.keyboard(
      '{ArrowLeft}{ArrowLeft}{ArrowLeft}{ArrowLeft}{ArrowLeft}@dev',
    );
    await screen.findByRole('listbox', { name: '选择 Bot' });
    await user.keyboard('{Enter}');
    await user.keyboard('{Enter}');

    expect(onSubmit).toHaveBeenCalledTimes(1);
    expect(onSubmit.mock.calls[0]?.[0]).toBe('先看 @Dev Lead hello');
  });

  it('selects all text and atomic chips via Ctrl+A / Cmd+A and clears them deterministically on Backspace', async () => {
    const { user, box } = setup();
    await user.type(box, 'Ask @dev');
    await screen.findByRole('listbox', { name: '选择 Bot' });
    await user.keyboard('{Enter}and /rev');
    await screen.findByRole('listbox', { name: '指令' });
    await user.keyboard('{Enter}');

    expect(box.querySelectorAll('[data-composer-token="true"]')).toHaveLength(
      2,
    );

    // 模拟 Linux/Windows Ctrl+A 全选 + Backspace 清空全部芯片与文本
    fireEvent.keyDown(box, { key: 'a', ctrlKey: true });
    await user.keyboard('{Backspace}');
    expect(box.querySelectorAll('[data-composer-token="true"]')).toHaveLength(
      0,
    );
    expect(box.textContent.trim()).toBe('');
  });

  it('protects IME composition: Enter does not submit and Backspace does not delete atomic chip while composing', async () => {
    const { onSubmit, user, box } = setup();
    await user.type(box, '/plan');
    await screen.findByRole('listbox', { name: '指令' });
    await user.keyboard('{Enter}');
    expect(box.querySelector('[data-composer-token="true"]')).not.toBeNull();

    // 模拟中文 IME 组字开始
    fireEvent.compositionStart(box);
    fireEvent.keyDown(box, { key: 'Enter', isComposing: true });
    fireEvent.keyDown(box, { key: 'Backspace', isComposing: true });
    expect(onSubmit).not.toHaveBeenCalled();
    expect(box.querySelector('[data-composer-token="true"]')).not.toBeNull();

    // 组字结束，正常按键恢复生效
    fireEvent.compositionEnd(box);
    await user.keyboard('{Enter}');
    expect(onSubmit).toHaveBeenCalledTimes(1);
  });

  it('morphs Stop ↔ Steer/Queue while running and supports ⌘Enter invert, ⌥Up recall, and ⇧⌘Enter promote', async () => {
    const { onSubmit, onStop, user, box } = setup({
      sessionId: null,
      running: true,
    });

    // 空输入态：显示红色 Stop 按钮
    const stopBtn = screen.getByRole('button', { name: '停止' });
    expect(stopBtn).toHaveAttribute('data-action-mode', 'stop');
    await user.click(stopBtn);
    expect(onStop).toHaveBeenCalledTimes(1);

    // 键入任意字符：平滑变形为钴蓝 Steer 按钮
    await user.type(box, '先补单测');
    const steerBtn = screen.getByRole('button', { name: '插队' });
    expect(steerBtn).toHaveAttribute('data-action-mode', 'steer');

    // ⌘Enter 单次反转为 Queue（加入行内队列条而非立即发送）
    await user.keyboard('{Meta>}{Enter}{/Meta}');
    expect(onSubmit).not.toHaveBeenCalled();
    expect(screen.getByTestId('composer-queue-bar')).toHaveTextContent(
      '先补单测',
    );

    // 清空后按钮回到 Stop 态
    expect(screen.getByRole('button', { name: '停止' })).toHaveAttribute(
      'data-action-mode',
      'stop',
    );

    // ⌥Up 撤回队尾到编辑器编辑
    await user.keyboard('{Alt>}{ArrowUp}{/Alt}');
    expect(screen.queryByTestId('composer-queue-bar')).toBeNull();
    expect(box.textContent).toContain('先补单测');

    // 重新 ⌘Enter 入队，再用 ⇧⌘Enter 立即发射队首
    await user.keyboard('{Meta>}{Enter}{/Meta}');
    expect(screen.getByTestId('composer-queue-bar')).toBeInTheDocument();
    await user.keyboard('{Meta>}{Shift>}{Enter}{/Shift}{/Meta}');
    expect(onSubmit).toHaveBeenCalledTimes(1);
    expect(onSubmit.mock.calls[0]?.[0]).toBe('先补单测');
    expect(onSubmit.mock.calls[0]?.[2]?.deliveryMode).toBe('steer');
    expect(screen.queryByTestId('composer-queue-bar')).toBeNull();
  });

  it('disables only the send button while busy', async () => {
    const { onSubmit, user, box } = setup({ sessionId: null, busy: true });
    await user.type(box, '你好{Enter}');
    expect(box).toBeEnabled();
    expect(box.textContent).toContain('你好');
    expect(screen.getByRole('button', { name: '发送' })).toBeDisabled();
    expect(onSubmit).not.toHaveBeenCalled();
  });

  it('browses what the owner said with ↑ and ↓ when empty', async () => {
    const { user, box } = setup({ history: ['旧的', '新的'] });
    await user.click(box);
    await user.keyboard('{ArrowUp}');
    expect(box.textContent).toBe('新的');
    await user.keyboard('{ArrowUp}');
    expect(box.textContent).toBe('旧的');
    await user.keyboard('{ArrowDown}{ArrowDown}');
    expect(box.textContent).toBe('');
  });

  it('keeps drafts per session and attaches files while rejecting an oversized image', async () => {
    const { onSubmit, user, box } = setup();
    await user.type(box, '没写完');
    expect(getComposerDraftsState().drafts[draftKey('s1')]?.text).toBe(
      '没写完',
    );

    const input = screen.getByTestId('composer-file');
    const pdf = new File(['%PDF'], '报价.pdf', { type: 'application/pdf' });
    fireEvent.change(input, { target: { files: [pdf] } });
    await screen.findByText('报价.pdf');

    const big = new File(['x'], 'big.png', { type: 'image/png' });
    Object.defineProperty(big, 'size', { value: IMAGE_MAX_BYTES + 1 });
    fireEvent.change(input, { target: { files: [big] } });
    await screen.findByText(/图片超过/);

    await user.click(box);
    await user.keyboard('{Enter}');
    await waitFor(() => {
      expect(onSubmit).toHaveBeenCalledTimes(1);
    });
    const [text, attachments] = onSubmit.mock.calls[0] ?? [];
    expect(text).toBe('没写完');
    expect(attachments).toEqual([
      expect.objectContaining({ kind: 'file', name: '报价.pdf' }),
    ]);
  });

  it('produces zero React StrictMode render-update warnings and submits strictly once on ⇧⌘Enter promote', async () => {
    const consoleErrorSpy = vi
      .spyOn(console, 'error')
      .mockImplementation(() => {});
    try {
      const onSubmit = vi.fn<Parameters<typeof Composer>[0]['onSubmit']>();
      const user = userEvent.setup();
      const shell = createTestShell(new FakeBackend());
      renderWithProviders(
        <StrictMode>
          <Composer sessionId={null} running onSubmit={onSubmit} />
        </StrictMode>,
        { shell },
      );
      const box = screen.getByRole('textbox', { name: '消息' });

      // 触发三触发器并入队、核验队列预览芯片不带 `@` 符号、撤回、再次入队后使用 ⇧⌘Enter 立即发射队首
      await user.type(box, '@dev');
      await screen.findByRole('listbox', { name: '选择 Bot' });
      await user.keyboard('{Enter} 检查 StrictMode');
      await user.keyboard('{Meta>}{Enter}{/Meta}');
      const queueBar = screen.getByTestId('composer-queue-bar');
      expect(queueBar).toBeInTheDocument();
      const queuedBotChip = queueBar.querySelector(
        '[data-composer-queue-token="true"][data-token-kind="bot_mention"]',
      );
      expect(queuedBotChip).toHaveTextContent('Dev Lead');
      expect(queuedBotChip?.textContent).not.toContain('@');

      await user.keyboard('{Alt>}{ArrowUp}{/Alt}');
      expect(screen.queryByTestId('composer-queue-bar')).toBeNull();

      await user.keyboard('{Meta>}{Enter}{/Meta}');
      await user.keyboard('{Meta>}{Shift>}{Enter}{/Shift}{/Meta}');

      expect(onSubmit).toHaveBeenCalledTimes(1);
      expect(consoleErrorSpy).not.toHaveBeenCalled();
    } finally {
      consoleErrorSpy.mockRestore();
    }
  });

  it('auto-parses pasted plain text with @, /, # into symbol-free atomic chips while leaving $skills/emails/URLs/currency/hex/headings untouched', async () => {
    const { onSubmit, user, box } = setup();
    await user.click(box);

    const pasted =
      'Ask @Dev Lead check @src/foo/bar.ts with /skill:review /compact #sprint-review\nEmail alice@example.com https://example.com/a/b $100 $PATH #fff # Title';
    fireEvent.paste(box, {
      clipboardData: {
        files: [],
        getData: (type: string) => (type === 'text/plain' ? pasted : ''),
      },
    });

    await waitFor(() => {
      expect(box.querySelectorAll('[data-composer-token="true"]')).toHaveLength(
        5,
      );
    });

    const botChip = box.querySelector(
      `[data-token-kind="bot_mention"][data-token-id="${SEED_BOT_IDS.devLead}"]`,
    );
    const fileChip = box.querySelector(
      '[data-token-kind="file_mention"][data-token-id="src/foo/bar.ts"]',
    );
    const skillChip = box.querySelector(
      '[data-token-kind="skill_ref"][data-token-id="skill:review"]',
    );
    const cmdChip = box.querySelector(
      '[data-token-kind="slash_command"][data-token-id="/compact"]',
    );
    const chatChip = box.querySelector(
      '[data-token-kind="chat_mention"][data-token-id="sprint-review"]',
    );

    expect(botChip).toHaveTextContent('Dev Lead');
    expect(fileChip).toHaveTextContent('bar.ts');
    expect(skillChip).toHaveTextContent('review');
    expect(cmdChip).toHaveTextContent('compact');
    expect(chatChip).toHaveTextContent('sprint-review');
    for (const chip of [botChip, fileChip, skillChip, cmdChip, chatChip]) {
      expect(chip?.textContent).not.toMatch(/^[@/$#]/);
    }

    // 确认反例保持纯文本且未产生额外芯片
    expect(box.textContent).toContain('alice@example.com');
    expect(box.textContent).toContain('https://example.com/a/b');
    expect(box.textContent).toContain('$100');
    expect(box.textContent).toContain('#fff');
    expect(box.textContent).toContain('# Title');

    // 提交时保持结构化 segments[] 顺序
    await user.keyboard('{Enter}');
    expect(onSubmit).toHaveBeenCalledTimes(1);
    const [_plain, _attachments, meta] = onSubmit.mock.calls[0] ?? [];
    expect(meta?.mentionedBotIds).toEqual([SEED_BOT_IDS.devLead]);
    expect(meta?.segments.filter((seg) => seg.type !== 'text')).toEqual([
      {
        type: 'bot_mention',
        bot_id: SEED_BOT_IDS.devLead,
        name: 'Dev Lead',
      },
      { type: 'file_mention', path: 'src/foo/bar.ts', label: 'bar.ts' },
      {
        type: 'skill_ref',
        skill_id: 'skill:review',
        name: 'review',
        source: 'project',
      },
      { type: 'slash_command', command: '/compact', source: 'builtin' },
      {
        type: 'chat_mention',
        session_id: 'sprint-review',
        bot_id: '',
        title: 'sprint-review',
      },
    ]);
  });

  it('honestly shows unbound workspace in footer when session has null project_id/worktree_id instead of faking projects[0], and persists selection via PATCH', async () => {
    const backend = new FakeBackend();
    const unboundSession = backend.addSession({
      title: '未绑定工作区的会话',
      project_id: null,
      worktree_id: null,
    });
    const user = userEvent.setup();
    const shell = createTestShell(backend);

    renderWithProviders(
      <Composer sessionId={unboundSession.id} onSubmit={vi.fn()} />,
      { shell },
    );

    const trigger = await screen.findByTestId('composer-worktree-trigger');
    expect(trigger).toHaveAttribute('data-workspace-bound', 'false');
    expect(
      within(trigger).getByTestId('composer-worktree-unbound'),
    ).toHaveTextContent('未绑定本地工作目录');
    expect(
      within(trigger).queryByTestId('composer-worktree-branch'),
    ).toBeNull();

    // 点击选择工作区后真实调用 PATCH /v1/sessions/:id 持久化绑定
    await user.click(trigger);
    const popover = await screen.findByTestId('composer-worktree-popover');
    const firstProject = backend.projects[0];
    const firstWorktree = backend.worktrees.find(
      (wt) => wt.project_id === firstProject?.id,
    );
    if (!firstProject || !firstWorktree) {
      throw new Error('expected seed project and worktree');
    }
    const wtBtn = popover.querySelector<HTMLButtonElement>(
      `[data-worktree-id="${firstWorktree.id}"]`,
    );
    if (!wtBtn) throw new Error('expected worktree option button');
    await user.click(wtBtn);

    await waitFor(() => {
      const patchReq = backend.requests.find(
        (req) =>
          req.method === 'PATCH' &&
          req.path === `/v1/sessions/${unboundSession.id}`,
      );
      expect(patchReq?.body).toMatchObject({
        project_id: firstProject.id,
        worktree_id: firstWorktree.id,
      });
    });
    expect(screen.getByTestId('composer-worktree-trigger')).toHaveAttribute(
      'data-workspace-bound',
      'true',
    );
    expect(screen.getByTestId('composer-worktree-branch')).toHaveTextContent(
      firstWorktree.branch,
    );
  });

  it('forwards bound bot project_id and primary worktree_id when creating a new project session from NewSessionView', async () => {
    const backend = new FakeBackend();
    const devLead = backend.bots.find((b) => b.id === SEED_BOT_IDS.devLead);
    const firstProject = backend.projects[0];
    const primaryWorktree = backend.worktrees.find(
      (wt) => wt.project_id === firstProject?.id && wt.is_primary,
    );
    if (!devLead || !firstProject || !primaryWorktree) {
      throw new Error('expected seed bot, project, and primary worktree');
    }
    devLead.project_ids = [firstProject.id];

    const user = userEvent.setup();
    const shell = createTestShell(backend);
    renderWithProviders(
      <NewSessionView lockedBotId={devLead.id} sessionKind="project" />,
      { shell },
    );

    await waitFor(() => {
      expect(screen.getByTestId('composer-worktree-trigger')).toHaveAttribute(
        'data-workspace-bound',
        'true',
      );
    });

    const box = screen.getByRole('textbox', { name: '消息' });
    await user.type(box, '检查项目文件{Enter}');

    await waitFor(() => {
      const createReq = backend.requests.find(
        (req) => req.method === 'POST' && req.path === '/v1/sessions',
      );
      expect(createReq?.body).toMatchObject({
        bot_id: devLead.id,
        session_kind: 'project',
        project_id: firstProject.id,
        worktree_id: primaryWorktree.id,
      });
    });
  });

  it('sends worktree_id: null instead of leaking old default worktree_id when switching NewSessionView to a project without worktrees', async () => {
    const backend = new FakeBackend();
    const devLead = backend.bots.find((b) => b.id === SEED_BOT_IDS.devLead);
    const firstProject = backend.projects[0];
    if (!devLead || !firstProject) {
      throw new Error('expected seed bot and project');
    }
    devLead.project_ids = [firstProject.id];

    const emptyProjectId = 'proj_no_worktrees';
    backend.projects.push({
      ...firstProject,
      id: emptyProjectId,
      name: 'docs-only',
      root_path: '/tmp/docs-only',
    });

    const user = userEvent.setup();
    const shell = createTestShell(backend);
    renderWithProviders(
      <NewSessionView lockedBotId={devLead.id} sessionKind="project" />,
      { shell },
    );

    const trigger = await screen.findByTestId('composer-worktree-trigger');
    await waitFor(() => {
      expect(trigger).toHaveAttribute('data-workspace-bound', 'true');
    });

    // 在 Footer 切换到没有 worktree 的第二个项目
    await user.click(trigger);
    const popover = await screen.findByTestId('composer-worktree-popover');
    const docsGroup = within(popover)
      .getByText('docs-only')
      .closest('div')?.parentElement;
    if (!docsGroup) throw new Error('expected docs-only project group');
    await user.click(within(docsGroup).getByRole('button', { name: 'main' }));

    const box = screen.getByRole('textbox', { name: '消息' });
    await user.type(box, '在新项目开会话{Enter}');

    await waitFor(() => {
      const createReq = backend.requests.find(
        (req) => req.method === 'POST' && req.path === '/v1/sessions',
      );
      expect(createReq?.body).toMatchObject({
        bot_id: devLead.id,
        session_kind: 'project',
        project_id: emptyProjectId,
        worktree_id: null,
      });
    });
  });

  it('auto-scrolls .ello-composer-editor during left-button drag selection near edges and cleans up RAF on pointerup', () => {
    const rafQueue: Array<{ id: number; cb: FrameRequestCallback }> = [];
    let nextRafId = 1;
    const rafSpy = vi
      .spyOn(window, 'requestAnimationFrame')
      .mockImplementation((cb) => {
        const id = nextRafId;
        nextRafId += 1;
        rafQueue.push({ id, cb });
        return id;
      });
    const cancelSpy = vi
      .spyOn(window, 'cancelAnimationFrame')
      .mockImplementation((id) => {
        const idx = rafQueue.findIndex((item) => item.id === id);
        if (idx >= 0) rafQueue.splice(idx, 1);
      });

    try {
      const { box } = setup();
      Object.defineProperty(box, 'scrollHeight', {
        configurable: true,
        value: 600,
      });
      Object.defineProperty(box, 'clientHeight', {
        configurable: true,
        value: 200,
      });
      box.scrollTop = 100;
      vi.spyOn(box, 'getBoundingClientRect').mockReturnValue({
        top: 100,
        bottom: 300,
        left: 0,
        right: 400,
        width: 400,
        height: 200,
        x: 0,
        y: 100,
        toJSON: () => ({}),
      });

      // 按住左键向下拖过底部边界触发向下滚屏
      fireEvent.pointerDown(box, {
        button: 0,
        buttons: 1,
        pointerId: 1,
        pointerType: 'mouse',
        clientY: 200,
      });
      fireEvent.pointerMove(window, {
        button: 0,
        buttons: 1,
        pointerId: 1,
        pointerType: 'mouse',
        clientY: 320,
      });

      expect(rafQueue.length).toBeGreaterThan(0);
      const downFrame = rafQueue.shift();
      downFrame?.cb(16);
      expect(box.scrollTop).toBeGreaterThan(100);
      const afterDown = box.scrollTop;

      // 拖过顶部边界触发向上滚屏
      fireEvent.pointerMove(window, {
        button: 0,
        buttons: 1,
        pointerId: 1,
        pointerType: 'mouse',
        clientY: 80,
      });
      const upFrame = rafQueue.shift();
      upFrame?.cb(32);
      expect(box.scrollTop).toBeLessThan(afterDown);

      // 松开左键立即销毁 RAF 与监听，后续移动不再滚屏
      fireEvent.pointerUp(window, { button: 0, pointerId: 1 });
      const settledScrollTop = box.scrollTop;
      expect(cancelSpy).toHaveBeenCalled();
      expect(rafQueue).toHaveLength(0);

      fireEvent.pointerMove(window, {
        button: 0,
        buttons: 1,
        pointerId: 1,
        pointerType: 'mouse',
        clientY: 350,
      });
      expect(rafQueue).toHaveLength(0);
      expect(box.scrollTop).toBe(settledScrollTop);
    } finally {
      rafSpy.mockRestore();
      cancelSpy.mockRestore();
    }
  });

  it('hides fake steer toggle when supportsLiveSteer=false and exposes honest Interrupt & send + Move to front controls', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    const session = backend.addSession({
      id: 'ses-agy-queue',
      harness_id: 'agy',
      title: 'AGY 排队验证',
    });
    const onSubmit = vi.fn();

    renderWithProviders(
      <Composer
        sessionId={session.id}
        running
        supportsLiveSteerOverride={false}
        initialQueuedItems={[
          {
            id: 'q1',
            segments: [{ type: 'text', text: '第一条排队任务' }],
            plainText: '第一条排队任务',
            attachments: [],
            deliveryMode: 'queue',
            createdAt: 1,
          },
          {
            id: 'q2',
            segments: [{ type: 'text', text: '第二条加急任务' }],
            plainText: '第二条加急任务',
            attachments: [],
            deliveryMode: 'queue',
            createdAt: 2,
          },
        ]}
        onSubmit={onSubmit}
      />,
      { shell: createTestShell(backend) },
    );

    // No fake steer/queue segmented toggle; honest read-only queue indicator instead
    expect(
      await screen.findByTestId('composer-followup-readonly-queue'),
    ).toHaveTextContent('排队（下一轮发送）');
    expect(screen.queryByTestId('composer-followup-toggle')).toBeNull();

    // Queue bar shows Interrupt & send now instead of misleading steer
    expect(
      screen.getByTestId('composer-queue-interrupt-now'),
    ).toHaveTextContent('打断并立即发送');

    // Non-head item exposes Move to front button; clicking promotes q2 to #1
    await user.click(screen.getByTestId('composer-queue-promote-front-q2'));
    const rows = screen.getAllByTestId('composer-queue-item');
    expect(rows[0]).toHaveTextContent('第二条加急任务');
    expect(rows[1]).toHaveTextContent('第一条排队任务');

    // Clicking Interrupt & send dispatches the promoted head item
    await user.click(screen.getByTestId('composer-queue-interrupt-now'));
    expect(onSubmit).toHaveBeenCalledTimes(1);
    expect(onSubmit.mock.calls[0]?.[0]).toBe('第二条加急任务');
  });

  it('clears Tiptap document and draft completely before opening /btw side question and preserves anchor metadata', async () => {
    getSideChatState().reset();
    const backend = new FakeBackend();
    const session = backend.addSession({
      id: 'ses-btw-clear',
      bot_id: SEED_BOT_IDS.devLead,
      title: 'Main Session',
    });
    const onSubmit = vi.fn();
    const user = userEvent.setup();

    renderWithProviders(
      <Composer
        sessionId={session.id}
        btwAnchor={{
          nodeId: 'nd_turn1_reply',
          seq: 4,
          snippet: '第一轮架构结论',
        }}
        initialSegments={[
          { type: 'slash_command', command: '/btw', source: 'builtin' },
          { type: 'text', text: ' 为什么这里用退避窗口？' },
        ]}
        onSubmit={onSubmit}
      />,
      { shell: createTestShell(backend) },
    );

    const box = screen.getByRole('textbox', { name: '消息' });
    expect(box.textContent).toContain('为什么这里用退避窗口？');

    await user.click(box);
    await user.keyboard('{Enter}');

    // Must not submit to main session onSubmit; opens side chat thread with pendingPrompt + real anchor
    expect(onSubmit).not.toHaveBeenCalled();
    const threads = Object.values(getSideChatState().threads);
    expect(threads).toHaveLength(1);
    expect(threads[0]).toMatchObject({
      sourceSessionId: session.id,
      sourceNodeId: 'nd_turn1_reply',
      sourceSeq: 4,
      originSnippet: '第一轮架构结论',
      pendingPrompt: '为什么这里用退避窗口？',
      pendingPromptStatus: 'pending',
    });

    // Both Tiptap editor DOM (including slash-command chip) and Zustand draft must be completely cleared
    expect(box.textContent.trim()).toBe('');
    expect(box.querySelector('[data-composer-token]')).toBeNull();
    expect(
      getComposerDraftsState().drafts[draftKey(session.id)],
    ).toBeUndefined();

    // Clicking toolbar composer-btw-btn consumes existing plain text and clears the main input cleanly
    await user.type(box, '再确认一下超时时间');
    expect(box.textContent).toContain('再确认一下超时时间');
    await user.click(screen.getByTestId('composer-btw-btn'));

    const allThreads = Object.values(getSideChatState().threads);
    expect(allThreads).toHaveLength(2);
    const secondThread = allThreads.find(
      (item) => item.pendingPrompt === '再确认一下超时时间',
    );
    expect(secondThread).toBeDefined();
    expect(secondThread?.sourceNodeId).toBe('nd_turn1_reply');
    expect(box.textContent.trim()).toBe('');
    expect(
      getComposerDraftsState().drafts[draftKey(session.id)],
    ).toBeUndefined();
  });

  it('deduplicates rapid /btw materialization clicks when sessionId is null so only one session is created', async () => {
    getSideChatState().reset();
    const backend = new FakeBackend();
    const shell = createTestShell(backend);
    const baseFetch = backend.fetch;

    let createCalls = 0;
    let releaseCreate: () => void = () => undefined;
    const createGate = new Promise<void>((resolve) => {
      releaseCreate = resolve;
    });

    shell.shellOptions.fetch = async (input, init) => {
      const url = new URL(
        typeof input === 'string'
          ? input
          : input instanceof Request
            ? input.url
            : input.toString(),
      );
      const method = (init?.method ?? 'GET').toUpperCase();
      if (method === 'POST' && url.pathname === '/v1/sessions') {
        createCalls += 1;
        await createGate;
      }
      return baseFetch(input, init);
    };

    const user = userEvent.setup();
    renderWithProviders(
      <Composer
        sessionId={null}
        botId={SEED_BOT_IDS.devLead}
        onSubmit={vi.fn()}
      />,
      { shell },
    );

    const box = await screen.findByRole('textbox', { name: '消息' });
    // Wait deterministically for ConnectionProvider shell + bots/harnesses hydration
    await waitFor(() => {
      expect(screen.getByTestId('model-picker-trigger').textContent).toMatch(
        /Claude|Gemini|GPT|MiniMax/i,
      );
    });

    // Submit /btw twice rapidly before createSession resolves: in-flight lock must keep createCalls at 1
    await user.click(box);
    await user.type(box, '/btw 第一个旁问{Enter}');
    await waitFor(() => {
      expect(createCalls).toBe(1);
    });

    await user.type(box, '/btw 重复触发旁问{Enter}');
    expect(box.textContent.trim()).toBe('');
    expect(createCalls).toBe(1);

    releaseCreate();
    await waitFor(() => {
      expect(Object.keys(getSideChatState().threads)).toHaveLength(1);
    });
    expect(createCalls).toBe(1);
    expect(Object.values(getSideChatState().threads)[0]?.pendingPrompt).toBe(
      '第一个旁问',
    );
  });
});
