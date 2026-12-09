import { Check, ChevronDown } from 'lucide-react';
import {
  type KeyboardEvent,
  useEffect,
  useMemo,
  useRef,
  useState,
} from 'react';

import { BotAvatar } from '@/components/bot-avatar';
import { usePaneActive } from '@/components/layouts';
import {
  Popover,
  PopoverContent,
  PopoverTrigger,
} from '@/components/ui/popover';
import { useI18n } from '@/hooks/use-i18n';
import type { Bot } from '@/lib/api';
import type { GroupReplyPolicy } from '@/lib/composer';
import { getUiState } from '@/store/ui';
import { cn } from '@/utils/cn';

export interface GroupRepliesPopoverProps {
  members: readonly Bot[];
  value: GroupReplyPolicy;
  disabled?: boolean;
  onChange: (next: GroupReplyPolicy) => void;
  /** 仅用于 Storybook/测试默认展开选单。 */
  defaultOpen?: boolean;
}

function pureBotName(bot: Bot): string {
  return bot.display_name.trim() || bot.handle;
}

function isSamePolicy(a: GroupReplyPolicy, b: GroupReplyPolicy): boolean {
  if (a.kind !== b.kind) return false;
  if (a.kind === 'bot' && b.kind === 'bot') return a.botId === b.botId;
  return true;
}

/**
 * 群聊专属 Replies 回复路由选择器（1:1 对标 Orca 群聊 Composer）：
 * - 位于 `+` 附件钮右侧，仅群聊模式展示；
 * - 95% 中性单色 Popover：标题 `Who answers your messages` → 可滚动成员列表（18px 头像 + 纯名无 `@` + 选中打勾 `✓`）→ 分割线 → `All bots` → `Only when mentioned`。
 */
export function GroupRepliesPopover({
  members,
  value,
  disabled = false,
  onChange,
  defaultOpen = false,
}: GroupRepliesPopoverProps) {
  const { t } = useI18n();
  const paneActive = usePaneActive();
  const [open, setOpen] = useState(defaultOpen);
  const triggerRef = useRef<HTMLButtonElement>(null);
  const itemRefs = useRef<(HTMLButtonElement | null)[]>([]);

  // 展开时对称递增 nativeBrowserOccludedCount，避让右侧 Electron 原生 WebContentsView
  useEffect(() => {
    if (!open) return;
    getUiState().pushNativeBrowserOcclusion();
    return () => {
      getUiState().popNativeBrowserOcclusion();
    };
  }, [open]);

  // 切页失活自动收起
  useEffect(() => {
    if (!paneActive) {
      setOpen(false);
    }
  }, [paneActive]);

  const effectiveValue = useMemo<GroupReplyPolicy>(() => {
    if (value.kind === 'bot') {
      const exists = members.some((m) => m.id === value.botId);
      if (exists) return value;
      const fallback = members[0];
      return fallback
        ? { kind: 'bot', botId: fallback.id }
        : { kind: 'mentioned_only' };
    }
    return value;
  }, [members, value]);

  const activeTargetLabel = useMemo(() => {
    if (effectiveValue.kind === 'all') return t('group.repliesAllBots');
    if (effectiveValue.kind === 'mentioned_only') {
      return t('group.repliesMentionedOnly');
    }
    const found = members.find((m) => m.id === effectiveValue.botId);
    return found ? pureBotName(found) : t('group.repliesMentionedOnly');
  }, [effectiveValue, members, t]);

  const allOptions = useMemo<GroupReplyPolicy[]>(
    () => [
      ...members.map((m) => ({ kind: 'bot' as const, botId: m.id })),
      { kind: 'all' as const },
      { kind: 'mentioned_only' as const },
    ],
    [members],
  );

  const focusItemAt = (index: number) => {
    const count = allOptions.length;
    if (count === 0) return;
    const normalized = ((index % count) + count) % count;
    const target = itemRefs.current[normalized];
    if (target && typeof target.scrollIntoView === 'function') {
      target.scrollIntoView({ block: 'nearest' });
    }
    target?.focus();
  };

  const selectPolicy = (next: GroupReplyPolicy) => {
    if (!isSamePolicy(next, effectiveValue)) {
      onChange(next);
    }
    setOpen(false);
    triggerRef.current?.focus();
  };

  const handleMenuKeyDown = (event: KeyboardEvent<HTMLDivElement>) => {
    const activeEl = document.activeElement;
    const currentIdx = itemRefs.current.findIndex((el) => el === activeEl);

    if (event.key === 'ArrowDown') {
      event.preventDefault();
      focusItemAt(currentIdx < 0 ? 0 : currentIdx + 1);
      return;
    }
    if (event.key === 'ArrowUp') {
      event.preventDefault();
      focusItemAt(currentIdx < 0 ? allOptions.length - 1 : currentIdx - 1);
      return;
    }
    if (event.key === 'Home') {
      event.preventDefault();
      focusItemAt(0);
      return;
    }
    if (event.key === 'End') {
      event.preventDefault();
      focusItemAt(allOptions.length - 1);
      return;
    }
    if (event.key === 'Escape') {
      event.preventDefault();
      setOpen(false);
      triggerRef.current?.focus();
    }
  };

  const allBotsIdx = members.length;
  const mentionedOnlyIdx = members.length + 1;

  return (
    <Popover open={open} onOpenChange={setOpen}>
      <PopoverTrigger asChild>
        <button
          ref={triggerRef}
          type="button"
          disabled={disabled}
          aria-haspopup="menu"
          aria-expanded={open}
          aria-label={t('group.repliesTriggerLabel', {
            target: activeTargetLabel,
          })}
          data-testid="group-replies-trigger"
          data-reply-policy={
            effectiveValue.kind === 'bot'
              ? `bot:${effectiveValue.botId}`
              : effectiveValue.kind
          }
          className={cn(
            'ello-composer-replies-trigger inline-flex h-7 max-w-[200px] min-w-0 shrink items-center gap-1 overflow-hidden rounded-md px-2 text-xs transition-colors duration-[120ms] hover:bg-accent focus-visible:outline-2 focus-visible:outline-ring disabled:pointer-events-none disabled:opacity-50',
            open ? 'bg-accent text-foreground' : 'text-foreground',
          )}
        >
          <span className="ello-composer-replies-prefix shrink-0 text-muted-foreground">
            {t('group.repliesPrefix')}
          </span>
          <span className="min-w-0 flex-1 truncate text-left font-medium text-foreground">
            {activeTargetLabel}
          </span>
          <ChevronDown
            aria-hidden
            className="size-3 shrink-0 text-muted-foreground"
          />
        </button>
      </PopoverTrigger>

      <PopoverContent
        side="top"
        align="start"
        sideOffset={8}
        collisionPadding={8}
        onOpenAutoFocus={(event) => {
          event.preventDefault();
          const activeIndex = allOptions.findIndex((opt) =>
            isSamePolicy(opt, effectiveValue),
          );
          focusItemAt(activeIndex >= 0 ? activeIndex : 0);
        }}
        className="w-[236px] max-w-[calc(100vw-16px)] rounded-[8px] border border-border bg-popover p-1.5 text-popover-foreground shadow-none"
      >
        <div
          role="menu"
          aria-label={t('group.repliesHeading')}
          data-testid="group-replies-menu"
          onKeyDown={handleMenuKeyDown}
          className="flex flex-col"
        >
          <div className="px-2.5 pt-1 pb-1.5 text-xs font-medium text-muted-foreground">
            {t('group.repliesHeading')}
          </div>

          {members.length > 0 && (
            <>
              <div className="flex max-h-[240px] flex-col gap-0.5 overflow-y-auto overscroll-contain">
                {members.map((member, idx) => {
                  const displayName = pureBotName(member);
                  const checked =
                    effectiveValue.kind === 'bot' &&
                    effectiveValue.botId === member.id;
                  return (
                    <button
                      key={member.id}
                      ref={(el) => {
                        itemRefs.current[idx] = el;
                      }}
                      type="button"
                      role="menuitemradio"
                      aria-checked={checked}
                      data-reply-option={`bot:${member.id}`}
                      onClick={() => {
                        selectPolicy({ kind: 'bot', botId: member.id });
                      }}
                      className="flex w-full items-center gap-2 rounded-[6px] px-2.5 py-1.5 text-left text-[13px] font-medium text-foreground transition-colors duration-[120ms] hover:bg-accent focus-visible:bg-accent focus-visible:ring-2 focus-visible:ring-ring focus-visible:outline-none focus-visible:ring-inset"
                    >
                      <BotAvatar
                        icon={member.icon}
                        color={member.color}
                        avatar={member.avatar_ref}
                        name={displayName}
                        size="xs"
                        className="size-[18px] shrink-0 rounded-full"
                      />
                      <span className="min-w-0 flex-1 truncate">
                        {displayName}
                      </span>
                      {checked && (
                        <Check
                          aria-hidden
                          className="size-3.5 shrink-0 text-foreground"
                        />
                      )}
                    </button>
                  );
                })}
              </div>

              <div role="separator" className="my-1 border-t border-border" />
            </>
          )}

          <div className="flex flex-col gap-0.5">
            <button
              ref={(el) => {
                itemRefs.current[allBotsIdx] = el;
              }}
              type="button"
              role="menuitemradio"
              aria-checked={effectiveValue.kind === 'all'}
              data-reply-option="all"
              onClick={() => {
                selectPolicy({ kind: 'all' });
              }}
              className="flex w-full items-center justify-between gap-2 rounded-[6px] px-2.5 py-1.5 text-left text-[13px] font-medium text-foreground transition-colors duration-[120ms] hover:bg-accent focus-visible:bg-accent focus-visible:ring-2 focus-visible:ring-ring focus-visible:outline-none focus-visible:ring-inset"
            >
              <span className="min-w-0 flex-1 truncate">
                {t('group.repliesAllBots')}
              </span>
              {effectiveValue.kind === 'all' && (
                <Check
                  aria-hidden
                  className="size-3.5 shrink-0 text-foreground"
                />
              )}
            </button>

            <button
              ref={(el) => {
                itemRefs.current[mentionedOnlyIdx] = el;
              }}
              type="button"
              role="menuitemradio"
              aria-checked={effectiveValue.kind === 'mentioned_only'}
              data-reply-option="mentioned_only"
              onClick={() => {
                selectPolicy({ kind: 'mentioned_only' });
              }}
              className="flex w-full items-center justify-between gap-2 rounded-[6px] px-2.5 py-1.5 text-left text-[13px] font-medium text-foreground transition-colors duration-[120ms] hover:bg-accent focus-visible:bg-accent focus-visible:ring-2 focus-visible:ring-ring focus-visible:outline-none focus-visible:ring-inset"
            >
              <span className="min-w-0 flex-1 truncate">
                {t('group.repliesMentionedOnly')}
              </span>
              {effectiveValue.kind === 'mentioned_only' && (
                <Check
                  aria-hidden
                  className="size-3.5 shrink-0 text-foreground"
                />
              )}
            </button>
          </div>
        </div>
      </PopoverContent>
    </Popover>
  );
}
