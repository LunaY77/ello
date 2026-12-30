import { Check } from 'lucide-react';
import { useCallback, useEffect, useId, useRef, useState } from 'react';

import { sanitizeBotAvatarRef } from '../model/bot-config-mappers';

import { formatPureBotName } from './bot-config-helpers';
import type {
  BotConfigHeaderTabId,
  BotConfigMemoryItemKey,
  BotConfigProfilePatch,
  BotConfigSectionId,
  BotConfigViewProps,
  BotConfigWorkspaceView,
} from './bot-config-types';
import { BotConfigConnectorsSection } from './BotConfigConnectorsSection';
import { BotConfigEngineSection } from './BotConfigEngineSection';
import {
  BotConfigDangerZone,
  BotConfigGeneralSection,
} from './BotConfigGeneralSection';
import { BotConfigMemorySection } from './BotConfigMemorySection';
import { BotConfigPermissionsSection } from './BotConfigPermissionsSection';

import { BotAvatar } from '@/components/bot-avatar';
import { useChromeI18n } from '@/components/layouts/chrome';
import { cn } from '@/utils/cn';

type ConfigGroupId = 'general' | 'engine' | 'permissions' | 'connectors';

const CONFIG_ANCHOR_ITEMS: readonly {
  readonly id: ConfigGroupId;
  readonly label: { readonly zh: string; readonly en: string };
}[] = [
  { id: 'general', label: { zh: '身份', en: 'Identity' } },
  { id: 'engine', label: { zh: '引擎与模型', en: 'Engine & Model' } },
  { id: 'permissions', label: { zh: '权限与工作区', en: 'Permissions' } },
  {
    id: 'connectors',
    label: { zh: '连接器与技能', en: 'Connectors & Skills' },
  },
];

function isMemorySection(
  section: BotConfigSectionId,
): section is 'soul' | 'memory' {
  return section === 'soul' || section === 'memory';
}

/**
 * Ello 桌面端 Bot 配置与人设/记忆工作区（`Bots/BotConfig`）：
 * - 零内嵌左侧栏：彻底消除第二条侧栏挤压正文，所有配置与文档均在单一圆角 `--paper` 画布内展开；
 * - `view="config"`（配置）：顶部轻单行锚点 + 4 个紧凑配置组（身份、引擎与模型、权限与工作区、连接器与技能）单栏纵向呈现；
 * - `view="memory"`（人设与记忆）：左统一分组文件清单（`SOUL.md` / `MEMORY.md` / `memory/*.md` / 项目记忆）+ 右全宽专注 Markdown 阅读与编辑。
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
  const anchorUid = useId();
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
  const effectiveView: BotConfigWorkspaceView =
    controlledView ?? (isMemorySection(activeSection) ? 'memory' : 'config');
  const resolvedHeaderTab: BotConfigHeaderTabId =
    activeHeaderTab ?? (effectiveView === 'memory' ? 'memory' : 'config');
  const activeConfigAnchor: ConfigGroupId = isMemorySection(activeSection)
    ? 'general'
    : activeSection;

  const resolvedInitialMemoryItem: BotConfigMemoryItemKey | undefined =
    initialMemoryItem ??
    (activeSection === 'soul'
      ? 'soul'
      : initialMemoryTab === 'index'
        ? 'index'
        : undefined);

  const pureName = formatPureBotName(profile.name, profile.id);
  const safeAvatarRef = sanitizeBotAvatarRef(profile.avatarRef);

  const selectSection = (next: BotConfigSectionId) => {
    if (controlledSection === undefined) {
      setUncontrolledSection(next);
    }
    onSectionChange?.(next);
  };

  const scrollToConfigAnchor = (groupId: ConfigGroupId) => {
    selectSection(groupId);
    const el = document.getElementById(`${anchorUid}-group-${groupId}`);
    if (el && typeof el.scrollIntoView === 'function') {
      el.scrollIntoView({ behavior: 'smooth', block: 'start' });
    }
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

  const headerTabs: readonly {
    readonly id: BotConfigHeaderTabId;
    readonly label: { readonly zh: string; readonly en: string };
    readonly count?: number;
  }[] = [
    {
      id: 'chats',
      label: { zh: '会话', en: 'Chats' },
      count: profile.chatsCount,
    },
    {
      id: 'items',
      label: { zh: '任务', en: 'Items' },
      count: profile.itemsCount,
    },
    {
      id: 'memory',
      label: { zh: '人设与记忆', en: 'Persona & Memory' },
    },
    {
      id: 'config',
      label: { zh: '配置', en: 'Config' },
    },
  ];

  const handleHeaderTabClick = (tabId: BotConfigHeaderTabId) => {
    if (tabId === 'memory') {
      selectSection('memory');
    } else if (tabId === 'config' && isMemorySection(activeSection)) {
      selectSection('general');
    }
    onHeaderTabChange?.(tabId);
  };

  return (
    <div
      data-slot="bot-config-view"
      data-testid="bot-config-view"
      data-workspace-view={effectiveView}
      className={cn(
        '@container flex h-full min-h-0 w-full flex-col overflow-hidden bg-floor text-foreground',
        className,
      )}
    >
      {/* 紧凑 Bot 页头：左单头像 36px + 纯名无 @ + 状态微标 | 右极简 4 Tab */}
      {!hideHeader ? (
        <div
          data-testid="bot-config-header"
          className="flex flex-none flex-wrap items-center justify-between gap-3 px-3 pt-1 pb-3 @[840px]:pr-4 @[840px]:pl-2.5"
        >
          <div className="flex min-w-0 items-center gap-[11px]">
            <BotAvatar
              botId={profile.id}
              avatar={safeAvatarRef}
              name={pureName}
              size="md"
              className="size-9 rounded-[var(--radius-lg)]"
            />
            <div className="flex min-w-0 items-center gap-2">
              <span
                data-testid="bot-config-header-name"
                className="truncate text-lg font-semibold tracking-[-0.02em] text-foreground"
              >
                {pureName}
              </span>
              <span
                data-testid="bot-config-header-status"
                className="inline-flex h-[22px] shrink-0 items-center gap-1.5 rounded-full bg-foreground/[0.05] px-2 text-2xs font-medium whitespace-nowrap text-muted-foreground"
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
          </div>

          <div
            role="tablist"
            aria-label={pick({ zh: 'Bot 分区', en: 'Bot sections' })}
            className="inline-flex shrink-0 items-center gap-0.5 rounded-[var(--radius-md)] bg-foreground/[0.055] p-[3px]"
          >
            {headerTabs.map((tab) => {
              const selected = resolvedHeaderTab === tab.id;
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
                    'ello-press inline-flex h-[26px] cursor-pointer items-center gap-1.5 rounded-[var(--radius-sm)] px-[11px] text-xs whitespace-nowrap transition-[background-color,color,box-shadow] duration-[var(--duration-tab)] ease-[var(--ease-tab)] outline-none focus-visible:ring-2 focus-visible:ring-ring',
                    selected
                      ? 'bg-paper font-semibold text-foreground shadow-[var(--paper-lift)]'
                      : 'font-medium text-muted-foreground pointer-hover:hover:text-foreground',
                  )}
                >
                  <span>{pick(tab.label)}</span>
                  {tab.count !== undefined ? (
                    <span className="font-mono text-2xs font-medium text-muted-foreground">
                      {tab.count}
                    </span>
                  ) : null}
                </button>
              );
            })}
          </div>
        </div>
      ) : null}

      {/* 单一圆角 --paper 大画布（零内嵌侧栏） */}
      <main className="relative mx-2.5 mb-2.5 ml-1 flex min-h-0 flex-1 flex-col overflow-hidden rounded-[var(--radius-paper)] bg-paper shadow-[var(--paper-lift)]">
        {effectiveView === 'memory' ? (
          <BotConfigMemorySection
            key={profile.id}
            soulContent={soulContent}
            initialSoulMode={initialSoulMode}
            onSaveSoul={onSaveSoul}
            facts={memoryFacts}
            lastTidiedLabel={memoryLastTidiedLabel}
            memoryCandidates={memoryCandidates}
            topicNotes={topicNotes}
            projectMemories={projectMemories}
            initialSelectedItem={resolvedInitialMemoryItem}
            initialTab={initialMemoryTab}
            onForgetFact={onForgetMemoryFact}
            onRestoreFact={onRestoreMemoryFact}
            onTidyMemory={onTidyMemory}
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
        ) : (
          <div
            data-testid="bot-config-single-column"
            className="flex min-h-0 flex-1 flex-col overflow-hidden"
          >
            {/* 顶部极轻单行锚点条（无左侧栏） */}
            <nav
              aria-label={pick({
                zh: '配置分组锚点',
                en: 'Configuration section anchors',
              })}
              data-testid="bot-config-anchors"
              className="flex min-h-[42px] flex-none items-center justify-between gap-3 border-b border-border-subtle px-5 py-1.5 select-none @[840px]:px-9"
            >
              <div className="flex min-w-0 items-center gap-1 overflow-x-auto">
                {CONFIG_ANCHOR_ITEMS.map((item) => {
                  const active = activeConfigAnchor === item.id;
                  return (
                    <button
                      key={item.id}
                      type="button"
                      data-testid={`config-anchor-${item.id}`}
                      aria-current={active ? 'location' : undefined}
                      onClick={() => {
                        scrollToConfigAnchor(item.id);
                      }}
                      className={cn(
                        'ello-press inline-flex h-7 shrink-0 cursor-pointer items-center rounded-[var(--radius-sm)] px-2.5 text-xs whitespace-nowrap transition-[background-color,color] duration-[120ms] ease-[var(--ease-hover)] outline-none focus-visible:ring-2 focus-visible:ring-ring',
                        active
                          ? 'bg-paper-inset font-semibold text-foreground'
                          : 'font-medium text-muted-foreground pointer-hover:hover:bg-foreground/[0.045] pointer-hover:hover:text-foreground',
                      )}
                    >
                      {pick(item.label)}
                    </button>
                  );
                })}
              </div>

              <span
                aria-live="polite"
                className={cn(
                  'inline-flex shrink-0 items-center gap-1.5 text-2xs font-medium text-success transition-[opacity] duration-[160ms] ease-[var(--ease-out)]',
                  savedSection ? 'opacity-100' : 'opacity-0',
                )}
              >
                <Check aria-hidden="true" className="size-3.5 stroke-[2.2]" />
                <span>{pick({ zh: '已保存', en: 'Saved' })}</span>
              </span>
            </nav>

            {/* 单栏纵向 4 组紧凑配置 */}
            <div className="min-h-0 flex-1 overflow-y-auto px-5 pt-6 pb-12 @[840px]:px-9 @[840px]:pt-7 @[840px]:pb-14">
              <div className="mx-auto flex w-full max-w-[680px] flex-col">
                <BotConfigGeneralSection
                  key={`${profile.id}-general`}
                  embedded
                  hideDangerZone
                  sectionId={`${anchorUid}-group-general`}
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
                  sectionId={`${anchorUid}-group-engine`}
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

                <BotConfigPermissionsSection
                  key={`${profile.id}-permissions`}
                  embedded
                  sectionId={`${anchorUid}-group-permissions`}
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
                  sectionId={`${anchorUid}-group-connectors`}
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
          </div>
        )}
      </main>
    </div>
  );
}
