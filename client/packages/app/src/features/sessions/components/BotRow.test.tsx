import { screen } from '@testing-library/react';
import { beforeEach, describe, expect, it, vi } from 'vitest';

import { BotRow, type BotRowProps } from './BotRow';

import type { Bot } from '@/lib/api';
import { getPrefsActions } from '@/store/prefs';
import { FakeBackend } from '@/testing/fake-backend';
import { renderWithProviders } from '@/testing/RenderWithProviders';

function makeBot(overrides: Partial<Bot> = {}): Bot {
  const seed = new FakeBackend().bots[0];
  if (!seed) throw new Error('expected seed bot');
  return {
    ...seed,
    id: 'bot_1',
    name: 'Claude Helper',
    role: '',
    ...overrides,
  };
}

function makeProps(overrides: Partial<BotRowProps> = {}): BotRowProps {
  return {
    bot: makeBot(),
    current: false,
    childCount: 0,
    expanded: false,
    pinned: false,
    attention: {
      needsYouCount: 0,
      isRunning: false,
      unreadCount: 0,
      lastActiveAt: null,
      latestPreview: null,
      avatarStatus: 'none',
    },
    folders: [],
    onToggle: vi.fn(),
    onOpenHome: vi.fn(),
    onNewChat: vi.fn(),
    onStartFreshHomeChat: vi.fn(),
    onTogglePin: vi.fn(),
    onMoveToFolder: vi.fn(),
    onOpenSettings: vi.fn(),
    onTogglePause: vi.fn(),
    onToggleMute: vi.fn(),
    onDeleteBot: vi.fn(),
    ...overrides,
  };
}

describe('BotRow (P2-6 deduplicate line 2 bot name)', () => {
  beforeEach(() => {
    getPrefsActions().setLocale('zh-CN');
  });

  it('hides line 2 when latestPreview and role both duplicate bot.name or @bot.name', () => {
    const props = makeProps({
      bot: makeBot({ name: 'Claude Helper', role: '@claude helper' }),
      attention: {
        needsYouCount: 0,
        isRunning: false,
        unreadCount: 0,
        lastActiveAt: null,
        latestPreview: 'Claude Helper',
        avatarStatus: 'none',
      },
    });

    renderWithProviders(<BotRow {...props} />);
    expect(screen.getAllByText('Claude Helper')).toHaveLength(1);
    expect(screen.queryByText('@claude helper')).not.toBeInTheDocument();
  });

  it('falls back to non-duplicate role when latestPreview equals @bot.name', () => {
    const props = makeProps({
      bot: makeBot({ name: 'Claude Helper', role: '代码与架构助手' }),
      attention: {
        needsYouCount: 0,
        isRunning: false,
        unreadCount: 0,
        lastActiveAt: null,
        latestPreview: '@Claude Helper',
        avatarStatus: 'none',
      },
    });

    renderWithProviders(<BotRow {...props} />);
    expect(screen.getAllByText('Claude Helper')).toHaveLength(1);
    expect(screen.getByText('代码与架构助手')).toBeInTheDocument();
  });
});
