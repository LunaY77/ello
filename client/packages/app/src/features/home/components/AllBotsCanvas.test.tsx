import { act, render, screen, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import {
  UNGROUPED_FOLDER_ID,
  type AllBotsAttentionShortcut,
  type AllBotsFolderGroup,
} from './all-bots-types';
import { AllBotsCanvas } from './AllBotsCanvas';

import type { SessionThumbnailItem } from '@/features/sessions';
import { getPrefsActions } from '@/store/prefs';

const FIXED_NOW = Date.parse('2026-12-22T12:00:00.000Z');
const minutesAgo = (minutes: number) =>
  new Date(FIXED_NOW - minutes * 60_000).toISOString();

function buildBaseGroups(): AllBotsFolderGroup[] {
  return [
    {
      id: UNGROUPED_FOLDER_ID,
      name: '',
      isUngrouped: true,
      bots: [
        {
          id: 'bot-lead',
          name: '@主控',
          avatar: 'preset:lead',
          summary: '设置页导航调整放哪个月？',
          updatedAt: minutesAgo(1),
          totalSessionCount: 10,
          sessions: [
            {
              id: 's-lead-home',
              title: '主对话',
              kind: 'home',
              modelLabel: 'Sonnet 4.5',
              lastMessagePreview: '建议 12 月先发连接器拆分。',
              state: 'asking',
              pendingQuestionTitle: '设置页导航调整放 12 月还是 1 月？',
              updatedAt: minutesAgo(1),
            },
            {
              id: 's-lead-daily',
              title: '每日迭代同步',
              kind: 'workflow',
              originWorkflowName: '定时 · 日报',
              lastMessagePreview: '今日 3 个 PR 已合并。',
              state: 'quiet',
              updatedAt: minutesAgo(20),
            },
          ],
        },
      ],
    },
    {
      id: 'folder-rd',
      name: '产品研发',
      order: 1,
      bots: [
        {
          id: 'bot-backend',
          name: '@后端',
          avatar: 'preset:backend',
          summary: 'OneBot 默认用哪种连接？',
          updatedAt: minutesAgo(4),
          totalSessionCount: 5,
          sessions: [
            {
              id: 's-be-1',
              title: 'OneBot 连接器拆分',
              kind: 'delegation',
              originBotId: 'bot-lead',
              originBotName: '@主控',
              originBotAvatar: 'preset:lead',
              lastMessagePreview: '24 项单测通过。',
              state: 'asking',
              pendingQuestionTitle: 'OneBot 默认用哪种连接？',
              updatedAt: minutesAgo(4),
            },
            {
              id: 's-be-2',
              title: '授权接口',
              kind: 'project',
              lastMessagePreview: '按 Bot 过滤完成。',
              state: 'unread',
              updatedAt: minutesAgo(9),
            },
            {
              id: 's-be-3',
              title: '断线重连',
              kind: 'home',
              lastMessagePreview: '运行并发压测。',
              state: 'running',
              runningActivityLabel: '运行 go test -race',
              updatedAt: minutesAgo(2),
            },
            {
              id: 's-be-4',
              title: '历史任务 4',
              kind: 'project',
              lastMessagePreview: '已归档完成。',
              state: 'quiet',
              updatedAt: minutesAgo(60),
            },
          ],
        },
        {
          id: 'bot-empty',
          name: '实验节点',
          avatar: 'preset:ops',
          paused: true,
          sessions: [],
          totalSessionCount: 0,
        },
      ],
    },
  ];
}

function buildTwentyBotGroups(): AllBotsFolderGroup[] {
  const bots = Array.from({ length: 20 }, (_, idx) => {
    const num = idx + 1;
    const botId = `bot-${num}`;
    return {
      id: botId,
      name: `Bot ${num}`,
      avatar: 'preset:backend',
      updatedAt: minutesAgo(num),
      totalSessionCount: 5,
      sessions: Array.from({ length: 5 }, (_, sIdx): SessionThumbnailItem => ({
        id: `${botId}-s-${sIdx + 1}`,
        title: sIdx === 0 ? 'Home' : `Session ${sIdx + 1}`,
        kind: sIdx === 0 ? 'home' : 'project',
        lastMessagePreview: `Preview ${num}-${sIdx + 1}`,
        state: 'quiet',
        updatedAt: minutesAgo(num + sIdx),
      })),
    };
  });
  return [
    {
      id: UNGROUPED_FOLDER_ID,
      name: '',
      isUngrouped: true,
      bots,
    },
  ];
}

describe('AllBotsCanvas', () => {
  beforeEach(() => {
    getPrefsActions().setLocale('zh-CN');
  });

  afterEach(() => {
    vi.unstubAllGlobals();
    vi.restoreAllMocks();
  });

  it('renders same-bot multiple attention items with distinct itemId keys without duplicate key warnings and keeps the bot intact in its original group', async () => {
    const user = userEvent.setup();
    const errorSpy = vi.spyOn(console, 'error').mockImplementation(() => {});
    const onOpenItem = vi.fn();
    const onOpenBot = vi.fn();
    const onOpenSession = vi.fn();
    const onStartNewChat = vi.fn();

    const sameBotAttention: AllBotsAttentionShortcut[] = [
      {
        itemId: 'item-lead-1',
        title: '设置页导航调整放 12 月还是 1 月？',
        botId: 'bot-lead',
        botName: '@主控',
        sessionTitle: '主对话',
        waitingSince: minutesAgo(40),
      },
      {
        itemId: 'item-lead-2',
        title: '0.9.2 发版窗口确认？',
        botId: 'bot-lead',
        botName: '@主控',
        sessionTitle: '发版对齐',
        waitingSince: minutesAgo(15),
      },
    ];

    render(
      <AllBotsCanvas
        groups={buildBaseGroups()}
        attentionItems={sameBotAttention}
        now={FIXED_NOW}
        onOpenItem={onOpenItem}
        onOpenBot={onOpenBot}
        onOpenSession={onOpenSession}
        onStartNewChat={onStartNewChat}
      />,
    );

    // 零 React duplicate key / 任何 console.error 告警
    expect(errorSpy).not.toHaveBeenCalled();

    // 顶部快捷区渲染 2 张独立卡片且自动剥离 @ 前缀
    const strip = screen.getByTestId('all-bots-attention-strip');
    expect(
      within(strip).getAllByTestId(/^attention-shortcut-card-/),
    ).toHaveLength(2);
    expect(strip.textContent).not.toContain('@主控');

    await user.click(screen.getByTestId('attention-shortcut-card-item-lead-2'));
    expect(onOpenItem).toHaveBeenCalledWith('item-lead-2');

    // 主控依然完整留在原分组（未分组）内，严禁被抽走
    const ungroupedFolder = screen.getByTestId(
      `all-bots-folder-${UNGROUPED_FOLDER_ID}`,
    );
    expect(
      within(ungroupedFolder).getByTestId('bot-swimlane-bot-lead'),
    ).toBeInTheDocument();
    expect(ungroupedFolder.textContent).not.toContain('@主控');

    // 主控有 2 张预览卡 + totalSessionCount=10 -> 精确显示「另外 8 个」
    const leadMore = screen.getByTestId('bot-swimlane-more-bot-lead');
    expect(leadMore).toHaveTextContent('另外 8 个');
    await user.click(leadMore);
    expect(onOpenBot).toHaveBeenCalledWith('bot-lead');

    // 后端最多展示 3 张缩略图卡 + 精确「另外 2 个」（total=5, visible=3）
    const backendLane = screen.getByTestId('bot-swimlane-bot-backend');
    expect(
      within(backendLane).getAllByTestId(/^session-thumbnail-card-/),
    ).toHaveLength(3);
    expect(
      screen.getByTestId('bot-swimlane-more-bot-backend'),
    ).toHaveTextContent('另外 2 个');

    // 头像只属于归属 Bot：每条泳道仅保留左侧 32px 归属 Bot 头像（1 个），缩略图卡内严格为 0 个
    const canvas = screen.getByTestId('all-bots-canvas');
    for (const lane of canvas.querySelectorAll(
      '[data-slot="bot-swimlane-card"]',
    )) {
      expect(lane.querySelectorAll('[data-slot="bot-avatar"]')).toHaveLength(1);
    }
    for (const thumb of canvas.querySelectorAll(
      '[data-slot="session-thumbnail-card"]',
    )) {
      expect(thumb.querySelectorAll('[data-slot="bot-avatar"]')).toHaveLength(
        0,
      );
    }

    // 点击泳道头与缩略图回调精确触发
    await user.click(screen.getByTestId('bot-swimlane-header-bot-backend'));
    expect(onOpenBot).toHaveBeenLastCalledWith('bot-backend');

    await user.click(screen.getByTestId('session-thumbnail-card-s-be-1'));
    expect(onOpenSession).toHaveBeenCalledWith('s-be-1', 'bot-backend');

    // 0 会话 Bot 展示安静占位 + 「开始新对话」
    await user.click(screen.getByTestId('bot-swimlane-new-chat-bot-empty'));
    expect(onStartNewChat).toHaveBeenCalledWith('bot-empty');
  });

  it('caps attention strip at 6 with "查看全部 N 项" button and hides entire strip when empty', async () => {
    const user = userEvent.setup();
    const onOpenAllTasks = vi.fn();
    const eightItems: AllBotsAttentionShortcut[] = Array.from(
      { length: 8 },
      (_, idx) => ({
        itemId: `overflow-item-${idx + 1}`,
        title: `待处理项 ${idx + 1}`,
        botId: 'bot-lead',
        botName: '主控',
        waitingSince: minutesAgo(60 - idx * 5),
      }),
    );

    const { rerender } = render(
      <AllBotsCanvas
        groups={buildBaseGroups()}
        attentionItems={eightItems}
        now={FIXED_NOW}
        onOpenAllTasks={onOpenAllTasks}
      />,
    );

    const strip = screen.getByTestId('all-bots-attention-strip');
    expect(
      within(strip).getAllByTestId(/^attention-shortcut-card-/),
    ).toHaveLength(6);
    const viewAllBtn = screen.getByTestId('all-bots-attention-view-all');
    expect(viewAllBtn).toHaveTextContent('查看全部 8 项');

    await user.click(viewAllBtn);
    expect(onOpenAllTasks).toHaveBeenCalledTimes(1);

    rerender(
      <AllBotsCanvas
        groups={buildBaseGroups()}
        attentionItems={[]}
        now={FIXED_NOW}
      />,
    );
    expect(
      screen.queryByTestId('all-bots-attention-strip'),
    ).not.toBeInTheDocument();
  });

  it('toggles folder collapse while keeping folder name, bot count, avatar stack, and attention micro-badge', async () => {
    const user = userEvent.setup();
    const onToggleFolderCollapse = vi.fn();

    render(
      <AllBotsCanvas
        groups={buildBaseGroups()}
        attentionItems={[
          {
            itemId: 'item-be-1',
            title: 'OneBot 连接方式？',
            botId: 'bot-backend',
            botName: '后端',
            waitingSince: minutesAgo(10),
          },
        ]}
        now={FIXED_NOW}
        onToggleFolderCollapse={onToggleFolderCollapse}
      />,
    );

    const toggleBtn = screen.getByTestId('all-bots-folder-toggle-folder-rd');
    expect(toggleBtn).toHaveAttribute('aria-expanded', 'true');
    expect(screen.getByTestId('bot-swimlane-bot-backend')).toBeInTheDocument();

    await user.click(toggleBtn);
    expect(onToggleFolderCollapse).toHaveBeenCalledWith('folder-rd', true);
    expect(toggleBtn).toHaveAttribute('aria-expanded', 'false');
    expect(
      screen.queryByTestId('bot-swimlane-bot-backend'),
    ).not.toBeInTheDocument();
    expect(
      screen.getByTestId('all-bots-folder-collapsed-summary-folder-rd'),
    ).toBeInTheDocument();
    expect(
      screen.getByTestId('all-bots-folder-attention-badge-folder-rd'),
    ).toHaveTextContent('1 项等你处理');

    // 再次点击展开
    await user.click(toggleBtn);
    expect(onToggleFolderCollapse).toHaveBeenLastCalledWith('folder-rd', false);
    expect(screen.getByTestId('bot-swimlane-bot-backend')).toBeInTheDocument();
  });

  it('supports controlled collapsedFolderIds passed as both Set and string[]', async () => {
    const user = userEvent.setup();
    const onToggleFolderCollapse = vi.fn();

    const { rerender } = render(
      <AllBotsCanvas
        groups={buildBaseGroups()}
        collapsedFolderIds={new Set(['folder-rd'])}
        onToggleFolderCollapse={onToggleFolderCollapse}
        now={FIXED_NOW}
      />,
    );

    expect(
      screen.queryByTestId('bot-swimlane-bot-backend'),
    ).not.toBeInTheDocument();
    await user.click(screen.getByTestId('all-bots-folder-toggle-folder-rd'));
    expect(onToggleFolderCollapse).toHaveBeenCalledWith('folder-rd', false);
    // 受控模式自身不私改折叠态
    expect(
      screen.queryByTestId('bot-swimlane-bot-backend'),
    ).not.toBeInTheDocument();

    rerender(
      <AllBotsCanvas
        groups={buildBaseGroups()}
        collapsedFolderIds={[]}
        onToggleFolderCollapse={onToggleFolderCollapse}
        now={FIXED_NOW}
      />,
    );
    expect(screen.getByTestId('bot-swimlane-bot-backend')).toBeInTheDocument();

    rerender(
      <AllBotsCanvas
        groups={buildBaseGroups()}
        collapsedFolderIds={['folder-rd']}
        onToggleFolderCollapse={onToggleFolderCollapse}
        now={FIXED_NOW}
      />,
    );
    expect(
      screen.queryByTestId('bot-swimlane-bot-backend'),
    ).not.toBeInTheDocument();
  });

  it('renders 0-Bot empty state without empty folder headers, single-bot state, and offline banner keeping lanes readable', async () => {
    const user = userEvent.setup();
    const onCreateFirstBot = vi.fn();
    const onReconnect = vi.fn();

    const { rerender } = render(
      <AllBotsCanvas
        groups={[{ id: 'empty-folder', name: '空分组', bots: [] }]}
        attentionItems={[]}
        onCreateFirstBot={onCreateFirstBot}
      />,
    );

    expect(screen.getByTestId('all-bots-zero-state')).toBeInTheDocument();
    expect(screen.queryByText('空分组')).not.toBeInTheDocument();
    expect(
      screen.queryByTestId('all-bots-folder-list'),
    ).not.toBeInTheDocument();

    await user.click(screen.getByTestId('all-bots-create-first-btn'));
    expect(onCreateFirstBot).toHaveBeenCalledTimes(1);

    // 单 Bot + 离线横幅态：缓存泳道保持可读且可触发重新连接
    const [singleGroup] = buildBaseGroups();
    expect(singleGroup).toBeDefined();
    rerender(
      <AllBotsCanvas
        groups={singleGroup ? [singleGroup] : []}
        connectionState="offline"
        onReconnect={onReconnect}
        now={FIXED_NOW}
      />,
    );

    expect(screen.getByTestId('all-bots-offline-banner')).toBeInTheDocument();
    expect(screen.getByTestId('bot-swimlane-bot-lead')).toBeInTheDocument();

    await user.click(screen.getByTestId('all-bots-reconnect-btn'));
    expect(onReconnect).toHaveBeenCalledTimes(1);
  });

  it('supports 20-bot / 100-session lazy viewport mounting via IntersectionObserver and graceful fallback without it', () => {
    // 1. 存在 IntersectionObserver 时：首屏仅挂载前 6 条，其余 14 条为等高占位，进入视口后再挂载
    const observedMap = new Map<
      Element,
      (entries: IntersectionObserverEntry[]) => void
    >();

    class FakeIntersectionObserver implements IntersectionObserver {
      readonly root = null;
      readonly rootMargin = '320px 0px';
      readonly thresholds = [0];
      readonly #callback: IntersectionObserverCallback;
      readonly #targets = new Set<Element>();

      constructor(callback: IntersectionObserverCallback) {
        this.#callback = callback;
      }

      observe(target: Element) {
        this.#targets.add(target);
        observedMap.set(target, (entries) => {
          this.#callback(entries, this);
        });
      }

      unobserve(target: Element) {
        this.#targets.delete(target);
        observedMap.delete(target);
      }

      disconnect() {
        for (const el of this.#targets) {
          observedMap.delete(el);
        }
        this.#targets.clear();
      }

      takeRecords(): IntersectionObserverEntry[] {
        return [];
      }
    }

    vi.stubGlobal('IntersectionObserver', FakeIntersectionObserver);

    const { unmount } = render(
      <AllBotsCanvas
        groups={buildTwentyBotGroups()}
        now={FIXED_NOW}
        virtualization={{ enabled: true, initialEagerCount: 6 }}
      />,
    );

    expect(screen.getAllByTestId(/^bot-swimlane-bot-/)).toHaveLength(6);
    expect(
      screen.getAllByTestId(/^bot-swimlane-placeholder-bot-/),
    ).toHaveLength(14);

    // 模拟第 7 条泳道进入视口
    const placeholder7 = screen.getByTestId('bot-swimlane-placeholder-bot-7');
    const slot7 = placeholder7.closest('[data-slot="all-bots-lane-slot"]');
    expect(slot7).not.toBeNull();
    const trigger = slot7 ? observedMap.get(slot7) : undefined;
    expect(trigger).toBeDefined();

    act(() => {
      trigger?.([{ isIntersecting: true } as IntersectionObserverEntry]);
    });

    expect(screen.getByTestId('bot-swimlane-bot-7')).toBeInTheDocument();
    expect(screen.getAllByTestId(/^bot-swimlane-bot-/)).toHaveLength(7);

    unmount();

    // 2. 无 IntersectionObserver 环境优雅降级为直渲染全部 20 个 Bot
    vi.stubGlobal('IntersectionObserver', undefined);

    render(<AllBotsCanvas groups={buildTwentyBotGroups()} now={FIXED_NOW} />);
    expect(screen.getAllByTestId(/^bot-swimlane-bot-/)).toHaveLength(20);
  });

  it('latches mounted swimlanes so expanding an upper folder never reverts mounted lanes back to skeleton placeholders', async () => {
    const user = userEvent.setup();

    class PassiveIntersectionObserver implements IntersectionObserver {
      readonly root = null;
      readonly rootMargin = '320px 0px';
      readonly thresholds = [0];
      observe() {}
      unobserve() {}
      disconnect() {}
      takeRecords(): IntersectionObserverEntry[] {
        return [];
      }
    }

    vi.stubGlobal('IntersectionObserver', PassiveIntersectionObserver);

    const makeBot = (id: string) => ({
      id,
      name: id,
      avatar: 'preset:backend',
      updatedAt: minutesAgo(2),
      sessions: [
        {
          id: `${id}-home`,
          title: 'Home',
          kind: 'home' as const,
          lastMessagePreview: 'Ready',
          state: 'quiet' as const,
          updatedAt: minutesAgo(2),
        },
      ],
    });

    const twoFolderGroups: AllBotsFolderGroup[] = [
      {
        id: 'folder-top',
        name: '上方分组',
        order: 1,
        bots: [makeBot('top-1'), makeBot('top-2'), makeBot('top-3')],
      },
      {
        id: 'folder-bottom',
        name: '下方分组',
        order: 2,
        bots: [makeBot('bot-a'), makeBot('bot-b'), makeBot('bot-c')],
      },
    ];

    // 场景 A：上方分组初始折叠 -> 下方 3 条泳道处于首屏 laneIndex 0..2 直接挂载；
    // 展开上方分组后下方泳道 laneIndex 后移至 3..5（越过 initialEagerCount=3），已挂载泳道绝不回退骨架
    const { unmount } = render(
      <AllBotsCanvas
        groups={twoFolderGroups}
        defaultCollapsedFolderIds={['folder-top']}
        virtualization={{ enabled: true, initialEagerCount: 3 }}
        now={FIXED_NOW}
      />,
    );

    expect(screen.getByTestId('bot-swimlane-bot-a')).toBeInTheDocument();
    expect(screen.getByTestId('bot-swimlane-bot-b')).toBeInTheDocument();
    expect(screen.getByTestId('bot-swimlane-bot-c')).toBeInTheDocument();

    await user.click(screen.getByTestId('all-bots-folder-toggle-folder-top'));

    expect(screen.getByTestId('bot-swimlane-top-1')).toBeInTheDocument();
    expect(screen.getByTestId('bot-swimlane-bot-a')).toBeInTheDocument();
    expect(screen.getByTestId('bot-swimlane-bot-b')).toBeInTheDocument();
    expect(screen.getByTestId('bot-swimlane-bot-c')).toBeInTheDocument();
    expect(
      screen.queryByTestId('bot-swimlane-placeholder-bot-a'),
    ).not.toBeInTheDocument();

    unmount();

    // 场景 B：上方初始展开 -> 下方 3 条初始为占位；折叠上方后下方前移挂载并锁存；再次展开上方后下方仍保持挂载不回退
    render(
      <AllBotsCanvas
        groups={twoFolderGroups}
        virtualization={{ enabled: true, initialEagerCount: 3 }}
        now={FIXED_NOW}
      />,
    );

    expect(
      screen.getByTestId('bot-swimlane-placeholder-bot-a'),
    ).toBeInTheDocument();

    await user.click(screen.getByTestId('all-bots-folder-toggle-folder-top'));
    expect(screen.getByTestId('bot-swimlane-bot-a')).toBeInTheDocument();

    await user.click(screen.getByTestId('all-bots-folder-toggle-folder-top'));
    expect(screen.getByTestId('bot-swimlane-top-1')).toBeInTheDocument();
    expect(screen.getByTestId('bot-swimlane-bot-a')).toBeInTheDocument();
    expect(
      screen.queryByTestId('bot-swimlane-placeholder-bot-a'),
    ).not.toBeInTheDocument();
  });

  it('switches cleanly to English across attention strip, offline banner, folders, lanes, and empty state with zero Chinese leakage', () => {
    act(() => {
      getPrefsActions().setLocale('en');
    });

    const englishGroups: AllBotsFolderGroup[] = [
      {
        id: UNGROUPED_FOLDER_ID,
        name: '',
        isUngrouped: true,
        bots: [
          {
            id: 'bot-en-1',
            name: 'Lead',
            avatar: 'preset:lead',
            summary: 'Confirm December release plan',
            updatedAt: minutesAgo(2),
            paused: true,
            offline: true,
            totalSessionCount: 7,
            sessions: [
              {
                id: 'en-s-1',
                title: 'Home',
                kind: 'home',
                lastMessagePreview: 'Ready to ship connector split.',
                state: 'asking',
                pendingQuestionTitle: 'Ship connector split first?',
                updatedAt: minutesAgo(2),
              },
            ],
          },
          {
            id: 'bot-en-empty',
            name: 'Scratch',
            avatar: 'preset:ops',
            sessions: [],
            totalSessionCount: 0,
          },
        ],
      },
    ];

    const englishAttention: AllBotsAttentionShortcut[] = Array.from(
      { length: 7 },
      (_, idx) => ({
        itemId: `en-item-${idx + 1}`,
        title: `Decision ${idx + 1}`,
        botId: 'bot-en-1',
        botName: 'Lead',
        sessionTitle: 'Home',
        waitingSince: minutesAgo(40 - idx * 3),
      }),
    );

    const { rerender } = render(
      <AllBotsCanvas
        groups={englishGroups}
        attentionItems={englishAttention}
        connectionState="offline"
        onReconnect={vi.fn()}
        now={FIXED_NOW}
      />,
    );

    const canvas = screen.getByTestId('all-bots-canvas');
    expect(canvas.textContent).toContain('Needs you 7');
    expect(canvas.textContent).toContain('View all 7');
    expect(canvas.textContent).toContain('Ungrouped');
    expect(canvas.textContent).toContain('6 more');
    expect(canvas.textContent).toContain('Paused');
    expect(canvas.textContent).toContain('Offline');
    expect(canvas.textContent).toContain('Start new chat');
    expect(canvas.textContent).toContain('Reconnect');
    expect(canvas.textContent).not.toMatch(/[\u4e00-\u9fff]/);

    rerender(<AllBotsCanvas groups={[]} attentionItems={[]} />);
    const emptyCanvas = screen.getByTestId('all-bots-canvas');
    expect(emptyCanvas.textContent).toContain('No bots yet');
    expect(emptyCanvas.textContent).toContain('Create first bot');
    expect(emptyCanvas.textContent).not.toMatch(/[\u4e00-\u9fff]/);
  });
});
