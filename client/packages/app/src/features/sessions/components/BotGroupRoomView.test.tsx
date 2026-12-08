import { screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { beforeEach, describe, expect, it } from 'vitest';

import { useBotGroupsStore } from '../model/bot-groups';

import { BotGroupRoomView } from './BotGroupRoomView';

import { getPrefsState } from '@/store/prefs';
import { FakeBackend } from '@/testing/fake-backend';
import { SEED_BOT_IDS } from '@/testing/fake-seed';
import {
  createTestShell,
  renderWithProviders,
} from '@/testing/RenderWithProviders';

describe('BotGroupRoomView (local mock group chat room)', () => {
  beforeEach(() => {
    useBotGroupsStore.getState().reset();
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

  it('renders group header with pure member names, accepts user messages, and generates local mock reply', async () => {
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

    const input = screen.getByLabelText('发消息给 Core Engineering…');
    await user.type(input, '同步一下今天的发布计划{Enter}');

    await waitFor(() => {
      expect(screen.getByText('同步一下今天的发布计划')).toBeInTheDocument();
      expect(
        screen.getByText(/收到，已同步给组内 2 位成员跟进/),
      ).toBeInTheDocument();
    });
  });
});
