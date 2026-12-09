import { screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { beforeEach, describe, expect, it } from 'vitest';

import { getLatestGroupPreview, useBotGroupsStore } from '../model/bot-groups';

import { BotGroupRoomView } from './BotGroupRoomView';

import { getPrefsState } from '@/store/prefs';
import { getUiState } from '@/store/ui';
import { FakeBackend } from '@/testing/fake-backend';
import { SEED_BOT_IDS } from '@/testing/fake-seed';
import {
  createTestShell,
  renderWithProviders,
} from '@/testing/RenderWithProviders';

describe('BotGroupRoomView (core Composer + Replies policy routing)', () => {
  beforeEach(() => {
    useBotGroupsStore.getState().reset();
    getUiState().clearDraft('group:group-core');
    const prefs = getPrefsState();
    prefs.setLocale('zh-CN');
    prefs.setTeamFolders([
      {
        id: 'group-core',
        name: 'Core Engineering',
        botIds: [SEED_BOT_IDS.devLead, SEED_BOT_IDS.researcher],
        collapsed: false,
      },
    ]);
    prefs.setMutedFolderIds([]);
  });

  it('reuses core Composer, defaults Replies to the first group member, and syncs preview on submit', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();

    renderWithProviders(<BotGroupRoomView groupId="group-core" />, {
      shell: createTestShell(backend),
    });

    expect(
      await screen.findByRole('heading', { name: 'Core Engineering' }),
    ).toBeInTheDocument();
    expect(await screen.findByText(/Dev Lead, Researcher/)).toBeInTheDocument();
    expect(screen.queryByText(/@dev-lead/)).toBeNull();

    // Reuses core Composer card + model picker + Replies trigger (defaults to 1st member)
    expect(screen.getByTestId('composer-card')).toBeInTheDocument();
    expect(screen.getByTestId('model-picker-trigger')).toBeInTheDocument();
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

    const preview = getLatestGroupPreview(
      useBotGroupsStore.getState().messagesByGroupId['group-core'],
    );
    expect(preview?.senderName).toBe('Dev Lead');
    expect(preview?.content).toContain('同步一下今天的发布计划');
  });

  it('supports @ mention completion scoped to group members and / slash command completion', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();

    renderWithProviders(<BotGroupRoomView groupId="group-core" />, {
      shell: createTestShell(backend),
    });
    await screen.findByRole('heading', { name: 'Core Engineering' });

    const box = screen.getByRole('textbox', { name: '消息' });

    // `/` command completion works inside group chat Composer
    await user.type(box, '/pl');
    const slashListbox = await screen.findByRole('listbox', {
      name: '指令',
    });
    expect(
      within(slashListbox).getByRole('option', { name: /\/plan/ }),
    ).toBeInTheDocument();
    await user.keyboard('{Escape}');
    await user.clear(box);

    // `@` mention completion prioritizes/focuses current group members (excludes non-member Daily Brief)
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

  it('switches Replies policy across member, All bots, and Only when mentioned, and honors model picker', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();

    renderWithProviders(<BotGroupRoomView groupId="group-core" />, {
      shell: createTestShell(backend),
    });
    await screen.findByRole('heading', { name: 'Core Engineering' });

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

    // 1. Switch to All bots -> both members respond
    await user.click(
      within(menu).getByRole('menuitemradio', { name: '全部成员' }),
    );
    expect(screen.getByTestId('group-replies-trigger')).toHaveAttribute(
      'data-reply-policy',
      'all',
    );

    const box = screen.getByRole('textbox', { name: '消息' });
    await user.type(box, '全员同步一下风险{Enter}');
    await waitFor(() => {
      const msgs =
        useBotGroupsStore.getState().messagesByGroupId['group-core'] ?? [];
      const botReplies = msgs.filter((m) => m.senderKind === 'bot');
      expect(botReplies.map((m) => m.senderBotId)).toEqual([
        SEED_BOT_IDS.devLead,
        SEED_BOT_IDS.researcher,
      ]);
    });

    // 2. Switch to Only when mentioned -> plain message gets 0 bot replies
    await user.click(screen.getByTestId('group-replies-trigger'));
    const menu2 = await screen.findByTestId('group-replies-menu');
    await user.click(
      within(menu2).getByRole('menuitemradio', { name: '仅被提及时' }),
    );
    expect(screen.getByTestId('group-replies-trigger')).toHaveAttribute(
      'data-reply-policy',
      'mentioned_only',
    );

    const countBefore = (
      useBotGroupsStore.getState().messagesByGroupId['group-core'] ?? []
    ).length;
    await user.type(box, '备忘一条不需要回复的记录{Enter}');
    await waitFor(() => {
      const msgs =
        useBotGroupsStore.getState().messagesByGroupId['group-core'] ?? [];
      expect(msgs.length).toBe(countBefore + 1);
      expect(msgs[msgs.length - 1]?.senderKind).toBe('user');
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
      const msgs =
        useBotGroupsStore.getState().messagesByGroupId['group-core'] ?? [];
      const last = msgs[msgs.length - 1];
      expect(last?.senderKind).toBe('bot');
      expect(last?.senderBotId).toBe(SEED_BOT_IDS.researcher);
    });

    // 3. Model picker works inside group chat
    await user.click(screen.getByTestId('model-picker-trigger'));
    expect(await screen.findByTestId('model-picker-menu')).toBeInTheDocument();
  });
});
