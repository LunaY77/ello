import { act, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { useState } from 'react';
import { beforeEach, describe, expect, it, vi } from 'vitest';

import {
  mergeGroupMessages,
  PENDING_GROUP_REPLY_TIMEOUT_MS,
  toGroupRoomPreview,
  useBotGroupsStore,
} from '../model/bot-groups';

import { BotGroupRoomView } from './BotGroupRoomView';

import { registerNavigator } from '@/lib/navigation';
import { getComposerDraftsActions } from '@/store/composer-drafts';
import { getPrefsActions } from '@/store/prefs';
import {
  getWorkbenchActions,
  getWorkbenchState,
  resetWorkbenchState,
} from '@/store/workbench';
import { FakeBackend } from '@/testing/fake-backend';
import { SEED_BOT_IDS } from '@/testing/fake-seed';
import {
  createTestShell,
  renderWithProviders,
} from '@/testing/RenderWithProviders';

describe('BotGroupRoomView (live /v1/bot-groups API + SSE + Composer)', () => {
  beforeEach(() => {
    useBotGroupsStore.getState().reset();
    resetWorkbenchState();
    getComposerDraftsActions().clearDraft('group:group-core');
    getComposerDraftsActions().clearDraft('group:group-second');
    const prefs = getPrefsActions();
    prefs.setLocale('zh-CN');
    prefs.setTeamFolders([]);
    prefs.setCollapsedGroupIds([]);
    prefs.setMutedFolderIds([]);
  });

  function createBackendWithCoreGroup() {
    const backend = new FakeBackend();
    backend.botGroupReplyDelayMs = 15;
    backend.seedBotGroup({
      id: 'group-core',
      name: 'Core Engineering',
      member_bot_ids: [SEED_BOT_IDS.devLead, SEED_BOT_IDS.researcher],
    });
    return backend;
  }

  it('reuses core Composer, defaults Replies to the first group member, sends via live API, and receives SSE bot reply', async () => {
    const user = userEvent.setup();
    const backend = createBackendWithCoreGroup();

    renderWithProviders(<BotGroupRoomView groupId="group-core" />, {
      shell: createTestShell(backend),
    });

    expect(
      await screen.findByRole('heading', { name: 'Core Engineering' }),
    ).toBeInTheDocument();
    expect(await screen.findByText(/Dev Lead, Researcher/)).toBeInTheDocument();
    expect(screen.queryByText(/@dev-lead/)).toBeNull();

    // GroupComposer renders composer card + Replies trigger and strictly omits single-chat fake controls
    expect(screen.getByTestId('composer-card')).toBeInTheDocument();
    expect(screen.queryByTestId('model-picker-trigger')).toBeNull();
    expect(screen.queryByTestId('permission-trigger')).toBeNull();
    expect(screen.queryByTestId('composer-file')).toBeNull();
    expect(screen.queryByTestId('composer-footer-bar')).toBeNull();
    const repliesTrigger = screen.getByTestId('group-replies-trigger');
    expect(repliesTrigger).toHaveTextContent('回复:Dev Lead');
    expect(repliesTrigger).toHaveAttribute(
      'data-reply-policy',
      `bot:${SEED_BOT_IDS.devLead}`,
    );

    const box = screen.getByRole('textbox', { name: '消息' });
    await user.type(box, '同步一下今天的发布计划{Enter}');

    await waitFor(() => {
      expect(screen.getByText('同步一下今天的发布计划')).toBeInTheDocument();
      expect(
        screen.getByText(/收到，已同步给组内 2 位成员跟进/),
      ).toBeInTheDocument();
    });

    // Verify deduplication: exactly 2 messages rendered (1 user + 1 bot, no duplicates from HTTP + SSE)
    const renderedMsgs = document.querySelectorAll(
      '[data-slot="bot-group-message"]',
    );
    expect(renderedMsgs).toHaveLength(2);

    const preview = toGroupRoomPreview(
      backend.botGroups.find((g) => g.id === 'group-core')?.last_message,
    );
    expect(preview?.senderName).toBe('Dev Lead');
    expect(preview?.content).toContain('同步一下今天的发布计划');
  });

  it('supports @ mention completion scoped to group members and suppresses single-chat / slash commands', async () => {
    const user = userEvent.setup();
    const backend = createBackendWithCoreGroup();

    renderWithProviders(<BotGroupRoomView groupId="group-core" />, {
      shell: createTestShell(backend),
    });
    await screen.findByRole('heading', { name: 'Core Engineering' });

    const box = screen.getByRole('textbox', { name: '消息' });

    // Single-chat `/` slash commands do NOT appear inside GroupComposer
    await user.type(box, '/pl');
    expect(screen.queryByRole('listbox', { name: '指令' })).toBeNull();
    await user.clear(box);

    // `@` mention completion focuses strictly on current group members (excludes non-member Daily Brief)
    await user.type(box, '@');
    const botListbox = await screen.findByRole('listbox', { name: '选择 Bot' });
    expect(
      within(botListbox).getByRole('option', { name: /@dev-lead/ }),
    ).toBeInTheDocument();
    expect(
      within(botListbox).getByRole('option', { name: /@researcher/ }),
    ).toBeInTheDocument();
    expect(
      within(botListbox).queryByRole('option', { name: /@daily-brief/ }),
    ).toBeNull();
  });

  it('switches Replies policy via PATCH API, handles concurrent multi-bot responses, and honors @mention override', async () => {
    const user = userEvent.setup();
    const backend = createBackendWithCoreGroup();

    renderWithProviders(<BotGroupRoomView groupId="group-core" />, {
      shell: createTestShell(backend),
    });
    await screen.findByRole('heading', { name: 'Core Engineering' });
    await screen.findByText(/Dev Lead, Researcher/);

    // Open Replies menu -> verify heading, pure member names without @, and both global policies
    await user.click(screen.getByTestId('group-replies-trigger'));
    const menu = await screen.findByTestId('group-replies-menu');
    expect(within(menu).getByText('谁来回复你的消息')).toBeInTheDocument();
    const devLeadOpt = within(menu).getByRole('menuitemradio', {
      name: 'Dev Lead',
    });
    const researcherOpt = within(menu).getByRole('menuitemradio', {
      name: 'Researcher',
    });
    expect(devLeadOpt).toHaveAttribute('aria-checked', 'true');
    expect(researcherOpt).toHaveAttribute('aria-checked', 'false');
    expect(within(menu).queryByText(/@dev-lead/)).toBeNull();

    // 1. Switch to All bots -> persisted via PATCH and both members respond concurrently
    await user.click(
      within(menu).getByRole('menuitemradio', { name: '全部成员' }),
    );
    await waitFor(() => {
      expect(screen.getByTestId('group-replies-trigger')).toHaveAttribute(
        'data-reply-policy',
        'all',
      );
      expect(
        backend.botGroups.find((g) => g.id === 'group-core')?.reply_policy,
      ).toEqual({ kind: 'all' });
    });

    const box = screen.getByRole('textbox', { name: '消息' });
    await user.type(box, '全员同步一下风险{Enter}');
    await waitFor(() => {
      const msgs = backend.botGroupMessages['group-core'] ?? [];
      const botReplies = msgs.filter((m) => m.sender_kind === 'bot');
      expect(botReplies.map((m) => m.sender_bot_id)).toEqual([
        SEED_BOT_IDS.devLead,
        SEED_BOT_IDS.researcher,
      ]);
    });
    await waitFor(() => {
      expect(screen.getByText(/Dev Lead 已跟进/)).toBeInTheDocument();
      expect(screen.getByText(/Researcher 已跟进/)).toBeInTheDocument();
    });

    // 2. Switch to Only when mentioned -> plain message gets 0 bot replies
    await user.click(screen.getByTestId('group-replies-trigger'));
    const menu2 = await screen.findByTestId('group-replies-menu');
    await user.click(
      within(menu2).getByRole('menuitemradio', { name: '仅被提及时' }),
    );
    await waitFor(() => {
      expect(screen.getByTestId('group-replies-trigger')).toHaveAttribute(
        'data-reply-policy',
        'mentioned_only',
      );
    });

    const countBefore = (backend.botGroupMessages['group-core'] ?? []).length;
    await user.type(box, '备忘一条不需要回复的记录{Enter}');
    await waitFor(() => {
      const msgs = backend.botGroupMessages['group-core'] ?? [];
      expect(msgs.length).toBe(countBefore + 1);
      expect(msgs[msgs.length - 1]?.sender_kind).toBe('user');
    });

    // Mentioning @researcher in Only when mentioned mode -> only Researcher replies
    await user.type(box, '@res');
    const botListbox = await screen.findByRole('listbox', { name: '选择 Bot' });
    expect(
      within(botListbox).getByRole('option', { name: /@researcher/ }),
    ).toBeInTheDocument();
    await user.keyboard('{Enter}');
    await user.keyboard('帮我查一下{Enter}');

    await waitFor(() => {
      const msgs = backend.botGroupMessages['group-core'] ?? [];
      const last = msgs[msgs.length - 1];
      expect(last?.sender_kind).toBe('bot');
      expect(last?.sender_bot_id).toBe(SEED_BOT_IDS.researcher);
    });
  });

  it('renders single bot status="failed" neutrally without blocking other bots or the room', async () => {
    const user = userEvent.setup();
    const backend = createBackendWithCoreGroup();
    backend.botGroupFailBotIds.add(SEED_BOT_IDS.researcher);
    backend.seedBotGroup({
      id: 'group-core',
      name: 'Core Engineering',
      member_bot_ids: [SEED_BOT_IDS.devLead, SEED_BOT_IDS.researcher],
      reply_policy: { kind: 'all' },
    });

    renderWithProviders(<BotGroupRoomView groupId="group-core" />, {
      shell: createTestShell(backend),
    });
    await screen.findByRole('heading', { name: 'Core Engineering' });

    const box = screen.getByRole('textbox', { name: '消息' });
    await user.type(box, '并发测试容错{Enter}');

    await waitFor(() => {
      expect(screen.getByText(/Dev Lead 已跟进/)).toBeInTheDocument();
      const failedCard = document.querySelector(
        '[data-slot="bot-group-message-failed"]',
      );
      expect(failedCard).not.toBeNull();
      expect(failedCard?.textContent).toContain('Researcher 暂时无法响应');
    });
    // Waiting indicator clears once all bots have settled (completed or failed)
    expect(
      document.querySelector('[data-slot="bot-group-waiting"]'),
    ).toBeNull();
  });

  it('deduplicates repeated SSE bot_group.message.created events by message.id', async () => {
    const backend = createBackendWithCoreGroup();
    renderWithProviders(<BotGroupRoomView groupId="group-core" />, {
      shell: createTestShell(backend),
    });
    await screen.findByRole('heading', { name: 'Core Engineering' });

    const sseMsg = {
      id: 'bgmsg_dedupe_1',
      group_id: 'group-core',
      sender_kind: 'bot' as const,
      sender_bot_id: SEED_BOT_IDS.devLead,
      sender_name: 'Dev Lead',
      content: '跨窗口实时推送消息',
      reply_policy: null,
      mentioned_bot_ids: [],
      status: 'completed' as const,
      error_message: null,
      created_at: '2026-12-09T10:00:00.000Z',
    };
    backend.emitBotGroupMessage('group-core', sseMsg);
    backend.emitBotGroupMessage('group-core', sseMsg);

    await waitFor(() => {
      expect(screen.getAllByText('跨窗口实时推送消息')).toHaveLength(1);
    });

    expect(mergeGroupMessages([sseMsg], [sseMsg])).toHaveLength(1);
  });

  it('syncs reply_policy fallback when targeted member bot is removed from the group', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    backend.seedBotGroup({
      id: 'group-core',
      name: 'Core Engineering',
      member_bot_ids: [
        SEED_BOT_IDS.devLead,
        SEED_BOT_IDS.researcher,
        SEED_BOT_IDS.dailyBrief,
      ],
      reply_policy: { kind: 'bot', bot_id: SEED_BOT_IDS.devLead },
    });

    renderWithProviders(<BotGroupRoomView groupId="group-core" />, {
      shell: createTestShell(backend),
    });
    await screen.findByRole('heading', { name: 'Core Engineering' });
    expect(screen.getByTestId('group-replies-trigger')).toHaveAttribute(
      'data-reply-policy',
      `bot:${SEED_BOT_IDS.devLead}`,
    );

    // Open Manage members -> remove Dev Lead -> Save
    await user.click(screen.getByRole('button', { name: '管理成员' }));
    const dialog = await screen.findByRole('dialog');
    await user.click(
      within(dialog).getByRole('checkbox', { name: /Dev Lead/ }),
    );
    await user.click(within(dialog).getByRole('button', { name: '保存' }));

    await waitFor(() => {
      expect(screen.getByTestId('group-replies-trigger')).toHaveAttribute(
        'data-reply-policy',
        `bot:${SEED_BOT_IDS.researcher}`,
      );
      expect(screen.getByTestId('group-replies-trigger')).toHaveTextContent(
        '回复:Researcher',
      );
    });
  });

  it('resets Composer suggest popover state when switching between groups via key={group.id}', async () => {
    const user = userEvent.setup();
    const backend = createBackendWithCoreGroup();
    backend.seedBotGroup({
      id: 'group-second',
      name: 'Release Room',
      member_bot_ids: [SEED_BOT_IDS.dailyBrief, SEED_BOT_IDS.researcher],
    });

    function SwitchableRoom() {
      const [activeGroupId, setActiveGroupId] = useState('group-core');
      return (
        <>
          <button
            type="button"
            onClick={() => {
              setActiveGroupId('group-second');
            }}
          >
            switch-group
          </button>
          <BotGroupRoomView groupId={activeGroupId} />
        </>
      );
    }

    renderWithProviders(<SwitchableRoom />, {
      shell: createTestShell(backend),
    });
    await screen.findByRole('heading', { name: 'Core Engineering' });
    await screen.findByText(/Dev Lead, Researcher/);

    const box = screen.getByRole('textbox', { name: '消息' });
    await user.type(box, '@');
    expect(
      await screen.findByRole('listbox', { name: '选择 Bot' }),
    ).toBeInTheDocument();

    // Switch to another group -> Composer remounts via key={group.id}, suggest popover closes cleanly
    await user.click(screen.getByRole('button', { name: 'switch-group' }));
    expect(
      await screen.findByRole('heading', { name: 'Release Room' }),
    ).toBeInTheDocument();
    expect(screen.queryByRole('listbox', { name: '选择 Bot' })).toBeNull();
  });

  it('uses locale-appropriate separator in waiting indicator and clears pending batch on timeout or group switch', async () => {
    const user = userEvent.setup();
    const backend = createBackendWithCoreGroup();
    backend.seedBotGroup({
      id: 'group-second',
      name: 'Release Room',
      member_bot_ids: [SEED_BOT_IDS.dailyBrief, SEED_BOT_IDS.researcher],
    });
    getPrefsActions().setLocale('en');
    useBotGroupsStore
      .getState()
      .setPendingBatch('group-core', 'bgmsg_pending', [
        SEED_BOT_IDS.devLead,
        SEED_BOT_IDS.researcher,
      ]);

    function SwitchableRoom() {
      const [activeGroupId, setActiveGroupId] = useState('group-core');
      return (
        <>
          <button
            type="button"
            onClick={() => {
              setActiveGroupId('group-second');
            }}
          >
            switch-group
          </button>
          <BotGroupRoomView groupId={activeGroupId} />
        </>
      );
    }

    renderWithProviders(<SwitchableRoom />, {
      shell: createTestShell(backend),
    });
    await screen.findByRole('heading', { name: 'Core Engineering' });

    // EN locale uses ", " instead of Chinese "、"
    const waiting = await screen.findByText(
      'Waiting for Dev Lead, Researcher…',
    );
    expect(waiting).toBeInTheDocument();

    // Switching group clears pending batch for the previous group
    await user.click(screen.getByRole('button', { name: 'switch-group' }));
    await screen.findByRole('heading', { name: 'Release Room' });
    expect(
      useBotGroupsStore.getState().pendingByGroupId['group-core'],
    ).toBeUndefined();

    // Auto-clear after 90s timeout
    vi.useFakeTimers();
    try {
      act(() => {
        useBotGroupsStore
          .getState()
          .setPendingBatch('group-second', 'bgmsg_timeout', [
            SEED_BOT_IDS.dailyBrief,
          ]);
      });
      expect(
        useBotGroupsStore.getState().pendingByGroupId['group-second'],
      ).toBeDefined();
      act(() => {
        vi.advanceTimersByTime(PENDING_GROUP_REPLY_TIMEOUT_MS + 50);
      });
      expect(
        useBotGroupsStore.getState().pendingByGroupId['group-second'],
      ).toBeUndefined();
    } finally {
      vi.useRealTimers();
    }
  });

  it('auto-closes stale group tab and navigates home on 404 RESOURCE_NOT_FOUND', async () => {
    const backend = new FakeBackend();
    const prevHash = window.location.hash;
    window.location.hash = '#/groups/group-deleted-404';
    const navSpy = vi.fn();
    const unregister = registerNavigator((to, options) => {
      navSpy(to, options);
    });
    try {
      getWorkbenchActions().openMainTab({
        id: 'group:group-deleted-404',
        kind: 'group',
        groupId: 'group-deleted-404',
        title: 'Stale Group',
      });
      expect(
        getWorkbenchState().mainTabs.some(
          (tab) => tab.id === 'group:group-deleted-404',
        ),
      ).toBe(true);

      renderWithProviders(<BotGroupRoomView groupId="group-deleted-404" />, {
        route: '/groups/group-deleted-404',
        shell: createTestShell(backend),
      });

      await waitFor(() => {
        expect(
          getWorkbenchState().mainTabs.some(
            (tab) => tab.id === 'group:group-deleted-404',
          ),
        ).toBe(false);
        expect(navSpy).toHaveBeenCalledWith('/', { replace: true });
      });
    } finally {
      unregister();
      window.location.hash = prevHash;
    }
  });
});
