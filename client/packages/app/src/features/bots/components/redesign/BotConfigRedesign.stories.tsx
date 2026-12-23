import type { Meta, StoryObj } from '@storybook/react-vite';
import { useState, type CSSProperties } from 'react';
import { fn } from 'storybook/test';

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
  BotConfigDocMode,
  BotConfigMemoryFact,
  BotConfigMemoryTab,
  BotConfigProfile,
  BotConfigProfilePatch,
  BotConfigProjectAccessRole,
  BotConfigProjectItem,
  BotConfigSectionId,
  BotConfigSkillItem,
  BotConfigTopicNote,
} from './bot-config-types';
import { BotConfigRedesign } from './BotConfigRedesign';

import { getAvatarHueSync } from '@/components/bot-avatar';
import {
  RedesignLocaleContext,
  RedesignSidebar,
  RedesignTopBar,
  useRedesignI18n,
  type RedesignSidebarBot,
  type RedesignSidebarVisualState,
} from '@/components/layouts/redesign';
import type { Locale } from '@/lib/i18n';

function botFloorStyle(avatar?: string | null): CSSProperties {
  const hue = getAvatarHueSync(avatar ?? 'preset:lead');
  return {
    '--bot-hue': String(hue?.hue ?? 255),
    '--bot-chroma': String(hue?.chroma ?? 0.7),
  } as CSSProperties;
}

const SHELL_BOTS: readonly RedesignSidebarBot[] = [
  {
    id: 'bot-lead',
    name: '主控',
    avatar: 'preset:lead',
    status: 'running',
  },
  {
    id: 'bot-developer',
    name: 'developer',
    avatar: 'preset:backend',
    status: 'needs_you',
  },
  {
    id: 'bot-designer',
    name: 'designer',
    avatar: 'preset:designer',
    status: 'idle',
  },
  {
    id: 'bot-reviewer',
    name: 'reviewer',
    avatar: 'preset:backend-reviewer',
    status: 'idle',
  },
  {
    id: 'bot-acceptance',
    name: 'acceptance',
    avatar: 'preset:acceptance',
    status: 'idle',
  },
];

interface BotConfigStoryHarnessProps {
  readonly defaultSection?: BotConfigSectionId;
  readonly initialHarnessPickerOpen?: boolean;
  readonly initialModelPickerOpen?: boolean;
  readonly initialDeleteConfirmOpen?: boolean;
  readonly initialSoulMode?: BotConfigDocMode;
  readonly initialMemoryTab?: BotConfigMemoryTab;
  readonly showDesktopShell?: boolean;
  readonly localeOverride?: Locale;
  readonly narrowWidth?: number;
  readonly onUpdateProfile?: (patch: BotConfigProfilePatch) => void;
  readonly onUploadAvatar?: (file?: File) => void;
  readonly onDeleteBot?: (transferTargetId: string) => void;
  readonly onOpenGlobalConnectors?: () => void;
  readonly onSaveSoul?: (nextContent: string) => void;
}

function BotConfigStoryInner({
  defaultSection = 'engine',
  initialHarnessPickerOpen = false,
  initialModelPickerOpen = false,
  initialDeleteConfirmOpen = false,
  initialSoulMode = 'preview',
  initialMemoryTab = 'topics',
  showDesktopShell = true,
  narrowWidth,
  onUpdateProfile,
  onUploadAvatar,
  onDeleteBot,
  onOpenGlobalConnectors,
  onSaveSoul,
}: Omit<BotConfigStoryHarnessProps, 'localeOverride'>) {
  const { locale, pick } = useRedesignI18n();

  const [sidebarVisualState, setSidebarVisualState] =
    useState<RedesignSidebarVisualState>('collapsed');
  const [sidebarPinned, setSidebarPinned] = useState(false);

  const [profile, setProfile] = useState<BotConfigProfile>(() =>
    createStoryDefaultProfile(locale),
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
    pick(STORY_SOUL_DOCUMENT),
  );
  const [memoryFacts, setMemoryFacts] = useState<
    readonly BotConfigMemoryFact[]
  >(() => STORY_MEMORY_FACTS);
  const [topicNotes, setTopicNotes] = useState<readonly BotConfigTopicNote[]>(
    () => STORY_TOPIC_NOTES,
  );

  const handleProfilePatch = (patch: BotConfigProfilePatch) => {
    setProfile((prev) => ({ ...prev, ...patch }));
    onUpdateProfile?.(patch);
  };

  const handleToggleProject = (projectId: string, linked: boolean) => {
    setProjects((prev) =>
      prev.map((item) => (item.id === projectId ? { ...item, linked } : item)),
    );
  };

  const handleChangeProjectRole = (
    projectId: string,
    accessRole: BotConfigProjectAccessRole,
  ) => {
    setProjects((prev) =>
      prev.map((item) =>
        item.id === projectId ? { ...item, accessRole } : item,
      ),
    );
  };

  const handleToggleConnector = (connectorId: string, allowed: boolean) => {
    setConnectors((prev) =>
      prev.map((item) =>
        item.id === connectorId ? { ...item, allowed } : item,
      ),
    );
  };

  const handleToggleSkill = (skillId: string, enabled: boolean) => {
    setSkills((prev) =>
      prev.map((item) => (item.id === skillId ? { ...item, enabled } : item)),
    );
  };

  const handleSaveSoul = (next: string) => {
    setSoulContent(next);
    onSaveSoul?.(next);
  };

  const handleForgetFact = (factId: string) => {
    setMemoryFacts((prev) => prev.filter((item) => item.id !== factId));
  };

  const handleRestoreFact = (fact: BotConfigMemoryFact, index: number) => {
    setMemoryFacts((prev) => {
      if (prev.some((item) => item.id === fact.id)) return prev;
      const safeIndex = Math.max(0, Math.min(index, prev.length));
      return [...prev.slice(0, safeIndex), fact, ...prev.slice(safeIndex)];
    });
  };

  const handleCreateTopic = () => {
    const seq = topicNotes.length + 1;
    const slug = `custom-note-${seq}.md`;
    setTopicNotes((prev) => [
      {
        slug,
        category: { zh: '项目', en: 'Project' },
        lines: 3,
        updatedAt: { zh: '刚刚', en: 'Just now' },
        locked: false,
        content: {
          zh: `# 新主题笔记 ${seq}\n\n在此沉淀长期有效的架构与协作约束。`,
          en: `# Topic Note ${seq}\n\nCapture durable architecture and team decisions here.`,
        },
      },
      ...prev,
    ]);
  };

  const handleSaveTopic = (slug: string, nextContent: string) => {
    setTopicNotes((prev) =>
      prev.map((note) =>
        note.slug === slug
          ? {
              ...note,
              content: nextContent,
              lines: nextContent.split('\n').length,
            }
          : note,
      ),
    );
  };

  const handleToggleTopicLock = (slug: string, locked: boolean) => {
    setTopicNotes((prev) =>
      prev.map((note) => (note.slug === slug ? { ...note, locked } : note)),
    );
  };

  const workspaceNode = (
    <BotConfigRedesign
      profile={profile}
      folders={STORY_FOLDERS}
      harnesses={STORY_HARNESSES}
      models={STORY_MODELS}
      projects={projects}
      connectors={connectors}
      skills={skills}
      soulContent={soulContent}
      memoryFacts={memoryFacts}
      topicNotes={topicNotes}
      projectMemories={STORY_PROJECT_MEMORIES}
      transferTargets={STORY_TRANSFER_TARGETS}
      defaultSection={defaultSection}
      initialHarnessPickerOpen={initialHarnessPickerOpen}
      initialModelPickerOpen={initialModelPickerOpen}
      initialDeleteConfirmOpen={initialDeleteConfirmOpen}
      initialSoulMode={initialSoulMode}
      initialMemoryTab={initialMemoryTab}
      onUpdateProfile={handleProfilePatch}
      onUploadAvatar={onUploadAvatar}
      onDeleteBot={onDeleteBot}
      onToggleProjectGrant={handleToggleProject}
      onChangeProjectAccessRole={handleChangeProjectRole}
      onToggleConnectorAcl={handleToggleConnector}
      onOpenGlobalConnectors={onOpenGlobalConnectors}
      onToggleSkill={handleToggleSkill}
      onSaveSoul={handleSaveSoul}
      onForgetMemoryFact={handleForgetFact}
      onRestoreMemoryFact={handleRestoreFact}
      onCreateTopicNote={handleCreateTopic}
      onSaveTopicNote={handleSaveTopic}
      onToggleTopicLock={handleToggleTopicLock}
    />
  );

  if (!showDesktopShell) {
    return (
      <div
        data-bot-floor=""
        style={{
          ...botFloorStyle(profile.avatarRef),
          width: narrowWidth ? `${narrowWidth}px` : '100%',
        }}
        className="mx-auto flex h-[820px] max-w-full flex-col overflow-hidden bg-floor"
      >
        {workspaceNode}
      </div>
    );
  }

  return (
    <div
      data-bot-floor=""
      style={{
        ...botFloorStyle(profile.avatarRef),
        width: narrowWidth ? `${narrowWidth}px` : '100%',
      }}
      className="mx-auto flex h-[820px] max-w-full overflow-hidden bg-floor"
    >
      <RedesignSidebar
        pinned={sidebarPinned}
        onPinnedChange={setSidebarPinned}
        onVisualStateChange={setSidebarVisualState}
        ungroupedBots={SHELL_BOTS}
        activeBotId={profile.id}
        needsYouItems={[
          {
            id: 'ny-1',
            title: {
              zh: '确认 09-BotConfig v2.1 连接器范围',
              en: 'Confirm 09-BotConfig v2.1 connector scope',
            },
            botId: 'bot-developer',
            botName: 'developer',
            botAvatar: 'preset:backend',
            waitingDuration: { zh: '12 分钟', en: '12m' },
            waitingMinutes: 12,
          },
        ]}
        simulateMacTrafficLights
        isMac
        ariaLabel={pick({ zh: '全局工作区侧栏', en: 'Workspace sidebar' })}
      />

      <div className="flex min-h-0 min-w-0 flex-1 flex-col overflow-hidden bg-floor">
        <RedesignTopBar
          sidebarVisualState={sidebarVisualState}
          onToggleSidebar={() => {
            setSidebarPinned((prev) => !prev);
          }}
          canGoBack
          canGoForward={false}
          zoomLevel="bot-sessions"
          activeBot={{
            id: profile.id,
            name: profile.name,
            avatar: profile.avatarRef ?? null,
            sessionCount: profile.chatsCount ?? 12,
          }}
          backgroundProcessCount={2}
          isMac
          ariaLabel={pick({ zh: '桌面顶栏导航', en: 'Desktop top navigation' })}
        />
        <div className="min-h-0 flex-1 overflow-hidden">{workspaceNode}</div>
      </div>
    </div>
  );
}

function BotConfigStoryHarness({
  localeOverride,
  ...props
}: BotConfigStoryHarnessProps) {
  if (localeOverride) {
    return (
      <RedesignLocaleContext.Provider value={localeOverride}>
        <BotConfigStoryInner {...props} />
      </RedesignLocaleContext.Provider>
    );
  }
  return <BotConfigStoryInner {...props} />;
}

const meta = {
  title: 'Redesign/09-BotConfig',
  component: BotConfigStoryHarness,
  args: {
    onUpdateProfile: fn(),
    onUploadAvatar: fn(),
    onDeleteBot: fn(),
    onOpenGlobalConnectors: fn(),
    onSaveSoul: fn(),
  },
  parameters: {
    layout: 'fullscreen',
  },
} satisfies Meta<typeof BotConfigStoryHarness>;

export default meta;
type Story = StoryObj<typeof meta>;

/** 1. 完整可交互 6 页签工作区：可自由切换通用/引擎/权限/连接器/SOUL.md/记忆库，体验所有搜索弹层与编辑撤销交互。 */
export const InteractiveFullConfig: Story = {
  args: {
    defaultSection: 'engine',
  },
};

/** 2. 执行引擎品牌图标弹层展开态：9 枚执行引擎分组（已安装就绪 5 / 其他可用引擎 4）+ 搜索 + 键盘导航。 */
export const HarnessPickerOpen: Story = {
  args: {
    defaultSection: 'engine',
    initialHarnessPickerOpen: true,
  },
};

/** 3. 38 模型多供应商搜索分组弹层展开态：最近使用 + 6 大供应商分组 + 等宽上下文规格 + 唯一主勾选。 */
export const ModelPicker38ModelsOpen: Story = {
  args: {
    defaultSection: 'engine',
    initialModelPickerOpen: true,
  },
};

/** 4. 通用与身份页签：头像快捷预设/全部预设、纯名无 @、职责、分组选择、单暂停态、通知胶囊与内联删除二次确认。 */
export const GeneralIdentitySection: Story = {
  args: {
    defaultSection: 'general',
    initialDeleteConfirmOpen: true,
  },
};

/** 5. 权限与工作区页签：3 档精致权限单选块（零灰色副标题、零 >20px 琥珀铺底）+ 运行主机 + 谁能调用 + 工作目录读写切换。 */
export const PermissionsAndWorkspaceSection: Story = {
  args: {
    defaultSection: 'permissions',
  },
};

/** 6. 连接器与技能页签：严格仅 GitHub 与飞书（Feishu）2 项连接器授权 + 14 个可按来源筛选/搜索的装配技能。 */
export const ConnectorsGitHubFeishuAndSkills: Story = {
  args: {
    defaultSection: 'connectors',
  },
};

/** 7. SOUL.md 全幅沉浸式 148 行长文档工作区：解除 680px 表单约束，70ch 舒展读宽 + 10 节无框本页目录 + 源码模式。 */
export const SoulLongMarkdownDocument: Story = {
  args: {
    defaultSection: 'soul',
    initialSoulMode: 'preview',
  },
};

/** 8. 记忆库双层记忆大画布：主题笔记 244px 文件清单 + 长文档阅读/编辑，可一键切换 MEMORY.md 28 条索引遗忘撤销与项目记忆。 */
export const MemoryDualLayerWorkspace: Story = {
  args: {
    defaultSection: 'memory',
    initialMemoryTab: 'topics',
  },
};

/** 9. 720px 窄屏与英文长文案响应式边界态：左侧子导航自动退让为顶部紧凑分区条，全页 0px 横向溢出，隔离 en 语言无污染。 */
export const Narrow720pxResponsive: Story = {
  args: {
    defaultSection: 'permissions',
    showDesktopShell: false,
    narrowWidth: 720,
    localeOverride: 'en',
  },
};
