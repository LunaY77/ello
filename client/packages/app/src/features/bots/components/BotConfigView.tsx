import {
  BookOpen,
  Cpu,
  FileText,
  Plug,
  Shield,
  SlidersHorizontal,
} from 'lucide-react';
import { useCallback, useEffect, useRef, useState } from 'react';

import { sanitizeBotAvatarRef } from '../model/bot-config-mappers';

import { countDocumentLines, formatPureBotName } from './bot-config-helpers';
import type {
  BotConfigHeaderTabId,
  BotConfigProfilePatch,
  BotConfigSectionId,
  BotConfigViewProps,
} from './bot-config-types';
import { BotConfigConnectorsSection } from './BotConfigConnectorsSection';
import { BotConfigEngineSection } from './BotConfigEngineSection';
import { BotConfigGeneralSection } from './BotConfigGeneralSection';
import { BotConfigMemorySection } from './BotConfigMemorySection';
import { BotConfigPermissionsSection } from './BotConfigPermissionsSection';
import { BotConfigSoulSection } from './BotConfigSoulSection';

import { BotAvatar } from '@/components/bot-avatar';
import { useRedesignI18n } from '@/components/layouts/redesign';
import { cn } from '@/utils/cn';

/**
 * Ello 桌面端「Bot 完整配置与人设/记忆工作区」（`Bots/BotConfig`）：
 * - 顶栏极简 3 Tab（`会话 | 任务 | 配置`）+ 单头像纯名无 `@` 页头；
 * - 统一圆角 `--paper` 大画布内嵌 `192px` 无框分组子导航（`配置` 4 项 + 分隔线 + `人设与记忆` 2 项）；
 * - 响应式 `@container` 退让：`< 840px`（含 `720px`）左侧子导航自动变为顶部紧凑横向分区条，全页 `0px` 横向溢出。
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
  topicNotes,
  projectMemories,
  transferTargets,
  section: controlledSection,
  defaultSection = 'engine',
  onSectionChange,
  activeHeaderTab = 'config',
  onHeaderTabChange,
  hideHeader = false,
  initialHarnessPickerOpen = false,
  initialModelPickerOpen = false,
  initialDeleteConfirmOpen = false,
  initialSoulMode = 'preview',
  initialMemoryTab = 'topics',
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
  onCreateTopicNote,
  onSaveTopicNote,
  onDeleteTopicNote,
  onToggleTopicLock,
  className,
}: BotConfigViewProps) {
  const { pick } = useRedesignI18n();
  const [uncontrolledSection, setUncontrolledSection] =
    useState<BotConfigSectionId>(defaultSection);
  const [savedSection, setSavedSection] = useState<BotConfigSectionId | null>(
    null,
  );
  const [liveSoulLines, setLiveSoulLines] = useState(() =>
    countDocumentLines(soulContent),
  );
  const savedTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);
  const mountedRef = useRef(true);
  const activeBotIdRef = useRef(profile.id);
  activeBotIdRef.current = profile.id;

  useEffect(() => {
    setLiveSoulLines(countDocumentLines(soulContent));
  }, [soulContent]);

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
  const pureName = formatPureBotName(profile.name, profile.id);
  const safeAvatarRef = sanitizeBotAvatarRef(profile.avatarRef);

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
      id: 'config',
      label: { zh: '配置', en: 'Config' },
    },
  ];

  const settingsNavItems: readonly {
    readonly id: BotConfigSectionId;
    readonly label: string;
    readonly icon: typeof SlidersHorizontal;
  }[] = [
    {
      id: 'general',
      label: pick({ zh: '通用与身份', en: 'General' }),
      icon: SlidersHorizontal,
    },
    {
      id: 'engine',
      label: pick({ zh: '引擎与模型', en: 'Engine & Model' }),
      icon: Cpu,
    },
    {
      id: 'permissions',
      label: pick({ zh: '权限与工作区', en: 'Permissions' }),
      icon: Shield,
    },
    {
      id: 'connectors',
      label: pick({ zh: '连接器与技能', en: 'Connectors' }),
      icon: Plug,
    },
  ];

  const identityNavItems: readonly {
    readonly id: BotConfigSectionId;
    readonly label: string;
    readonly mono?: boolean;
    readonly meta: string;
    readonly icon: typeof FileText;
  }[] = [
    {
      id: 'soul',
      label: 'SOUL.md',
      mono: true,
      meta: pick({ zh: `${liveSoulLines} 行`, en: `${liveSoulLines}L` }),
      icon: FileText,
    },
    {
      id: 'memory',
      label: pick({ zh: '记忆库', en: 'Memory' }),
      meta: pick({
        zh: `${memoryFacts.length}条 · ${topicNotes.length}篇`,
        en: `${memoryFacts.length} · ${topicNotes.length}`,
      }),
      icon: BookOpen,
    },
  ];

  return (
    <div
      data-slot="bot-config-view"
      data-testid="bot-config-view"
      className={cn(
        '@container flex h-full min-h-0 w-full flex-col overflow-hidden bg-floor text-foreground',
        className,
      )}
    >
      {/* 紧凑 Bot 页头：左单头像 36px + 纯名无 @ + 状态微标 | 右极简 3 Tab */}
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
              const selected = activeHeaderTab === tab.id;
              return (
                <button
                  key={tab.id}
                  type="button"
                  role="tab"
                  aria-selected={selected}
                  data-testid={`bot-header-tab-${tab.id}`}
                  onClick={() => {
                    onHeaderTabChange?.(tab.id);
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

      {/* 一体化圆角 --paper 大画布（192px 左子导航 + 右侧独占画布） */}
      <main className="relative mx-2.5 mb-2.5 ml-1 flex min-h-0 flex-1 flex-col overflow-hidden rounded-[var(--radius-paper)] bg-paper shadow-[var(--paper-lift)] @[840px]:flex-row">
        {/* 左侧无框分组子导航（宽屏 192px 纵排；<840px 自动退让为顶部紧凑分区条） */}
        <nav
          aria-label={pick({
            zh: 'Bot 配置导航',
            en: 'Bot configuration navigation',
          })}
          data-testid="bot-config-subnav"
          className="flex flex-none flex-row items-center gap-1.5 overflow-x-auto border-b border-border-subtle bg-[color-mix(in_srgb,var(--floor)_42%,var(--paper))] px-3 py-2 select-none @[840px]:h-full @[840px]:w-[192px] @[840px]:flex-col @[840px]:items-stretch @[840px]:gap-0 @[840px]:overflow-x-visible @[840px]:overflow-y-auto @[840px]:border-r @[840px]:border-b-0 @[840px]:px-2.5 @[840px]:py-4"
        >
          <div className="hidden px-[9px] pt-0.5 pb-1.5 text-2xs font-medium text-muted-foreground @[840px]:block">
            {pick({ zh: '配置', en: 'Settings' })}
          </div>
          <div className="flex flex-row gap-1 @[840px]:flex-col @[840px]:gap-0.5">
            {settingsNavItems.map((item) => {
              const Icon = item.icon;
              const selected = activeSection === item.id;
              return (
                <button
                  key={item.id}
                  type="button"
                  data-testid={`subnav-item-${item.id}`}
                  aria-current={selected ? 'page' : undefined}
                  onClick={() => {
                    selectSection(item.id);
                  }}
                  className={cn(
                    'ello-press flex h-7 w-auto shrink-0 cursor-pointer items-center gap-2 rounded-[var(--radius-sm)] px-[9px] text-left text-xs whitespace-nowrap transition-[background-color,color] duration-[120ms] ease-[var(--ease-hover)] outline-none focus-visible:ring-2 focus-visible:ring-ring @[840px]:h-[31px] @[840px]:w-full',
                    selected
                      ? 'bg-paper-inset font-semibold text-foreground'
                      : 'font-medium text-muted-foreground pointer-hover:hover:bg-foreground/[0.045] pointer-hover:hover:text-foreground',
                  )}
                >
                  <Icon
                    aria-hidden="true"
                    className={cn(
                      'size-3.5 shrink-0',
                      selected ? 'opacity-100' : 'opacity-78',
                    )}
                  />
                  <span className="min-w-0 truncate @[840px]:flex-1">
                    {item.label}
                  </span>
                </button>
              );
            })}
          </div>

          <div
            aria-hidden="true"
            className="mx-1 h-4 w-px shrink-0 bg-border-subtle @[840px]:mx-2 @[840px]:my-3 @[840px]:h-px @[840px]:w-auto"
          />

          <div className="hidden px-[9px] pt-0.5 pb-1.5 text-2xs font-medium text-muted-foreground @[840px]:block">
            {pick({ zh: '人设与记忆', en: 'Identity & Memory' })}
          </div>
          <div className="flex flex-row gap-1 @[840px]:flex-col @[840px]:gap-0.5">
            {identityNavItems.map((item) => {
              const Icon = item.icon;
              const selected = activeSection === item.id;
              return (
                <button
                  key={item.id}
                  type="button"
                  data-testid={`subnav-item-${item.id}`}
                  aria-current={selected ? 'page' : undefined}
                  onClick={() => {
                    selectSection(item.id);
                  }}
                  className={cn(
                    'ello-press flex h-7 w-auto shrink-0 cursor-pointer items-center gap-2 rounded-[var(--radius-sm)] px-[9px] text-left text-xs whitespace-nowrap transition-[background-color,color] duration-[120ms] ease-[var(--ease-hover)] outline-none focus-visible:ring-2 focus-visible:ring-ring @[840px]:h-[31px] @[840px]:w-full',
                    selected
                      ? 'bg-paper-inset font-semibold text-foreground'
                      : 'font-medium text-muted-foreground pointer-hover:hover:bg-foreground/[0.045] pointer-hover:hover:text-foreground',
                  )}
                >
                  <Icon
                    aria-hidden="true"
                    className={cn(
                      'size-3.5 shrink-0',
                      selected ? 'opacity-100' : 'opacity-78',
                    )}
                  />
                  <span
                    className={cn(
                      'min-w-0 truncate @[840px]:flex-1',
                      item.mono && 'font-mono text-xs',
                    )}
                  >
                    {item.label}
                  </span>
                  <span className="hidden shrink-0 font-mono text-2xs font-medium tracking-[-0.02em] text-muted-foreground @[840px]:inline">
                    {item.meta}
                  </span>
                </button>
              );
            })}
          </div>
        </nav>

        {/* 右侧独占大画布 */}
        <section
          aria-label={pick({ zh: '配置详情画布', en: 'Configuration canvas' })}
          className="relative flex min-h-0 min-w-0 flex-1 flex-col overflow-hidden bg-paper"
        >
          {activeSection === 'general' ? (
            <BotConfigGeneralSection
              key={profile.id}
              profile={profile}
              folders={folders}
              transferTargets={transferTargets}
              initialDeleteConfirmOpen={initialDeleteConfirmOpen}
              savedVisible={savedSection === 'general'}
              onUpdateProfile={(patch) => {
                handleUpdateProfileWithFeedback('general', patch);
              }}
              onUploadAvatar={onUploadAvatar}
              onDeleteBot={onDeleteBot}
            />
          ) : null}

          {activeSection === 'engine' ? (
            <BotConfigEngineSection
              key={profile.id}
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
          ) : null}

          {activeSection === 'permissions' ? (
            <BotConfigPermissionsSection
              key={profile.id}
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
          ) : null}

          {activeSection === 'connectors' ? (
            <BotConfigConnectorsSection
              key={profile.id}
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
          ) : null}

          {activeSection === 'soul' ? (
            <BotConfigSoulSection
              key={profile.id}
              content={soulContent}
              initialMode={initialSoulMode}
              onSave={onSaveSoul}
              onLineCountChange={setLiveSoulLines}
            />
          ) : null}

          {activeSection === 'memory' ? (
            <BotConfigMemorySection
              key={profile.id}
              facts={memoryFacts}
              lastTidiedLabel={memoryLastTidiedLabel}
              topicNotes={topicNotes}
              projectMemories={projectMemories}
              initialTab={initialMemoryTab}
              onForgetFact={onForgetMemoryFact}
              onRestoreFact={onRestoreMemoryFact}
              onTidyMemory={onTidyMemory}
              onCreateTopicNote={onCreateTopicNote}
              onSaveTopicNote={onSaveTopicNote}
              onDeleteTopicNote={onDeleteTopicNote}
              onToggleTopicLock={onToggleTopicLock}
            />
          ) : null}
        </section>
      </main>
    </div>
  );
}
