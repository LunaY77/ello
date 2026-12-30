import { Check } from 'lucide-react';
import {
  useCallback,
  useEffect,
  useId,
  useMemo,
  useRef,
  useState,
} from 'react';

import { sanitizeBotAvatarRef } from '../model/bot-config-mappers';

import { formatPureBotName } from './bot-config-helpers';
import type {
  BotConfigHeaderTabId,
  BotConfigMemoryItemKey,
  BotConfigProfilePatch,
  BotConfigSectionId,
  BotConfigViewProps,
  BotProfileTabId,
} from './bot-config-types';
import { BotConfigConnectorsSection } from './BotConfigConnectorsSection';
import { BotConfigEngineSection } from './BotConfigEngineSection';
import {
  BotConfigDangerZone,
  BotConfigGeneralSection,
} from './BotConfigGeneralSection';
import { BotConfigMemorySection } from './BotConfigMemorySection';
import { BotConfigPermissionsSection } from './BotConfigPermissionsSection';
import { BotConfigSkillsPanel } from './BotConfigSkillsPanel';
import { BotConfigSoulSection } from './BotConfigSoulSection';

import { BotAvatar } from '@/components/bot-avatar';
import { useChromeI18n } from '@/components/layouts/chrome';
import { cn } from '@/utils/cn';

const PROFILE_TABS: readonly {
  readonly id: BotProfileTabId;
  readonly label: { readonly zh: string; readonly en: string };
}[] = [
  { id: 'overview', label: { zh: '概览与人设', en: 'Overview & Persona' } },
  { id: 'memory', label: { zh: '记忆与技能', en: 'Memory & Skills' } },
  {
    id: 'permissions',
    label: { zh: '权限与绑定', en: 'Permissions & Bindings' },
  },
];

function resolveProfileTab(params: {
  readonly activeHeaderTab?: BotConfigHeaderTabId;
  readonly view?: BotConfigViewProps['view'];
  readonly section: BotConfigSectionId;
}): BotProfileTabId {
  const { activeHeaderTab, view, section } = params;
  if (activeHeaderTab === 'overview') return 'overview';
  if (activeHeaderTab === 'memory') return 'memory';
  if (activeHeaderTab === 'permissions') return 'permissions';
  if (view === 'memory') return 'memory';
  if (section === 'memory' || section === 'soul') return 'memory';
  if (section === 'permissions' || section === 'connectors') {
    return 'permissions';
  }
  return 'overview';
}

function mapProfileTabToSection(tab: BotProfileTabId): BotConfigSectionId {
  switch (tab) {
    case 'memory':
      return 'memory';
    case 'permissions':
      return 'permissions';
    default:
      return 'general';
  }
}

/**
 * Ello 桌面端单层「Bot 档案、记忆与技能」工作区（`Bots/BotConfig`）：
 * - 彻底消除两层水平 Tab 套娃与内嵌侧栏，页头仅保留单一分段导航：`概览与人设 | 记忆与技能 | 权限与绑定`；
 * - `概览与人设`：Bot 身份、引擎与模型、`SOUL.md` 人设及危险区单栏聚焦呈现；
 * - `记忆与技能`：左侧 40+ 技能装配（实时搜索 + 已启用置顶展开 + 全局技能库按来源默认折叠）与右侧人设/记忆工作区并列展开；
 * - `权限与绑定`：三档权限模式、工作目录授权与 GitHub / 飞书连接器绑定。
 */
export function BotConfigView({
  profile,
  folders,
  harnesses,
  models,
  projects,
  connectors,
  skills,
  soulContent,
  memoryFacts,
  memoryLastTidiedLabel,
  memoryTidyReceipt,
  memoryCandidates,
  topicNotes,
  projectMemories,
  transferTargets,
  view: controlledView,
  section: controlledSection,
  defaultSection = 'general',
  onSectionChange,
  initialMemoryItem,
  activeHeaderTab,
  onHeaderTabChange,
  hideHeader = false,
  initialHarnessPickerOpen = false,
  initialModelPickerOpen = false,
  initialDeleteConfirmOpen = false,
  initialSoulMode = 'preview',
  initialMemoryTab,
  onUpdateProfile,
  onUploadAvatar,
  onDeleteBot,
  onToggleProjectGrant,
  onChangeProjectAccessRole,
  onToggleConnectorAcl,
  onOpenGlobalConnectors,
  onToggleSkill,
  onSaveSoul,
  onForgetMemoryFact,
  onRestoreMemoryFact,
  onTidyMemory,
  onUndoTidyMemory,
  onRebuildMemory,
  onCreateTopicNote,
  onSaveTopicNote,
  onArchiveTopicNote,
  onRestoreTopicNote,
  onDeleteTopicNote,
  onToggleTopicLock,
  onSaveProjectMemory,
  onArchiveProjectMemory,
  className,
}: BotConfigViewProps) {
  const { pick } = useChromeI18n();
  const sectionUid = useId();
  const [uncontrolledSection, setUncontrolledSection] =
    useState<BotConfigSectionId>(defaultSection);
  const [savedSection, setSavedSection] = useState<BotConfigSectionId | null>(
    null,
  );
  const savedTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);
  const mountedRef = useRef(true);
  const activeBotIdRef = useRef(profile.id);
  activeBotIdRef.current = profile.id;

  // 切换 Bot 时清理上一个 Bot 的「已保存」提示与定时器，杜绝跨 Bot 残影
  useEffect(() => {
    setSavedSection(null);
    if (savedTimerRef.current !== null) {
      clearTimeout(savedTimerRef.current);
      savedTimerRef.current = null;
    }
  }, [profile.id]);

  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
      if (savedTimerRef.current !== null) {
        clearTimeout(savedTimerRef.current);
      }
    };
  }, []);

  const activeSection = controlledSection ?? uncontrolledSection;
  const activeProfileTab = resolveProfileTab({
    activeHeaderTab,
    view: controlledView,
    section: activeSection,
  });

  const resolvedInitialMemoryItem: BotConfigMemoryItemKey | undefined =
    initialMemoryItem ??
    (activeSection === 'soul'
      ? 'soul'
      : initialMemoryTab === 'index'
        ? 'index'
        : undefined);

  const pureName = formatPureBotName(profile.name, profile.id);
  const safeAvatarRef = sanitizeBotAvatarRef(profile.avatarRef);

  const activeFolderLabel = useMemo(() => {
    if (!profile.folderId) return null;
    const matched = folders.find((f) => f.id === profile.folderId);
    return matched ? pick(matched.name) : null;
  }, [folders, pick, profile.folderId]);

  const activeHarnessName = useMemo(() => {
    const matched = harnesses.find((h) => h.id === profile.defaultHarnessId);
    return matched?.name ?? profile.defaultHarnessId;
  }, [harnesses, profile.defaultHarnessId]);

  const activeModelSummary = useMemo(() => {
    const matched = models.find((m) => m.id === profile.defaultModel);
    const modelLabel = matched?.displayName || profile.defaultModel;
    if (modelLabel && activeHarnessName) {
      return `${modelLabel} · ${activeHarnessName}`;
    }
    return modelLabel || activeHarnessName || null;
  }, [activeHarnessName, models, profile.defaultModel]);

  const selectSection = (next: BotConfigSectionId) => {
    if (controlledSection === undefined) {
      setUncontrolledSection(next);
    }
    onSectionChange?.(next);
  };

  const flashSaved = useCallback((sec: BotConfigSectionId) => {
    setSavedSection(sec);
    if (savedTimerRef.current !== null) {
      clearTimeout(savedTimerRef.current);
    }
    savedTimerRef.current = setTimeout(() => {
      setSavedSection(null);
      savedTimerRef.current = null;
    }, 1800);
  }, []);

  // 异步写操作仅在 Promise 成功落盘且仍处于同一 Bot 时展示「已保存」，失败时绝不误闪
  const runWithSavedFeedback = useCallback(
    (sec: BotConfigSectionId, result: void | Promise<void>) => {
      const targetBotId = profile.id;
      if (result && typeof result.then === 'function') {
        void result.then(
          () => {
            if (mountedRef.current && activeBotIdRef.current === targetBotId) {
              flashSaved(sec);
            }
          },
          () => {
            // 写操作失败时由调用方展示错误提示，此处抑制「已保存」徽标
          },
        );
        return;
      }
      flashSaved(sec);
    },
    [flashSaved, profile.id],
  );

  const handleUpdateProfileWithFeedback = useCallback(
    (sec: BotConfigSectionId, patch: BotConfigProfilePatch) => {
      if (!onUpdateProfile) return;
      runWithSavedFeedback(sec, onUpdateProfile(patch));
    },
    [onUpdateProfile, runWithSavedFeedback],
  );

  const handleHeaderTabClick = (tabId: BotProfileTabId) => {
    selectSection(mapProfileTabToSection(tabId));
    onHeaderTabChange?.(tabId);
  };

  const showEmbeddedFullConfig =
    hideHeader && controlledView === 'config' && activeHeaderTab === undefined;

  return (
    <div
      data-slot="bot-config-view"
      data-testid="bot-config-view"
      data-workspace-view={activeProfileTab === 'memory' ? 'memory' : 'config'}
      data-profile-tab={activeProfileTab}
      className={cn(
        '@container flex h-full min-h-0 w-full flex-col overflow-hidden bg-floor text-foreground',
        className,
      )}
    >
      {/* 单层 Bot 档案页头：左头像 + 纯名无 @ + 分组/模型摘要 | 右单层 3 分段导航（零双层 Tab 套娃） */}
      {!hideHeader ? (
        <header
          data-testid="bot-config-header"
          className="flex flex-none flex-wrap items-center justify-between gap-3 px-4 pt-2 pb-3 @[840px]:px-6"
        >
          <div className="flex min-w-0 items-center gap-3">
            <BotAvatar
              botId={profile.id}
              avatar={safeAvatarRef}
              name={pureName}
              size="md"
              className="size-10 shrink-0 rounded-[var(--radius-md)]"
            />
            <div className="flex min-w-0 flex-col gap-0.5">
              <div className="flex min-w-0 flex-wrap items-center gap-2">
                <span
                  data-testid="bot-config-header-name"
                  className="truncate text-base font-semibold tracking-[-0.02em] text-foreground"
                >
                  {pureName}
                </span>
                {activeFolderLabel ? (
                  <span className="inline-flex h-5 shrink-0 items-center rounded-[var(--radius-sm)] border border-border bg-paper px-1.5 text-2xs font-medium whitespace-nowrap text-muted-foreground">
                    {activeFolderLabel}
                  </span>
                ) : null}
                {activeModelSummary ? (
                  <span className="hidden h-5 max-w-[260px] shrink-0 items-center truncate rounded-[var(--radius-sm)] border border-border bg-paper px-1.5 font-mono text-2xs whitespace-nowrap text-muted-foreground @[720px]:inline-flex">
                    {activeModelSummary}
                  </span>
                ) : null}
                <span
                  data-testid="bot-config-header-status"
                  className="inline-flex h-5 shrink-0 items-center gap-1.5 rounded-full bg-foreground/[0.05] px-2 text-2xs font-medium whitespace-nowrap text-muted-foreground"
                >
                  <span
                    aria-hidden="true"
                    className={cn(
                      'size-1.5 shrink-0 rounded-full',
                      profile.paused ? 'bg-muted-foreground' : 'bg-success',
                    )}
                  />
                  <span>
                    {profile.paused
                      ? pick({ zh: '已暂停', en: 'Paused' })
                      : pick({ zh: '运行中', en: 'Active' })}
                  </span>
                </span>
              </div>
              {profile.role.trim() ? (
                <p className="truncate text-xs text-muted-foreground">
                  {profile.role}
                </p>
              ) : null}
            </div>
          </div>

          <div className="flex shrink-0 items-center gap-2.5">
            <span
              aria-live="polite"
              className={cn(
                'inline-flex shrink-0 items-center gap-1 text-2xs font-medium text-success transition-[opacity] duration-[160ms] ease-[var(--ease-out)]',
                savedSection ? 'opacity-100' : 'pointer-events-none opacity-0',
              )}
            >
              <Check aria-hidden="true" className="size-3.5 stroke-[2.2]" />
              <span>{pick({ zh: '已保存', en: 'Saved' })}</span>
            </span>

            <div
              role="tablist"
              aria-label={pick({ zh: 'Bot 档案分区', en: 'Bot profile tabs' })}
              data-testid="bot-profile-tablist"
              className="inline-flex shrink-0 items-center gap-0.5 rounded-[var(--radius-sm)] border border-border bg-muted p-[3px]"
            >
              {PROFILE_TABS.map((tab) => {
                const selected = activeProfileTab === tab.id;
                return (
                  <button
                    key={tab.id}
                    type="button"
                    role="tab"
                    aria-selected={selected}
                    data-testid={`bot-header-tab-${tab.id}`}
                    onClick={() => {
                      handleHeaderTabClick(tab.id);
                    }}
                    className={cn(
                      'ello-press inline-flex h-[26px] cursor-pointer items-center rounded-[var(--radius-sm)] px-3 text-xs whitespace-nowrap transition-[background-color,color,box-shadow] duration-[var(--duration-tab)] ease-[var(--ease-tab)] outline-none focus-visible:ring-2 focus-visible:ring-ring',
                      selected
                        ? 'bg-paper font-semibold text-foreground shadow-[var(--paper-lift)]'
                        : 'font-medium text-muted-foreground pointer-hover:hover:text-foreground',
                    )}
                  >
                    {pick(tab.label)}
                  </button>
                );
              })}
            </div>
          </div>
        </header>
      ) : null}

      {/* 单一圆角 --paper 主画布（零第二层水平锚点栏、零内嵌侧栏） */}
      <main className="relative mx-2.5 mb-2.5 flex min-h-0 flex-1 flex-col overflow-hidden rounded-[var(--radius-paper)] bg-paper shadow-[var(--paper-lift)]">
        {activeProfileTab === 'memory' ? (
          <div
            data-testid="bot-profile-memory-skills-pane"
            className="grid min-h-0 flex-1 grid-cols-1 overflow-y-auto @[1040px]:grid-cols-[minmax(320px,0.88fr)_minmax(0,1.25fr)] @[1040px]:overflow-hidden"
          >
            {/* 左列：技能装配（40+ 技能搜索 + 已启用置顶展开 + 全局技能库按来源默认折叠） */}
            <div className="flex min-h-0 flex-col border-b border-border-subtle p-4 @[1040px]:overflow-hidden @[1040px]:border-r @[1040px]:border-b-0 @[1040px]:p-5">
              <BotConfigSkillsPanel
                key={`${profile.id}-skills`}
                skills={skills}
                onToggleSkill={(skillId, enabled) => {
                  if (!onToggleSkill) return;
                  runWithSavedFeedback(
                    'connectors',
                    onToggleSkill(skillId, enabled),
                  );
                }}
                className="min-h-0 flex-1 border-0 bg-transparent p-0"
              />
            </div>

            {/* 右列：SOUL.md / MEMORY.md 只读索引（无空日期列 + 整理撤销条）/ memory/*.md / 项目记忆 */}
            <div className="flex min-h-[420px] min-w-0 flex-1 flex-col @[1040px]:min-h-0 @[1040px]:overflow-hidden">
              <BotConfigMemorySection
                key={profile.id}
                soulContent={soulContent}
                initialSoulMode={initialSoulMode}
                onSaveSoul={onSaveSoul}
                facts={memoryFacts}
                lastTidiedLabel={memoryLastTidiedLabel}
                tidyReceipt={memoryTidyReceipt}
                memoryCandidates={memoryCandidates}
                topicNotes={topicNotes}
                projectMemories={projectMemories}
                initialSelectedItem={resolvedInitialMemoryItem}
                initialTab={initialMemoryTab}
                onForgetFact={onForgetMemoryFact}
                onRestoreFact={onRestoreMemoryFact}
                onTidyMemory={onTidyMemory}
                onUndoTidyMemory={onUndoTidyMemory}
                onRebuildMemory={onRebuildMemory}
                onCreateTopicNote={onCreateTopicNote}
                onSaveTopicNote={onSaveTopicNote}
                onArchiveTopicNote={onArchiveTopicNote}
                onRestoreTopicNote={onRestoreTopicNote}
                onDeleteTopicNote={onDeleteTopicNote}
                onToggleTopicLock={onToggleTopicLock}
                onSaveProjectMemory={onSaveProjectMemory}
                onArchiveProjectMemory={onArchiveProjectMemory}
              />
            </div>
          </div>
        ) : activeProfileTab === 'permissions' && !showEmbeddedFullConfig ? (
          <div
            data-testid="bot-profile-permissions-pane"
            className="min-h-0 flex-1 overflow-y-auto px-5 pt-6 pb-12 @[840px]:px-9 @[840px]:pt-7 @[840px]:pb-14"
          >
            <div className="mx-auto flex w-full max-w-[680px] flex-col">
              <BotConfigPermissionsSection
                key={`${profile.id}-permissions`}
                embedded
                sectionId={`${sectionUid}-group-permissions`}
                profile={profile}
                projects={projects}
                savedVisible={savedSection === 'permissions'}
                onUpdateProfile={(patch) => {
                  handleUpdateProfileWithFeedback('permissions', patch);
                }}
                onToggleProjectGrant={(projectId, linked) => {
                  if (!onToggleProjectGrant) return;
                  runWithSavedFeedback(
                    'permissions',
                    onToggleProjectGrant(projectId, linked),
                  );
                }}
                onChangeProjectAccessRole={(projectId, role) => {
                  if (!onChangeProjectAccessRole) return;
                  runWithSavedFeedback(
                    'permissions',
                    onChangeProjectAccessRole(projectId, role),
                  );
                }}
              />

              <BotConfigConnectorsSection
                key={`${profile.id}-connectors`}
                embedded
                hideSkills
                sectionId={`${sectionUid}-group-connectors`}
                connectors={connectors}
                skills={skills}
                savedVisible={savedSection === 'connectors'}
                onToggleConnectorAcl={(connectorId, allowed) => {
                  if (!onToggleConnectorAcl) return;
                  runWithSavedFeedback(
                    'connectors',
                    onToggleConnectorAcl(connectorId, allowed),
                  );
                }}
                onOpenGlobalConnectors={onOpenGlobalConnectors}
                onToggleSkill={(skillId, enabled) => {
                  if (!onToggleSkill) return;
                  runWithSavedFeedback(
                    'connectors',
                    onToggleSkill(skillId, enabled),
                  );
                }}
              />
            </div>
          </div>
        ) : (
          <div
            data-testid="bot-config-single-column"
            className="min-h-0 flex-1 overflow-y-auto px-5 pt-6 pb-12 @[840px]:px-9 @[840px]:pt-7 @[840px]:pb-14"
          >
            <div className="mx-auto flex w-full max-w-[740px] flex-col">
              {showEmbeddedFullConfig ? (
                <nav
                  aria-label={pick({
                    zh: '配置分组跳转',
                    en: 'Configuration sections',
                  })}
                  data-testid="bot-config-anchors"
                  className="mb-5 flex flex-wrap items-center gap-1.5 border-b border-border-subtle pb-3 text-xs text-muted-foreground"
                >
                  {(
                    [
                      ['general', { zh: '身份与默认项', en: 'Identity' }],
                      ['engine', { zh: '执行引擎', en: 'Engine' }],
                      [
                        'permissions',
                        { zh: '权限与工作区', en: 'Permissions' },
                      ],
                      [
                        'connectors',
                        { zh: '连接与技能', en: 'Connectors & Skills' },
                      ],
                    ] as const
                  ).map(([id, label]) => (
                    <a
                      key={id}
                      href={`#${sectionUid}-group-${id}`}
                      className="rounded-[var(--radius-sm)] px-2 py-1 hover:bg-muted hover:text-foreground"
                    >
                      {pick(label)}
                    </a>
                  ))}
                </nav>
              ) : null}
              <BotConfigGeneralSection
                key={`${profile.id}-general`}
                embedded
                hideDangerZone
                sectionId={`${sectionUid}-group-general`}
                profile={profile}
                folders={folders}
                savedVisible={savedSection === 'general'}
                onUpdateProfile={(patch) => {
                  handleUpdateProfileWithFeedback('general', patch);
                }}
                onUploadAvatar={onUploadAvatar}
              />

              <BotConfigEngineSection
                key={`${profile.id}-engine`}
                embedded
                sectionId={`${sectionUid}-group-engine`}
                profile={profile}
                harnesses={harnesses}
                models={models}
                initialHarnessPickerOpen={initialHarnessPickerOpen}
                initialModelPickerOpen={initialModelPickerOpen}
                savedVisible={savedSection === 'engine'}
                onUpdateProfile={(patch) => {
                  handleUpdateProfileWithFeedback('engine', patch);
                }}
              />

              {showEmbeddedFullConfig ? (
                <>
                  <BotConfigPermissionsSection
                    key={`${profile.id}-permissions`}
                    embedded
                    sectionId={`${sectionUid}-group-permissions`}
                    profile={profile}
                    projects={projects}
                    savedVisible={savedSection === 'permissions'}
                    onUpdateProfile={(patch) => {
                      handleUpdateProfileWithFeedback('permissions', patch);
                    }}
                    onToggleProjectGrant={(projectId, linked) => {
                      if (!onToggleProjectGrant) return;
                      runWithSavedFeedback(
                        'permissions',
                        onToggleProjectGrant(projectId, linked),
                      );
                    }}
                    onChangeProjectAccessRole={(projectId, role) => {
                      if (!onChangeProjectAccessRole) return;
                      runWithSavedFeedback(
                        'permissions',
                        onChangeProjectAccessRole(projectId, role),
                      );
                    }}
                  />

                  <BotConfigConnectorsSection
                    key={`${profile.id}-connectors`}
                    embedded
                    sectionId={`${sectionUid}-group-connectors`}
                    connectors={connectors}
                    skills={skills}
                    savedVisible={savedSection === 'connectors'}
                    onToggleConnectorAcl={(connectorId, allowed) => {
                      if (!onToggleConnectorAcl) return;
                      runWithSavedFeedback(
                        'connectors',
                        onToggleConnectorAcl(connectorId, allowed),
                      );
                    }}
                    onOpenGlobalConnectors={onOpenGlobalConnectors}
                    onToggleSkill={(skillId, enabled) => {
                      if (!onToggleSkill) return;
                      runWithSavedFeedback(
                        'connectors',
                        onToggleSkill(skillId, enabled),
                      );
                    }}
                  />
                </>
              ) : (
                <section
                  aria-label={pick({
                    zh: '人设文档（SOUL.md）',
                    en: 'Persona (SOUL.md)',
                  })}
                  data-testid="bot-overview-soul-panel"
                  className="mt-8 flex min-h-[360px] flex-col overflow-hidden rounded-[var(--radius-md)] border border-border-subtle bg-paper"
                >
                  <BotConfigSoulSection
                    key={`${profile.id}-overview-soul`}
                    content={soulContent}
                    initialMode={initialSoulMode}
                    onSave={onSaveSoul}
                  />
                </section>
              )}

              <BotConfigDangerZone
                key={`${profile.id}-danger`}
                profile={profile}
                transferTargets={transferTargets}
                initialDeleteConfirmOpen={initialDeleteConfirmOpen}
                onDeleteBot={onDeleteBot}
                className="mt-8 border-t border-border-subtle pt-3"
              />
            </div>
          </div>
        )}
      </main>
    </div>
  );
}
