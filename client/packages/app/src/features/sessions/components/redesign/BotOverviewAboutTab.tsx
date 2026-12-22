import {
  Bell,
  BookOpen,
  ChevronRight,
  Cpu,
  FileText,
  FolderGit2,
  Gauge,
  Laptop,
  Loader2,
  Lock,
  Plug,
  Shield,
  Smile,
  Sparkles,
  Users,
} from 'lucide-react';
import { useId, type ReactNode } from 'react';

import type {
  BotOverviewAboutData,
  BotOverviewMemoryTopic,
  BotOverviewRuntimeSection,
} from './bot-overview-types';

import { RelativeTime } from '@/components/time';
import { Switch } from '@/components/ui/switch';
import { useI18n } from '@/hooks/use-i18n';

export interface BotOverviewAboutTabProps {
  readonly about: BotOverviewAboutData;
  readonly now?: number;
  readonly onOpenRuntimeSection?: (section: BotOverviewRuntimeSection) => void;
  readonly onOpenSoul?: () => void;
  readonly onOpenMemoryIndex?: () => void;
  readonly onOpenMemoryTopic?: (topicName: string) => void;
  readonly onTriggerMemoryTidy?: () => void;
  readonly onTogglePaused?: (nextPaused: boolean) => void;
  readonly onToggleNotificationsMuted?: (nextMuted: boolean) => void;
}

/** 单条资料属性行：支持点击钻取，零控件下方灰色解释小字。 */
function AboutKeyValueRow({
  icon,
  label,
  value,
  onClick,
}: {
  readonly icon: ReactNode;
  readonly label: string;
  readonly value?: string;
  readonly onClick?: () => void;
}) {
  const interactive = Boolean(onClick);
  const content = (
    <>
      <span
        aria-hidden="true"
        className="inline-flex size-4 shrink-0 items-center justify-center text-muted-foreground"
      >
        {icon}
      </span>
      <span className="min-w-0 flex-1 truncate text-sm text-foreground">
        {label}
      </span>
      {value ? (
        <span className="max-w-[52%] shrink-0 truncate text-xs text-muted-foreground">
          {value}
        </span>
      ) : null}
      {interactive ? (
        <ChevronRight
          aria-hidden="true"
          className="size-3.5 shrink-0 text-muted-foreground"
        />
      ) : null}
    </>
  );

  if (interactive) {
    return (
      <button
        type="button"
        onClick={onClick}
        className="flex min-h-[38px] w-full cursor-pointer items-center gap-2.5 rounded-[var(--radius-md)] px-2.5 py-1.5 text-left transition-[background-color] duration-[var(--duration-row)] ease-[var(--ease-row)] outline-none hover:bg-foreground/[0.05] focus-visible:ring-2 focus-visible:ring-ring"
      >
        {content}
      </button>
    );
  }

  return (
    <div className="flex min-h-[38px] items-center gap-2.5 rounded-[var(--radius-md)] px-2.5 py-1.5">
      {content}
    </div>
  );
}

/** 布尔开关行（严格遵守 DESIGN.md：标签自解释，零灰色解释副标题）。 */
function AboutSwitchRow({
  id,
  label,
  checked,
  onCheckedChange,
}: {
  readonly id: string;
  readonly label: string;
  readonly checked: boolean;
  readonly onCheckedChange?: (nextChecked: boolean) => void;
}) {
  return (
    <div className="flex min-h-[38px] items-center justify-between gap-3 rounded-[var(--radius-md)] px-2.5 py-1.5">
      <label
        htmlFor={id}
        className="min-w-0 flex-1 cursor-pointer truncate text-sm text-foreground select-none"
      >
        {label}
      </label>
      <Switch
        id={id}
        checked={checked}
        aria-label={label}
        disabled={!onCheckedChange}
        onCheckedChange={(next) => {
          onCheckedChange?.(next);
        }}
      />
    </div>
  );
}

/** 单篇记忆条目行：传入回调时可点击钻取，未传回调时降级为非交互只读行。 */
function AboutMemoryTopicRow({
  topic,
  typeLabel,
  manualLabel,
  onOpen,
}: {
  readonly topic: BotOverviewMemoryTopic;
  readonly typeLabel: string;
  readonly manualLabel: string;
  readonly onOpen?: (topicName: string) => void;
}) {
  const interactive = Boolean(onOpen);
  const content = (
    <>
      <FileText
        aria-hidden="true"
        className="size-3.5 shrink-0 text-muted-foreground"
      />
      <span className="min-w-0 flex-1">
        <span className="flex items-center gap-1.5">
          <span className="truncate font-mono text-xs font-medium text-foreground">
            {topic.name}
          </span>
          <span className="shrink-0 rounded-[var(--radius-xs)] bg-foreground/[0.06] px-1.5 text-2xs text-muted-foreground">
            {typeLabel}
          </span>
          {topic.maintenance === 'manual' ? (
            <span
              title={manualLabel}
              className="inline-flex shrink-0 items-center text-muted-foreground"
            >
              <Lock aria-hidden="true" className="size-3" />
            </span>
          ) : null}
        </span>
        <span className="block truncate text-xs text-muted-foreground">
          {topic.description}
        </span>
      </span>
      {interactive ? (
        <ChevronRight
          aria-hidden="true"
          className="size-3.5 shrink-0 text-muted-foreground"
        />
      ) : null}
    </>
  );

  if (interactive) {
    return (
      <button
        type="button"
        data-testid={`bot-overview-memory-topic-${topic.name}`}
        onClick={() => {
          onOpen?.(topic.name);
        }}
        className="flex w-full cursor-pointer items-center gap-2.5 rounded-[var(--radius-md)] px-2.5 py-1.5 text-left transition-[background-color] duration-[var(--duration-row)] ease-[var(--ease-row)] outline-none hover:bg-foreground/[0.05] focus-visible:ring-2 focus-visible:ring-ring"
      >
        {content}
      </button>
    );
  }

  return (
    <div
      data-testid={`bot-overview-memory-topic-${topic.name}`}
      className="flex w-full items-center gap-2.5 rounded-[var(--radius-md)] px-2.5 py-1.5"
    >
      {content}
    </div>
  );
}

/**
 * Bot 概览页「资料」切页（双栏展示真实 Ello Bot 属性）：
 * - 左栏：运行配置（模型、思考深度、权限档位、项目目录、运行主机）与连接/技能（严禁废除的「工具 12」行）；
 * - 右栏：性格与记忆（`SOUL.md` 入口、`MEMORY.md` 只读索引摘要、单篇记忆列表、手动整理入口）与真实启停/通知开关。
 */
export function BotOverviewAboutTab({
  about,
  now,
  onOpenRuntimeSection,
  onOpenSoul,
  onOpenMemoryIndex,
  onOpenMemoryTopic,
  onTriggerMemoryTidy,
  onTogglePaused,
  onToggleNotificationsMuted,
}: BotOverviewAboutTabProps) {
  const { pick } = useI18n();
  const switchIdPrefix = useId();
  const { runtime, personalityAndMemory, controls } = about;

  const noneText = pick({ zh: '无', en: 'None' });

  const modelValue = runtime.harnessLabel
    ? `${runtime.modelLabel} · ${runtime.harnessLabel}`
    : runtime.modelLabel;

  const projectSummary =
    runtime.projectDirs.length === 0
      ? pick({ zh: '未绑定', en: 'Unbound' })
      : runtime.projectDirs.length === 1
        ? (runtime.projectDirs[0]?.name ?? '1')
        : `${runtime.projectDirs[0]?.name ?? ''} +${runtime.projectDirs.length - 1}`;

  const connectorSummary =
    runtime.connectors.length === 0
      ? noneText
      : runtime.connectors
          .map((connector) => connector.name)
          .join(pick({ zh: '、', en: ', ' }));

  const skillsSummary =
    runtime.skills.length === 0
      ? noneText
      : pick({
          zh: `${runtime.skills.length} 个`,
          en: `${runtime.skills.length}`,
        });

  const topicTypeLabel = (
    type: 'project' | 'feedback' | 'user' | 'reference',
  ): string => {
    switch (type) {
      case 'project':
        return pick({ zh: '项目', en: 'Project' });
      case 'feedback':
        return pick({ zh: '偏好', en: 'Feedback' });
      case 'user':
        return pick({ zh: '用户', en: 'User' });
      case 'reference':
        return pick({ zh: '参考', en: 'Reference' });
    }
  };

  const memoryCount = personalityAndMemory.memoryTopics.length;

  return (
    <div
      data-testid="bot-overview-about"
      className="grid grid-cols-1 gap-x-12 gap-y-6 md:grid-cols-2"
    >
      {/* 左栏：运行配置 + 连接与技能（零已废除的「工具」行） */}
      <div className="flex flex-col gap-6">
        <section className="flex flex-col gap-1">
          <h2 className="flex min-h-6 items-center px-2.5 text-xs font-medium text-muted-foreground">
            {pick({ zh: '运行配置', en: 'Runtime' })}
          </h2>

          <AboutKeyValueRow
            icon={<Cpu className="size-[15px]" />}
            label={pick({ zh: '模型', en: 'Model' })}
            value={modelValue}
            onClick={
              onOpenRuntimeSection
                ? () => {
                    onOpenRuntimeSection('model');
                  }
                : undefined
            }
          />

          {runtime.reasoningEffortLabel ? (
            <AboutKeyValueRow
              icon={<Gauge className="size-[15px]" />}
              label={pick({ zh: '思考深度', en: 'Reasoning effort' })}
              value={runtime.reasoningEffortLabel}
              onClick={
                onOpenRuntimeSection
                  ? () => {
                      onOpenRuntimeSection('reasoning');
                    }
                  : undefined
              }
            />
          ) : null}

          <AboutKeyValueRow
            icon={<Shield className="size-[15px]" />}
            label={pick({ zh: '权限档位', en: 'Permissions' })}
            value={runtime.permissionModeLabel}
            onClick={
              onOpenRuntimeSection
                ? () => {
                    onOpenRuntimeSection('permissions');
                  }
                : undefined
            }
          />

          {runtime.computerLabel ? (
            <AboutKeyValueRow
              icon={<Laptop className="size-[15px]" />}
              label={pick({ zh: '运行主机', en: 'Host' })}
              value={runtime.computerLabel}
              onClick={
                onOpenRuntimeSection
                  ? () => {
                      onOpenRuntimeSection('computer');
                    }
                  : undefined
              }
            />
          ) : null}

          <AboutKeyValueRow
            icon={<FolderGit2 className="size-[15px]" />}
            label={pick({ zh: '项目目录', en: 'Project directories' })}
            value={projectSummary}
            onClick={
              onOpenRuntimeSection
                ? () => {
                    onOpenRuntimeSection('projects');
                  }
                : undefined
            }
          />
        </section>

        <section className="flex flex-col gap-1">
          <h2 className="px-2.5 pb-1 text-xs font-medium text-muted-foreground">
            {pick({ zh: '连接与技能', en: 'Connectors & skills' })}
          </h2>

          <AboutKeyValueRow
            icon={<Plug className="size-[15px]" />}
            label={pick({ zh: '连接器', en: 'Connectors' })}
            value={connectorSummary}
            onClick={
              onOpenRuntimeSection
                ? () => {
                    onOpenRuntimeSection('connectors');
                  }
                : undefined
            }
          />

          <AboutKeyValueRow
            icon={<Sparkles className="size-[15px]" />}
            label={pick({ zh: '技能', en: 'Skills' })}
            value={skillsSummary}
            onClick={
              onOpenRuntimeSection
                ? () => {
                    onOpenRuntimeSection('skills');
                  }
                : undefined
            }
          />

          {runtime.whoCanAskLabel ? (
            <AboutKeyValueRow
              icon={<Users className="size-[15px]" />}
              label={pick({ zh: '谁能找它', en: 'Who can ask' })}
              value={runtime.whoCanAskLabel}
              onClick={
                onOpenRuntimeSection
                  ? () => {
                      onOpenRuntimeSection('who_can_ask');
                    }
                  : undefined
              }
            />
          ) : null}
        </section>
      </div>

      {/* 右栏：性格与记忆 + 启用/暂停与通知开关（零未实现假开关） */}
      <div className="flex flex-col gap-6">
        <section className="flex flex-col gap-1">
          <div className="flex min-h-6 items-center justify-between gap-2 px-2.5">
            <h2 className="text-xs font-medium text-muted-foreground">
              {pick({ zh: '性格与记忆', en: 'Soul & memory' })}
            </h2>
            {onTriggerMemoryTidy ? (
              <button
                type="button"
                data-testid="bot-overview-tidy-memory"
                disabled={Boolean(personalityAndMemory.tidyingMemory)}
                onClick={onTriggerMemoryTidy}
                className="ello-press inline-flex h-6 cursor-pointer items-center gap-1 rounded-[var(--radius-sm)] bg-paper px-2 text-xs font-medium text-foreground shadow-[var(--paper-lift)] transition-[background-color,opacity] duration-[120ms] ease-[var(--ease-out)] hover:bg-accent disabled:cursor-not-allowed disabled:opacity-60"
              >
                {personalityAndMemory.tidyingMemory ? (
                  <Loader2
                    aria-hidden="true"
                    className="size-3 animate-spin text-muted-foreground"
                  />
                ) : (
                  <Sparkles
                    aria-hidden="true"
                    className="size-3 text-muted-foreground"
                  />
                )}
                <span>
                  {personalityAndMemory.tidyingMemory
                    ? pick({ zh: '整理中…', en: 'Tidying…' })
                    : pick({ zh: '手动整理', en: 'Tidy memory' })}
                </span>
              </button>
            ) : null}
          </div>

          <AboutKeyValueRow
            icon={<Smile className="size-[15px]" />}
            label="SOUL.md"
            value={
              personalityAndMemory.soulSummary?.trim() ||
              pick({ zh: '性格设定', en: 'Personality' })
            }
            onClick={onOpenSoul}
          />

          {/* MEMORY.md 只读索引摘要卡 */}
          <div className="mt-1 rounded-[var(--radius-paper)] bg-paper px-3.5 py-3 shadow-[var(--paper-lift)]">
            <div className="flex items-center gap-2">
              <BookOpen
                aria-hidden="true"
                className="size-3.5 shrink-0 text-muted-foreground"
              />
              <span className="text-xs font-semibold text-foreground">
                MEMORY.md
              </span>
              <span className="rounded-[var(--radius-xs)] bg-paper-inset px-1.5 py-0.5 text-2xs font-medium text-muted-foreground">
                {pick({ zh: '只读索引', en: 'Read-only index' })}
              </span>
              {onOpenMemoryIndex ? (
                <button
                  type="button"
                  onClick={onOpenMemoryIndex}
                  className="ml-auto inline-flex cursor-pointer items-center gap-0.5 rounded-[var(--radius-xs)] px-1.5 py-0.5 text-xs text-muted-foreground transition-[background-color,color] duration-[120ms] ease-[var(--ease-out)] hover:bg-accent hover:text-foreground"
                >
                  <span>{pick({ zh: '查看', en: 'View' })}</span>
                  <ChevronRight aria-hidden="true" className="size-3" />
                </button>
              ) : null}
            </div>
            <p className="mt-1.5 line-clamp-3 text-xs leading-[1.55] text-muted-foreground">
              {personalityAndMemory.memoryIndexSummary?.trim() ||
                pick({
                  zh: '尚无索引摘要，触发手动整理后会自动汇总单篇记忆。',
                  en: 'No index summary yet. Run manual tidy to summarize memory topics.',
                })}
            </p>
            {personalityAndMemory.lastTidyAt ? (
              <p className="mt-1.5 text-2xs text-muted-foreground">
                {pick({ zh: '上次整理：', en: 'Last tidy: ' })}
                <RelativeTime
                  value={personalityAndMemory.lastTidyAt}
                  mode="ago"
                  now={now}
                />
              </p>
            ) : null}
          </div>

          {/* 单篇记忆列表 */}
          <div className="flex flex-col gap-0.5 pt-1">
            <div className="flex items-center justify-between px-2.5 pb-0.5">
              <span className="text-xs font-medium text-muted-foreground">
                {pick({
                  zh: `单篇记忆 (${memoryCount})`,
                  en: `Memory topics (${memoryCount})`,
                })}
              </span>
            </div>

            {memoryCount === 0 ? (
              <p className="px-2.5 py-2 text-xs text-muted-foreground">
                {pick({ zh: '还没有单篇记忆', en: 'No memory topics yet' })}
              </p>
            ) : (
              personalityAndMemory.memoryTopics.map((topic) => (
                <AboutMemoryTopicRow
                  key={topic.name}
                  topic={topic}
                  typeLabel={topicTypeLabel(topic.type)}
                  manualLabel={pick({ zh: '手动维护', en: 'Manual' })}
                  onOpen={onOpenMemoryTopic}
                />
              ))
            )}
          </div>
        </section>

        <section className="flex flex-col gap-1">
          <h2 className="flex items-center gap-1.5 px-2.5 pb-1 text-xs font-medium text-muted-foreground">
            <Bell aria-hidden="true" className="size-3" />
            <span>
              {pick({ zh: '启用与通知', en: 'Status & notifications' })}
            </span>
          </h2>

          <AboutSwitchRow
            id={`${switchIdPrefix}-enabled`}
            label={pick({ zh: '启用 Bot', en: 'Enable bot' })}
            checked={!controls.paused}
            onCheckedChange={
              onTogglePaused
                ? (nextEnabled) => {
                    onTogglePaused(!nextEnabled);
                  }
                : undefined
            }
          />

          <AboutSwitchRow
            id={`${switchIdPrefix}-notifications`}
            label={pick({ zh: '接收通知', en: 'Receive notifications' })}
            checked={!controls.notificationsMuted}
            onCheckedChange={
              onToggleNotificationsMuted
                ? (nextReceive) => {
                    onToggleNotificationsMuted(!nextReceive);
                  }
                : undefined
            }
          />
        </section>
      </div>
    </div>
  );
}
