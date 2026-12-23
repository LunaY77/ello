import { ArrowUpRight } from 'lucide-react';
import { useMemo } from 'react';

import {
  MAX_ATTENTION_SHORTCUTS,
  selectAttentionShortcuts,
  type AllBotsAttentionShortcut,
} from './all-bots-types';

import { BotAvatar } from '@/components/bot-avatar';
import { RelativeTime } from '@/components/time';
import { formatPureBotName } from '@/features/sessions';
import { useI18n } from '@/hooks/use-i18n';
import { cn } from '@/utils/cn';

export interface AttentionShortcutStripProps {
  /** 待人类拍板的快捷条目；为空时整块隐藏不渲染。 */
  readonly items: readonly AllBotsAttentionShortcut[];
  /** 可选服务端返回的全部待处理总数（超出 6 条时在标题右侧显示「查看全部 N 项 ↗」）。 */
  readonly totalAttentionCount?: number;
  /** 点击单张快捷卡直接打开该 `itemId` 对应的一叠（Deck）。 */
  readonly onOpenItem?: (itemId: string) => void;
  /** 点击「查看全部 N 项 ↗」跳转到任务页。 */
  readonly onOpenAllTasks?: () => void;
  /** 确定性基准时间（Storybook 与单测传入）。 */
  readonly now?: number;
  readonly className?: string;
}

/**
 * 「所有 Bot」画布顶部「等你处理」快捷区：
 * - 仅当存在待处理项时渲染，0 条时直接返回 `null` 整块隐藏；
 * - 严格以 `itemId` 为 React key，同一 Bot 存在多条待办时各自独立渲染零 key 冲突；
 * - 仅用于直达拍板（打开一叠），绝不将对应 Bot 从下方原分组中抽走；
 * - 严禁大面积琥珀铺底：单卡采用纯中性 `--paper` 底面 + `--paper-lift` 轻投影，
 *   暖琥珀色仅克制落在标题 6px 状态点、标题计数与副行等待时长文字上。
 */
export function AttentionShortcutStrip({
  items,
  totalAttentionCount,
  onOpenItem,
  onOpenAllTasks,
  now,
  className,
}: AttentionShortcutStripProps) {
  const { pick } = useI18n();

  const selection = useMemo(
    () =>
      selectAttentionShortcuts(
        items,
        totalAttentionCount,
        MAX_ATTENTION_SHORTCUTS,
      ),
    [items, totalAttentionCount],
  );

  if (selection.visibleItems.length === 0) {
    return null;
  }

  return (
    <section
      data-slot="attention-shortcut-strip"
      data-testid="all-bots-attention-strip"
      className={cn('flex flex-col gap-2', className)}
    >
      {/* 标题行：● 等你处理 N + 超出 6 条时右侧「查看全部 N 项 ↗」 */}
      <div className="flex items-center justify-between gap-3">
        <h2 className="flex items-center gap-1.5 text-xs font-semibold text-warning tabular-nums">
          <span
            aria-hidden="true"
            className="size-1.5 shrink-0 rounded-full bg-warning-dot"
          />
          <span>
            {pick({
              zh: `等你处理 ${selection.totalCount}`,
              en: `Needs you ${selection.totalCount}`,
            })}
          </span>
        </h2>

        {selection.hasOverflow ? (
          <button
            type="button"
            data-testid="all-bots-attention-view-all"
            onClick={() => {
              onOpenAllTasks?.();
            }}
            className="ello-press inline-flex h-6 shrink-0 cursor-pointer items-center gap-1 rounded-[var(--radius-sm)] px-1.5 text-xs font-medium text-muted-foreground tabular-nums transition-[background-color,color] duration-[120ms] ease-[var(--ease-out)] hover:bg-foreground/[0.06] hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring focus-visible:outline-none"
          >
            <span>
              {pick({
                zh: `查看全部 ${selection.totalCount} 项`,
                en: `View all ${selection.totalCount}`,
              })}
            </span>
            <ArrowUpRight aria-hidden="true" className="size-3.5 shrink-0" />
          </button>
        ) : null}
      </div>

      {/* 响应式快捷卡栅格（最多 6 张）；预留轻内距防止悬停浮起阴影与键盘焦点环被裁切 */}
      <div className="-m-1 grid grid-cols-[repeat(auto-fill,minmax(min(280px,100%),1fr))] gap-2.5 p-1">
        {selection.visibleItems.map((item) => {
          const pureBotName = formatPureBotName(item.botName, item.botId);
          const sessionTitle = item.sessionTitle?.trim() || null;

          return (
            <button
              key={item.itemId}
              type="button"
              data-slot="attention-shortcut-card"
              data-testid={`attention-shortcut-card-${item.itemId}`}
              data-bot-id={item.botId}
              onClick={() => {
                onOpenItem?.(item.itemId);
              }}
              className="group flex min-h-[62px] min-w-0 cursor-pointer items-center gap-2.5 rounded-[var(--radius-xl)] bg-paper px-3 py-2 text-left shadow-[var(--paper-lift)] transition-[transform,box-shadow] duration-[160ms] ease-[var(--ease-out)] focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-offset-2 focus-visible:ring-offset-floor focus-visible:outline-none pointer-hover:hover:-translate-y-0.5 pointer-hover:hover:shadow-[0_0_0_1px_var(--ring),var(--shadow-md)]"
            >
              <BotAvatar
                botId={item.botId}
                avatar={item.botAvatar}
                name={pureBotName}
                size="md"
                className="size-7 rounded-[var(--radius-sm)]"
              />

              <span className="min-w-0 flex-1">
                <span className="block truncate text-sm font-[550] text-foreground">
                  {item.title}
                </span>
                <span className="mt-0.5 flex min-w-0 items-center gap-1.5 text-xs text-muted-foreground">
                  <span className="max-w-[42%] shrink-0 truncate">
                    {pureBotName}
                  </span>
                  {sessionTitle ? (
                    <>
                      <span aria-hidden="true" className="shrink-0">
                        ·
                      </span>
                      <span className="min-w-0 shrink truncate">
                        {sessionTitle}
                      </span>
                    </>
                  ) : null}
                  <span aria-hidden="true" className="shrink-0">
                    ·
                  </span>
                  <RelativeTime
                    value={item.waitingSince}
                    mode="elapsed"
                    now={now}
                    className="shrink-0 font-medium text-warning tabular-nums"
                  />
                </span>
              </span>

              <ArrowUpRight
                aria-hidden="true"
                className="size-4 shrink-0 text-muted-foreground transition-[color,transform] duration-[120ms] ease-[var(--ease-out)] pointer-hover:group-hover:translate-x-0.5 pointer-hover:group-hover:-translate-y-0.5 pointer-hover:group-hover:text-foreground"
              />
            </button>
          );
        })}
      </div>
    </section>
  );
}
