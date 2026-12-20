import { screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { useEffect } from 'react';
import { beforeEach, describe, expect, it } from 'vitest';

import { buildSteps } from '../../model/steps';
import { useTranscript } from '../../model/use-transcript';
import { SessionHeader } from '../SessionHeader';

import { BotCreateOfferCard } from './BotCreateOfferCard';
import { Markdown } from './Markdown';
import { RewindDialog } from './RewindDialog';
import { Transcript } from './Transcript';

import { useShell } from '@/features/connection';
import { NewBotDialog } from '@/features/home';
import type { RecordLine } from '@/lib/api';
import { getOverlaysActions, getOverlaysState } from '@/store/overlays';
import { getPrefsActions, getPrefsState } from '@/store/prefs';
import {
  botSpaceKey,
  getWorkbenchState,
  resetWorkbenchState,
} from '@/store/workbench';
import { FakeBackend } from '@/testing/fake-backend';
import {
  createTestShell,
  renderWithProviders,
} from '@/testing/RenderWithProviders';

function makeOfferNotice(seq: number, name = '发布守门员'): RecordLine {
  return {
    seq,
    kind: 'system.notice',
    data: {
      code: 'bot.create_offer',
      text: `Proposed creating bot ${name}.`,
      metadata: {
        offer_id: 'offer_rel_01',
        proposer_bot_id: 'bot_lead',
        proposer_bot_name: 'lead',
        status: 'pending',
        created_bot_id: null,
        offered_at: '2026-12-12T10:00:00Z',
        proposal: {
          name,
          role: '发版前核验构建与依赖',
          avatar_ref: 'preset:shiba',
          initial_soul: '核验 CI 状态与高危依赖，未经确认不执行发版推送。',
          default_harness_id: 'claude',
          default_model: 'claude-sonnet-4-5',
          default_effort: 'high',
          default_fast: false,
          default_permission_mode: 'accept_edits',
          project_ids: ['proj-ello'],
          tools_config: { web: true, browser: false, terminal: true },
          connector_ids: [],
        },
      },
    },
  };
}

describe('BotCreateOfferCard & steps aggregation', () => {
  beforeEach(() => {
    getPrefsActions().setLocale('zh-CN');
    getOverlaysActions().closeOverlays();
  });

  it('aggregates bot.create_offer and bot.create_offer.resolved into one latest step', () => {
    const records: RecordLine[] = [
      makeOfferNotice(1),
      {
        seq: 2,
        kind: 'system.notice',
        data: {
          code: 'bot.create_offer.resolved',
          text: 'Bot offer offer_rel_01 updated to created.',
          metadata: {
            offer_id: 'offer_rel_01',
            status: 'created',
            created_bot_id: 'bot_release_01',
            created_bot_name: '发布守门员 Pro',
            created_bot_avatar_ref: 'preset:shiba',
            resolved_at: '2026-12-12T10:01:00Z',
          },
        },
      },
    ];
    const { steps } = buildSteps(records);
    expect(steps).toHaveLength(1);
    const step = steps[0];
    expect(step?.kind).toBe('bot.create_offer');
    if (step?.kind === 'bot.create_offer') {
      expect(step.status).toBe('created');
      expect(step.createdBotId).toBe('bot_release_01');
      expect(step.createdBotName).toBe('发布守门员 Pro');
    }
  });

  it('creates bot directly, morphs to created receipt, and persists dismissed/undo transitions', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    const session = backend.addSession({
      id: 'sess-offer-direct',
      title: 'lead',
    });
    const { steps } = buildSteps([makeOfferNotice(1)]);
    const offerStep = steps[0];
    if (offerStep?.kind !== 'bot.create_offer')
      throw new Error('expected offer step');

    renderWithProviders(
      <BotCreateOfferCard step={offerStep} sessionId={session.id} />,
      { shell: createTestShell(backend) },
    );

    const card = await screen.findByTestId('bot-create-offer-card');
    expect(card).toHaveAttribute('data-offer-state', 'pending');
    expect(card).toHaveTextContent('发布守门员');
    expect(card).toHaveTextContent('新 Bot 提议');

    // Expand soul preview
    const soulToggle = within(card).getByTestId('bot-offer-soul-toggle');
    expect(soulToggle).toHaveAttribute('aria-expanded', 'false');
    await user.click(soulToggle);
    expect(soulToggle).toHaveAttribute('aria-expanded', 'true');

    // Dismiss & undo
    await user.click(within(card).getByTestId('bot-offer-dismiss'));
    await waitFor(() => {
      expect(screen.getByTestId('bot-create-offer-card')).toHaveAttribute(
        'data-offer-state',
        'dismissed',
      );
    });
    await user.click(screen.getByTestId('bot-offer-undo'));
    await waitFor(() => {
      expect(screen.getByTestId('bot-create-offer-card')).toHaveAttribute(
        'data-offer-state',
        'pending',
      );
    });

    // Direct create
    await user.click(screen.getByTestId('bot-offer-create'));
    await waitFor(() => {
      expect(screen.getByTestId('bot-create-offer-card')).toHaveAttribute(
        'data-offer-state',
        'created',
      );
    });
    expect(backend.bots.some((b) => b.name === '发布守门员')).toBe(true);
    expect(screen.getByTestId('bot-offer-open-chat')).toBeInTheDocument();
  });

  it('opens prefilled NewBotDialog on Edit and switches primary CTA on name conflict', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    const session = backend.addSession({
      id: 'sess-offer-edit',
      title: 'lead',
    });
    const existingName = backend.bots[0]?.name ?? 'Dev Lead';
    const { steps } = buildSteps([makeOfferNotice(1, existingName)]);
    const offerStep = steps[0];
    if (offerStep?.kind !== 'bot.create_offer')
      throw new Error('expected offer step');

    renderWithProviders(
      <>
        <BotCreateOfferCard step={offerStep} sessionId={session.id} />
        <NewBotDialog />
      </>,
      { shell: createTestShell(backend) },
    );

    const createBtn = await screen.findByTestId('bot-offer-create');
    await waitFor(() => {
      expect(createBtn).toHaveTextContent('重命名并创建…');
    });

    await user.click(createBtn);
    const dialog = await screen.findByRole('dialog');
    expect(getOverlaysState().newBotOfferDraft?.focusNameOnConflict).toBe(true);
    expect(within(dialog).getByRole('alert')).toHaveTextContent(
      '这个名称已被使用',
    );
  });

  it('renders BotCreateOfferCard in real time on Session SSE system.notice and updates live when resolved', async () => {
    const backend = new FakeBackend();
    const session = backend.addSession({
      id: 'sess-offer-live-sse',
      title: 'Live Offer SSE',
    });
    backend.appendOwnerMessage(session.id, '帮我新建一个发布守门员 Bot');

    function LiveOfferTranscript({ sessionId }: { sessionId: string }) {
      const shell = useShell();
      const transcript = useTranscript(sessionId);
      useEffect(() => shell?.openStream(sessionId), [shell, sessionId]);
      return (
        <Transcript
          sessionId={sessionId}
          transcript={transcript}
          outgoing={[]}
          runningRunId={null}
        />
      );
    }

    renderWithProviders(<LiveOfferTranscript sessionId={session.id} />, {
      shell: createTestShell(backend),
    });

    await waitFor(() => {
      expect(backend.streamConnections(session.id)).toBe(1);
    });
    expect(screen.queryByTestId('bot-create-offer-card')).toBeNull();

    // Agent 侧落盘 system.notice(bot.create_offer) 并通过 Session SSE 广播
    const notice = makeOfferNotice(0, '实时巡检助手');
    if (notice.kind !== 'system.notice') {
      throw new Error('expected system.notice');
    }
    const offerSeq = backend.appendRecord(session.id, {
      kind: 'system.notice',
      data: notice.data,
    });
    backend.emitSessionEvent(session.id, 'system.notice', {
      code: 'bot.create_offer',
      offer_id: 'offer_rel_01',
      node_id: 'node_offer_live',
      seq: offerSeq,
    });

    const card = await screen.findByTestId('bot-create-offer-card');
    expect(card).toHaveAttribute('data-offer-state', 'pending');
    expect(card).toHaveTextContent('实时巡检助手');

    // 另一端/后端写入 bot.create_offer.resolved 并广播 SSE -> 卡片实时切换为 dismissed
    const resolvedSeq = backend.appendRecord(session.id, {
      kind: 'system.notice',
      data: {
        code: 'bot.create_offer.resolved',
        text: 'Bot offer offer_rel_01 updated to dismissed.',
        metadata: {
          offer_id: 'offer_rel_01',
          status: 'dismissed',
          resolved_at: '2026-12-18T10:02:00Z',
        },
      },
    });
    backend.emitSessionEvent(session.id, 'system.notice', {
      code: 'bot.create_offer.resolved',
      offer_id: 'offer_rel_01',
      status: 'dismissed',
      seq: resolvedSeq,
    });

    await waitFor(() => {
      expect(screen.getByTestId('bot-create-offer-card')).toHaveAttribute(
        'data-offer-state',
        'dismissed',
      );
    });
  });

  it('honors tools_config.web=false for AGY proposals on display, direct create, and edit dialog', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    const session = backend.addSession({
      id: 'sess-offer-agy-web-false',
      title: 'lead',
    });

    const makeAgyWebFalseNotice = (
      seq: number,
      offerId: string,
      name: string,
    ): RecordLine => ({
      seq,
      kind: 'system.notice',
      data: {
        code: 'bot.create_offer',
        text: `Proposed creating bot ${name}.`,
        metadata: {
          offer_id: offerId,
          proposer_bot_id: 'bot_lead',
          proposer_bot_name: 'lead',
          status: 'pending',
          created_bot_id: null,
          offered_at: '2026-12-19T09:00:00Z',
          proposal: {
            name,
            role: '离线分析助手',
            avatar_ref: 'preset:shiba',
            initial_soul: '仅使用本地与浏览器工具，不启用联网搜索。',
            default_harness_id: 'agy',
            default_effort: 'medium',
            default_fast: false,
            default_permission_mode: 'accept_edits',
            project_ids: [],
            tools_config: { web: false, browser: true, terminal: true },
            connector_ids: [],
          },
        },
      },
    });

    const { steps: directSteps } = buildSteps([
      makeAgyWebFalseNotice(1, 'offer_agy_direct', 'agy-offline-direct'),
    ]);
    const directStep = directSteps[0];
    if (directStep?.kind !== 'bot.create_offer')
      throw new Error('expected offer step');

    const { unmount } = renderWithProviders(
      <BotCreateOfferCard step={directStep} sessionId={session.id} />,
      { shell: createTestShell(backend) },
    );

    const card = await screen.findByTestId('bot-create-offer-card');
    expect(card).toHaveTextContent('工具 · 2/3');

    await user.click(within(card).getByTestId('bot-offer-create'));
    await waitFor(() => {
      expect(screen.getByTestId('bot-create-offer-card')).toHaveAttribute(
        'data-offer-state',
        'created',
      );
    });

    const directBot = backend.bots.find((b) => b.name === 'agy-offline-direct');
    expect(directBot?.default_harness_id).toBe('agy');
    expect(directBot?.tools_config).toEqual({
      web: false,
      browser: true,
      terminal: true,
      computer_use: false,
    });

    unmount();

    const { steps: editSteps } = buildSteps([
      makeAgyWebFalseNotice(2, 'offer_agy_edit', 'agy-offline-edit'),
    ]);
    const editStep = editSteps[0];
    if (editStep?.kind !== 'bot.create_offer')
      throw new Error('expected offer step');

    renderWithProviders(
      <>
        <BotCreateOfferCard step={editStep} sessionId={session.id} />
        <NewBotDialog />
      </>,
      { shell: createTestShell(backend) },
    );

    await user.click(await screen.findByTestId('bot-offer-edit'));
    const dialog = await screen.findByRole('dialog');
    const toolsTrigger = within(dialog).getByTestId('new-bot-tools-trigger');
    expect(toolsTrigger).toHaveTextContent('2/3');

    await user.click(toolsTrigger);
    const toolsPopover = await screen.findByTestId('new-bot-tools-popover');
    const webSwitch = within(toolsPopover).getByRole('switch', {
      name: '联网搜索',
    });
    expect(webSwitch).not.toBeDisabled();
    expect(webSwitch).toHaveAttribute('aria-checked', 'false');

    await user.click(toolsTrigger);
    await user.click(within(dialog).getByRole('button', { name: /创建 Bot/ }));

    await waitFor(() => {
      expect(backend.bots.some((b) => b.name === 'agy-offline-edit')).toBe(
        true,
      );
    });
    const editedBot = backend.bots.find((b) => b.name === 'agy-offline-edit');
    expect(editedBot?.default_harness_id).toBe('agy');
    expect(editedBot?.tools_config.web).toBe(false);
  });

  it('Issue #328: renders pending connector_ids, avoids duplicate # Name soul heading, guards empty Home handoff & Continue in terminal, and renders browser.handoff_required row + Rewind scope notice', async () => {
    resetWorkbenchState();
    const user = userEvent.setup();
    const backend = new FakeBackend();
    const connectorId = backend.connectors[0]?.id ?? 'conn_github';
    const session = backend.addSession({
      id: 'sess-offer-c5',
      title: 'C5 Verification',
    });

    const offerLine: RecordLine = {
      seq: 1,
      kind: 'system.notice',
      data: {
        code: 'bot.create_offer',
        text: 'Proposed bot.',
        metadata: {
          offer_id: 'offer_c5_conn',
          proposer_bot_id: 'bot_lead',
          proposer_bot_name: 'lead',
          status: 'pending',
          created_bot_id: null,
          offered_at: '2026-12-20T01:00:00Z',
          proposal: {
            name: 'PR 巡检员',
            role: '巡检 PR 与连接器',
            avatar_ref: 'preset:shiba',
            initial_soul: '# PR 巡检员\n\n严格核对 CI 状态。',
            default_harness_id: 'claude',
            default_effort: 'medium',
            default_fast: false,
            default_permission_mode: 'accept_edits',
            project_ids: [],
            tools_config: { web: true, browser: true, terminal: true },
            connector_ids: [connectorId],
          },
        },
      },
    };
    const { steps } = buildSteps([offerLine]);
    const offerStep = steps[0];
    if (offerStep?.kind !== 'bot.create_offer') {
      throw new Error('expected bot.create_offer');
    }

    const shell = createTestShell(backend);
    const { unmount } = renderWithProviders(
      <BotCreateOfferCard step={offerStep} sessionId={session.id} />,
      { shell },
    );

    expect(await screen.findByTestId('bot-offer-connectors')).toHaveTextContent(
      /待授权连接器/,
    );

    await user.click(screen.getByTestId('bot-offer-create'));
    await waitFor(() => {
      expect(backend.bots.some((b) => b.name === 'PR 巡检员')).toBe(true);
    });
    const createBotReq = backend.requests.find(
      (r) => r.method === 'POST' && r.path === '/v1/bots',
    );
    const submittedSoul = (
      createBotReq?.body as { initial_soul?: string } | undefined
    )?.initial_soul;
    expect(submittedSoul).toBe('# PR 巡检员\n\n严格核对 CI 状态。\n');
    unmount();

    const { unmount: unmountRewind } = renderWithProviders(
      <RewindDialog
        open
        onOpenChange={() => undefined}
        messageText="测试回退消息"
        discardedCount={2}
        hasFileChangesAfter={false}
        onConfirm={() => undefined}
      />,
      { shell },
    );
    expect(screen.getByTestId('rewind-scope-boundary-hint')).toHaveTextContent(
      /不会撤销已发出的跨 Bot 任务或已创建的工作项/,
    );
    unmountRewind();

    // SessionHeader: empty Home session hides handoff-trigger; Continue in terminal does NOT open right inspector panel
    getPrefsActions().setRightPanelOpen(false);
    const emptyHome = backend.addSession({
      id: 'sess-empty-home',
      title: 'Home',
      session_kind: 'home',
      latest_seq: 0,
    });
    const { unmount: unmountEmptyHome } = renderWithProviders(
      <SessionHeader session={emptyHome} />,
      { shell },
    );
    expect(screen.queryByTestId('handoff-trigger')).toBeNull();
    unmountEmptyHome();

    const cliSession = backend.addSession({
      id: 'sess-cli-resume',
      title: 'CLI 接力',
      cli_resume_command: 'claude --resume ext_conv_99',
    });
    const { unmount: unmountCli } = renderWithProviders(
      <SessionHeader session={cliSession} />,
      { shell },
    );
    await user.click(screen.getByTestId('continue-in-terminal-btn'));
    expect(getPrefsState().rightPanel.open).toBe(false);
    expect(
      getWorkbenchState().spacesByKey[botSpaceKey(cliSession.bot_id)]?.secondary
        ?.tabs[0]?.kind,
    ).toBe('terminal');
    unmountCli();

    // Project session without backend cli_resume_command still opens worktree terminal in secondary pane without fabricating external CLI resume commands
    const clipboardSpy = vi
      .spyOn(navigator.clipboard, 'writeText')
      .mockResolvedValue(undefined);
    const noCliResumeSession = backend.addSession({
      id: 'sess-no-cli-cmd',
      title: '无外部 CLI 命令的项目会话',
      worktree_id: 'wt-ello-main',
      cli_resume_command: null,
    });
    const { unmount: unmountNoCli } = renderWithProviders(
      <SessionHeader session={noCliResumeSession} />,
      { shell },
    );
    await user.click(screen.getByTestId('continue-in-terminal-btn'));
    expect(clipboardSpy).not.toHaveBeenCalled();
    expect(getPrefsState().rightPanel.open).toBe(false);
    unmountNoCli();
    clipboardSpy.mockRestore();

    // Markdown passes onOpenInRightSplit to ElloVisualCard + Transcript renders browser.handoff_required single-line jump row
    backend.appendOwnerMessage(session.id, '触发网页登录接力');
    function LiveHandoffHarness() {
      const s = useShell();
      const transcript = useTranscript(session.id);
      useEffect(() => s?.openStream(session.id), [s]);
      return (
        <div>
          <Markdown
            text={'::ello-visual{file="chart.html" title="趋势图"}'}
            streaming={false}
            sessionId={session.id}
          />
          <Transcript
            sessionId={session.id}
            transcript={transcript}
            outgoing={[]}
            runningRunId={null}
          />
        </div>
      );
    }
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
    renderWithProviders(<LiveHandoffHarness />, { shell });
    expect(
      await screen.findByTestId('ello-visual-open-split'),
    ).toBeInTheDocument();

    await waitFor(() => {
      expect(backend.streamConnections(session.id)).toBeGreaterThan(0);
    });
    backend.emitSessionEvent(session.id, 'browser.handoff_required', {
      browser_tab_id: 'btab_login_77',
      reason: 'login',
      origin: 'https://github.com/login',
      inbox_item_id: 'inb_bh_77',
      message: '请完成 GitHub 登录',
    });

    const handoffRow = await screen.findByTestId(
      'transcript-browser-handoff-row',
    );
    expect(handoffRow.className).toContain('security-surface');
    expect(handoffRow).toHaveTextContent('请完成 GitHub 登录');
    await user.click(screen.getByTestId('transcript-browser-handoff-open-btn'));
    expect(
      getWorkbenchState().spacesByKey[
        botSpaceKey(session.bot_id)
      ]?.secondary?.tabs.some((t) => t.browserTabId === 'btab_login_77'),
    ).toBe(true);
  });
});
