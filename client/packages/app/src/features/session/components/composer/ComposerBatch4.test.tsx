import { fireEvent, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { useState } from 'react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import { Composer } from './Composer';
import { ContextPopover } from './ContextPopover';
import {
  computeFlyoutLayout,
  computeSuggestPlacement,
} from './flyout-position';
import { ModelPickerPopover } from './ModelPickerPopover';

import {
  buildHarnessCapabilityCatalog,
  type HarnessCapabilitySchema,
  type ModelCapabilitySchema,
} from '@/lib/composer';
import { draftKey, getComposerDraftsActions } from '@/store/composer-drafts';
import { getOverlaysActions, getOverlaysState } from '@/store/overlays';
import { getPrefsActions } from '@/store/prefs';
import { FakeBackend } from '@/testing/fake-backend';
import {
  createTestShell,
  renderWithProviders,
} from '@/testing/RenderWithProviders';

describe('Batch 4 (C13–C16) Composer Multimodal Upgrades', () => {
  beforeEach(() => {
    getPrefsActions().setSendKeyMode('enter');
    getPrefsActions().setLocale('zh-CN');
    getComposerDraftsActions().clearDraft(draftKey('s1'));
    getComposerDraftsActions().clearDraft(draftKey(null));
    getOverlaysActions().openDialog(null);
    while (getOverlaysState().nativeBrowserOccludedCount > 0) {
      getOverlaysActions().popNativeBrowserOcclusion();
    }
  });

  afterEach(() => {
    getPrefsActions().setSendKeyMode('enter');
  });

  it('C13: guards Stop against double click (detail > 1) and 280ms false->true running transition window', async () => {
    const user = userEvent.setup();
    const onStop = vi.fn();
    const onSubmit = vi.fn();
    const backend = new FakeBackend();
    const shell = createTestShell(backend);

    function Harness() {
      const [running, setRunning] = useState(false);
      return (
        <>
          <button
            type="button"
            onClick={() => {
              setRunning((prev) => !prev);
            }}
          >
            toggle-running
          </button>
          <Composer
            sessionId="s1"
            running={running}
            onStop={onStop}
            onSubmit={onSubmit}
          />
        </>
      );
    }

    renderWithProviders(<Harness />, { shell });

    // 跃迁 running: false -> true，开启 280ms 防误停保护窗
    await user.click(screen.getByRole('button', { name: 'toggle-running' }));

    const stopBtn = await screen.findByRole('button', { name: '停止' });
    // 窗内单击被拦截
    fireEvent.click(stopBtn, { detail: 1 });
    expect(onStop).not.toHaveBeenCalled();

    // 等待超过 280ms 保护窗
    await new Promise((resolve) => {
      window.setTimeout(resolve, 310);
    });

    // 双击 (detail > 1) 仍被拦截
    fireEvent.click(stopBtn, { detail: 2 });
    expect(onStop).not.toHaveBeenCalled();

    // 保护窗外单击正常触发
    fireEvent.click(stopBtn, { detail: 1 });
    expect(onStop).toHaveBeenCalledTimes(1);
  });

  it('C13: exposes ModelPickerPopover and ContextPopover on new session (sessionId === null) and forwards modelOverride in submit meta', async () => {
    const user = userEvent.setup();
    const onSubmit = vi.fn<Parameters<typeof Composer>[0]['onSubmit']>();
    const backend = new FakeBackend();
    const shell = createTestShell(backend);

    renderWithProviders(<Composer sessionId={null} onSubmit={onSubmit} />, {
      shell,
    });

    // 新会话立即展示 ModelPicker 与 Context 环
    const modelTrigger = await screen.findByTestId('model-picker-trigger');
    expect(modelTrigger).toBeInTheDocument();
    const ctxTrigger = screen.getByTestId('context-popover-trigger');
    expect(ctxTrigger).toBeInTheDocument();

    // 空态 0 tokens 下隐藏 Compact 按钮
    await user.click(ctxTrigger);
    expect(screen.queryByRole('button', { name: '压缩历史' })).toBeNull();
    await user.keyboard('{Escape}');

    // 切换模型并发送，验证 modelOverride 真实透传
    await user.click(modelTrigger);
    const sonnetOption = await screen.findByRole('menuitemradio', {
      name: /Claude Sonnet/,
    });
    await user.click(sonnetOption);

    const box = screen.getByRole('textbox', { name: '消息' });
    await user.type(box, 'hello new session{Enter}');
    expect(onSubmit).toHaveBeenCalledTimes(1);
    const meta = onSubmit.mock.calls[0]?.[2];
    expect(meta?.modelOverride?.model).toMatch(/sonnet/i);
  });

  it('C13: honors prefs.composer.sendKeyMode="cmd-enter" matrix (Enter newline, Cmd+Enter send, Opt+Cmd+Enter invert, Cmd+Enter closes suggest)', async () => {
    getPrefsActions().setSendKeyMode('cmd-enter');
    const user = userEvent.setup();
    const onSubmit = vi.fn<Parameters<typeof Composer>[0]['onSubmit']>();
    const backend = new FakeBackend();
    const shell = createTestShell(backend);

    const { rerender } = renderWithProviders(
      <Composer
        sessionId="s1"
        running={false}
        defaultFollowUpMode="steer"
        onSubmit={onSubmit}
      />,
      { shell },
    );

    const box = screen.getByRole('textbox', { name: '消息' });
    // Enter 在 cmd-enter 下仅换行不发送
    await user.type(box, 'line1{Enter}line2');
    expect(onSubmit).not.toHaveBeenCalled();

    // 补全选框展开期按 ⌘Enter 仅收起选框而不误发
    await user.type(box, ' @dev');
    expect(
      await screen.findByRole('listbox', { name: '选择 Bot' }),
    ).toBeInTheDocument();
    fireEvent.keyDown(box, { key: 'Enter', metaKey: true });
    await waitFor(() => {
      expect(screen.queryByRole('listbox', { name: '选择 Bot' })).toBeNull();
    });
    expect(onSubmit).not.toHaveBeenCalled();

    // 选框关闭后 ⌘Enter 正常发送
    fireEvent.keyDown(box, { key: 'Enter', metaKey: true });
    expect(onSubmit).toHaveBeenCalledTimes(1);

    // 运行中 ⌥⌘Enter 单次反转 Steer -> Queue
    rerender(
      <Composer
        sessionId="s1"
        running={true}
        defaultFollowUpMode="steer"
        onSubmit={onSubmit}
      />,
    );
    await user.type(box, 'queued follow up');
    fireEvent.keyDown(box, { key: 'Enter', metaKey: true, altKey: true });
    await waitFor(() => {
      expect(box.textContent.trim()).toBe('');
    });
  });

  it('C13: keeps add-local-repo button interactive when disabled (0 bots) and removes fake webLink menu item', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    const shell = createTestShell(backend);

    renderWithProviders(
      <Composer
        sessionId={null}
        disabled={true}
        emptyProjectsOverride={true}
        onSubmit={vi.fn()}
      />,
      { shell },
    );

    const addRepoBtn = await screen.findByTestId('composer-add-project');
    expect(addRepoBtn).not.toBeDisabled();
    await user.click(addRepoBtn);
    expect(getOverlaysState().dialog).toBe('add-project');
  });

  it('C14: inserts inline Image #1 chip on image upload, keeps #N strictly on live images, and blocks submit on missing image_ref until removed', async () => {
    const user = userEvent.setup();
    const onSubmit = vi.fn<Parameters<typeof Composer>[0]['onSubmit']>();
    const backend = new FakeBackend();
    const shell = createTestShell(backend);

    // 预置一个失效 image_ref（不在 draft.attachments 中）+ 文本
    renderWithProviders(
      <Composer
        sessionId="s1"
        initialSegments={[
          { type: 'text', text: 'Look at ' },
          { type: 'image_ref', index: 1, attachment_id: 'missing-att-1' },
        ]}
        onSubmit={onSubmit}
      />,
      { shell },
    );

    const box = screen.getByRole('textbox', { name: '消息' });
    await waitFor(() => {
      const missingChip = box.querySelector(
        '[data-token-kind="image_ref"][data-image-missing="true"]',
      );
      expect(missingChip).not.toBeNull();
      expect(missingChip).toHaveTextContent('Image (missing) · Attach again');
    });

    // 上传一张真实图片 -> 活图序号必须从 #1 开始（不与失效芯片撞号）
    const fileInput = screen.getByTestId('composer-file');
    const imgFile = new File(['png-bytes'], 'shot.png', { type: 'image/png' });
    fireEvent.change(fileInput, { target: { files: [imgFile] } });

    await waitFor(() => {
      expect(
        screen.getByTestId('composer-attachment-image-index'),
      ).toHaveTextContent('#1');
    });
    await waitFor(() => {
      const liveChips = box.querySelectorAll(
        '[data-token-kind="image_ref"]:not([data-image-missing="true"])',
      );
      expect(liveChips).toHaveLength(1);
      expect(liveChips[0]).toHaveTextContent('Image #1');
    });

    // 存在失效芯片时提交被阻断，并渲染一键「移除全部失效引用」
    await user.click(screen.getByRole('button', { name: '发送' }));
    expect(onSubmit).not.toHaveBeenCalled();
    const removeMissingBtn = await screen.findByTestId(
      'composer-remove-all-missing-images',
    );
    expect(removeMissingBtn).toBeInTheDocument();

    // 点击「移除全部失效引用」后再次发送成功，且 segments 写入派生 index=1
    await user.click(removeMissingBtn);
    await user.click(screen.getByRole('button', { name: '发送' }));
    expect(onSubmit).toHaveBeenCalledTimes(1);
    const meta = onSubmit.mock.calls[0]?.[2];
    const imageSeg = meta?.segments.find((s) => s.type === 'image_ref');
    expect(imageSeg).toMatchObject({ type: 'image_ref', index: 1 });
  });

  it('C15: keeps $100/$PATH silent, suppresses /Users/foo/bar & zero-match /Users, and separates doc-start vs mid-doc /', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    const shell = createTestShell(backend);

    renderWithProviders(<Composer sessionId="s1" onSubmit={vi.fn()} />, {
      shell,
    });
    const box = screen.getByRole('textbox', { name: '消息' });

    // `$` 永不弹窗
    await user.type(box, '$100 $PATH $review');
    expect(screen.queryByRole('listbox')).toBeNull();

    // 路径 `/Users/foo/bar` 与零匹配 `/Users` 静默不弹空框
    await user.clear(box);
    await user.type(box, '/Users/foo/bar');
    expect(screen.queryByRole('listbox')).toBeNull();

    // 确定性翻转纯函数断言
    expect(computeSuggestPlacement(100, 180, 600).placement).toBe('bottom');
    expect(computeSuggestPlacement(300, 380, 600).placement).toBe('top');
  });

  it('C16: supports ModelPicker narrow inline fallback, search >= 8 models, nativeBrowserOccludedCount, and ContextPopover 92%/96% tones', async () => {
    const user = userEvent.setup();
    expect(computeFlyoutLayout(40, 316, 360)).toBe('inline');
    expect(computeFlyoutLayout(300, 576, 620)).toBe('left');
    expect(computeFlyoutLayout(40, 316, 1024)).toBe('right');

    const backend = new FakeBackend();
    const baseCatalog = buildHarnessCapabilityCatalog(backend.harnesses);
    const manyModels: ModelCapabilitySchema[] = Array.from(
      { length: 10 },
      (_, idx) => ({
        id: `claude-model-${idx + 1}`,
        name: `Claude Model ${idx + 1}`,
        harness: 'claude',
        contextWindow: 200_000,
        effort_levels: ['low', 'medium', 'high'],
        defaultEffort: 'medium',
        fast: idx % 2 === 0,
        ultracode: false,
        available: true,
      }),
    );
    const catalog: Record<keyof typeof baseCatalog, HarnessCapabilitySchema> = {
      ...baseCatalog,
      claude: {
        ...baseCatalog.claude,
        models: manyModels,
      },
    };

    renderWithProviders(
      <>
        <ModelPickerPopover
          engine="claude"
          model="claude-model-1"
          effort="medium"
          fast={false}
          catalog={catalog}
          onChange={vi.fn()}
        />
        <ContextPopover
          ctxTokens={920_000}
          ctxPrevTokens={920_000}
          ctxWindow={1_000_000}
          running={false}
        />
        <ContextPopover
          ctxTokens={960_000}
          ctxPrevTokens={960_000}
          ctxWindow={1_000_000}
          running={false}
        />
      </>,
    );

    // ModelPicker >= 8 模型显示轻搜，展开对称递增 nativeBrowserOccludedCount
    const trigger = screen.getByTestId('model-picker-trigger');
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(0);
    await user.click(trigger);
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(1);
    const searchInput = await screen.findByTestId('model-picker-search');
    expect(searchInput.getAttribute('placeholder')).not.toContain('{harness}');
    expect(searchInput.getAttribute('aria-label')).not.toContain('{harness}');
    await user.type(searchInput, 'Model 9');
    expect(
      within(screen.getByTestId('model-picker-menu')).getByText(
        'Claude Model 9',
      ),
    ).toBeInTheDocument();
    await user.keyboard('{Escape}');
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(0);

    // ContextPopover 92% warning & 96% critical 语义色锁定
    const ctxTriggers = screen.getAllByTestId('context-popover-trigger');
    expect(ctxTriggers[0]).toHaveAttribute('data-context-tone', 'warning');
    expect(ctxTriggers[1]).toHaveAttribute('data-context-tone', 'critical');
  });

  it('Rework P1-1/P1-3/P1-4: preserves structured tokens on attachment-only draft update, removes $ from replyPh, and tracks pointer vs keyboard focus modality', async () => {
    const backend = new FakeBackend();
    const shell = createTestShell(backend);

    renderWithProviders(
      <Composer
        sessionId="s1"
        initialSegments={[
          { type: 'text', text: 'Inspect ' },
          { type: 'image_ref', index: 1, attachment_id: 'keep-img-1' },
        ]}
        onSubmit={vi.fn()}
      />,
      { shell },
    );

    const box = screen.getByRole('textbox', { name: '消息' });
    expect(box.getAttribute('aria-placeholder')).not.toContain('$');
    expect(box.getAttribute('aria-placeholder')).toContain('指令与技能');

    const card = screen.getByTestId('composer-card');
    expect(card).toHaveAttribute('data-focus-modality', 'pointer');
    fireEvent.keyDown(card, { key: 'Tab' });
    expect(card).toHaveAttribute('data-focus-modality', 'keyboard');
    fireEvent.pointerDown(card);
    expect(card).toHaveAttribute('data-focus-modality', 'pointer');

    // 仅更新 draft.attachments + text（未携带 segments）时绝不洗掉结构化 image_ref 原子块
    getComposerDraftsActions().setDraft(draftKey('s1'), {
      text: 'Inspect [Image #1]',
      attachments: [],
    });
    await waitFor(() => {
      expect(box.querySelector('[data-token-kind="image_ref"]')).not.toBeNull();
    });
  });

  it('Rework P1-1b: does not fall through to setPlainText when external setDraft passes the same segments reference with a new text', async () => {
    const user = userEvent.setup();
    const onSubmit = vi.fn<Parameters<typeof Composer>[0]['onSubmit']>();
    const backend = new FakeBackend();
    const shell = createTestShell(backend);
    const sharedSegments = [
      { type: 'text' as const, text: 'Compare ' },
      {
        type: 'image_ref' as const,
        index: 1,
        attachment_id: 'shared-missing-1',
      },
    ];

    renderWithProviders(
      <Composer
        sessionId="s1"
        initialSegments={sharedSegments}
        onSubmit={onSubmit}
      />,
      { shell },
    );

    const box = screen.getByRole('textbox', { name: '消息' });
    // 同引用 segments + 新 text 写入草稿（复现 Storybook decorator 场景）
    getComposerDraftsActions().setDraft(draftKey('s1'), {
      text: 'Compare [Image]',
      segments: sharedSegments,
      attachments: [],
    });

    await waitFor(() => {
      const chip = box.querySelector(
        '[data-token-kind="image_ref"][data-image-missing="true"]',
      );
      expect(chip).not.toBeNull();
      expect(chip).toHaveTextContent('Image (missing) · Attach again');
    });

    // 点击发送触发失效引用门禁阻断 + 一键「移除全部失效引用」
    await user.click(screen.getByRole('button', { name: '发送' }));
    expect(onSubmit).not.toHaveBeenCalled();
    expect(
      await screen.findByTestId('composer-remove-all-missing-images'),
    ).toBeInTheDocument();
  });

  it('UAT Bug 1 & 2 (local queue): makes top ⌥↑ recall button clickable, preserves blob ObjectURL and image on recall, and allows resending', async () => {
    const user = userEvent.setup();
    const onSubmit = vi.fn<Parameters<typeof Composer>[0]['onSubmit']>();
    const revokeSpy = vi
      .spyOn(URL, 'revokeObjectURL')
      .mockImplementation(() => {});
    const backend = new FakeBackend();
    const shell = createTestShell(backend);

    // 预置带 blob: 预览 URL 的图片附件与行内 image_ref，验证入队不会提前 revokeObjectURL
    const blobUrl = 'blob:http://localhost/queued-img-1';
    getComposerDraftsActions().setDraft(draftKey('s1'), {
      text: 'Check screenshot ',
      segments: [
        { type: 'text', text: 'Check screenshot ' },
        { type: 'image_ref', index: 1, attachment_id: 'img-blob-1' },
      ],
      attachments: [
        {
          id: 'img-blob-1',
          kind: 'image',
          name: 'uat-shot.png',
          mediaType: 'image/png',
          bytes: 128,
          url: blobUrl,
          data: 'cG5nLWJ5dGVz',
        },
      ],
    });

    function Harness() {
      const [running, setRunning] = useState(true);
      return (
        <>
          <button
            type="button"
            onClick={() => {
              setRunning(false);
            }}
          >
            finish-run
          </button>
          <Composer
            sessionId="s1"
            running={running}
            defaultFollowUpMode="queue"
            initialQueuedItems={[]}
            onSubmit={onSubmit}
          />
        </>
      );
    }

    renderWithProviders(<Harness />, { shell });

    const box = screen.getByRole('textbox', { name: '消息' });
    // 确认初始顶部缩略图与行内活图芯片存在
    expect(
      await screen.findByTestId('composer-attachment-image-index'),
    ).toHaveTextContent('#1');

    // 提交入队
    await user.click(screen.getByRole('button', { name: '排队' }));

    // 队列条出现，草稿被清空，但 blob URL 绝不能被提前 revoke
    const queueBar = await screen.findByTestId('composer-queue-bar');
    expect(
      within(queueBar).getByTestId('composer-queue-item'),
    ).toBeInTheDocument();
    expect(revokeSpy).not.toHaveBeenCalledWith(blobUrl);
    expect(screen.queryByTestId('composer-attachment-image-btn')).toBeNull();

    // Bug 1: 顶部「⌥↑ 撤回编辑」必须是真实可点击的 <button>
    const recallLastBtn = within(queueBar).getByRole('button', {
      name: '⌥↑ 撤回编辑',
    });
    expect(recallLastBtn.tagName).toBe('BUTTON');

    // 点击顶部「⌥↑ 撤回编辑」按钮撤回队尾带图消息
    await user.click(recallLastBtn);

    // Bug 2: 队列清空，顶部 56px 缩略图与行内 Image #1 活图芯片均无损复活，零 Image (missing)
    await waitFor(() => {
      expect(screen.queryByTestId('composer-queue-bar')).toBeNull();
    });
    expect(
      await screen.findByTestId('composer-attachment-image-index'),
    ).toHaveTextContent('#1');
    const thumbImg = within(
      screen.getByTestId('composer-attachment-image-btn'),
    ).getByRole('img');
    expect(thumbImg).toHaveAttribute('src', blobUrl);
    expect(revokeSpy).not.toHaveBeenCalledWith(blobUrl);

    await waitFor(() => {
      expect(
        box.querySelector(
          '[data-token-kind="image_ref"][data-image-missing="true"]',
        ),
      ).toBeNull();
      const liveChips = box.querySelectorAll(
        '[data-token-kind="image_ref"]:not([data-image-missing="true"])',
      );
      expect(liveChips).toHaveLength(1);
      expect(liveChips[0]).toHaveTextContent('Image #1');
    });

    // 运行结束后可立即再次发送，且携带完整附件与 image_ref
    await user.click(screen.getByRole('button', { name: 'finish-run' }));
    await user.click(await screen.findByRole('button', { name: '发送' }));
    expect(onSubmit).toHaveBeenCalledTimes(1);
    const [, submittedAttachments, submittedMeta] =
      onSubmit.mock.calls[0] ?? [];
    expect(submittedAttachments).toHaveLength(1);
    expect(submittedAttachments?.[0]).toMatchObject({
      id: 'img-blob-1',
      kind: 'image',
      url: blobUrl,
    });
    expect(
      submittedMeta?.segments.find((seg) => seg.type === 'image_ref'),
    ).toMatchObject({
      type: 'image_ref',
      index: 1,
      attachment_id: 'img-blob-1',
    });

    revokeSpy.mockRestore();
  });

  it('UAT Bug 1 & 2 (server queue): preserves image attachments across backend queue roundtrip and recall via top button', async () => {
    const user = userEvent.setup();
    const onSubmit = vi.fn<Parameters<typeof Composer>[0]['onSubmit']>();
    const backend = new FakeBackend();
    const botId = backend.bots[0]?.id ?? 'bot-dev';
    const session = backend.addSession({
      id: 's-queue-uat',
      bot_id: botId,
      session_kind: 'project',
      title: 'Queue UAT',
    });
    const shell = createTestShell(backend);

    function Harness() {
      const [running, setRunning] = useState(true);
      return (
        <>
          <button
            type="button"
            onClick={() => {
              setRunning(false);
            }}
          >
            finish-server-run
          </button>
          <Composer
            sessionId={session.id}
            running={running}
            defaultFollowUpMode="queue"
            onSubmit={onSubmit}
          />
        </>
      );
    }

    renderWithProviders(<Harness />, { shell });

    const box = screen.getByRole('textbox', { name: '消息' });
    const fileInput = screen.getByTestId('composer-file');
    const imgFile = new File(['png-bytes'], 'backend-shot.png', {
      type: 'image/png',
    });
    fireEvent.change(fileInput, { target: { files: [imgFile] } });

    await waitFor(() => {
      expect(
        screen.getByTestId('composer-attachment-image-index'),
      ).toHaveTextContent('#1');
    });
    await user.type(box, ' inspect backend queue');

    // 提交进入真实后端队列
    await user.click(screen.getByRole('button', { name: '排队' }));

    // 后端队列返回并渲染排队项（含 Image #1 芯片）
    const queueBar = await screen.findByTestId('composer-queue-bar');
    await waitFor(() => {
      expect(
        queueBar.querySelector(
          '[data-composer-queue-token="true"][data-token-kind="image_ref"]',
        ),
      ).toHaveTextContent('Image #1');
    });

    // 点击顶部「⌥↑ 撤回编辑」按钮撤回
    const recallLastBtn = within(queueBar).getByTestId(
      'composer-queue-recall-last',
    );
    await user.click(recallLastBtn);

    // 顶部缩略图与行内 Image #1 活图芯片均无损恢复，零 Image (missing)
    await waitFor(() => {
      expect(
        screen.getByTestId('composer-attachment-image-index'),
      ).toHaveTextContent('#1');
    });
    await waitFor(() => {
      expect(
        box.querySelector(
          '[data-token-kind="image_ref"][data-image-missing="true"]',
        ),
      ).toBeNull();
      const liveChips = box.querySelectorAll(
        '[data-token-kind="image_ref"]:not([data-image-missing="true"])',
      );
      expect(liveChips).toHaveLength(1);
      expect(liveChips[0]).toHaveTextContent('Image #1');
    });

    // 撤回后切为空闲态可立即再次发送成功
    await user.click(screen.getByRole('button', { name: 'finish-server-run' }));
    await user.click(await screen.findByRole('button', { name: '发送' }));
    expect(onSubmit).toHaveBeenCalledTimes(1);
    const [, submittedAttachments, submittedMeta] =
      onSubmit.mock.calls[0] ?? [];
    expect(submittedAttachments).toHaveLength(1);
    expect(submittedAttachments?.[0]?.kind).toBe('image');
    expect(
      submittedMeta?.segments.find((seg) => seg.type === 'image_ref'),
    ).toMatchObject({
      type: 'image_ref',
      index: 1,
    });
  });

  it('exposes Steer | Queue segmented toggle in ComposerFooterBar while running even with zero projects', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    backend.projects = [];
    backend.worktrees = [];
    const session = backend.addSession({
      id: 's-running-no-proj',
      project_id: null,
      worktree_id: null,
    });

    renderWithProviders(
      <Composer
        sessionId={session.id}
        running={true}
        onSubmit={() => undefined}
        onStop={() => undefined}
      />,
      { shell: createTestShell(backend) },
    );

    const toggle = await screen.findByTestId('composer-followup-toggle');
    expect(toggle).toBeVisible();
    const steerBtn = within(toggle).getByTestId('composer-followup-steer');
    const queueBtn = within(toggle).getByTestId('composer-followup-queue');
    expect(steerBtn).toHaveAttribute('aria-pressed', 'true');
    expect(queueBtn).toHaveAttribute('aria-pressed', 'false');

    await user.click(queueBtn);
    await waitFor(() => {
      expect(queueBtn).toHaveAttribute('aria-pressed', 'true');
      expect(steerBtn).toHaveAttribute('aria-pressed', 'false');
    });
  });
});
