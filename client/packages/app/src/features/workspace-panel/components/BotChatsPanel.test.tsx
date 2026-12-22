import { fireEvent, screen, within } from '@testing-library/react';
import { beforeEach, describe, expect, it } from 'vitest';

import { BotChatsPanel } from './BotChatsPanel';

import { getPrefsActions } from '@/store/prefs';
import {
  botSpaceKey,
  getWorkbenchState,
  resetWorkbenchState,
} from '@/store/workbench';
import { FakeBackend } from '@/testing/fake-backend';
import { SEED_BOT_IDS } from '@/testing/fake-seed';
import {
  createTestShell,
  renderWithProviders,
} from '@/testing/RenderWithProviders';

function seedDeepChatsBackend(): FakeBackend {
  const backend = new FakeBackend({
    now: () => new Date('2026-12-19T10:00:00.000Z'),
  });
  backend.addSession({
    id: 'home-dev',
    bot_id: SEED_BOT_IDS.devLead,
    session_kind: 'home',
    title: '',
    last_suggestion: '已完成五轮增量快验与热环境保活',
    updated_at: '2026-12-19T09:59:00.000Z',
  });
  backend.addSession({
    id: 'c-root',
    bot_id: SEED_BOT_IDS.devLead,
    title: '新对话',
    last_suggestion: '这是 reviewer 对自我介绍提问的回复',
    updated_at: '2026-12-19T09:58:00.000Z',
  });
  backend.addSession({
    id: 'c-d1',
    bot_id: SEED_BOT_IDS.devLead,
    parent_session_id: 'c-root',
    title: 'Swarm AGY Dogfood',
    last_suggestion: '已完成 3 项基准核验',
    active_run: {
      id: '1'.repeat(32),
      status: 'running',
      started_at: '2026-12-19T09:43:00.000Z',
    },
    updated_at: '2026-12-19T09:43:00.000Z',
  });
  backend.addSession({
    id: 'c-d2',
    bot_id: SEED_BOT_IDS.devLead,
    parent_session_id: 'c-d1',
    title: '检索策略对比与排序实验',
    last_suggestion: 'Recall@10 稳定提升至 94.2%',
    updated_at: '2026-12-19T09:48:00.000Z',
  });
  backend.addSession({
    id: 'c-d3',
    bot_id: SEED_BOT_IDS.devLead,
    parent_session_id: 'c-d2',
    title: '回归用例集 A 差异排查',
    last_suggestion: '定位到 2 处边界超时待确认',
    active_run: {
      id: '2'.repeat(32),
      status: 'waiting_for_user',
      started_at: '2026-12-19T09:54:00.000Z',
    },
    updated_at: '2026-12-19T09:54:00.000Z',
  });
  backend.addSession({
    id: 'c-d4',
    bot_id: SEED_BOT_IDS.devLead,
    parent_session_id: 'c-d3',
    title: '超长深层嵌套验证：最小宽度下单行可读零裁切',
    last_suggestion: '全部断言已绿',
    updated_at: '2026-12-19T09:58:00.000Z',
  });
  return backend;
}

describe('BotChatsPanel (multi-level tree alignment & capped depth >= 4)', () => {
  beforeEach(() => {
    resetWorkbenchState();
    getPrefsActions().setLocale('zh-CN');
  });

  it('reserves uniform 16px chevron slots on Home and leaves, aligns depth 0..4 with capped 48px padding and 56px dashed guide, and renders parent origin on depth >= 4', async () => {
    const backend = seedDeepChatsBackend();
    renderWithProviders(
      <div className="w-[320px]">
        <BotChatsPanel
          botId={SEED_BOT_IDS.devLead}
          botName="developer"
          homeSessionId="home-dev"
          defaultExpandedIds={['c-root', 'c-d1', 'c-d2', 'c-d3']}
        />
      </div>,
      { shell: createTestShell(backend) },
    );

    const rootRow = await screen.findByTestId('bot-chat-row-c-root');
    const homeRow = screen.getByTestId('bot-chat-row-home');
    expect(homeRow).toHaveStyle({ paddingLeft: '6px' });
    expect(
      homeRow.querySelector('[data-slot="chat-chevron-placeholder"]'),
    ).not.toBeNull();

    expect(rootRow).toHaveStyle({ paddingLeft: '6px' });
    expect(rootRow).toHaveAttribute('data-depth', '0');

    const d1Row = screen.getByTestId('bot-chat-row-c-d1');
    expect(d1Row).toHaveStyle({ paddingLeft: '20px' });
    expect(
      Array.from(d1Row.querySelectorAll('[data-slot="tree-guide"]')).map((el) =>
        el.getAttribute('data-guide-x'),
      ),
    ).toEqual(['14']);

    const d2Row = screen.getByTestId('bot-chat-row-c-d2');
    expect(d2Row).toHaveStyle({ paddingLeft: '34px' });
    expect(
      Array.from(d2Row.querySelectorAll('[data-slot="tree-guide"]')).map((el) =>
        el.getAttribute('data-guide-x'),
      ),
    ).toEqual(['14', '28']);

    const d3Row = screen.getByTestId('bot-chat-row-c-d3');
    expect(d3Row).toHaveStyle({ paddingLeft: '48px' });
    expect(
      Array.from(d3Row.querySelectorAll('[data-slot="tree-guide"]')).map((el) =>
        el.getAttribute('data-guide-x'),
      ),
    ).toEqual(['14', '28', '42']);

    const d4Row = screen.getByTestId('bot-chat-row-c-d4');
    expect(d4Row).toHaveStyle({ paddingLeft: '48px' });
    expect(d4Row).toHaveAttribute('data-depth', '4');
    expect(d4Row).toHaveAttribute('data-visual-depth', '3');
    expect(d4Row).toHaveAttribute('data-capped', 'true');
    expect(d4Row).toHaveAttribute(
      'title',
      '新对话 › Swarm AGY Dogfood › 检索策略对比与排序实验 › 回归用例集 A 差异排查',
    );
    expect(
      d4Row
        .querySelector('[data-slot="tree-guide-capped"]')
        ?.getAttribute('data-guide-x'),
    ).toBe('56');
    expect(
      d4Row.querySelector('[data-slot="chat-parent-origin"]'),
    ).toHaveTextContent('回归用例集 A 差异排查');
    // Zero nested interactive buttons inside role="button"
    expect(d4Row.getAttribute('role')).toBeNull();
  });

  it('auto-expands full ancestor path when searching a depth-4 descendant and opens chat into workspace tabs on click', async () => {
    const backend = seedDeepChatsBackend();
    renderWithProviders(
      <BotChatsPanel
        botId={SEED_BOT_IDS.devLead}
        botName="developer"
        homeSessionId="home-dev"
      />,
      { shell: createTestShell(backend) },
    );

    // Initially collapsed: depth-4 node is hidden
    await screen.findByTestId('bot-chat-row-c-root');
    expect(screen.queryByTestId('bot-chat-row-c-d4')).toBeNull();

    // Searching a depth-4 title automatically preserves and expands depth 0..4
    const searchInput = screen.getByTestId('bot-chats-search');
    fireEvent.change(searchInput, { target: { value: '最小宽度下单行可读' } });

    const d4Row = await screen.findByTestId('bot-chat-row-c-d4');
    expect(d4Row).toBeInTheDocument();
    expect(screen.getByTestId('bot-chat-row-c-d2')).toBeInTheDocument();
    expect(screen.getByTestId('bot-chat-row-c-d3')).toBeInTheDocument();

    // Clicking opens the chat as a session tab in the Bot workspace
    const openBtn = within(d4Row).getByTestId('bot-chat-open-c-d4');
    fireEvent.click(openBtn);

    const tabs =
      getWorkbenchState().spacesByKey[botSpaceKey(SEED_BOT_IDS.devLead)]
        ?.primary.tabs ?? [];
    expect(
      tabs.some((t) => t.kind === 'session' && t.sessionId === 'c-d4'),
    ).toBe(true);
  });
});
