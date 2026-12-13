import {
  ArrowLeft,
  BookMarked,
  BookOpen,
  ChevronRight,
  FileCode2,
  GitBranch,
  GitFork,
  ListChecks,
  MessageSquare,
  Minimize2,
  SearchCheck,
  Terminal,
} from 'lucide-react';
import {
  type MouseEvent,
  type ReactNode,
  type RefObject,
  useCallback,
  useEffect,
  useId,
  useLayoutEffect,
  useRef,
  useState,
} from 'react';

import {
  computeSuggestPlacement,
  SUGGEST_MAX_LIST_HEIGHT_PX,
  suggestOptionDomId,
} from './flyout-position';

import { BotAvatar } from '@/components/bot-avatar';
import { useI18n } from '@/hooks/use-i18n';
import type { Bot, HarnessId } from '@/lib/api';
import {
  fileBaseName,
  HARNESS_UI_META,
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
    case 'builtin':
      return 'composer.skillSourcePlugin';
  }
}

function commandIcon(command: string): ReactNode {
  if (command.startsWith('/skill:')) {
    return (
      <BookMarked aria-hidden className="size-3.5 text-muted-foreground" />
    );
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
  drillBot: Bot | null;
  /** 外层无 overflow 裁切的锚点容器引用（用于 ResizeObserver + 确定性翻转）。 */
  anchorRef?: RefObject<HTMLDivElement | null>;
  /** 可选强制方向（供 Storybook/测试验证）。 */
  placement?: 'top' | 'bottom';
  /** 与输入框 `aria-activedescendant` 对齐的 ID 前缀。 */
  optionIdPrefix?: string;
  onHover: (index: number) => void;
  onSelect: (item: ComposerSuggestItem) => void;
  onDrillBot: (bot: Bot) => void;
  onExitDrill: () => void;
}

/**
 * C15 全宽静默补全弹层（仅 `@` 与 `/`）：
 * - 全宽贴合 Composer 外壳，确定性翻转 + ResizeObserver `width === 0 || height === 0` 早退；
 * - `/` 零匹配静默关闭不弹空框；
 * - 95% 纯单色列表、`onMouseMove` 坐标差分防指针抢焦、`scrollIntoView({ block: 'nearest' })`；
 * - 条件底部描述条（仅高亮项携带描述时显示，零 `aria-live="polite"`，由 `aria-activedescendant` + `aria-describedby` 单次播报）。
 */
export function ComposerSuggestPopover({
  kind,
  engine,
  items,
  activeIndex,
  drillBot,
  anchorRef,
  placement: placementOverride,
  optionIdPrefix: optionIdPrefixProp,
  onHover,
  onSelect,
  onDrillBot,
  onExitDrill,
}: ComposerSuggestPopoverProps) {
  const { t } = useI18n();
  const autoId = useId();
  const optionIdPrefix = optionIdPrefixProp ?? `composer-suggest-${autoId}`;
  const descId = `${optionIdPrefix}-desc`;
  const harnessShort = HARNESS_UI_META[engine].short;

  const [measured, setMeasured] = useState<{
    placement: 'top' | 'bottom';
    maxHeight: number;
  }>({
    placement: placementOverride ?? 'top',
    maxHeight: SUGGEST_MAX_LIST_HEIGHT_PX,
  });

  const optionRefs = useRef<(HTMLButtonElement | null)[]>([]);
  const lastPointerRef = useRef<{ x: number; y: number } | null>(null);

  const measureAnchor = useCallback(() => {
    if (placementOverride) {
      setMeasured((prev) =>
        prev.placement === placementOverride
          ? prev
          : { ...prev, placement: placementOverride },
      );
      return;
    }
    const anchor = anchorRef?.current;
    if (!anchor) return;
    const rect = anchor.getBoundingClientRect();
    if (rect.width === 0 || rect.height === 0) return;
    const next = computeSuggestPlacement(
      rect.top,
      rect.bottom,
      window.innerHeight,
    );
    setMeasured((prev) =>
      prev.placement === next.placement && prev.maxHeight === next.maxHeight
        ? prev
        : next,
    );
  }, [anchorRef, placementOverride]);

  useLayoutEffect(() => {
    measureAnchor();
  }, [measureAnchor, items.length, kind]);

  useEffect(() => {
    const anchor = anchorRef?.current;
    let observer: ResizeObserver | null = null;
    if (anchor && typeof ResizeObserver !== 'undefined') {
      observer = new ResizeObserver((entries) => {
        const entry = entries[0];
        if (!entry) return;
        const { width, height } = entry.contentRect;
        if (width === 0 || height === 0) return;
        measureAnchor();
      });
      observer.observe(anchor);
    }
    const onResize = () => {
      measureAnchor();
    };
    window.addEventListener('resize', onResize);
    return () => {
      observer?.disconnect();
      window.removeEventListener('resize', onResize);
    };
  }, [anchorRef, measureAnchor]);

  useEffect(() => {
    const activeEl = optionRefs.current[activeIndex];
    if (activeEl && typeof activeEl.scrollIntoView === 'function') {
      activeEl.scrollIntoView({ block: 'nearest' });
    }
  }, [activeIndex, items.length]);

  const handleOptionMouseMove = useCallback(
    (idx: number, event: MouseEvent<HTMLButtonElement>) => {
      const prev = lastPointerRef.current;
      if (prev && prev.x === event.clientX && prev.y === event.clientY) {
        return;
      }
      lastPointerRef.current = { x: event.clientX, y: event.clientY };
      if (idx !== activeIndex) {
        onHover(idx);
      }
    },
    [activeIndex, onHover],
  );

  // `/` 零匹配静默不弹空框（杜绝 `/Users` 等路径输入视觉打扰）
  if (kind === 'slash' && items.length === 0) {
    return null;
  }

  const activeItem = items[activeIndex] ?? null;
  const activeDescription =
    activeItem?.kind === 'skill'
      ? activeItem.skill.description || activeItem.skill.summary
      : activeItem?.kind === 'command'
        ? activeItem.command.description
        : '';
  const activeSourcePath =
    activeItem?.kind === 'skill' ? activeItem.skill.sourcePath : undefined;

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
  const skillItems = items
    .map((item, idx) => ({ item, idx }))
    .filter(
      (entry) =>
        entry.item.kind === 'skill' ||
        (entry.item.kind === 'command' &&
          entry.item.command.source === 'skill_mirror'),
    );

  const listboxLabel =
    kind === 'slash'
      ? t('composer.slashCommands')
      : drillBot
        ? `${drillBot.name} ${t('composer.mentionChats')}`
        : t('composer.pickBot');

  const rowClass = (highlighted: boolean) =>
    cn(
      /* Owner 覆盖裁决 ②：@ / 补全列表选中态切换采用 180ms ease 柔和渐变 */
      'flex h-[34px] w-full items-center gap-2.5 rounded-[6px] border border-transparent px-2.5 text-left text-[12px] transition-[background-color,border-color,color] duration-[180ms] ease-[var(--ease-row)] focus-visible:ring-2 focus-visible:ring-ring focus-visible:outline-none focus-visible:ring-inset',
      highlighted
        ? 'bg-accent text-foreground'
        : 'text-foreground pointer-hover:hover:bg-accent/60',
    );

  const effectivePlacement = placementOverride ?? measured.placement;

  return (
    <div
      data-testid="composer-suggest-popover"
      data-placement={effectivePlacement}
      className={cn(
        'ello-enter-popover absolute -inset-x-px z-40 w-[calc(100%+2px)]',
        effectivePlacement === 'top' ? 'bottom-full mb-1' : 'top-full mt-1',
      )}
    >
      <div className="overflow-hidden rounded-[8px] border border-border bg-popover text-popover-foreground shadow-none">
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
              botId={drillBot.id}
              icon={drillBot.icon}
              color={drillBot.color}
              avatar={drillBot.avatar_ref}
              name={drillBot.name}
              size="xs"
            />
            <span className="font-sans text-sm font-medium text-foreground">
              {drillBot.name}
            </span>
            <span className="text-2xs text-muted-foreground">
              / {t('composer.mentionChats')}
            </span>
          </div>
        )}

        <div
          role="listbox"
          aria-label={listboxLabel}
          style={{ maxHeight: `${measured.maxHeight}px` }}
          className="overflow-y-auto p-1"
        >
          {items.length === 0 ? (
            <div
              role="presentation"
              className="px-2.5 py-2.5 text-xs text-muted-foreground"
            >
              {drillBot ? t('composer.noChatsForBot') : t('composer.noMatches')}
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
                    className="px-2 py-1 text-[11px] font-medium text-muted-foreground"
                  >
                    {t('composer.providerCommands', { harness: harnessShort })}
                  </div>
                  {commandItems.map(({ item, idx }) => {
                    if (item.kind !== 'command') return null;
                    const highlighted = idx === activeIndex;
                    return (
                      <button
                        key={item.id}
                        ref={(el) => {
                          optionRefs.current[idx] = el;
                        }}
                        id={suggestOptionDomId(optionIdPrefix, idx)}
                        type="button"
                        role="option"
                        aria-selected={highlighted}
                        aria-describedby={
                          highlighted && activeDescription ? descId : undefined
                        }
                        onMouseMove={(event) => {
                          handleOptionMouseMove(idx, event);
                        }}
                        onMouseDown={(event) => {
                          event.preventDefault();
                          onSelect(item);
                        }}
                        className={rowClass(highlighted)}
                      >
                        <span className="inline-flex shrink-0 text-muted-foreground">
                          {commandIcon(item.command.command)}
                        </span>
                        <span className="shrink-0 font-mono text-[12px] font-medium">
                          {item.command.command}
                        </span>
                        <span className="min-w-0 flex-1 truncate text-[12px] text-muted-foreground">
                          {item.command.description}
                        </span>
                      </button>
                    );
                  })}
                </div>
              )}

              {skillItems.length > 0 && (
                <div
                  role="group"
                  aria-label={t('composer.skillsHeading')}
                  className={cn(
                    commandItems.length > 0 &&
                      'mt-1 border-t border-border pt-1',
                  )}
                >
                  <div
                    role="presentation"
                    className="px-2 py-1 text-[11px] font-medium text-muted-foreground"
                  >
                    {t('composer.skillsHeading')}
                  </div>
                  {skillItems.map(({ item, idx }) => {
                    const skill =
                      item.kind === 'skill'
                        ? item.skill
                        : item.kind === 'command'
                          ? item.command.skill
                          : undefined;
                    if (!skill) return null;
                    const highlighted = idx === activeIndex;
                    return (
                      <button
                        key={item.id}
                        ref={(el) => {
                          optionRefs.current[idx] = el;
                        }}
                        id={suggestOptionDomId(optionIdPrefix, idx)}
                        type="button"
                        role="option"
                        aria-selected={highlighted}
                        aria-describedby={
                          highlighted && activeDescription ? descId : undefined
                        }
                        onMouseMove={(event) => {
                          handleOptionMouseMove(idx, event);
                        }}
                        onMouseDown={(event) => {
                          event.preventDefault();
                          onSelect(item);
                        }}
                        className={rowClass(highlighted)}
                      >
                        <BookMarked
                          aria-hidden
                          className="size-3.5 shrink-0 text-muted-foreground"
                        />
                        <span className="shrink-0 font-mono text-[12px] font-medium">
                          /{skill.name}
                        </span>
                        <span className="min-w-0 flex-1 truncate text-[12px] text-muted-foreground">
                          {skill.summary}
                        </span>
                        <span
                          data-testid="skill-source-label"
                          className="shrink-0 text-[11px] text-muted-foreground"
                        >
                          {t(skillSourceKey(skill.source))}
                        </span>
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
                    ref={(el) => {
                      optionRefs.current[idx] = el;
                    }}
                    id={suggestOptionDomId(optionIdPrefix, idx)}
                    type="button"
                    role="option"
                    aria-selected={highlighted}
                    onMouseMove={(event) => {
                      handleOptionMouseMove(idx, event);
                    }}
                    onMouseDown={(event) => {
                      event.preventDefault();
                      onSelect(item);
                    }}
                    className={rowClass(highlighted)}
                  >
                    <MessageSquare
                      aria-hidden
                      className="size-3.5 shrink-0 text-muted-foreground"
                    />
                    <span className="min-w-0 flex-1 truncate text-[12px] font-medium">
                      {item.chat.title}
                    </span>
                    {item.chat.branch && (
                      <span className="inline-flex shrink-0 items-center gap-1 font-mono text-[11px] text-muted-foreground">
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
                    className="px-2 py-1 text-[11px] font-medium text-muted-foreground"
                  >
                    {t('composer.mentionBots')}
                  </div>
                  {botItems.map(({ item, idx }) => {
                    if (item.kind !== 'bot') return null;
                    const highlighted = idx === activeIndex;
                    return (
                      <button
                        key={item.id}
                        ref={(el) => {
                          optionRefs.current[idx] = el;
                        }}
                        id={suggestOptionDomId(optionIdPrefix, idx)}
                        type="button"
                        role="option"
                        aria-selected={highlighted}
                        onMouseMove={(event) => {
                          handleOptionMouseMove(idx, event);
                        }}
                        onMouseDown={(event) => {
                          event.preventDefault();
                          onSelect(item);
                        }}
                        className={rowClass(highlighted)}
                      >
                        <BotAvatar
                          botId={item.bot.id}
                          icon={item.bot.icon}
                          color={item.bot.color}
                          avatar={item.bot.avatar_ref}
                          name={item.bot.name}
                          size="xs"
                        />
                        <span className="shrink-0 font-sans text-sm font-medium text-foreground">
                          {item.bot.name}
                        </span>
                        <span className="min-w-0 flex-1 truncate text-xs text-muted-foreground">
                          {item.bot.role}
                        </span>
                        <span
                          role="presentation"
                          data-testid={`mention-chats-drill-${item.bot.id}`}
                          title={t('composer.chatsDrillTitle')}
                          onMouseDown={(event) => {
                            event.preventDefault();
                            event.stopPropagation();
                            onDrillBot(item.bot);
                          }}
                          className="inline-flex h-6 shrink-0 cursor-pointer items-center gap-0.5 rounded-md px-1.5 text-[11px] font-medium text-muted-foreground transition-colors duration-[120ms] hover:bg-card hover:text-foreground"
                        >
                          <span>{t('composer.chatsDrillHint')}</span>
                          <ChevronRight aria-hidden className="size-3" />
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
                    className="px-2 py-1 text-[11px] font-medium text-muted-foreground"
                  >
                    {t('composer.mentionFiles')}
                  </div>
                  {fileItems.map(({ item, idx }) => {
                    if (item.kind !== 'file') return null;
                    const highlighted = idx === activeIndex;
                    return (
                      <button
                        key={item.id}
                        ref={(el) => {
                          optionRefs.current[idx] = el;
                        }}
                        id={suggestOptionDomId(optionIdPrefix, idx)}
                        type="button"
                        role="option"
                        aria-selected={highlighted}
                        onMouseMove={(event) => {
                          handleOptionMouseMove(idx, event);
                        }}
                        onMouseDown={(event) => {
                          event.preventDefault();
                          onSelect(item);
                        }}
                        className={rowClass(highlighted)}
                      >
                        <FileCode2
                          aria-hidden
                          className="size-3.5 shrink-0 text-muted-foreground"
                        />
                        <span className="shrink-0 font-mono text-[12px] font-medium">
                          {fileBaseName(item.path)}
                        </span>
                        <span className="min-w-0 flex-1 truncate font-mono text-[11px] text-muted-foreground">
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

        {/* 条件底部描述条：仅高亮项携带描述文案时渲染，零 aria-live="polite" 防重复播报 */}
        {activeDescription && (
          <div
            id={descId}
            data-testid="suggest-description-bar"
            className="border-t border-border bg-sidebar/60 px-2.5 py-1.5 text-[11px] text-muted-foreground"
          >
            <p className="line-clamp-2 leading-snug text-foreground/85">
              {activeDescription}
            </p>
            {activeSourcePath && (
              <p className="mt-0.5 truncate font-mono text-[10px] text-muted-foreground">
                {activeSourcePath}
              </p>
            )}
          </div>
        )}
      </div>
    </div>
  );
}
