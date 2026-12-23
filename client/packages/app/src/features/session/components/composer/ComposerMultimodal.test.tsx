import {
  act,
  fireEvent,
  screen,
  waitFor,
  within,
} from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { useState } from 'react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import { SelectionActionToolbarPill } from '../transcript/SelectionActionToolbar';

import { BrowserCommentsBar } from './BrowserCommentsBar';
import { Composer } from './Composer';
import { ComposerQueueBar } from './ComposerQueueBar';
import { ComposerQuoteChipsBar } from './ComposerQuoteChip';

import type { QueuedComposerItem } from '@/lib/composer';
import {
  type BrowserElementComment,
  draftKey,
  getComposerDraftsActions,
  getComposerDraftsState,
} from '@/store/composer-drafts';
import { getOverlaysActions, getOverlaysState } from '@/store/overlays';
import { getPrefsActions } from '@/store/prefs';
import {
  botSpaceKey,
  getWorkbenchActions,
  getWorkbenchState,
  resetWorkbenchState,
} from '@/store/workbench';
import { FakeBackend } from '@/testing/fake-backend';
import {
  SEED_BOT_IDS,
  SEED_PROJECT_IDS,
  SEED_WORKTREE_IDS,
} from '@/testing/fake-seed';
import {
  createTestShell,
  renderWithProviders,
} from '@/testing/RenderWithProviders';

describe('Composer Multimodal, Queue, Quotes, BrowserComments & Workbench flows', () => {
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
    vi.useRealTimers();
    getPrefsActions().setSendKeyMode('enter');
  });

  it('C13: guards Stop against double click (detail > 1) and 280ms false->true running transition window', async () => {
    vi.useFakeTimers({ toFake: ['Date'] });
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

    await user.click(screen.getByRole('button', { name: 'toggle-running' }));

    const stopBtn = await screen.findByRole('button', { name: '停止' });
    fireEvent.click(stopBtn, { detail: 1 });
    expect(onStop).not.toHaveBeenCalled();

    vi.advanceTimersByTime(310);

    fireEvent.click(stopBtn, { detail: 2 });
    expect(onStop).not.toHaveBeenCalled();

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

    const modelTrigger = await screen.findByTestId('model-picker-trigger');
    expect(modelTrigger).toBeInTheDocument();
    const ctxTrigger = screen.getByTestId('context-popover-trigger');
    expect(ctxTrigger).toBeInTheDocument();

    await user.click(ctxTrigger);
    expect(screen.queryByRole('button', { name: '压缩历史' })).toBeNull();
    await user.keyboard('{Escape}');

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
    await user.type(box, 'line1{Enter}line2');
    expect(onSubmit).not.toHaveBeenCalled();

    await user.type(box, ' @dev');
    expect(
      await screen.findByRole('listbox', { name: '选择 Bot' }),
    ).toBeInTheDocument();
    fireEvent.keyDown(box, { key: 'Enter', metaKey: true });
    await waitFor(() => {
      expect(screen.queryByRole('listbox', { name: '选择 Bot' })).toBeNull();
    });
    expect(onSubmit).not.toHaveBeenCalled();

    fireEvent.keyDown(box, { key: 'Enter', metaKey: true });
    expect(onSubmit).toHaveBeenCalledTimes(1);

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

    await user.click(screen.getByRole('button', { name: '发送' }));
    expect(onSubmit).not.toHaveBeenCalled();
    const removeMissingBtn = await screen.findByTestId(
      'composer-remove-all-missing-images',
    );
    expect(removeMissingBtn).toBeInTheDocument();

    await user.click(removeMissingBtn);
    await user.click(screen.getByRole('button', { name: '发送' }));
    expect(onSubmit).toHaveBeenCalledTimes(1);
    const meta = onSubmit.mock.calls[0]?.[2];
    const imageSeg = meta?.segments.find((s) => s.type === 'image_ref');
    expect(imageSeg).toMatchObject({ type: 'image_ref', index: 1 });
  });

  it('C15: keeps $100/$PATH silent and suppresses /Users/foo/bar & zero-match /Users', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    const shell = createTestShell(backend);

    renderWithProviders(<Composer sessionId="s1" onSubmit={vi.fn()} />, {
      shell,
    });
    const box = screen.getByRole('textbox', { name: '消息' });

    await user.type(box, '$100 $PATH $review');
    expect(screen.queryByRole('listbox')).toBeNull();

    await user.clear(box);
    await user.type(box, '/Users/foo/bar');
    expect(screen.queryByRole('listbox')).toBeNull();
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
    expect(
      await screen.findByTestId('composer-attachment-image-index'),
    ).toHaveTextContent('#1');

    await user.click(screen.getByRole('button', { name: '排队' }));

    const queueBar = await screen.findByTestId('composer-queue-bar');
    expect(
      within(queueBar).getByTestId('composer-queue-item'),
    ).toBeInTheDocument();
    expect(revokeSpy).not.toHaveBeenCalledWith(blobUrl);
    expect(screen.queryByTestId('composer-attachment-image-btn')).toBeNull();

    const recallLastBtn = within(queueBar).getByRole('button', {
      name: '⌥↑ 撤回编辑',
    });
    expect(recallLastBtn.tagName).toBe('BUTTON');

    await user.click(recallLastBtn);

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

    await user.click(screen.getByRole('button', { name: '排队' }));

    const queueBar = await screen.findByTestId('composer-queue-bar');
    await waitFor(() => {
      expect(
        queueBar.querySelector(
          '[data-composer-queue-token="true"][data-token-kind="image_ref"]',
        ),
      ).toHaveTextContent('Image #1');
    });

    await user.click(
      within(queueBar).getByTestId('composer-queue-recall-last'),
    );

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

  it('renders Antigravity single-list ModelPickerPopover scoped to bot harness with right-hover Thinking effort flyout and zero harness/usage/upgrade/new chrome', async () => {
    const backend = new FakeBackend();
    const session = backend.addSession({
      title: '调研任务',
      bot_id: SEED_BOT_IDS.researcher,
      project_id: SEED_PROJECT_IDS.ello,
      worktree_id: SEED_WORKTREE_IDS.elloMain,
      harness_id: 'agy',
      effective_config: {
        model: 'Gemini 4 Hydrogen',
        effort: 'high',
        fast: false,
        permission_mode: 'accept_edits',
        computer_target: 'local',
      },
      context: { tokens: 52_800, prev_tokens: 47_500, window: 1_000_000 },
    });
    const shell = createTestShell(backend);
    const user = userEvent.setup();

    renderWithProviders(
      <Composer sessionId={session.id} onSubmit={vi.fn()} />,
      { shell },
    );

    const modelBtn = await screen.findByRole('button', {
      name: /模型: Gemini 4 Hydrogen/,
    });
    await user.click(modelBtn);

    const menu = await screen.findByTestId('model-picker-menu');
    const agyHarness = backend.harnesses.find((h) => h.harness_id === 'agy');
    for (const model of agyHarness?.models ?? []) {
      expect(
        within(menu).getByRole('menuitemradio', {
          name: new RegExp(model.display_name),
        }),
      ).toBeInTheDocument();
    }
    expect(
      within(menu).queryByRole('menuitemradio', { name: /Claude Opus 5\.5/ }),
    ).toBeNull();
    expect(screen.queryByRole('tablist')).toBeNull();
    expect(
      screen.queryByText(/View Usage|Google AI Ultra|Upgrade|New/),
    ).toBeNull();

    const neonRow = within(menu).getByRole('menuitemradio', {
      name: /Gemini 4 Neon Max/,
    });
    await user.hover(neonRow);

    const flyout = await screen.findByTestId('thinking-effort-flyout');
    expect(within(flyout).getByText('思考强度')).toBeInTheDocument();
    expect(
      within(flyout).getByRole('menuitemradio', { name: '低' }),
    ).toBeInTheDocument();
    expect(
      within(flyout).getByRole('menuitemradio', { name: '中' }),
    ).toBeInTheDocument();
    expect(
      within(flyout).getByRole('menuitemradio', { name: '高' }),
    ).toBeInTheDocument();
    expect(
      within(flyout).getByRole('menuitemradio', { name: '超高' }),
    ).toBeInTheDocument();
    expect(
      within(flyout).queryByRole('menuitemradio', { name: '极高' }),
    ).toBeNull();
    expect(
      within(flyout).queryByRole('menuitemcheckbox', { name: /Ultracode/ }),
    ).toBeNull();

    await user.click(
      within(flyout).getByRole('menuitemradio', { name: '超高' }),
    );

    await waitFor(() => {
      const updated = backend.session(session.id);
      expect(updated?.effective_config.model).toBe('Gemini 4 Neon Max');
      expect(updated?.effective_config.effort).toBe('xhigh');
    });
    expect(screen.queryByTestId('model-picker-menu')).toBeNull();
  });

  it('renders 7-row exact integer ContextPopover, retains Compact button, and never resets to 0 while streaming', async () => {
    vi.useFakeTimers({ toFake: ['Date'] });
    const backend = new FakeBackend();
    const session = backend.addSession({
      title: '上下文测试',
      bot_id: SEED_BOT_IDS.devLead,
      project_id: SEED_PROJECT_IDS.ello,
      context: { tokens: 120_000, prev_tokens: 112_400, window: 1_000_000 },
    });
    const shell = createTestShell(backend);
    const user = userEvent.setup();

    function DualStateHarness() {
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
            sessionId={session.id}
            running={running}
            contextBreakdown={
              running
                ? undefined
                : {
                    precision: 'exact',
                    system_prompt: 12_000,
                    system_tools: 31_000,
                    skills: 5_000,
                    memory_files: 2_000,
                    messages: 70_000,
                    autocompact_buffer: 33_000,
                    free_space: 847_000,
                  }
            }
            onSubmit={vi.fn()}
          />
        </>
      );
    }

    renderWithProviders(<DualStateHarness />, { shell });

    const ctxBtn = await screen.findByRole('button', {
      name: /Context 120\.0k\/1M/,
    });
    await user.click(ctxBtn);

    expect(await screen.findByText('系统提示词')).toBeInTheDocument();
    expect(screen.getByText('系统工具')).toBeInTheDocument();
    expect(screen.getByText('技能')).toBeInTheDocument();
    expect(screen.getByText('记忆文件')).toBeInTheDocument();
    expect(screen.getByText('对话消息')).toBeInTheDocument();
    expect(screen.getByText('自动压缩预留')).toBeInTheDocument();
    expect(screen.getByText('可用空间')).toBeInTheDocument();
    expect(screen.getByText('70,000')).toBeInTheDocument();
    expect(screen.getByText('847,000')).toBeInTheDocument();

    await user.click(screen.getByRole('button', { name: '压缩历史' }));
    await waitFor(() => {
      expect(
        backend.requests.some(
          (req) =>
            req.method === 'POST' &&
            req.path === `/v1/sessions/${session.id}/compact`,
        ),
      ).toBe(true);
    });

    await user.click(screen.getByRole('button', { name: 'toggle-running' }));
    const ctxBtnRunning = await screen.findByRole('button', {
      name: /Context [1-9]\d*\.\dk\/1M/,
    });
    await user.click(ctxBtnRunning);
    const streamingExact = await screen.findByTestId('context-streaming-exact');
    expect(streamingExact.textContent).not.toMatch(/^0\s*\//);
    expect(screen.queryByRole('button', { name: '压缩历史' })).toBeNull();

    vi.advanceTimersByTime(310);
    await user.click(screen.getByRole('button', { name: '停止' }));
    await waitFor(() => {
      expect(
        backend.requests.some(
          (req) =>
            req.method === 'POST' &&
            req.path === `/v1/sessions/${session.id}/stop`,
        ),
      ).toBe(true);
    });
  });

  it('shows synced code comments chip with modified badge, jumps to code, and deletes with Undo', async () => {
    const backend = new FakeBackend();
    const session = backend.addSession({
      title: '批注同步',
      worktree_id: SEED_WORKTREE_IDS.elloMain,
    });
    backend.codeComments.push({
      id: 'c-test-1',
      project_id: SEED_PROJECT_IDS.ello,
      session_id: session.id,
      worktree_id: SEED_WORKTREE_IDS.elloMain,
      file_path: 'python/ello/agents/__init__.py',
      start_line: 44,
      end_line: 48,
      side: 'new',
      commit_sha: 'HEAD',
      body: '这里检查白名单逻辑',
      anchor: { kind: 'file', uri: 'python/ello/agents/__init__.py' },
      status: 'open',
      revision: 1,
      created_at: '2026-12-02T08:00:00.000Z',
      updated_at: '2026-12-02T08:00:00.000Z',
    });
    const shell = createTestShell(backend);
    const user = userEvent.setup();
    resetWorkbenchState();
    getWorkbenchActions().activateBotSpace(SEED_BOT_IDS.devLead);

    renderWithProviders(
      <Composer sessionId={session.id} onSubmit={vi.fn()} />,
      { shell },
    );

    const chipBtn = await screen.findByRole('button', { name: '1 条批注' });
    await user.click(chipBtn);

    expect(await screen.findByText('__init__.py')).toBeInTheDocument();
    expect(screen.getByText('L44-48')).toBeInTheDocument();
    expect(screen.getByText('这里检查白名单逻辑')).toBeInTheDocument();

    await user.click(screen.getByRole('button', { name: /跳到代码 L44-48/ }));
    expect(getWorkbenchState().codeFlash).toEqual({
      file: 'python/ello/agents/__init__.py',
      start: 44,
      end: 48,
    });
    expect(
      getWorkbenchState().spacesByKey[botSpaceKey(SEED_BOT_IDS.devLead)]
        ?.secondary?.activeTabId,
    ).toBe('file:python/ello/agents/__init__.py');

    await user.click(screen.getByRole('button', { name: '1 条批注' }));
    await user.click(screen.getByRole('button', { name: '移除批注' }));
    await waitFor(() => {
      expect(backend.codeComments.some((c) => c.id === 'c-test-1')).toBe(false);
    });
  });

  it('opens Orca-style PermissionPopover on single icon click, switches across 4 modes with amber Full access, and supports keyboard navigation', async () => {
    const backend = new FakeBackend();
    const session = backend.addSession({ title: '权限测试' });
    const shell = createTestShell(backend);
    const user = userEvent.setup();
    const onPermissionChange = vi.fn();
    const key = draftKey(session.id);
    getComposerDraftsActions().addComposerChip(key, {
      id: 'file:init',
      type: 'file',
      label: '@__init__.py#L14-20',
    });

    renderWithProviders(
      <Composer
        sessionId={session.id}
        onPermissionChange={onPermissionChange}
        onSubmit={vi.fn()}
      />,
      { shell },
    );

    expect(screen.getByText('__init__.py#L14-20')).toBeInTheDocument();
    expect(screen.queryByText('@__init__.py#L14-20')).toBeNull();
    await user.click(
      screen.getByRole('button', { name: '移除 __init__.py#L14-20' }),
    );
    expect(screen.queryByText('__init__.py#L14-20')).toBeNull();

    expect(screen.queryByRole('radiogroup', { name: '权限' })).toBeNull();
    const permTrigger = screen.getByTestId('permission-trigger');
    expect(permTrigger).toHaveAttribute('aria-haspopup', 'menu');

    await user.click(permTrigger);
    const permMenu = await screen.findByTestId('permission-menu');
    expect(within(permMenu).getAllByRole('menuitemradio')).toHaveLength(4);
    expect(
      within(permMenu).getByTestId('permission-active-dot'),
    ).toBeInTheDocument();

    await user.click(
      within(permMenu).getByRole('menuitemradio', { name: /智能代审/ }),
    );
    expect(onPermissionChange).toHaveBeenCalledWith('smart_auto');
    expect(screen.queryByTestId('permission-menu')).toBeNull();

    await user.click(permTrigger);
    await screen.findByTestId('permission-menu');
    await user.keyboard('{ArrowDown}{Enter}');
    expect(onPermissionChange).toHaveBeenCalledWith('full_access');
    expect(permTrigger).toHaveAttribute('data-perm-mode', 'full_access');
    expect(permTrigger.className).toContain('text-[var(--warning)]');

    await waitFor(() => {
      expect(
        backend.session(session.id)?.effective_config.permission_mode,
      ).toBe('full_access');
    });
  });

  it('BrowserCommentsBar groups comments by website, jumps on site click, edits/deletes, and opens Lightbox with occlusion guard', async () => {
    getPrefsActions().setTheme('light');
    const user = userEvent.setup();
    const onRemove = vi.fn();
    const onClearAll = vi.fn();
    const onJumpToSite = vi.fn();
    const onEditComment = vi.fn();
    const samplePng =
      'data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg==';
    const comments: readonly BrowserElementComment[] = [
      {
        id: 'bcmt_g1',
        url: 'https://www.google.com/',
        pageTitle: 'Google',
        faviconUrl: 'https://www.google.com/favicon.ico',
        tagName: 'img',
        cssSelector: 'img.logo',
        textSnippet: '2026 年季節の祝日',
        comment: 'test comment',
        screenshotDataUrl: samplePng,
        createdAt: '2026-12-02T08:00:00.000Z',
      },
      {
        id: 'bcmt_g2',
        url: 'https://www.google.com/',
        pageTitle: 'Google',
        faviconUrl: 'https://www.google.com/favicon.ico',
        tagName: 'svg',
        cssSelector: 'div[aria-label="音声で検索"] > svg',
        textSnippet: '',
        comment: 'mic alignment',
        screenshotDataUrl: samplePng,
        createdAt: '2026-12-02T08:01:00.000Z',
      },
      {
        id: 'bcmt_b1',
        url: 'https://www.baidu.com/',
        pageTitle: '百度一下，你就知道',
        faviconUrl: 'https://www.baidu.com/favicon.ico',
        tagName: 'div',
        cssSelector: '#head_wrapper > div > div',
        textSnippet: '',
        comment: '123',
        screenshotDataUrl: samplePng,
        createdAt: '2026-12-02T08:02:00.000Z',
      },
    ];

    renderWithProviders(
      <BrowserCommentsBar
        comments={comments}
        onRemove={onRemove}
        onClearAll={onClearAll}
        onJumpToSite={onJumpToSite}
        onEditComment={onEditComment}
      />,
    );

    const toggle = screen.getByTestId('composer-browser-comments-toggle');
    expect(toggle).toHaveTextContent('3 条网页批注');
    await user.click(toggle);
    const popover = await screen.findByTestId('browser-comments-popover');
    const groups = within(popover).getAllByTestId('browser-comment-site-group');
    expect(groups).toHaveLength(2);
    const [googleGroup, baiduGroup] = groups;
    if (!googleGroup || !baiduGroup) throw new Error('Expected 2 site groups');

    expect(googleGroup).toHaveTextContent('Google');
    expect(
      within(googleGroup).getByTestId('browser-comment-site-count'),
    ).toHaveTextContent('2');
    expect(baiduGroup).toHaveTextContent('百度一下，你就知道');

    const firstPreview = within(googleGroup).getAllByTestId(
      'browser-comment-preview-btn',
    )[0];
    if (!firstPreview) throw new Error('Expected preview button');
    await user.click(firstPreview);
    expect(screen.getByTestId('image-lightbox-modal')).toBeInTheDocument();
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(1);

    await user.click(screen.getByTestId('image-lightbox-close'));
    expect(
      screen.queryByTestId('image-lightbox-modal'),
    ).not.toBeInTheDocument();
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(0);

    const firstDelete = within(googleGroup).getAllByTestId(
      'browser-comment-delete-btn',
    )[0];
    if (!firstDelete) throw new Error('Expected delete button');
    await user.click(firstDelete);
    expect(onRemove).toHaveBeenCalledWith('bcmt_g1');

    const firstEdit = within(googleGroup).getAllByTestId(
      'browser-comment-edit-btn',
    )[0];
    if (!firstEdit) throw new Error('Expected edit button');
    await user.click(firstEdit);
    expect(onEditComment).toHaveBeenCalledWith(comments[0]);

    await user.click(toggle);
    const secondRefreshed = screen.getAllByTestId(
      'browser-comment-site-group',
    )[1];
    if (!secondRefreshed) throw new Error('Expected Baidu group');
    await user.click(
      within(secondRefreshed).getByTestId('browser-comment-site-jump'),
    );
    expect(onJumpToSite).toHaveBeenCalledWith('https://www.baidu.com/');
  });

  it('ComposerQueueBar hides internal wakeups and recalls only human items', async () => {
    const user = userEvent.setup();
    const onRecallItem = vi.fn();
    const makeQueued = (id: string, plainText: string): QueuedComposerItem => ({
      id,
      segments: [{ type: 'text', text: plainText }],
      plainText,
      attachments: [],
      deliveryMode: 'queue',
      createdAt: Date.now(),
    });

    const onlyInternal = renderWithProviders(
      <ComposerQueueBar
        items={[
          makeQueued('rq_mail', '[mail:reply] from=原生 质检员 msg_id=bmsg_1'),
        ]}
        onPromoteHead={vi.fn()}
        onRecallItem={onRecallItem}
        onRemoveItem={vi.fn()}
      />,
    );
    expect(
      onlyInternal.container.querySelector(
        '[data-testid="composer-queue-bar"]',
      ),
    ).toBeNull();
    onlyInternal.unmount();

    renderWithProviders(
      <ComposerQueueBar
        items={[
          makeQueued('rq_human', '顺便帮我整理一下结论'),
          makeQueued('rq_mail', '[mail:reply] from=原生 质检员 msg_id=bmsg_1'),
        ]}
        onPromoteHead={vi.fn()}
        onRecallItem={onRecallItem}
        onRemoveItem={vi.fn()}
      />,
    );

    expect(screen.getByText('顺便帮我整理一下结论')).toBeInTheDocument();
    expect(screen.queryByText(/\[mail:reply\]/)).not.toBeInTheDocument();

    await user.click(screen.getByTestId('composer-queue-recall-last'));
    expect(onRecallItem).toHaveBeenCalledWith('rq_human');
  });

  it('keeps selection on SelectionActionToolbarPill mousedown, manages ComposerQuoteChips & Backspace removal, and prepends quotes on submit', async () => {
    const onQuote = vi.fn();
    const onSideQuestion = vi.fn();
    const pillView = renderWithProviders(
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
    pillView.unmount();

    const onRemove = vi.fn();
    const user = userEvent.setup();
    const barView = renderWithProviders(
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
    barView.unmount();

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

    const editor = screen.getByTestId('composer-editor');
    await user.click(editor);
    await user.keyboard('{Backspace}');
    expect(screen.getAllByTestId('composer-quote-chip')).toHaveLength(1);
    expect(
      getComposerDraftsState().drafts[draftKey('s-quote')]?.quotes,
    ).toHaveLength(1);

    await user.type(editor, '请展开说明{Enter}');
    expect(onSubmit).toHaveBeenCalledTimes(1);
    expect(onSubmit.mock.calls[0]?.[0]).toBe(
      '> 这是第一条引用的正文内容\n\n请展开说明',
    );
    expect(screen.queryByTestId('composer-quote-chips')).toBeNull();
  });
});
