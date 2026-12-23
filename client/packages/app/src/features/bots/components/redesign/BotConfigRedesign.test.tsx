import { fireEvent, render, screen, within } from '@testing-library/react';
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
import { BotConfigRedesign } from './BotConfigRedesign';

import { RedesignLocaleContext } from '@/components/layouts/redesign';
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
    <RedesignLocaleContext.Provider value={locale}>
      <BotConfigRedesign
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
    </RedesignLocaleContext.Provider>
  );
}

describe('BotConfigRedesign (jsdom component tests)', () => {
  beforeEach(() => {
    getPrefsActions().setLocale('zh-CN');
    expect(getOverlaysState().nativeBrowserOccludedCount).toBe(0);
  });

  it('switches cleanly across all 6 left navigation sections and renders pure Bot names with zero @ prefix', () => {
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

    expect(screen.getByTestId('bot-config-section-engine')).toBeInTheDocument();

    fireEvent.click(screen.getByTestId('subnav-item-general'));
    expect(
      screen.getByTestId('bot-config-section-general'),
    ).toBeInTheDocument();

    fireEvent.click(screen.getByTestId('subnav-item-permissions'));
    expect(
      screen.getByTestId('bot-config-section-permissions'),
    ).toBeInTheDocument();

    fireEvent.click(screen.getByTestId('subnav-item-connectors'));
    expect(
      screen.getByTestId('bot-config-section-connectors'),
    ).toBeInTheDocument();

    fireEvent.click(screen.getByTestId('subnav-item-soul'));
    expect(screen.getByTestId('bot-config-section-soul')).toBeInTheDocument();

    fireEvent.click(screen.getByTestId('subnav-item-memory'));
    expect(screen.getByTestId('bot-config-section-memory')).toBeInTheDocument();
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

  it('strictly renders GitHub and Feishu connectors ONLY with zero Slack/Telegram/QQ/Webhook/MCP, and filters skills', () => {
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

    // 技能按来源过滤与关键词搜索
    fireEvent.click(screen.getByTestId('skill-source-builtin'));
    const skillsList = screen.getByTestId('skills-list');
    expect(
      within(skillsList).getByTestId('skill-row-github-issues'),
    ).toBeInTheDocument();
    expect(
      within(skillsList).queryByTestId('skill-row-orca-cli'),
    ).not.toBeInTheDocument();

    fireEvent.click(screen.getByTestId('skill-source-all'));
    fireEvent.change(screen.getByTestId('skill-search-input'), {
      target: { value: 'playwright' },
    });
    expect(
      within(skillsList).getByTestId('skill-row-playwright-core'),
    ).toBeInTheDocument();
    expect(
      within(skillsList).queryByTestId('skill-row-github-issues'),
    ).not.toBeInTheDocument();
  });

  it('enforces 3-tier permission modes with zero deprecated boolean tool switches and toggles workspace grants', () => {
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

    // 零废弃旧版布尔工具开关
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

  it('supports Memory dual-layer tabs, fact forget/undo restoration, and project memory read-only view', () => {
    render(<ControlledBotConfigHarness defaultSection="memory" />);

    expect(screen.getByTestId('memory-topics-panel')).toBeInTheDocument();

    // 切换至 MEMORY.md 索引并遗忘 + 撤销恢复
    fireEvent.click(screen.getByTestId('memory-tab-index'));
    expect(screen.getByTestId('memory-fact-m01')).toBeInTheDocument();

    fireEvent.click(screen.getByTestId('memory-forget-m01'));
    expect(screen.queryByTestId('memory-fact-m01')).not.toBeInTheDocument();
    expect(screen.getByTestId('memory-undo-bar')).toBeInTheDocument();

    fireEvent.click(screen.getByTestId('memory-undo-btn'));
    expect(screen.getByTestId('memory-fact-m01')).toBeInTheDocument();
    expect(screen.queryByTestId('memory-undo-bar')).not.toBeInTheDocument();

    // 切换至项目共享记忆
    fireEvent.click(screen.getByTestId('memory-tab-project'));
    expect(screen.getByTestId('memory-project-panel')).toBeInTheDocument();
    expect(screen.getByTestId('memory-project-panel')).toHaveTextContent(
      '只读共享',
    );
  });

  it('renders zero leaked Chinese characters across all 6 sections in English (en) locale', () => {
    const { container } = render(
      <ControlledBotConfigHarness locale="en" defaultSection="general" />,
    );

    const sections: readonly BotConfigSectionId[] = [
      'general',
      'engine',
      'permissions',
      'connectors',
      'soul',
      'memory',
    ];

    for (const sec of sections) {
      fireEvent.click(screen.getByTestId(`subnav-item-${sec}`));
      expect(
        CJK_RE.test(container.textContent),
        `Leaked Chinese in en locale section "${sec}"`,
      ).toBe(false);
    }

    // 额外展开两个命令弹层检查英文零漏中文
    fireEvent.click(screen.getByTestId('subnav-item-engine'));
    fireEvent.click(screen.getByTestId('harness-picker-trigger'));
    expect(CJK_RE.test(container.textContent)).toBe(false);

    fireEvent.click(screen.getByTestId('model-picker-trigger'));
    expect(CJK_RE.test(container.textContent)).toBe(false);
  });
});
