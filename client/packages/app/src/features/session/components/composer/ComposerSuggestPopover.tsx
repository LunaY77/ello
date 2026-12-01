import {
  ArrowLeft,
  BookMarked,
  BookOpen,
  ChevronRight,
  FileCode2,
  GitBranch,
  GitCompareArrows,
  GitFork,
  ListChecks,
  MessageSquare,
  Minimize2,
  SearchCheck,
  Terminal,
} from 'lucide-react';
import type { ReactNode } from 'react';

import { BotAvatar } from '@/components/bot-avatar';
import { useI18n } from '@/hooks/use-i18n';
import type { HarnessId, WorkbenchBot } from '@/lib/api';
import {
  DEFAULT_HARNESS_CAPABILITIES,
  fileBaseName,
  type ComposerSuggestItem,
  type ComposerTriggerKind,
  type SkillSource,
} from '@/lib/composer';
import type { MessageKey } from '@/lib/i18n';
import { cn } from '@/utils/cn';

function skillSourceKey(source: SkillSource): MessageKey {
  switch (source) {
    case 'project':
      return 'composer.skillSourceProject';
    case 'personal':
      return 'composer.skillSourcePersonal';
    case 'bot':
      return 'composer.skillSourceBot';
    case 'plugin':
      return 'composer.skillSourcePlugin';
  }
}

function skillSourceBadgeClass(source: SkillSource): string {
  switch (source) {
    case 'project':
      return 'border-primary/25 bg-primary/10 text-primary';
    case 'personal':
      return 'border-success/25 bg-success/10 text-success';
    case 'bot':
      return 'border-running/30 bg-running/10 text-foreground';
    case 'plugin':
      return 'border-border bg-secondary text-muted-foreground';
  }
}

function commandIcon(command: string): ReactNode {
  if (command.startsWith('/skill:')) {
    return <BookMarked aria-hidden className="size-3.5 text-success" />;
  }
  switch (command) {
    case '/compact':
    case '/autocompact':
      return <Minimize2 aria-hidden className="size-3.5" />;
    case '/review':
    case '/security-review':
      return <SearchCheck aria-hidden className="size-3.5" />;
    case '/plan':
    case '/goal':
      return <ListChecks aria-hidden className="size-3.5" />;
    case '/btw':
    case '/side':
    case '/fork':
      return <GitFork aria-hidden className="size-3.5" />;
    case '/diff':
      return <GitCompareArrows aria-hidden className="size-3.5" />;
    case '/soul':
    case '/memory':
      return <BookOpen aria-hidden className="size-3.5" />;
    default:
      return <Terminal aria-hidden className="size-3.5" />;
  }
}

export interface ComposerSuggestPopoverProps {
  kind: ComposerTriggerKind;
  engine: HarnessId;
  items: readonly ComposerSuggestItem[];
  activeIndex: number;
  drillBot: WorkbenchBot | null;
  placement?: 'top' | 'bottom';
  onHover: (index: number) => void;
  onSelect: (item: ComposerSuggestItem) => void;
  onDrillBot: (bot: WorkbenchBot) => void;
  onExitDrill: () => void;
}

/**
 * 三触发器补全弹层（`@` Bots+Chats>/Files、`$` Skills+上方完整描述浮卡、`/` Harness 动态指令+/skill: 镜像）。
 */
export function ComposerSuggestPopover({
  kind,
  engine,
  items,
  activeIndex,
  drillBot,
  placement = 'top',
  onHover,
  onSelect,
  onDrillBot,
  onExitDrill,
}: ComposerSuggestPopoverProps) {
  const { t, pick } = useI18n();
  const harnessShort = DEFAULT_HARNESS_CAPABILITIES[engine].short;

  const activeItem = items[activeIndex] ?? null;
  const activeSkill =
    kind === 'skill' && activeItem?.kind === 'skill' ? activeItem.skill : null;
  const activeBotItem =
    kind === 'mention' && !drillBot && activeItem?.kind === 'bot'
      ? activeItem
      : null;

  const botItems = items
    .map((item, idx) => ({ item, idx }))
    .filter((entry) => entry.item.kind === 'bot');
  const fileItems = items
    .map((item, idx) => ({ item, idx }))
    .filter((entry) => entry.item.kind === 'file');
  const chatItems = items
    .map((item, idx) => ({ item, idx }))
    .filter((entry) => entry.item.kind === 'chat');
  const commandItems = items
    .map((item, idx) => ({ item, idx }))
    .filter(
      (entry) =>
        entry.item.kind === 'command' &&
        entry.item.command.source !== 'skill_mirror',
    );
  const mirrorItems = items
    .map((item, idx) => ({ item, idx }))
    .filter(
      (entry) =>
        entry.item.kind === 'command' &&
        entry.item.command.source === 'skill_mirror',
    );

  const listboxLabel =
    kind === 'slash'
      ? t('composer.slashCommands')
      : kind === 'skill'
        ? t('composer.skillsHeading')
        : drillBot
          ? `${drillBot.id} ${t('composer.mentionChats')}`
          : t('composer.pickBot');

  return (
    <div
      className={cn(
        'absolute left-3 z-40 flex w-[360px] max-w-[calc(100%-24px)] flex-col gap-1.5',
        placement === 'top' ? 'bottom-full mb-2' : 'top-full mt-1.5',
      )}
    >
      {/* `$` Skills 导航时在列表正上方独立浮出完整多行描述卡 + 来源标 */}
      {activeSkill && (
        <div
          data-testid="skill-description-card"
          aria-live="polite"
          className="rounded-xl border border-border bg-popover px-3 py-2.5 text-popover-foreground shadow-lg"
        >
          <div className="flex items-center justify-between gap-2">
            <span className="truncate font-mono text-xs font-semibold text-foreground">
              ${activeSkill.name}
            </span>
            <span
              data-testid="skill-source-badge"
              className={cn(
                'shrink-0 rounded-sm border px-1.5 py-0.5 text-2xs leading-none font-medium',
                skillSourceBadgeClass(activeSkill.source),
              )}
            >
              {t(skillSourceKey(activeSkill.source))}
            </span>
          </div>
          <p className="mt-1.5 text-xs leading-relaxed whitespace-normal text-foreground/90">
            {pick(activeSkill.description)}
          </p>
          {activeSkill.sourcePath && (
            <p className="mt-1.5 truncate font-mono text-2xs text-muted-foreground">
              {activeSkill.sourcePath}
            </p>
          )}
        </div>
      )}

      <div className="overflow-hidden rounded-xl border border-border bg-popover text-popover-foreground shadow-lg">
        {drillBot && kind === 'mention' && (
          <div className="flex items-center gap-1.5 border-b border-border px-2 py-1.5">
            <button
              type="button"
              aria-label={t('composer.backToMentions')}
              onMouseDown={(event) => {
                event.preventDefault();
                onExitDrill();
              }}
              className="inline-flex size-6 shrink-0 items-center justify-center rounded-md text-muted-foreground transition-colors duration-[120ms] hover:bg-accent hover:text-foreground focus-visible:outline-2 focus-visible:outline-ring"
            >
              <ArrowLeft aria-hidden className="size-3.5" />
            </button>
            <BotAvatar
              icon={drillBot.icon}
              color={drillBot.color}
              avatar={drillBot.avatar}
              size="xs"
            />
            <span className="font-mono text-xs font-medium text-foreground">
              @{drillBot.id}
            </span>
            <span className="text-2xs text-muted-foreground">
              / {t('composer.mentionChats')}
            </span>
          </div>
        )}

        <div
          role="listbox"
          aria-label={listboxLabel}
          className="max-h-72 overflow-y-auto p-1"
        >
          {items.length === 0 ? (
            <div
              role="presentation"
              className="px-2.5 py-2.5 text-xs text-muted-foreground"
            >
              {drillBot ? t('composer.noChatsForBot') : t('composer.noMatches')}
            </div>
          ) : kind === 'skill' ? (
            <div role="group" aria-label={t('composer.skillsHeading')}>
              <div
                role="presentation"
                className="px-2 py-1 text-2xs font-medium text-muted-foreground"
              >
                {t('composer.skillsHeading')}
              </div>
              {items.map((item, idx) => {
                if (item.kind !== 'skill') return null;
                const highlighted = idx === activeIndex;
                return (
                  <button
                    key={item.id}
                    type="button"
                    role="option"
                    aria-selected={highlighted}
                    onMouseEnter={() => {
                      onHover(idx);
                    }}
                    onMouseDown={(event) => {
                      event.preventDefault();
                      onSelect(item);
                    }}
                    className={cn(
                      'flex w-full items-center gap-2 rounded-lg px-2 py-1.5 text-left text-sm transition-colors duration-[120ms] focus-visible:ring-2 focus-visible:ring-ring focus-visible:outline-none focus-visible:ring-inset',
                      highlighted
                        ? 'bg-accent text-accent-foreground'
                        : 'hover:bg-accent/60',
                    )}
                  >
                    <BookMarked
                      aria-hidden
                      className="size-3.5 shrink-0 text-success"
                    />
                    <span className="shrink-0 font-mono text-xs font-medium">
                      ${item.skill.name}
                    </span>
                    <span className="min-w-0 flex-1 truncate text-xs text-muted-foreground">
                      {pick(item.skill.summary)}
                    </span>
                    <span
                      className={cn(
                        'shrink-0 rounded-sm border px-1.5 py-0.5 text-2xs leading-none font-medium',
                        skillSourceBadgeClass(item.skill.source),
                      )}
                    >
                      {t(skillSourceKey(item.skill.source))}
                    </span>
                  </button>
                );
              })}
            </div>
          ) : kind === 'slash' ? (
            <>
              {commandItems.length > 0 && (
                <div
                  role="group"
                  aria-label={t('composer.providerCommands', {
                    harness: harnessShort,
                  })}
                >
                  <div
                    role="presentation"
                    className="px-2 py-1 text-2xs font-medium text-muted-foreground"
                  >
                    {t('composer.providerCommands', { harness: harnessShort })}
                  </div>
                  {commandItems.map(({ item, idx }) => {
                    if (item.kind !== 'command') return null;
                    const highlighted = idx === activeIndex;
                    return (
                      <button
                        key={item.id}
                        type="button"
                        role="option"
                        aria-selected={highlighted}
                        onMouseEnter={() => {
                          onHover(idx);
                        }}
                        onMouseDown={(event) => {
                          event.preventDefault();
                          onSelect(item);
                        }}
                        className={cn(
                          'flex w-full items-center gap-2.5 rounded-lg px-2 py-1.5 text-left text-sm transition-colors duration-[120ms] focus-visible:ring-2 focus-visible:ring-ring focus-visible:outline-none focus-visible:ring-inset',
                          highlighted
                            ? 'bg-accent text-accent-foreground'
                            : 'hover:bg-accent/60',
                        )}
                      >
                        <span className="inline-flex shrink-0 text-muted-foreground">
                          {commandIcon(item.command.command)}
                        </span>
                        <span className="shrink-0 font-mono text-xs font-medium">
                          {item.command.command}
                        </span>
                        <span className="min-w-0 flex-1 truncate text-xs text-muted-foreground">
                          {pick(item.command.description)}
                        </span>
                      </button>
                    );
                  })}
                </div>
              )}

              {mirrorItems.length > 0 && (
                <div
                  role="group"
                  aria-label={t('composer.skillMirrors')}
                  className={cn(
                    commandItems.length > 0 &&
                      'mt-1 border-t border-border pt-1',
                  )}
                >
                  <div
                    role="presentation"
                    className="px-2 py-1 text-2xs font-medium text-muted-foreground"
                  >
                    {t('composer.skillMirrors')}
                  </div>
                  {mirrorItems.map(({ item, idx }) => {
                    if (item.kind !== 'command') return null;
                    const highlighted = idx === activeIndex;
                    const skillSource = item.command.skill?.source;
                    return (
                      <button
                        key={item.id}
                        type="button"
                        role="option"
                        aria-selected={highlighted}
                        onMouseEnter={() => {
                          onHover(idx);
                        }}
                        onMouseDown={(event) => {
                          event.preventDefault();
                          onSelect(item);
                        }}
                        className={cn(
                          'flex w-full items-center gap-2 rounded-lg px-2 py-1.5 text-left text-sm transition-colors duration-[120ms] focus-visible:ring-2 focus-visible:ring-ring focus-visible:outline-none focus-visible:ring-inset',
                          highlighted
                            ? 'bg-accent text-accent-foreground'
                            : 'hover:bg-accent/60',
                        )}
                      >
                        <span className="inline-flex shrink-0">
                          {commandIcon(item.command.command)}
                        </span>
                        <span className="shrink-0 font-mono text-xs font-medium">
                          {item.command.command}
                        </span>
                        <span className="min-w-0 flex-1 truncate text-xs text-muted-foreground">
                          {pick(item.command.description)}
                        </span>
                        {skillSource && (
                          <span
                            className={cn(
                              'shrink-0 rounded-sm border px-1.5 py-0.5 text-2xs leading-none font-medium',
                              skillSourceBadgeClass(skillSource),
                            )}
                          >
                            {t(skillSourceKey(skillSource))}
                          </span>
                        )}
                      </button>
                    );
                  })}
                </div>
              )}
            </>
          ) : drillBot ? (
            <div role="group" aria-label={t('composer.mentionChats')}>
              {chatItems.map(({ item, idx }) => {
                if (item.kind !== 'chat') return null;
                const highlighted = idx === activeIndex;
                return (
                  <button
                    key={item.id}
                    type="button"
                    role="option"
                    aria-selected={highlighted}
                    onMouseEnter={() => {
                      onHover(idx);
                    }}
                    onMouseDown={(event) => {
                      event.preventDefault();
                      onSelect(item);
                    }}
                    className={cn(
                      'flex w-full items-center gap-2 rounded-lg px-2 py-1.5 text-left text-sm transition-colors duration-[120ms] focus-visible:ring-2 focus-visible:ring-ring focus-visible:outline-none focus-visible:ring-inset',
                      highlighted
                        ? 'bg-accent text-accent-foreground'
                        : 'hover:bg-accent/60',
                    )}
                  >
                    <MessageSquare
                      aria-hidden
                      className="size-3.5 shrink-0 text-muted-foreground"
                    />
                    <span className="min-w-0 flex-1 truncate text-xs font-medium">
                      {item.chat.title}
                    </span>
                    {item.chat.branch && (
                      <span className="inline-flex shrink-0 items-center gap-1 font-mono text-2xs text-muted-foreground">
                        <GitBranch aria-hidden className="size-3" />
                        {item.chat.branch}
                      </span>
                    )}
                  </button>
                );
              })}
            </div>
          ) : (
            <>
              {botItems.length > 0 && (
                <div role="group" aria-label={t('composer.mentionBots')}>
                  <div
                    role="presentation"
                    className="px-2 py-1 text-2xs font-medium text-muted-foreground"
                  >
                    {t('composer.mentionBots')}
                  </div>
                  {botItems.map(({ item, idx }) => {
                    if (item.kind !== 'bot') return null;
                    const highlighted = idx === activeIndex;
                    return (
                      <button
                        key={item.id}
                        type="button"
                        role="option"
                        aria-selected={highlighted}
                        onMouseEnter={() => {
                          onHover(idx);
                        }}
                        onMouseDown={(event) => {
                          event.preventDefault();
                          onSelect(item);
                        }}
                        className={cn(
                          'flex w-full items-center gap-2 rounded-lg px-2 py-1.5 text-left text-sm transition-colors duration-[120ms] focus-visible:ring-2 focus-visible:ring-ring focus-visible:outline-none focus-visible:ring-inset',
                          highlighted
                            ? 'bg-accent text-accent-foreground'
                            : 'hover:bg-accent/60',
                        )}
                      >
                        <BotAvatar
                          icon={item.bot.icon}
                          color={item.bot.color}
                          avatar={item.bot.avatar}
                          size="sm"
                        />
                        <span className="shrink-0 font-mono text-xs font-medium">
                          @{item.bot.id}
                        </span>
                        <span className="min-w-0 flex-1 truncate text-xs text-muted-foreground">
                          {pick(item.bot.role)}
                        </span>
                        <span
                          aria-hidden
                          className="inline-flex shrink-0 items-center gap-0.5 text-2xs text-muted-foreground"
                        >
                          {t('composer.chatsDrillHint')}
                          <ChevronRight className="size-3" />
                        </span>
                      </button>
                    );
                  })}
                </div>
              )}

              {fileItems.length > 0 && (
                <div
                  role="group"
                  aria-label={t('composer.mentionFiles')}
                  className={cn(
                    botItems.length > 0 && 'mt-1 border-t border-border pt-1',
                  )}
                >
                  <div
                    role="presentation"
                    className="px-2 py-1 text-2xs font-medium text-muted-foreground"
                  >
                    {t('composer.mentionFiles')}
                  </div>
                  {fileItems.map(({ item, idx }) => {
                    if (item.kind !== 'file') return null;
                    const highlighted = idx === activeIndex;
                    return (
                      <button
                        key={item.id}
                        type="button"
                        role="option"
                        aria-selected={highlighted}
                        onMouseEnter={() => {
                          onHover(idx);
                        }}
                        onMouseDown={(event) => {
                          event.preventDefault();
                          onSelect(item);
                        }}
                        className={cn(
                          'flex w-full items-center gap-2 rounded-lg px-2 py-1.5 text-left text-sm transition-colors duration-[120ms] focus-visible:ring-2 focus-visible:ring-ring focus-visible:outline-none focus-visible:ring-inset',
                          highlighted
                            ? 'bg-accent text-accent-foreground'
                            : 'hover:bg-accent/60',
                        )}
                      >
                        <FileCode2
                          aria-hidden
                          className="size-3.5 shrink-0 text-muted-foreground"
                        />
                        <span className="shrink-0 font-mono text-xs font-medium">
                          {fileBaseName(item.path)}
                        </span>
                        <span className="min-w-0 flex-1 truncate font-mono text-2xs text-muted-foreground">
                          {item.path}
                        </span>
                      </button>
                    );
                  })}
                </div>
              )}
            </>
          )}
        </div>

        {/* Bot 二级 Chats > 钻取按钮（位于 listbox 外部，确保严格无障碍合规） */}
        {activeBotItem && (
          <div className="flex items-center justify-between gap-2 border-t border-border bg-muted/40 px-2.5 py-1.5">
            <span className="truncate text-2xs text-muted-foreground">
              @{activeBotItem.bot.id}
            </span>
            <button
              type="button"
              data-testid="mention-chats-drill"
              onMouseDown={(event) => {
                event.preventDefault();
                onDrillBot(activeBotItem.bot);
              }}
              className="inline-flex h-6 shrink-0 items-center gap-1 rounded-md border border-border bg-card px-2 text-2xs font-medium text-foreground transition-colors duration-[120ms] hover:bg-accent focus-visible:outline-2 focus-visible:outline-ring"
            >
              <MessageSquare aria-hidden className="size-3" />
              <span>{t('composer.chatsDrillHint')}</span>
              <ChevronRight aria-hidden className="size-3" />
            </button>
          </div>
        )}
      </div>
    </div>
  );
}
