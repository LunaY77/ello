import { act, fireEvent, render, screen, within } from '@testing-library/react';
import { useState } from 'react';
import { beforeEach, describe, expect, it, vi } from 'vitest';

import {
  createStoryDefaultProfile,
  STORY_CONNECTORS,
  STORY_FOLDERS,
  STORY_HARNESSES,
  STORY_MEMORY_FACTS,
  STORY_MODELS,
  STORY_PROJECT_MEMORIES,
  STORY_PROJECTS,
  STORY_SKILLS,
  STORY_SOUL_DOCUMENT,
  STORY_TOPIC_NOTES,
  STORY_TRANSFER_TARGETS,
} from './bot-config-story-data';
import type {
  BotConfigConnectorItem,
  BotConfigProfile,
  BotConfigProfilePatch,
  BotConfigProjectAccessRole,
  BotConfigProjectItem,
  BotConfigSectionId,
  BotConfigSkillItem,
} from './bot-config-types';
import { BotConfigMemorySection } from './BotConfigMemorySection';
import { BotConfigSoulSection } from './BotConfigSoulSection';
import { BotConfigView } from './BotConfigView';

import { ChromeLocaleContext } from '@/components/layouts/chrome';
import type { Locale } from '@/lib/i18n';
import { getOverlaysState } from '@/store/overlays';
import { getPrefsActions } from '@/store/prefs';

const CJK_RE = /[\u4e00-\u9fff]/;

function ControlledBotConfigHarness({
  locale = 'zh-CN',
  defaultSection = 'engine',
  initialProfile,
  onSaveSoul,
  onDeleteBot,
  onOpenGlobalConnectors,
}: {
  readonly locale?: Locale;
  readonly defaultSection?: BotConfigSectionId;
  readonly initialProfile?: BotConfigProfile;
  readonly onSaveSoul?: (next: string) => void;
  readonly onDeleteBot?: (transferId: string) => void;
  readonly onOpenGlobalConnectors?: () => void;
}) {
  const [profile, setProfile] = useState<BotConfigProfile>(
    () => initialProfile ?? createStoryDefaultProfile(locale),
  );
  const [projects, setProjects] = useState<readonly BotConfigProjectItem[]>(
    () => STORY_PROJECTS,
  );
  const [connectors, setConnectors] = useState<
    readonly BotConfigConnectorItem[]
  >(() => STORY_CONNECTORS);
  const [skills, setSkills] = useState<readonly BotConfigSkillItem[]>(
    () => STORY_SKILLS,
  );
  const [soulContent, setSoulContent] = useState<string>(() =>
    locale === 'en' ? STORY_SOUL_DOCUMENT.en : STORY_SOUL_DOCUMENT.zh,
  );

  return (
    <ChromeLocaleContext.Provider value={locale}>
      <BotConfigView
        profile={profile}
        folders={STORY_FOLDERS}
        harnesses={STORY_HARNESSES}
        models={STORY_MODELS}
        projects={projects}
        connectors={connectors}
        skills={skills}
        soulContent={soulContent}
        memoryFacts={STORY_MEMORY_FACTS}
        topicNotes={STORY_TOPIC_NOTES}
        projectMemories={STORY_PROJECT_MEMORIES}
        transferTargets={STORY_TRANSFER_TARGETS}
        defaultSection={defaultSection}
        onUpdateProfile={(patch: BotConfigProfilePatch) => {
          setProfile((prev) => ({ ...prev, ...patch }));
        }}
        onToggleProjectGrant={(projectId, linked) => {
          setProjects((prev) =>
            prev.map((p) => (p.id === projectId ? { ...p, linked } : p)),
          );
        }}
        onChangeProjectAccessRole={(
          projectId,
          accessRole: BotConfigProjectAccessRole,
        ) => {
          setProjects((prev) =>
            prev.map((p) => (p.id === projectId ? { ...p, accessRole } : p)),
          );
        }}
        onToggleConnectorAcl={(connectorId, allowed) => {
          setConnectors((prev) =>
            prev.map((c) => (c.id === connectorId ? { ...c, allowed } : c)),
          );
        }}
        onOpenGlobalConnectors={onOpenGlobalConnectors}
        onToggleSkill={(skillId, enabled) => {
          setSkills((prev) =>
            prev.map((s) => (s.id === skillId ? { ...s, enabled } : s)),
          );
        }}
        onSaveSoul={(next) => {
          setSoulContent(next);
          onSaveSoul?.(next);
        }}
        onDeleteBot={onDeleteBot}
      />
    </ChromeLocaleContext.Provider>
  );
}

describe('BotConfigView (jsdom component tests)', () => {
  beforeEach(() => {
    getPrefsActions().setLocale('zh-CN');
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(0);
  });

  it('renders single-layer 3-tab Bot profile navigation without second-level anchor bar, switches cleanly across tabs, and strips @ prefix', () => {
    const profileWithAt: BotConfigProfile = {
      ...createStoryDefaultProfile('zh-CN'),
      name: '@主控',
    };
    render(<ControlledBotConfigHarness initialProfile={profileWithAt} />);

    expect(screen.getByTestId('bot-config-header-name')).toHaveTextContent(
      '主控',
    );
    expect(
      screen.getByTestId('bot-config-header-name').textContent,
    ).not.toContain('@');

    // 单层三段式导航（概览与人设 | 记忆与技能 | 权限与绑定），彻底无双层 Tab 套娃与内嵌侧栏
    expect(screen.queryByTestId('bot-config-subnav')).toBeNull();
    expect(screen.queryByTestId('bot-config-anchors')).toBeNull();
    const tablist = screen.getByTestId('bot-profile-tablist');
    expect(within(tablist).getAllByRole('tab')).toHaveLength(3);
    expect(screen.getByTestId('bot-header-tab-overview')).toHaveTextContent(
      '概览与人设',
    );
    expect(screen.getByTestId('bot-header-tab-memory')).toHaveTextContent(
      '记忆与技能',
    );
    expect(screen.getByTestId('bot-header-tab-permissions')).toHaveTextContent(
      '权限与绑定',
    );
    expect(
      screen.getByTestId('bot-config-section-general'),
    ).toBeInTheDocument();
    expect(screen.getByTestId('bot-config-section-engine')).toBeInTheDocument();
    expect(screen.getByTestId('bot-overview-soul-panel')).toBeInTheDocument();
    expect(screen.getByTestId('bot-config-danger-zone')).toBeInTheDocument();

    // 切换至「记忆与技能」：左侧 40+ 技能装配 + 右侧统一文件清单
    fireEvent.click(screen.getByTestId('bot-header-tab-memory'));
    expect(screen.getByTestId('bot-skills-panel')).toBeInTheDocument();
    expect(screen.getByTestId('bot-config-section-memory')).toBeInTheDocument();
    expect(screen.queryByTestId('memory-tab-index')).toBeNull();
    expect(screen.getByTestId('memory-file-soul')).toBeInTheDocument();
    expect(screen.getByTestId('memory-file-index')).toBeInTheDocument();
    expect(screen.getByTestId('bot-config-section-soul')).toBeInTheDocument();

    // 切换至「权限与绑定」：三档权限 + 工作目录 + GitHub/飞书连接器绑定
    fireEvent.click(screen.getByTestId('bot-header-tab-permissions'));
    expect(
      screen.getByTestId('bot-config-section-permissions'),
    ).toBeInTheDocument();
    expect(
      screen.getByTestId('bot-config-section-connectors'),
    ).toBeInTheDocument();
  });

  it('supports Harness & 38-Model command popovers keyboard nav, IME guard, and symmetric native browser occlusion', () => {
    const { unmount } = render(
      <ControlledBotConfigHarness defaultSection="engine" />,
    );
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(0);

    // 1. 打开执行引擎弹层，检查遮挡计数 +1、搜索、键盘导航与 IME 守卫
    fireEvent.click(screen.getByTestId('harness-picker-trigger'));
    expect(screen.getByTestId('harness-picker-popover')).toBeInTheDocument();
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(1);

    const harnessSearch = screen.getByTestId('harness-search-input');
    // IME 组合态下按 Enter/Escape 不应关闭或选中
    fireEvent.keyDown(harnessSearch, { key: 'Escape', keyCode: 229 });
    expect(screen.getByTestId('harness-picker-popover')).toBeInTheDocument();

    // 向下导航选择 Antigravity 并回车确认
    fireEvent.keyDown(harnessSearch, { key: 'ArrowDown' });
    fireEvent.keyDown(harnessSearch, { key: 'Enter' });
    expect(
      screen.queryByTestId('harness-picker-popover'),
    ).not.toBeInTheDocument();
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(0);
    expect(screen.getByTestId('harness-picker-trigger')).toHaveTextContent(
      'Antigravity',
    );

    // 切回 Claude Code 以展开完整 38 模型目录
    fireEvent.click(screen.getByTestId('harness-picker-trigger'));
    fireEvent.click(screen.getByTestId('harness-option-claude'));
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(0);

    // 2. 打开 38 模型弹层，验证遮挡计数 +1、搜索与键盘选择
    fireEvent.click(screen.getByTestId('model-picker-trigger'));
    const modelPopover = screen.getByTestId('model-picker-popover');
    expect(modelPopover).toBeInTheDocument();
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(1);
    expect(modelPopover).toHaveTextContent('38 个模型 · 6 个供应商');

    // 验证唯一主勾选：同模型不会出现两个 aria-selected="true"
    const selectedOpts = within(modelPopover)
      .getAllByRole('option')
      .filter((el) => el.getAttribute('aria-selected') === 'true');
    expect(selectedOpts).toHaveLength(1);

    const modelSearch = screen.getByTestId('model-picker-search-input');
    fireEvent.change(modelSearch, { target: { value: 'k3.1-pro' } });
    fireEvent.keyDown(modelSearch, { key: 'Enter' });
    expect(
      screen.queryByTestId('model-picker-popover'),
    ).not.toBeInTheDocument();
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(0);
    expect(screen.getByTestId('model-picker-trigger')).toHaveTextContent(
      'kimi-code-cn/k3.1-pro[1m]',
    );

    // 3. 验证备用回退模型可留空
    fireEvent.click(screen.getByTestId('fallback-model-picker-clear'));
    expect(
      screen.getByTestId('fallback-model-picker-trigger'),
    ).toHaveTextContent('未设置备用回退模型');

    // 4. 弹层打开时直接卸载组件也必须对称归零 nativeBrowserOccludedCount
    fireEvent.click(screen.getByTestId('model-picker-trigger'));
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(1);
    unmount();
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(0);
  });

  it('strictly renders GitHub and Feishu connectors ONLY with zero Slack/Telegram/QQ/Webhook/MCP, and pins enabled skills above collapsible source library groups', () => {
    const onOpenGlobal = vi.fn();
    render(
      <ControlledBotConfigHarness
        defaultSection="connectors"
        onOpenGlobalConnectors={onOpenGlobal}
      />,
    );

    const connectorsList = screen.getByTestId('connectors-list');
    expect(
      within(connectorsList).getByTestId('connector-row-github'),
    ).toBeInTheDocument();
    expect(
      within(connectorsList).getByTestId('connector-row-feishu'),
    ).toBeInTheDocument();
    expect(connectorsList.textContent).not.toMatch(
      /Slack|Telegram|QQ|Webhook|MCP/i,
    );
    expect(screen.getByTestId('connectors-count-stat')).toHaveTextContent(
      '2 / 2',
    );

    // 切换飞书 ACL 开关
    const feishuSwitch = screen.getByTestId('connector-switch-feishu');
    expect(feishuSwitch).toHaveAttribute('aria-checked', 'true');
    fireEvent.click(feishuSwitch);
    expect(feishuSwitch).toHaveAttribute('aria-checked', 'false');
    expect(screen.getByTestId('connectors-count-stat')).toHaveTextContent(
      '1 / 2',
    );

    // 全局连接器回调
    fireEvent.click(screen.getByTestId('open-global-connectors-btn'));
    expect(onOpenGlobal).toHaveBeenCalledTimes(1);

    // 切至「记忆与技能」校验已启用技能置顶展开 + 全局技能库按来源默认折叠 + 实时搜索
    fireEvent.click(screen.getByTestId('bot-header-tab-memory'));
    const enabledSection = screen.getByTestId('skills-enabled-section');
    expect(
      within(enabledSection).getByTestId('skill-row-github-issues'),
    ).toBeInTheDocument();
    // 未启用技能默认折叠在全局技能库各来源分组内
    const builtinToggle = screen.getByTestId('skill-group-toggle-builtin');
    expect(builtinToggle).toHaveAttribute('aria-expanded', 'false');
    expect(
      screen.queryByTestId('skill-row-test-driven-development'),
    ).toBeNull();

    // 点击展开「官方内建」分组后可见未启用技能
    fireEvent.click(builtinToggle);
    expect(builtinToggle).toHaveAttribute('aria-expanded', 'true');
    expect(
      screen.getByTestId('skill-row-test-driven-development'),
    ).toBeInTheDocument();

    // 实时搜索跨已启用与全局库自动展开命中分组
    fireEvent.change(screen.getByTestId('skill-search-input'), {
      target: { value: 'sharp-edges' },
    });
    expect(screen.getByTestId('skill-row-sharp-edges')).toBeInTheDocument();
    expect(screen.queryByTestId('skill-row-github-issues')).toBeNull();
  });

  it('enforces 3-tier permission modes with zero boolean tool switches and toggles workspace grants', () => {
    render(<ControlledBotConfigHarness defaultSection="permissions" />);

    const section = screen.getByTestId('bot-config-section-permissions');
    expect(screen.getByTestId('perm-tile-ask')).toHaveAttribute(
      'aria-checked',
      'false',
    );
    expect(screen.getByTestId('perm-tile-accept_edits')).toHaveAttribute(
      'aria-checked',
      'true',
    );
    expect(screen.getByTestId('perm-tile-full_access')).toHaveAttribute(
      'aria-checked',
      'false',
    );

    // 不渲染布尔工具开关
    expect(section.textContent).not.toMatch(/tools_config/i);
    expect(within(section).queryAllByRole('switch')).toHaveLength(0);

    // 切换完全放行（高权限无 >20px 琥珀铺底，保持中性 bg-paper）
    const fullTile = screen.getByTestId('perm-tile-full_access');
    fireEvent.click(fullTile);
    expect(fullTile).toHaveAttribute('aria-checked', 'true');
    expect(fullTile.className).toContain('bg-paper');
    expect(fullTile.className).not.toContain('bg-warning-surface');

    // 工作目录读写/只读切换与移除
    expect(screen.getByTestId('bound-workspaces-count')).toHaveTextContent('2');
    fireEvent.click(screen.getByTestId('workspace-role-proj-ello-readonly'));
    expect(
      screen.getByTestId('workspace-role-proj-ello-readonly'),
    ).toHaveAttribute('aria-checked', 'true');
    fireEvent.click(screen.getByTestId('workspace-remove-proj-docs'));
    expect(screen.getByTestId('bound-workspaces-count')).toHaveTextContent('1');
  });

  it('handles General section pause status sync, notify prefs, and inline delete confirmation focusing Cancel', () => {
    const onDelete = vi.fn();
    render(
      <ControlledBotConfigHarness
        defaultSection="general"
        onDeleteBot={onDelete}
      />,
    );

    // 暂停运行同步到顶部状态微标
    expect(screen.getByTestId('bot-config-header-status')).toHaveTextContent(
      '运行中',
    );
    fireEvent.click(screen.getByTestId('general-paused-switch'));
    expect(screen.getByTestId('bot-config-header-status')).toHaveTextContent(
      '已暂停',
    );

    // 静音与通知事件切换
    const muteBtn = screen.getByTestId('notify-pref-muted');
    fireEvent.click(muteBtn);
    expect(muteBtn).toHaveAttribute('aria-pressed', 'true');
    fireEvent.click(screen.getByTestId('notify-pref-ask'));
    expect(muteBtn).toHaveAttribute('aria-pressed', 'false');

    // 展开原位内联删除确认时默认聚焦「取消」防误删
    fireEvent.click(screen.getByTestId('open-delete-bot-btn'));
    expect(screen.getByTestId('delete-bot-confirm-box')).toBeInTheDocument();
    expect(document.activeElement).toBe(
      screen.getByTestId('cancel-delete-bot-btn'),
    );

    fireEvent.click(screen.getByTestId('confirm-delete-bot-btn'));
    expect(onDelete).toHaveBeenCalledWith('developer');
  });

  it('supports SOUL.md preview/source switching, dirty indicator, and Cmd+S save', () => {
    const onSaveSoul = vi.fn();
    render(
      <ControlledBotConfigHarness
        defaultSection="soul"
        onSaveSoul={onSaveSoul}
      />,
    );

    expect(screen.getByTestId('soul-toc')).toBeInTheDocument();
    expect(screen.getByTestId('soul-line-status')).toHaveTextContent('已保存');

    // 切至源码编辑并触发脏标记
    fireEvent.click(screen.getByTestId('soul-mode-source'));
    const textarea = screen.getByTestId('soul-source-textarea');
    fireEvent.change(textarea, {
      target: { value: '# 主控\n\n## 1. 更新后的规则\n\n新增一条约束。' },
    });
    expect(screen.getByTestId('soul-dirty-dot')).toBeInTheDocument();
    expect(screen.getByTestId('soul-line-status')).toHaveTextContent('未保存');

    // ⌘S 保存
    fireEvent.keyDown(screen.getByTestId('bot-config-section-soul'), {
      key: 's',
      metaKey: true,
    });
    expect(onSaveSoul).toHaveBeenCalledWith(
      '# 主控\n\n## 1. 更新后的规则\n\n新增一条约束。',
    );
    expect(screen.queryByTestId('soul-dirty-dot')).not.toBeInTheDocument();
    expect(screen.getByTestId('soul-line-status')).toHaveTextContent('已保存');
  });

  it('supports flattened 2-column Persona & Memory file list, fact forget/undo restoration, topic notes, and project memory read-only view', () => {
    render(<ControlledBotConfigHarness defaultSection="memory" />);

    expect(screen.getByTestId('memory-file-list')).toBeInTheDocument();
    expect(screen.queryByTestId('memory-tab-index')).toBeNull();
    expect(screen.getByTestId('bot-config-section-soul')).toBeInTheDocument();

    // 点击左侧清单中的主题笔记
    const firstTopicSlug = STORY_TOPIC_NOTES[0]?.slug ?? '';
    fireEvent.click(screen.getByTestId(`topic-item-${firstTopicSlug}`));
    expect(screen.getByTestId('memory-topics-panel')).toBeInTheDocument();

    // 点击左侧清单中的 MEMORY.md 并遗忘 + 撤销恢复
    fireEvent.click(screen.getByTestId('memory-file-index'));
    expect(screen.getByTestId('memory-fact-m01')).toBeInTheDocument();

    fireEvent.click(screen.getByTestId('memory-forget-m01'));
    expect(screen.queryByTestId('memory-fact-m01')).not.toBeInTheDocument();
    expect(screen.getByTestId('memory-undo-bar')).toBeInTheDocument();

    fireEvent.click(screen.getByTestId('memory-undo-btn'));
    expect(screen.getByTestId('memory-fact-m01')).toBeInTheDocument();
    expect(screen.queryByTestId('memory-undo-bar')).not.toBeInTheDocument();

    // 点击左侧清单中的项目共享记忆
    const firstProjSlug = STORY_PROJECT_MEMORIES[0]?.slug ?? '';
    fireEvent.click(screen.getByTestId(`project-memory-item-${firstProjSlug}`));
    expect(screen.getByTestId('memory-project-panel')).toBeInTheDocument();
    expect(screen.getByTestId('memory-project-panel')).toHaveTextContent(
      '只读共享',
    );
  });

  it('renders zero leaked Chinese characters across Config and Persona & Memory views in English (en) locale', () => {
    const { container } = render(
      <ControlledBotConfigHarness locale="en" defaultSection="general" />,
    );

    // 单栏配置页 4 个分组全部可见，检查英文零漏中文
    expect(
      CJK_RE.test(container.textContent),
      'Leaked Chinese in en locale config view',
    ).toBe(false);

    // 展开两个命令弹层检查英文零漏中文
    fireEvent.click(screen.getByTestId('harness-picker-trigger'));
    expect(CJK_RE.test(container.textContent)).toBe(false);

    fireEvent.click(screen.getByTestId('model-picker-trigger'));
    expect(CJK_RE.test(container.textContent)).toBe(false);
    fireEvent.keyDown(screen.getByTestId('model-picker-search-input'), {
      key: 'Escape',
    });

    // 切至「人设与记忆」并逐一点击 SOUL.md / MEMORY.md / 主题笔记 / 项目记忆
    fireEvent.click(screen.getByTestId('bot-header-tab-memory'));
    expect(CJK_RE.test(container.textContent)).toBe(false);

    fireEvent.click(screen.getByTestId('memory-file-index'));
    expect(CJK_RE.test(container.textContent)).toBe(false);

    const firstTopicSlug = STORY_TOPIC_NOTES[0]?.slug ?? '';
    fireEvent.click(screen.getByTestId(`topic-item-${firstTopicSlug}`));
    expect(CJK_RE.test(container.textContent)).toBe(false);

    const firstProjSlug = STORY_PROJECT_MEMORIES[0]?.slug ?? '';
    fireEvent.click(screen.getByTestId(`project-memory-item-${firstProjSlug}`));
    expect(CJK_RE.test(container.textContent)).toBe(false);
  });

  it('P1-1: prevents SOUL.md draft rollback on async/omitted save, auto-clears dirty on revert, and guards Cmd+S', () => {
    const onSave = vi.fn();
    render(
      <ChromeLocaleContext.Provider value="zh-CN">
        <BotConfigSoulSection
          content="# 初始正文"
          initialMode="source"
          onSave={onSave}
        />
      </ChromeLocaleContext.Provider>,
    );

    const textarea = screen.getByTestId<HTMLTextAreaElement>(
      'soul-source-textarea',
    );
    expect(textarea).toHaveAttribute('wrap', 'off');

    // 修改后标脏，再改回原值自动归零脏标
    fireEvent.change(textarea, { target: { value: '# 修改后正文' } });
    expect(screen.getByTestId('soul-dirty-dot')).toBeInTheDocument();
    fireEvent.change(textarea, { target: { value: '# 初始正文' } });
    expect(screen.queryByTestId('soul-dirty-dot')).not.toBeInTheDocument();

    // 再次修改后测试 Cmd+S 守卫（忽略 repeat / shiftKey / altKey / IME keyCode 229）
    fireEvent.change(textarea, { target: { value: '# 异步保存正文' } });
    const root = screen.getByTestId('bot-config-section-soul');
    fireEvent.keyDown(root, { key: 's', metaKey: true, repeat: true });
    fireEvent.keyDown(root, { key: 's', metaKey: true, shiftKey: true });
    fireEvent.keyDown(root, { key: 's', metaKey: true, altKey: true });
    fireEvent.keyDown(root, { key: 's', metaKey: true, keyCode: 229 });
    expect(onSave).not.toHaveBeenCalled();

    // 真实 Cmd+S 保存（外部 content prop 尚未异步更新时，草稿绝不回卷）
    fireEvent.keyDown(root, { key: 's', metaKey: true });
    expect(onSave).toHaveBeenCalledTimes(1);
    expect(onSave).toHaveBeenCalledWith('# 异步保存正文');
    expect(textarea.value).toBe('# 异步保存正文');
    expect(screen.queryByTestId('soul-dirty-dot')).not.toBeInTheDocument();
  });

  it('P1-1: saves topic notes explicitly on Save button / Cmd+S instead of on every keystroke', () => {
    const onSaveTopicNote = vi.fn();
    render(
      <ChromeLocaleContext.Provider value="zh-CN">
        <BotConfigMemorySection
          facts={STORY_MEMORY_FACTS}
          topicNotes={STORY_TOPIC_NOTES}
          projectMemories={STORY_PROJECT_MEMORIES}
          initialTab="topics"
          onSaveTopicNote={onSaveTopicNote}
        />
      </ChromeLocaleContext.Provider>,
    );

    fireEvent.click(screen.getByTestId('topic-mode-edit'));
    const textarea = screen.getByTestId<HTMLTextAreaElement>(
      'topic-editor-textarea',
    );
    expect(textarea).toHaveAttribute('wrap', 'off');

    fireEvent.change(textarea, { target: { value: '# 本地编辑草稿' } });
    expect(onSaveTopicNote).not.toHaveBeenCalled();
    expect(screen.getByTestId('topic-dirty-dot')).toBeInTheDocument();

    // 忽略 repeat/alt/shift/IME 组合态的 Cmd+S
    fireEvent.keyDown(textarea, { key: 's', metaKey: true, repeat: true });
    fireEvent.keyDown(textarea, { key: 's', metaKey: true, shiftKey: true });
    fireEvent.keyDown(textarea, { key: 's', metaKey: true, keyCode: 229 });
    expect(onSaveTopicNote).not.toHaveBeenCalled();

    // 显式点击保存按钮提交且不回卷草稿
    fireEvent.click(screen.getByTestId('topic-save-btn'));
    expect(onSaveTopicNote).toHaveBeenCalledTimes(1);
    expect(onSaveTopicNote).toHaveBeenCalledWith(
      'architecture-decisions.md',
      '# 本地编辑草稿',
    );
    expect(textarea.value).toBe('# 本地编辑草稿');
    expect(screen.queryByTestId('topic-dirty-dot')).not.toBeInTheDocument();
  });

  it('P1-2: preserves spaces and empty input while typing Bot name and normalizes cleanly on blur', () => {
    render(<ControlledBotConfigHarness defaultSection="general" />);
    const input = screen.getByTestId<HTMLInputElement>('general-name-input');

    // 允许清空输入框而不会立刻回弹 profile.id
    fireEvent.change(input, { target: { value: '' } });
    expect(input.value).toBe('');
    expect(input).toHaveAttribute('aria-invalid', 'true');

    // 允许自然键入尾随空格和词间空格
    fireEvent.change(input, { target: { value: 'Lead ' } });
    expect(input.value).toBe('Lead ');
    fireEvent.change(input, { target: { value: '  @Lead Coordinator  ' } });
    expect(input.value).toBe('  @Lead Coordinator  ');

    // 失焦时剥离前导 @ 与首尾空白并归一化
    fireEvent.blur(input);
    expect(input.value).toBe('Lead Coordinator');
    expect(screen.getByTestId('bot-config-header-name')).toHaveTextContent(
      'Lead Coordinator',
    );

    // 清空后失焦回退为上次有效纯名
    fireEvent.change(input, { target: { value: '   ' } });
    fireEvent.blur(input);
    expect(input.value).toBe('Lead Coordinator');
  });

  it('P1-3: enforces unique model testids, fallback clear focus return, grouped harness index, scrollIntoView, and Esc focus restore', () => {
    const interleavedHarnesses = [
      STORY_HARNESSES[5],
      STORY_HARNESSES[0],
      STORY_HARNESSES[1],
    ].filter((h): h is (typeof STORY_HARNESSES)[number] => h !== undefined);

    const originalScrollIntoView = Element.prototype.scrollIntoView;
    const scrollSpy = vi.fn();
    Element.prototype.scrollIntoView = scrollSpy;

    try {
      render(
        <ChromeLocaleContext.Provider value="zh-CN">
          <BotConfigView
            profile={{
              ...createStoryDefaultProfile('zh-CN'),
              defaultHarnessId: 'agy',
            }}
            folders={STORY_FOLDERS}
            harnesses={interleavedHarnesses}
            models={STORY_MODELS}
            projects={STORY_PROJECTS}
            connectors={STORY_CONNECTORS}
            skills={STORY_SKILLS}
            soulContent={STORY_SOUL_DOCUMENT.zh}
            memoryFacts={STORY_MEMORY_FACTS}
            topicNotes={STORY_TOPIC_NOTES}
            projectMemories={STORY_PROJECT_MEMORIES}
            defaultSection="engine"
          />
        </ChromeLocaleContext.Provider>,
      );

      // 1. Harness 交错输入下，打开弹层高亮应定位到分组后顺序中的 agy（索引 1 而非原数组索引 2）
      fireEvent.click(screen.getByTestId('harness-picker-trigger'));
      const harnessSearch = screen.getByTestId('harness-search-input');
      expect(harnessSearch.getAttribute('aria-activedescendant')).toMatch(
        /-harness-opt-1$/,
      );
      fireEvent.keyDown(harnessSearch, { key: 'Escape' });
      expect(document.activeElement).toBe(
        screen.getByTestId('harness-picker-trigger'),
      );

      // 2. 38 模型弹层无重复 data-testid、重开重置高亮、↑↓ 调用 scrollIntoView
      fireEvent.click(screen.getByTestId('model-picker-trigger'));
      const modelPopover = screen.getByTestId('model-picker-popover');
      const optionTestIds = within(modelPopover)
        .getAllByRole('option')
        .map((el) => el.getAttribute('data-testid'));
      expect(new Set(optionTestIds).size).toBe(optionTestIds.length);

      const modelSearch = screen.getByTestId('model-picker-search-input');
      fireEvent.keyDown(modelSearch, { key: 'ArrowDown' });
      expect(scrollSpy).toHaveBeenCalledWith({ block: 'nearest' });

      // 搜索后关闭再重开，高亮应按空 query 重新定位至主勾选模型索引 0
      fireEvent.change(modelSearch, { target: { value: 'gemini' } });
      fireEvent.keyDown(modelSearch, { key: 'Escape' });
      fireEvent.click(screen.getByTestId('model-picker-trigger'));
      expect(
        screen
          .getByTestId('model-picker-search-input')
          .getAttribute('aria-activedescendant'),
      ).toMatch(/-model-opt-0$/);
      fireEvent.keyDown(screen.getByTestId('model-picker-search-input'), {
        key: 'Escape',
      });

      // 3. fallback_model 清除按钮同时关闭已展开的弹层并将焦点归还至触发器（绝不跌落到 body）
      fireEvent.click(screen.getByTestId('fallback-model-picker-trigger'));
      expect(
        screen.getByTestId('fallback-model-picker-popover'),
      ).toBeInTheDocument();
      fireEvent.click(screen.getByTestId('fallback-model-picker-clear'));
      expect(
        screen.queryByTestId('fallback-model-picker-popover'),
      ).not.toBeInTheDocument();
      expect(document.activeElement).toBe(
        screen.getByTestId('fallback-model-picker-trigger'),
      );

      // 4. General 分组弹层与 Permissions 目录弹层 Esc 关闭归还焦点且忽略 WebKit keyCode 229（单栏配置页直接可见）
      const folderTrigger = screen.getByTestId('general-folder-trigger');
      fireEvent.click(folderTrigger);
      expect(screen.getByTestId('general-folder-popover')).toBeInTheDocument();
      fireEvent.keyDown(document, { key: 'Escape', keyCode: 229 });
      expect(screen.getByTestId('general-folder-popover')).toBeInTheDocument();
      fireEvent.keyDown(document, { key: 'Escape', repeat: true });
      expect(screen.getByTestId('general-folder-popover')).toBeInTheDocument();
      fireEvent.keyDown(document, { key: 'Escape' });
      expect(
        screen.queryByTestId('general-folder-popover'),
      ).not.toBeInTheDocument();
      expect(document.activeElement).toBe(folderTrigger);

      fireEvent.click(screen.getByTestId('bot-header-tab-permissions'));
      const addWsBtn = screen.getByTestId('add-workspace-btn');
      fireEvent.click(addWsBtn);
      expect(
        screen.getByTestId('workspace-grants-popover'),
      ).toBeInTheDocument();
      fireEvent.keyDown(document, { key: 'Escape' });
      expect(
        screen.queryByTestId('workspace-grants-popover'),
      ).not.toBeInTheDocument();
      expect(document.activeElement).toBe(addWsBtn);
    } finally {
      Element.prototype.scrollIntoView = originalScrollIntoView;
    }
  });

  it('P1-4: auto-dismisses memory undo bar after 6s and clears it on tab switch or external facts refresh', () => {
    vi.useFakeTimers();
    try {
      const { rerender } = render(
        <ChromeLocaleContext.Provider value="zh-CN">
          <BotConfigMemorySection
            facts={STORY_MEMORY_FACTS}
            topicNotes={STORY_TOPIC_NOTES}
            projectMemories={STORY_PROJECT_MEMORIES}
            initialTab="index"
          />
        </ChromeLocaleContext.Provider>,
      );

      // 1. 6s 后自动清理撤销条
      fireEvent.click(screen.getByTestId('memory-forget-m01'));
      expect(screen.getByTestId('memory-undo-bar')).toBeInTheDocument();
      act(() => {
        vi.advanceTimersByTime(6000);
      });
      expect(screen.queryByTestId('memory-undo-bar')).not.toBeInTheDocument();

      // 2. 切换记忆文件立即收起撤销条
      fireEvent.click(screen.getByTestId('memory-forget-m02'));
      expect(screen.getByTestId('memory-undo-bar')).toBeInTheDocument();
      const firstTopicSlug = STORY_TOPIC_NOTES[0]?.slug ?? '';
      fireEvent.click(screen.getByTestId(`topic-item-${firstTopicSlug}`));
      expect(screen.queryByTestId('memory-undo-bar')).not.toBeInTheDocument();

      // 3. 外部 facts 列表变化立即收起撤销条
      fireEvent.click(screen.getByTestId('memory-file-index'));
      fireEvent.click(screen.getByTestId('memory-forget-m03'));
      expect(screen.getByTestId('memory-undo-bar')).toBeInTheDocument();
      rerender(
        <ChromeLocaleContext.Provider value="zh-CN">
          <BotConfigMemorySection
            facts={STORY_MEMORY_FACTS.slice(0, 5)}
            topicNotes={STORY_TOPIC_NOTES}
            projectMemories={STORY_PROJECT_MEMORIES}
            initialTab="index"
          />
        </ChromeLocaleContext.Provider>,
      );
      expect(screen.queryByTestId('memory-undo-bar')).not.toBeInTheDocument();
    } finally {
      vi.useRealTimers();
    }
  });

  it('P1-2 / P2-2 / P2-3: isolates drafts across botId switches, disambiguates multi-Feishu testids, and suppresses Saved badge on failed async writes', async () => {
    const botA: BotConfigProfile = {
      ...createStoryDefaultProfile('zh-CN'),
      id: 'bot_alpha',
      name: 'Alpha',
    };
    const botB: BotConfigProfile = {
      ...createStoryDefaultProfile('zh-CN'),
      id: 'bot_beta',
      name: 'Beta',
    };
    const multiConnectors: readonly BotConfigConnectorItem[] = [
      STORY_CONNECTORS[0] ?? {
        id: 'conn-gh',
        kind: 'github',
        name: 'GitHub',
        connectionState: 'connected',
        transportSummary: 'gh CLI',
        allowed: true,
      },
      {
        id: 'conn_feishu_cn',
        kind: 'feishu',
        name: '飞书国内',
        connectionState: 'connected',
        transportSummary: '长连接 · cli_cn',
        allowed: true,
      },
      {
        id: 'conn_feishu_intl',
        kind: 'feishu',
        name: 'Lark Global',
        connectionState: 'connected',
        transportSummary: '长连接 · cli_intl',
        allowed: false,
      },
    ];

    let resolveWrite: (() => void) | null = null;
    let rejectWrite: ((err: Error) => void) | null = null;
    const onUpdateProfile = vi.fn(
      () =>
        new Promise<void>((resolve, reject) => {
          resolveWrite = resolve;
          rejectWrite = reject;
        }),
    );

    const { rerender } = render(
      <ChromeLocaleContext.Provider value="zh-CN">
        <BotConfigView
          profile={botA}
          folders={STORY_FOLDERS}
          harnesses={STORY_HARNESSES}
          models={STORY_MODELS}
          projects={STORY_PROJECTS}
          connectors={multiConnectors}
          skills={STORY_SKILLS}
          soulContent="# Alpha Soul"
          memoryFacts={STORY_MEMORY_FACTS}
          topicNotes={[
            {
              slug: 'shared-slug.md',
              category: '项目',
              updatedAt: '2026-12-20',
              locked: true,
              content: '# Alpha Topic Content',
            },
          ]}
          projectMemories={STORY_PROJECT_MEMORIES}
          defaultSection="general"
          onUpdateProfile={onUpdateProfile}
        />
      </ChromeLocaleContext.Provider>,
    );

    // P2-3: 异步写操作未完成前和失败时绝不同步误闪「已保存」
    fireEvent.click(screen.getByTestId('general-paused-switch'));
    const savedBadge = screen.getByText('已保存').parentElement;
    expect(savedBadge?.className).toContain('opacity-0');
    await act(async () => {
      rejectWrite?.(new Error('500 failed'));
      await Promise.resolve();
    });
    expect(savedBadge?.className).toContain('opacity-0');

    // 写操作成功 resolve 后才展示「已保存」
    fireEvent.click(screen.getByTestId('general-paused-switch'));
    expect(savedBadge?.className).toContain('opacity-0');
    await act(async () => {
      resolveWrite?.();
      await Promise.resolve();
    });
    expect(savedBadge?.className).toContain('opacity-100');

    // 展开删除确认框，切换 botId 后必须自动复位关闭
    fireEvent.click(screen.getByTestId('open-delete-bot-btn'));
    expect(screen.getByTestId('delete-bot-confirm-box')).toBeInTheDocument();

    // P2-2: 多飞书实例 data-testid 必须携带 connector ID 唯一化（切至权限与绑定可见）
    fireEvent.click(screen.getByTestId('bot-header-tab-permissions'));
    const connectorsList = screen.getByTestId('connectors-list');
    expect(
      within(connectorsList).getByTestId('connector-row-github'),
    ).toBeInTheDocument();
    expect(
      within(connectorsList).getByTestId('connector-row-feishu-conn_feishu_cn'),
    ).toBeInTheDocument();
    expect(
      within(connectorsList).getByTestId(
        'connector-row-feishu-conn_feishu_intl',
      ),
    ).toBeInTheDocument();
    expect(
      within(connectorsList).getByTestId(
        'connector-switch-feishu-conn_feishu_cn',
      ),
    ).toBeInTheDocument();
    expect(
      within(connectorsList).getByTestId(
        'connector-switch-feishu-conn_feishu_intl',
      ),
    ).toBeInTheDocument();
    const rowTestIds = Array.from(
      connectorsList.querySelectorAll('[data-testid^="connector-row-"]'),
    ).map((el) => el.getAttribute('data-testid'));
    expect(new Set(rowTestIds).size).toBe(rowTestIds.length);

    // P1-2: SOUL.md 与同名主题笔记草稿在切换 botId 时彻底隔离
    fireEvent.click(screen.getByTestId('bot-header-tab-memory'));
    fireEvent.click(screen.getByTestId('soul-mode-source'));
    fireEvent.change(screen.getByTestId('soul-source-textarea'), {
      target: { value: '# Alpha Unsaved Draft' },
    });
    expect(screen.getByTestId('soul-dirty-dot')).toBeInTheDocument();

    rerender(
      <ChromeLocaleContext.Provider value="zh-CN">
        <BotConfigView
          profile={botB}
          folders={STORY_FOLDERS}
          harnesses={STORY_HARNESSES}
          models={STORY_MODELS}
          projects={STORY_PROJECTS}
          connectors={multiConnectors}
          skills={STORY_SKILLS}
          soulContent="# Beta Soul"
          memoryFacts={STORY_MEMORY_FACTS}
          topicNotes={[
            {
              slug: 'shared-slug.md',
              category: '项目',
              updatedAt: '2026-12-21',
              locked: false,
              content: '# Beta Topic Content',
            },
          ]}
          projectMemories={STORY_PROJECT_MEMORIES}
          defaultSection="general"
          initialSoulMode="source"
          onUpdateProfile={onUpdateProfile}
        />
      </ChromeLocaleContext.Provider>,
    );

    expect(
      screen.getByTestId<HTMLTextAreaElement>('soul-source-textarea').value,
    ).toBe('# Beta Soul');
    expect(screen.queryByTestId('soul-dirty-dot')).not.toBeInTheDocument();

    // 同名主题笔记草稿跨 Bot 切换同样隔离
    fireEvent.click(screen.getByTestId('topic-item-shared-slug.md'));
    fireEvent.click(screen.getByTestId('topic-mode-edit'));
    fireEvent.change(screen.getByTestId('topic-editor-textarea'), {
      target: { value: '# Beta Unsaved Topic Draft' },
    });
    expect(screen.getByTestId('topic-dirty-dot')).toBeInTheDocument();

    rerender(
      <ChromeLocaleContext.Provider value="zh-CN">
        <BotConfigView
          profile={botA}
          folders={STORY_FOLDERS}
          harnesses={STORY_HARNESSES}
          models={STORY_MODELS}
          projects={STORY_PROJECTS}
          connectors={multiConnectors}
          skills={STORY_SKILLS}
          soulContent="# Alpha Soul"
          memoryFacts={STORY_MEMORY_FACTS}
          topicNotes={[
            {
              slug: 'shared-slug.md',
              category: '项目',
              updatedAt: '2026-12-20',
              locked: true,
              content: '# Alpha Topic Content',
            },
          ]}
          projectMemories={STORY_PROJECT_MEMORIES}
          defaultSection="general"
          onUpdateProfile={onUpdateProfile}
        />
      </ChromeLocaleContext.Provider>,
    );

    fireEvent.click(screen.getByTestId('topic-item-shared-slug.md'));
    expect(screen.getByTestId('memory-topics-panel')).toHaveTextContent(
      'Alpha Topic Content',
    );
    expect(screen.getByTestId('memory-topics-panel').textContent).not.toContain(
      'Beta Unsaved Topic Draft',
    );
  });

  it('keeps archived/superseded topics read-only and supports Cmd/Ctrl+S in project memory editor', () => {
    const onRestoreTopicNote = vi.fn();
    const onDeleteTopicNote = vi.fn();
    const onSaveTopicNote = vi.fn();
    const onToggleTopicLock = vi.fn();
    const onSaveProjectMemory = vi.fn();

    render(
      <ChromeLocaleContext.Provider value="zh-CN">
        <BotConfigMemorySection
          facts={STORY_MEMORY_FACTS}
          topicNotes={[
            {
              slug: 'archived-note.md',
              category: '参考',
              updatedAt: '2026-12-20',
              locked: false,
              status: 'archived',
              content: '# Archived Snapshot',
            },
          ]}
          projectMemories={[
            {
              projectId: 'proj_1',
              project: 'ello',
              slug: 'shared-guide.md',
              updatedAt: '2026-12-20',
              writable: true,
              content: '# Shared Guide',
            },
          ]}
          initialSelectedItem="topic:archived-note.md"
          onRestoreTopicNote={onRestoreTopicNote}
          onDeleteTopicNote={onDeleteTopicNote}
          onSaveTopicNote={onSaveTopicNote}
          onToggleTopicLock={onToggleTopicLock}
          onSaveProjectMemory={onSaveProjectMemory}
        />
      </ChromeLocaleContext.Provider>,
    );

    // Archived topic shows preview + restore + delete, hiding edit/save/lock controls.
    expect(screen.getByTestId('topic-restore-btn')).toBeInTheDocument();
    expect(screen.getByTestId('topic-delete-btn')).toBeInTheDocument();
    expect(
      screen.queryByTestId('topic-lock-toggle-btn'),
    ).not.toBeInTheDocument();
    expect(screen.queryByTestId('topic-mode-edit')).not.toBeInTheDocument();
    expect(screen.queryByTestId('topic-save-btn')).not.toBeInTheDocument();

    // Writable project memory supports Cmd+S save shortcut.
    fireEvent.click(screen.getByTestId('project-memory-item-shared-guide.md'));
    fireEvent.click(screen.getByTestId('project-memory-mode-edit'));
    const textarea = screen.getByTestId('project-memory-editor-textarea');
    fireEvent.change(textarea, { target: { value: '# Shared Guide Updated' } });
    fireEvent.keyDown(textarea, { key: 's', metaKey: true });
    expect(onSaveProjectMemory).toHaveBeenCalledWith(
      'proj_1',
      'shared-guide.md',
      '# Shared Guide Updated',
    );
  });

  it('folds 42 skills into pinned Enabled section + collapsed Built-in/Workspace/Personal groups and hides empty MEMORY.md date columns', () => {
    const onUndoTidy = vi.fn();
    const skills42: BotConfigSkillItem[] = [
      ...Array.from({ length: 4 }, (_, i) => ({
        id: `sk-en-${i}`,
        name: `enabled-skill-${i + 1}`,
        slashCommand: `/en-${i + 1}`,
        source: 'builtin' as const,
        enabled: true,
      })),
      ...Array.from({ length: 12 }, (_, i) => ({
        id: `sk-bi-${i}`,
        name: `builtin-skill-${i + 1}`,
        slashCommand: `/bi-${i + 1}`,
        source: 'builtin' as const,
        enabled: false,
      })),
      ...Array.from({ length: 8 }, (_, i) => ({
        id: `sk-ws-${i}`,
        name: `workspace-skill-${i + 1}`,
        slashCommand: `/ws-${i + 1}`,
        source: 'project' as const,
        enabled: false,
      })),
      ...Array.from({ length: 18 }, (_, i) => ({
        id: `sk-ps-${i}`,
        name: `personal-skill-${i + 1}`,
        slashCommand: `/ps-${i + 1}`,
        source: 'personal' as const,
        enabled: false,
      })),
    ];

    render(
      <ChromeLocaleContext.Provider value="zh-CN">
        <BotConfigView
          profile={createStoryDefaultProfile('zh-CN')}
          folders={STORY_FOLDERS}
          harnesses={STORY_HARNESSES}
          models={STORY_MODELS}
          projects={STORY_PROJECTS}
          connectors={STORY_CONNECTORS}
          skills={skills42}
          soulContent={STORY_SOUL_DOCUMENT.zh}
          memoryFacts={[
            {
              id: 'nodate-1',
              date: '',
              text: 'architecture-redlines.md — 核心发布流程与权限隔离边界',
              source: '反馈',
            },
            {
              id: 'nodate-2',
              date: '—',
              text: 'release-convention.md — 每次发版前执行 verify.sh',
              source: '项目',
            },
          ]}
          memoryTidyReceipt={{
            runId: 'mtr_99',
            addedCount: 1,
            updatedCount: 2,
            deletedCount: 0,
            skippedCount: 1,
            sessionsScanned: 5,
          }}
          topicNotes={STORY_TOPIC_NOTES}
          projectMemories={STORY_PROJECT_MEMORIES}
          defaultSection="memory"
          initialMemoryItem="index"
          onUndoTidyMemory={onUndoTidy}
        />
      </ChromeLocaleContext.Provider>,
    );

    // 42 skills: 4 enabled pinned & expanded; 38 collapsed across builtin (12), workspace (8), personal (18)
    expect(screen.getByTestId('skills-count-stat')).toHaveTextContent(
      '已启用 4 / 共 42',
    );
    expect(
      within(screen.getByTestId('skills-enabled-section')).getAllByRole(
        'switch',
      ),
    ).toHaveLength(4);
    expect(screen.getByTestId('skill-group-toggle-builtin')).toHaveAttribute(
      'aria-expanded',
      'false',
    );
    expect(screen.getByTestId('skill-group-toggle-workspace')).toHaveAttribute(
      'aria-expanded',
      'false',
    );
    expect(screen.getByTestId('skill-group-toggle-personal')).toHaveAttribute(
      'aria-expanded',
      'false',
    );
    expect(screen.queryByTestId('skill-row-personal-skill-18')).toBeNull();

    // Expand personal group on click
    fireEvent.click(screen.getByTestId('skill-group-toggle-personal'));
    expect(
      screen.getByTestId('skill-row-personal-skill-18'),
    ).toBeInTheDocument();

    // Live search finds workspace skill without manually opening workspace group,
    // and clicking the group toggle during search does not mutate expandedGroups
    fireEvent.change(screen.getByTestId('skill-search-input'), {
      target: { value: 'workspace-skill-7' },
    });
    expect(
      screen.getByTestId('skill-row-workspace-skill-7'),
    ).toBeInTheDocument();
    fireEvent.click(screen.getByTestId('skill-group-toggle-workspace'));
    fireEvent.change(screen.getByTestId('skill-search-input'), {
      target: { value: '' },
    });
    expect(screen.getByTestId('skill-group-toggle-workspace')).toHaveAttribute(
      'aria-expanded',
      'false',
    );

    // MEMORY.md without dates hides the left date column completely (zero w-[82px] gap)
    expect(screen.getByTestId('memory-fact-nodate-1')).toBeInTheDocument();
    expect(screen.queryByTestId('memory-fact-date-nodate-1')).toBeNull();
    expect(screen.queryByTestId('memory-fact-date-nodate-2')).toBeNull();

    // MemoryTidyReceipt renders with one-click undo
    expect(screen.getByTestId('memory-tidy-receipt')).toHaveTextContent(
      '本次整理新增 1 条',
    );
    fireEvent.click(screen.getByTestId('memory-tidy-undo-btn'));
    expect(onUndoTidy).toHaveBeenCalledWith('mtr_99');
  });
});
