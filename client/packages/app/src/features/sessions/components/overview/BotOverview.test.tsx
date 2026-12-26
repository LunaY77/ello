import { act, fireEvent, render, screen, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { beforeEach, describe, expect, it, vi } from 'vitest';

import type {
  BotOverviewAboutData,
  BotOverviewProfile,
  BotOverviewWorkItem,
  SessionThumbnailItem,
} from './bot-overview-types';
import { BotOverviewPage } from './BotOverviewPage';
import { SessionThumbnailCard } from './SessionThumbnailCard';

import { getOverlaysState } from '@/store/overlays';
import { getPrefsActions } from '@/store/prefs';

const FIXED_NOW = Date.parse('2026-12-22T12:00:00.000Z');
const minutesAgo = (minutes: number) =>
  new Date(FIXED_NOW - minutes * 60_000).toISOString();
const daysAgo = (days: number) =>
  new Date(FIXED_NOW - days * 86_400_000).toISOString();

const SAMPLE_BOT: BotOverviewProfile = {
  id: 'bot-backend',
  name: '@后端',
  role: 'Go 控制面与存储',
  avatar: 'preset:backend',
  paused: false,
};

function buildSampleSessions(): SessionThumbnailItem[] {
  const base: SessionThumbnailItem[] = [
    {
      id: 's-home',
      title: '主对话',
      kind: 'home',
      lastMessagePreview: '本周优先推进连接器拆分与数据库升级脚本。',
      modelLabel: 'GPT-5.5 Codex',
      state: 'quiet',
      updatedAt: minutesAgo(2),
    },
    {
      id: 's-asking',
      title: 'OneBot 连接器拆分',
      kind: 'delegation',
      originBotId: 'bot-lead',
      originBotName: '@主控',
      originBotAvatar: 'preset:lead',
      lastMessagePreview: '24 项单测通过，差默认连接方式拍板。',
      state: 'asking',
      pendingQuestionTitle: 'OneBot 默认用哪种连接？',
      pendingWorkItemId: 'item-needs',
      updatedAt: minutesAgo(4),
    },
    {
      id: 's-running',
      title: '断线重连压测',
      kind: 'project',
      lastMessagePreview: '正在运行竞态回归。',
      state: 'running',
      runningActivityLabel: '运行 go test -race',
      updatedAt: minutesAgo(5),
    },
  ];

  for (let i = 1; i <= 9; i += 1) {
    base.push({
      id: `q-${i}`,
      title: i === 1 ? '权限按模式过滤' : `安静会话 ${i}`,
      kind: i === 2 ? 'automation' : 'delegation',
      originBotId: i === 2 ? null : i % 2 === 1 ? 'bot-lead' : 'bot-frontend',
      originBotName: i === 2 ? null : i % 2 === 1 ? '主控' : '前端',
      originBotAvatar:
        i === 2 ? null : i % 2 === 1 ? 'preset:lead' : 'preset:frontend',
      originAutomationName: i === 2 ? '每日巡检' : null,
      lastMessagePreview: `已完成第 ${i} 项改动并合入。`,
      state: 'quiet',
      updatedAt: daysAgo(Math.ceil(i / 3)),
    });
  }

  base.push({
    id: 'q-archived',
    title: '历史归档会话',
    kind: 'project',
    lastMessagePreview: '历史迁移归档记录。',
    state: 'quiet',
    archived: true,
    updatedAt: daysAgo(15),
  });

  return base;
}

const SAMPLE_ITEMS: readonly BotOverviewWorkItem[] = [
  {
    id: 'item-needs',
    title: 'OneBot 连接器拆分',
    status: 'needs_you',
    sessionId: 's-asking',
    sessionTitle: 'OneBot 连接器拆分',
    pendingQuestionTitle: 'OneBot 默认用哪种连接？',
    updatedAt: minutesAgo(4),
  },
  {
    id: 'item-progress',
    title: '断线重连压测',
    status: 'in_progress',
    sessionId: 's-running',
    sessionTitle: '断线重连压测',
    updatedAt: minutesAgo(12),
  },
  {
    id: 'item-waiting',
    title: '等待上游契约冻结',
    status: 'waiting',
    sessionTitle: '授权接口',
    updatedAt: minutesAgo(40),
  },
  {
    id: 'item-done',
    title: '权限按模式过滤',
    status: 'done',
    sessionTitle: '权限按模式过滤',
    updatedAt: daysAgo(1),
  },
];

const SAMPLE_ABOUT: BotOverviewAboutData = {
  runtime: {
    modelLabel: 'GPT-5.5 Codex',
    harnessLabel: 'Codex',
    reasoningEffortLabel: '高',
    permissionModeLabel: '改文件，命令先问',
    computerLabel: '本机',
    projectDirs: [{ id: 'proj-ello', name: 'ello' }],
    connectors: [{ id: 'conn-gh', name: 'GitHub', connected: true }],
    skills: [
      { id: 'sk-go', name: 'ello-go-craft' },
      { id: 'sk-tdd', name: 'test-driven-development' },
    ],
    whoCanAskLabel: '我和其他 Bot',
  },
  personalityAndMemory: {
    soulSummary: 'Go 控制面与存储专家',
    memoryIndexSummary: '数据库仅允许单写连接，事务内严禁网络请求。',
    memoryTopics: [
      {
        name: 'sqlite-write-discipline',
        type: 'project',
        description: 'SQLite 单写连接原则',
        maintenance: 'manual',
      },
    ],
  },
  controls: {
    paused: false,
    notificationsMuted: false,
  },
};

describe('SessionThumbnailCard & BotOverviewPage', () => {
  beforeEach(() => {
    getPrefsActions().setLocale('zh-CN');
  });

  it('opens SessionThumbnailCard via click, Enter, and Space without @ prefixes or Transcript DOM', async () => {
    const user = userEvent.setup();
    const onOpen = vi.fn();

    render(
      <SessionThumbnailCard
        size="overview"
        onOpen={onOpen}
        session={{
          id: 's-asking',
          title: 'OneBot 连接器拆分',
          kind: 'delegation',
          originBotId: 'bot-lead',
          originBotName: '@主控',
          originBotAvatar: 'preset:lead',
          modelLabel: 'GPT-5.5 Codex',
          lastMessagePreview: '模块和 24 项单测都通过了。',
          state: 'asking',
          pendingQuestionTitle: 'OneBot 默认用哪种连接？',
          updatedAt: minutesAgo(4),
        }}
      />,
    );

    const card = screen.getByTestId('session-thumbnail-card-s-asking');
    expect(card).toHaveAttribute('data-size', 'overview');
    expect(card).toHaveAttribute('data-state', 'asking');
    // card 与 footer 必须为 relative 包含块，防止 sr-only 绝对定位逃逸撑破窄屏横向滚动宽度
    expect(card.className).toContain('relative');
    expect(
      card.querySelector('[data-slot="session-thumbnail-footer"]')?.className,
    ).toContain('relative');
    expect(card.textContent).toContain('主控 交代');
    expect(card.textContent).not.toContain('@主控');
    // 头像只属于归属 Bot：缩略图卡顶部来源行与底栏绝不渲染任何来源 BotAvatar
    expect(card.querySelectorAll('[data-slot="bot-avatar"]')).toHaveLength(0);
    // overview 档非 home 会话隐藏 modelLabel，避免顶部元信息行双侧截断
    expect(card.textContent).not.toContain('GPT-5.5 Codex');
    expect(card.textContent).toContain('OneBot 默认用哪种连接？');

    await user.click(card);
    expect(onOpen).toHaveBeenCalledTimes(1);
    expect(onOpen).toHaveBeenLastCalledWith('s-asking');

    card.focus();
    await user.keyboard('{Enter}');
    expect(onOpen).toHaveBeenCalledTimes(2);

    await user.keyboard(' ');
    expect(onOpen).toHaveBeenCalledTimes(3);

    fireEvent.keyDown(card, { key: 'Enter' });
    expect(onOpen).toHaveBeenCalledTimes(4);

    // 长按重复触发 keydown (repeat=true) 时忽略，避免连发多次 onOpen
    fireEvent.keyDown(card, { key: 'Enter', repeat: true });
    fireEvent.keyDown(card, { key: ' ', repeat: true });
    expect(onOpen).toHaveBeenCalledTimes(4);
  });

  it('invokes sibling onOpenItem when clicking pending task strip on SessionThumbnailCard without opening session', async () => {
    const user = userEvent.setup();
    const onOpen = vi.fn();
    const onOpenItem = vi.fn();

    render(
      <SessionThumbnailCard
        size="active"
        onOpen={onOpen}
        onOpenItem={onOpenItem}
        session={{
          id: 's-asking',
          title: 'OneBot 连接器拆分',
          kind: 'delegation',
          originBotId: 'bot-lead',
          originBotName: '主控',
          lastMessagePreview: '等待连接方式拍板。',
          state: 'asking',
          pendingQuestionTitle: 'OneBot 默认用哪种连接？',
          pendingWorkItemId: 'item-needs',
          updatedAt: minutesAgo(4),
        }}
      />,
    );

    const taskBtn = screen.getByTestId('session-thumbnail-open-item-s-asking');
    expect(taskBtn.closest('button')).toBe(taskBtn);
    await user.click(taskBtn);
    expect(onOpenItem).toHaveBeenCalledTimes(1);
    expect(onOpenItem).toHaveBeenCalledWith('item-needs');
    expect(onOpen).not.toHaveBeenCalled();
  });

  it('shows modelLabel on overview home cards and on active/home sizes', () => {
    render(
      <>
        <SessionThumbnailCard
          size="overview"
          session={{
            id: 's-overview-home',
            title: '主对话',
            kind: 'home',
            modelLabel: 'Sonnet 4.5',
            lastMessagePreview: '本周计划已对齐。',
            state: 'quiet',
            updatedAt: minutesAgo(1),
          }}
        />
        <SessionThumbnailCard
          size="active"
          session={{
            id: 's-active-delegation',
            title: '授权接口',
            kind: 'delegation',
            originBotName: '前端',
            modelLabel: 'GPT-5.5 Codex',
            lastMessagePreview: '已完成测试。',
            state: 'unread',
            updatedAt: minutesAgo(1),
          }}
        />
      </>,
    );

    expect(
      screen.getByTestId('session-thumbnail-card-s-overview-home').textContent,
    ).toContain('Sonnet 4.5');
    expect(
      screen.getByTestId('session-thumbnail-card-s-active-delegation')
        .textContent,
    ).toContain('GPT-5.5 Codex');
  });

  it('renders empty state cleanly in zh-CN and en', () => {
    const { rerender } = render(
      <SessionThumbnailCard
        size="home"
        session={{
          id: 's-empty',
          title: '',
          kind: 'home',
          lastMessagePreview: '',
          state: 'quiet',
          updatedAt: minutesAgo(1),
        }}
      />,
    );

    expect(screen.getByText('暂无消息')).toBeInTheDocument();

    act(() => {
      getPrefsActions().setLocale('en');
    });
    rerender(
      <SessionThumbnailCard
        size="home"
        session={{
          id: 's-empty',
          title: '',
          kind: 'home',
          lastMessagePreview: '',
          state: 'quiet',
          updatedAt: minutesAgo(1),
        }}
      />,
    );

    expect(screen.getByText('No messages yet')).toBeInTheDocument();
  });

  it('paginates quiet sessions (initial 6 + exact "更早的 N 个"), filters by search/origin/archived, and triggers onOpenBeside', async () => {
    const user = userEvent.setup();
    const onOpenSession = vi.fn();
    const onOpenBeside = vi.fn();
    const onLoadMoreQuiet = vi.fn();

    render(
      <BotOverviewPage
        bot={SAMPLE_BOT}
        sessions={buildSampleSessions()}
        items={SAMPLE_ITEMS}
        about={SAMPLE_ABOUT}
        now={FIXED_NOW}
        onOpenSession={onOpenSession}
        onOpenBeside={onOpenBeside}
        onLoadMoreQuiet={onLoadMoreQuiet}
      />,
    );

    // Bot 名称严禁带 @ 前缀
    expect(screen.getByRole('heading', { level: 1 })).toHaveTextContent('后端');
    expect(screen.getByRole('heading', { level: 1 }).textContent).not.toContain(
      '@',
    );

    // 初始仅显示 6 条安静会话，按钮精确写「更早的 3 个」（9 - 6 = 3）
    const quietList = screen.getByTestId('bot-overview-quiet-list');
    expect(
      within(quietList).getAllByTestId(/^bot-overview-session-row-/),
    ).toHaveLength(6);
    const loadEarlierBtn = screen.getByTestId('bot-overview-load-earlier');
    expect(loadEarlierBtn).toHaveTextContent('更早的 3 个');

    // 点击展开更早的 3 个
    await user.click(loadEarlierBtn);
    expect(onLoadMoreQuiet).toHaveBeenCalledTimes(1);
    expect(
      within(screen.getByTestId('bot-overview-quiet-list')).getAllByTestId(
        /^bot-overview-session-row-/,
      ),
    ).toHaveLength(9);
    expect(
      screen.queryByTestId('bot-overview-load-earlier'),
    ).not.toBeInTheDocument();

    // 整张 BotOverviewPage 从上到下只有顶部 60px 归属 Bot 头像（1 个），缩略图卡与安静会话行内严格为 0 个
    const pageRoot = screen.getByTestId('bot-overview-page');
    expect(pageRoot.querySelectorAll('[data-slot="bot-avatar"]')).toHaveLength(
      1,
    );
    for (const thumb of pageRoot.querySelectorAll(
      '[data-slot="session-thumbnail-card"]',
    )) {
      expect(thumb.querySelectorAll('[data-slot="bot-avatar"]')).toHaveLength(
        0,
      );
    }
    for (const row of pageRoot.querySelectorAll(
      '[data-slot="bot-overview-session-row"]',
    )) {
      expect(row.querySelectorAll('[data-slot="bot-avatar"]')).toHaveLength(0);
    }
    expect(
      screen.getByTestId('bot-overview-session-row-q-1').textContent,
    ).toContain('主控 交代');

    // 默认不包含已归档，且无孤立复选框；在顶部筛选下拉内开启「包含已归档」后显现
    expect(screen.queryByRole('checkbox')).toBeNull();
    expect(screen.queryByText('历史归档会话')).not.toBeInTheDocument();

    // 打开轻量「筛选」下拉菜单（对称维护原生浏览器遮挡计数、包含已归档与来源过滤、零别家 Bot 头像）
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(0);
    const originTrigger = screen.getByTestId('bot-overview-origin-filter');
    expect(originTrigger).toHaveTextContent('筛选');
    await user.click(originTrigger);
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(1);
    const menuContent = document.querySelector(
      '[data-slot="dropdown-menu-content"]',
    );
    expect(menuContent).not.toBeNull();
    expect(
      menuContent?.querySelectorAll('[data-slot="bot-avatar"]'),
    ).toHaveLength(0);
    expect(
      screen.getByTestId('bot-overview-origin-option-all'),
    ).toHaveAttribute('role', 'menuitemradio');
    expect(
      screen.getByTestId('bot-overview-origin-option-all'),
    ).toHaveAttribute('aria-checked', 'true');
    expect(
      screen.getByTestId('bot-overview-origin-option-automation:每日巡检'),
    ).toHaveAttribute('aria-checked', 'false');

    await user.click(screen.getByTestId('bot-overview-archived-toggle'));
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(0);
    expect(screen.getByText('历史归档会话')).toBeInTheDocument();

    await user.click(originTrigger);
    await user.click(
      screen.getByTestId('bot-overview-origin-option-automation:每日巡检'),
    );
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(0);
    expect(originTrigger).toHaveTextContent('来源：每日巡检 · 含归档');
    expect(
      originTrigger.closest('[data-slot="bot-overview-origin-filter-group"]'),
    ).toHaveAttribute('data-active', 'true');
    expect(
      within(screen.getByTestId('bot-overview-quiet-list')).getAllByTestId(
        /^bot-overview-session-row-/,
      ),
    ).toHaveLength(1);
    expect(screen.getByText('安静会话 2')).toBeInTheDocument();
    expect(screen.getByRole('searchbox', { name: '搜索会话' })).toHaveAttribute(
      'placeholder',
      '搜索 1 个会话',
    );

    // 再次打开菜单验证选中项 aria-checked="true"，按 Escape 关闭后遮挡计数归零
    await user.click(originTrigger);
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(1);
    expect(
      screen.getByTestId('bot-overview-origin-option-automation:每日巡检'),
    ).toHaveAttribute('aria-checked', 'true');
    expect(
      screen.getByTestId('bot-overview-origin-option-all'),
    ).toHaveAttribute('aria-checked', 'false');
    await user.keyboard('{Escape}');
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(0);

    // 点击一键清除筛选按钮后焦点安全归还给触发器，不跌回 document.body
    await user.click(screen.getByTestId('bot-overview-origin-filter-clear'));
    expect(originTrigger).toHaveTextContent('筛选');
    expect(originTrigger).toHaveFocus();
    await user.click(originTrigger);
    await user.click(
      screen.getByTestId('bot-overview-origin-option-bot:bot-lead'),
    );
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(0);
    expect(originTrigger).toHaveTextContent('来源：主控');
    expect(
      screen.getByTestId('bot-overview-session-row-s-asking'),
    ).toBeInTheDocument();
    expect(
      screen.getByTestId('bot-overview-session-row-q-1'),
    ).toBeInTheDocument();
    expect(
      screen.queryByTestId('bot-overview-session-row-q-2'),
    ).not.toBeInTheDocument();
    expect(pageRoot.querySelectorAll('[data-slot="bot-avatar"]')).toHaveLength(
      1,
    );

    // 清除筛选后测试搜索与「放到旁边」回调
    await user.click(screen.getByTestId('bot-overview-origin-filter-clear'));
    const searchInput = screen.getByRole('searchbox', { name: '搜索会话' });
    await user.type(searchInput, '权限按模式');
    expect(screen.getByText('权限按模式过滤')).toBeInTheDocument();

    const targetRow = screen.getByTestId('bot-overview-session-row-q-1');
    const besideBtn = within(targetRow).getByRole('button', {
      name: '放到旁边：权限按模式过滤',
    });
    fireEvent.click(besideBtn);
    expect(onOpenBeside).toHaveBeenCalledTimes(1);
    expect(onOpenBeside).toHaveBeenCalledWith('q-1');
  });

  it('resets chats tab filter/pagination state on bot switch and omits beside/topic buttons when callbacks are absent', async () => {
    const user = userEvent.setup();
    const sessions = buildSampleSessions();
    const { rerender } = render(
      <BotOverviewPage
        bot={SAMPLE_BOT}
        sessions={sessions}
        items={SAMPLE_ITEMS}
        about={SAMPLE_ABOUT}
        now={FIXED_NOW}
      />,
    );

    // 未传 onOpenBeside 时不渲染任何「放到旁边」按钮
    expect(
      screen.queryByRole('button', { name: /放到旁边/ }),
    ).not.toBeInTheDocument();

    await user.click(screen.getByTestId('bot-overview-load-earlier'));
    await user.click(screen.getByTestId('bot-overview-origin-filter'));
    await user.click(screen.getByTestId('bot-overview-archived-toggle'));
    await user.type(
      screen.getByRole('searchbox', { name: '搜索会话' }),
      '权限按模式',
    );

    // 切换不同 bot.id 时局部筛选与分页状态自动重置
    rerender(
      <BotOverviewPage
        bot={{ ...SAMPLE_BOT, id: 'bot-frontend', name: '前端' }}
        sessions={sessions}
        items={SAMPLE_ITEMS}
        about={SAMPLE_ABOUT}
        now={FIXED_NOW}
      />,
    );

    expect(screen.getByRole('searchbox', { name: '搜索会话' })).toHaveValue('');
    expect(screen.getByTestId('bot-overview-origin-filter')).toHaveTextContent(
      '筛选',
    );
    expect(
      within(screen.getByTestId('bot-overview-quiet-list')).getAllByTestId(
        /^bot-overview-session-row-/,
      ),
    ).toHaveLength(6);

    // 切到配置页：未传 onOpenMemoryTopic 时单篇记忆行降级为非交互 div
    await user.click(screen.getByTestId('bot-overview-tab-about'));
    const topicNode = screen.getByTestId(
      'bot-overview-memory-topic-sqlite-write-discipline',
    );
    expect(topicNode.tagName).toBe('DIV');
  });

  it('resets native browser occlusion count to 0 when sessions become empty or page unmounts while filter dropdown is open', async () => {
    const user = userEvent.setup();
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(0);

    const sessionsWithOrigin = buildSampleSessions();

    const { rerender, unmount } = render(
      <BotOverviewPage
        bot={SAMPLE_BOT}
        sessions={sessionsWithOrigin}
        items={SAMPLE_ITEMS}
        about={SAMPLE_ABOUT}
        now={FIXED_NOW}
      />,
    );

    await user.click(screen.getByTestId('bot-overview-origin-filter'));
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(1);

    // 会话归零卸载下拉菜单时，遮挡计数必须立刻归零防泄漏
    rerender(
      <BotOverviewPage
        bot={SAMPLE_BOT}
        sessions={[]}
        items={SAMPLE_ITEMS}
        about={SAMPLE_ABOUT}
        now={FIXED_NOW}
      />,
    );
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(0);

    // 重新有会话并打开菜单后直接卸载页面，遮挡计数同样归零
    rerender(
      <BotOverviewPage
        bot={SAMPLE_BOT}
        sessions={sessionsWithOrigin}
        items={SAMPLE_ITEMS}
        about={SAMPLE_ABOUT}
        now={FIXED_NOW}
      />,
    );
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(0);
    await user.click(screen.getByTestId('bot-overview-origin-filter'));
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(1);

    unmount();
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(0);
  });

  it('groups items in 4 buckets, invokes onOpenItem without mutating status, and omits virtual Tools row in About tab', async () => {
    const user = userEvent.setup();
    const onOpenItem = vi.fn();
    const onTriggerMemoryTidy = vi.fn();
    const onTogglePaused = vi.fn();
    const onToggleNotificationsMuted = vi.fn();

    render(
      <BotOverviewPage
        bot={SAMPLE_BOT}
        sessions={buildSampleSessions()}
        items={SAMPLE_ITEMS}
        about={SAMPLE_ABOUT}
        now={FIXED_NOW}
        onOpenItem={onOpenItem}
        onTriggerMemoryTidy={onTriggerMemoryTidy}
        onTogglePaused={onTogglePaused}
        onToggleNotificationsMuted={onToggleNotificationsMuted}
      />,
    );

    // 切到「任务」切页
    await user.click(screen.getByRole('tab', { name: /任务/ }));
    const itemsList = screen.getByTestId('bot-overview-items-list');
    expect(itemsList.textContent).toContain('等你处理');
    expect(itemsList.textContent).toContain('进行中');
    expect(itemsList.textContent).toContain('等待中');
    expect(itemsList.textContent).toContain('已完成');

    // 点击任意任务行仅回调 onOpenItem，且状态分组不变；同名会话不重复拼接主标题
    const needsRow = screen.getByTestId('bot-overview-item-row-item-needs');
    expect(needsRow.textContent).toContain('OneBot 默认用哪种连接？');
    expect(needsRow.textContent).not.toContain('OneBot 连接器拆分 · ');
    await user.click(needsRow);
    expect(onOpenItem).toHaveBeenCalledTimes(1);
    expect(onOpenItem).toHaveBeenCalledWith('item-needs');
    expect(needsRow.closest('section')).toHaveAttribute(
      'data-status-group',
      'needs_you',
    );

    // 切到「配置」切页
    await user.click(screen.getByTestId('bot-overview-tab-about'));
    const aboutPanel = screen.getByTestId('bot-overview-about');

    // 确认展示真实 Ello Bot 属性：模型、思考深度、权限档位、项目目录、连接器/技能、SOUL.md、MEMORY.md、单篇记忆、手动整理
    expect(aboutPanel.textContent).toContain('GPT-5.5 Codex · Codex');
    expect(aboutPanel.textContent).toContain('思考深度');
    expect(aboutPanel.textContent).toContain('SOUL.md');
    expect(aboutPanel.textContent).toContain('MEMORY.md');
    expect(aboutPanel.textContent).toContain('sqlite-write-discipline');

    // 严格校验：绝无虚拟「工具」行与未接线开关「每天整理记忆」
    expect(aboutPanel.textContent).not.toContain('工具');
    expect(aboutPanel.textContent).not.toContain('每天整理记忆');
    expect(screen.getAllByRole('switch')).toHaveLength(2);

    // 触发手动整理与双真实开关
    await user.click(screen.getByTestId('bot-overview-tidy-memory'));
    expect(onTriggerMemoryTidy).toHaveBeenCalledTimes(1);

    await user.click(screen.getByRole('switch', { name: '启用 Bot' }));
    expect(onTogglePaused).toHaveBeenCalledWith(true);

    await user.click(screen.getByRole('switch', { name: '接收通知' }));
    expect(onToggleNotificationsMuted).toHaveBeenCalledWith(true);
  });

  it('switches cleanly to English across all three tabs with zero hardcoded Chinese UI strings', async () => {
    const user = userEvent.setup();
    act(() => {
      getPrefsActions().setLocale('en');
    });

    render(
      <BotOverviewPage
        bot={{ ...SAMPLE_BOT, name: 'Backend', role: 'Go control plane' }}
        sessions={[
          {
            id: 'en-home',
            title: 'Home',
            kind: 'home',
            lastMessagePreview: 'Ready for migration checks.',
            state: 'quiet',
            updatedAt: minutesAgo(2),
          },
          ...Array.from({ length: 7 }, (_, idx) => ({
            id: `en-q-${idx}`,
            title: `Quiet session ${idx + 1}`,
            kind: idx === 0 ? ('delegation' as const) : ('project' as const),
            originBotId: idx === 0 ? 'bot-lead' : null,
            originBotName: idx === 0 ? 'Lead' : null,
            originBotAvatar: idx === 0 ? 'preset:lead' : null,
            lastMessagePreview: 'Merged to dev.',
            state: 'quiet' as const,
            updatedAt: daysAgo(idx + 1),
          })),
        ]}
        items={[
          {
            id: 'en-item-1',
            title: 'Confirm OneBot transport',
            status: 'needs_you',
            sessionTitle: 'OneBot split',
            pendingQuestionTitle: 'Forward or reverse WS?',
            updatedAt: minutesAgo(5),
          },
        ]}
        about={{
          runtime: {
            modelLabel: 'GPT-5.5 Codex',
            reasoningEffortLabel: 'High',
            permissionModeLabel: 'Ask before commands',
            projectDirs: [{ id: 'p1', name: 'ello' }],
            connectors: [{ id: 'c1', name: 'GitHub' }],
            skills: [{ id: 's1', name: 'ello-go-craft' }],
          },
          personalityAndMemory: {
            soulSummary: 'Go storage specialist',
            memoryIndexSummary: 'Single SQLite writer connection.',
            memoryTopics: [],
          },
          controls: {
            paused: false,
            notificationsMuted: false,
          },
        }}
        now={FIXED_NOW}
      />,
    );

    const root = screen.getByTestId('bot-overview-page');
    expect(screen.getByRole('tab', { name: /Chats/ })).toBeInTheDocument();
    expect(screen.getByRole('tab', { name: /Items/ })).toBeInTheDocument();
    expect(
      screen.getByRole('tab', { name: 'Persona & Memory' }),
    ).toBeInTheDocument();
    expect(screen.getByRole('tab', { name: 'Config' })).toBeInTheDocument();
    expect(screen.getByTestId('bot-overview-load-earlier')).toHaveTextContent(
      '1 earlier',
    );
    expect(screen.getByTestId('bot-overview-origin-filter')).toHaveTextContent(
      'Filter',
    );
    expect(
      screen.getByTestId('bot-overview-session-row-en-q-0').textContent,
    ).toContain('From Lead');
    expect(root.querySelectorAll('[data-slot="bot-avatar"]')).toHaveLength(1);
    expect(root.textContent).not.toMatch(/[\u4e00-\u9fff]/);

    await user.click(screen.getByRole('tab', { name: /Items/ }));
    expect(screen.getByText('Needs you')).toBeInTheDocument();
    expect(screen.getByText('OneBot split')).not.toHaveClass('text-warning');
    expect(screen.getByText('Forward or reverse WS?')).toHaveClass(
      'text-warning',
    );
    expect(root.textContent).not.toMatch(/[\u4e00-\u9fff]/);

    await user.click(screen.getByRole('tab', { name: 'Persona & Memory' }));
    const staticMemory = screen.getByTestId('bot-overview-memory-static');
    expect(staticMemory).toBeInTheDocument();
    // 未提供交互回调时，静态记忆摘要降级为非交互只读块（零死按钮）
    expect(within(staticMemory).queryAllByRole('button')).toHaveLength(0);
    expect(root.textContent).not.toMatch(/[\u4e00-\u9fff]/);

    await user.click(screen.getByRole('tab', { name: 'Config' }));
    expect(screen.getByText('Reasoning effort')).toBeInTheDocument();
    expect(screen.getByText('Read-only index')).toBeInTheDocument();
    expect(root.textContent).not.toContain('Tools');
    expect(root.textContent).not.toMatch(/[\u4e00-\u9fff]/);
  });

  it('renders pinned single-row home card and unified vertical session list with top toolbar filtering across all rows', async () => {
    const user = userEvent.setup();
    const onRenameSession = vi.fn();
    const onArchiveSession = vi.fn();

    render(
      <BotOverviewPage
        bot={SAMPLE_BOT}
        sessions={buildSampleSessions()}
        items={SAMPLE_ITEMS}
        about={SAMPLE_ABOUT}
        now={FIXED_NOW}
        onRenameSession={onRenameSession}
        onArchiveSession={onArchiveSession}
      />,
    );

    // 顶部统一工具栏位于主对话紧凑卡与纵向列表之上，且零横向活跃卡片条；默认标题「主对话」不重复渲染右侧徽标
    expect(
      screen.getByTestId('bot-overview-chats-toolbar'),
    ).toBeInTheDocument();
    expect(screen.getByTestId('bot-overview-home-card')).toBeInTheDocument();
    expect(screen.queryByTestId('bot-overview-home-badge')).toBeNull();
    expect(screen.getByTestId('bot-overview-active-list')).toBeInTheDocument();
    expect(screen.queryByTestId('bot-overview-active-strip')).toBeNull();

    // 搜索即时过滤整份列表，活跃会话仅以唯一纵向行呈现，绝不重复弹出双菜单
    await user.type(
      screen.getByRole('searchbox', { name: '搜索会话' }),
      'OneBot',
    );
    const rowMenus = screen.getAllByTestId(
      'bot-overview-session-menu-s-asking',
    );
    expect(rowMenus).toHaveLength(1);
    const rowMenu = rowMenus[0];
    if (!rowMenu) {
      throw new Error('Expected row menu trigger');
    }

    await user.click(rowMenu);
    expect(
      document.querySelectorAll('[data-slot="dropdown-menu-content"]'),
    ).toHaveLength(1);
    expect(
      screen.getByTestId('bot-overview-session-rename-s-asking'),
    ).toBeInTheDocument();
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(1);

    await user.keyboard('{Escape}');
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(0);
  });

  it('resets native browser occlusion count to 0 when menu target hides/archives/slides out or rename target empties', async () => {
    const user = userEvent.setup();
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(0);

    const initialSessions = buildSampleSessions();
    const onRenameSession = vi.fn();
    const onArchiveSession = vi.fn();

    const { rerender } = render(
      <BotOverviewPage
        bot={SAMPLE_BOT}
        sessions={initialSessions}
        items={SAMPLE_ITEMS}
        about={SAMPLE_ABOUT}
        now={FIXED_NOW}
        onRenameSession={onRenameSession}
        onArchiveSession={onArchiveSession}
      />,
    );

    // 1. 打开 q-1 的操作菜单，然后远端将其标记为 archived（仍在 sessions 数组中但已从列表卸载）
    await user.click(screen.getByTestId('bot-overview-session-menu-q-1'));
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(1);

    const archivedQ1Sessions = initialSessions.map((s) =>
      s.id === 'q-1' ? { ...s, archived: true } : s,
    );
    rerender(
      <BotOverviewPage
        bot={SAMPLE_BOT}
        sessions={archivedQ1Sessions}
        items={SAMPLE_ITEMS}
        about={SAMPLE_ABOUT}
        now={FIXED_NOW}
        onRenameSession={onRenameSession}
        onArchiveSession={onArchiveSession}
      />,
    );
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(0);

    // 2. 打开 q-6（第 6 条）的操作菜单，然后有更新的静默会话把 q-6 挤出前 6 条 shownQuiet
    await user.click(screen.getByTestId('bot-overview-session-menu-q-6'));
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(1);

    const pushedOutSessions: SessionThumbnailItem[] = [
      ...initialSessions,
      {
        id: 'q-newer-push',
        title: '更新的静默会话',
        kind: 'project',
        lastMessagePreview: '刚完成。',
        state: 'quiet',
        updatedAt: minutesAgo(1),
      },
    ];
    rerender(
      <BotOverviewPage
        bot={SAMPLE_BOT}
        sessions={pushedOutSessions}
        items={SAMPLE_ITEMS}
        about={SAMPLE_ABOUT}
        now={FIXED_NOW}
        onRenameSession={onRenameSession}
        onArchiveSession={onArchiveSession}
      />,
    );
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(0);

    // 3. 打开最后一条会话的重命名弹窗，随后该会话在远端被删空（进入空态），遮挡计数必须归零
    const singleSession: SessionThumbnailItem[] = [
      {
        id: 's-last',
        title: '最后一条会话',
        kind: 'project',
        lastMessagePreview: '即将清空。',
        state: 'quiet',
        updatedAt: minutesAgo(1),
      },
    ];
    rerender(
      <BotOverviewPage
        bot={SAMPLE_BOT}
        sessions={singleSession}
        items={SAMPLE_ITEMS}
        about={SAMPLE_ABOUT}
        now={FIXED_NOW}
        onRenameSession={onRenameSession}
      />,
    );
    await user.click(screen.getByTestId('bot-overview-session-menu-s-last'));
    await user.click(screen.getByTestId('bot-overview-session-rename-s-last'));
    expect(
      screen.getByTestId('bot-overview-rename-dialog'),
    ).toBeInTheDocument();
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(1);

    rerender(
      <BotOverviewPage
        bot={SAMPLE_BOT}
        sessions={[]}
        items={SAMPLE_ITEMS}
        about={SAMPLE_ABOUT}
        now={FIXED_NOW}
        onRenameSession={onRenameSession}
      />,
    );
    expect(screen.getByTestId('bot-overview-chats-empty')).toBeInTheDocument();
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(0);
  });

  it('guards RenameSessionDialog internally against rapid double submit even without pendingSessionIds', async () => {
    const user = userEvent.setup();
    let resolveRename!: () => void;
    const onRenameSession = vi.fn(
      () =>
        new Promise<void>((resolve) => {
          resolveRename = resolve;
        }),
    );

    render(
      <BotOverviewPage
        bot={SAMPLE_BOT}
        sessions={[
          {
            id: 's-rename-lock',
            title: '原名称',
            kind: 'project',
            lastMessagePreview: '测试重命名防连击。',
            state: 'quiet',
            updatedAt: minutesAgo(1),
          },
        ]}
        items={[]}
        about={SAMPLE_ABOUT}
        now={FIXED_NOW}
        onRenameSession={onRenameSession}
      />,
    );

    await user.click(
      screen.getByTestId('bot-overview-session-menu-s-rename-lock'),
    );
    await user.click(
      screen.getByTestId('bot-overview-session-rename-s-rename-lock'),
    );

    const input = screen.getByTestId('bot-overview-rename-input');
    await user.clear(input);
    await user.type(input, '防连击新名称');

    const submitBtn = screen.getByTestId('bot-overview-rename-submit');
    await user.click(submitBtn);
    await user.click(submitBtn);
    expect(onRenameSession).toHaveBeenCalledTimes(1);
    expect(submitBtn).toBeDisabled();

    await act(async () => {
      resolveRename();
      await Promise.resolve();
    });
    expect(
      screen.queryByTestId('bot-overview-rename-dialog'),
    ).not.toBeInTheDocument();
  });
});
