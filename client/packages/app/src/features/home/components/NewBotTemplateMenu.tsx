import { Check, ChevronDown, LayoutTemplate, Plus } from 'lucide-react';

import { BOT_TEMPLATES, type BotTemplateKey } from '../model/bot-templates';

import {
  NEW_BOT_COPY,
  NEW_BOT_TEMPLATE_AVATARS,
  NEW_BOT_TEMPLATE_LABELS,
} from './new-bot-copy';

import { HarnessIcon, resolveBotAvatarSrc } from '@/components/bot-avatar';
import {
  Popover,
  PopoverContent,
  PopoverTrigger,
} from '@/components/ui/popover';
import { useI18n } from '@/hooks/use-i18n';
import { cn } from '@/utils/cn';

export interface NewBotTemplateMenuProps {
  template: BotTemplateKey;
  open: boolean;
  onOpenChange: (open: boolean) => void;
  onSelectTemplate: (key: BotTemplateKey) => void;
}

/**
 * `NewBotDialog v2.1` Zone 1 顶栏原地模板切换浮层：
 * - 空白态触发器显示「从模板开始 ⌄」，选中模板后显示 `[17px 头像 模板名 ⌄]`；
 * - 列表项严格为 `34px` 纯单行实体项（头像/虚线加号 + 模板名 + 官方 `<HarnessIcon />` + 选中勾），零灰色解释小字。
 */
export function NewBotTemplateMenu({
  template,
  open,
  onOpenChange,
  onSelectTemplate,
}: NewBotTemplateMenuProps) {
  const { pick } = useI18n();
  const isCustomTemplate = template !== 'blank';
  const activeAvatarSrc = isCustomTemplate
    ? resolveBotAvatarSrc(NEW_BOT_TEMPLATE_AVATARS[template])
    : null;

  return (
    <Popover open={open} onOpenChange={onOpenChange}>
      <PopoverTrigger asChild>
        <button
          type="button"
          data-testid="new-bot-template-trigger"
          aria-haspopup="listbox"
          aria-expanded={open}
          className={cn(
            'inline-flex h-7 items-center gap-1.5 rounded-[7px] border border-border bg-popover text-xs font-medium whitespace-nowrap transition-[background-color,border-color,color,transform] duration-[110ms] ease-[var(--ease-out)] outline-none focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-offset-1 active:scale-[0.97]',
            isCustomTemplate
              ? 'border-foreground/20 bg-accent/80 pr-2 pl-1.5 text-foreground pointer-hover:bg-accent'
              : 'px-2.5 text-muted-foreground pointer-hover:bg-accent/70 pointer-hover:text-foreground',
          )}
        >
          {isCustomTemplate && activeAvatarSrc ? (
            <img
              src={activeAvatarSrc}
              alt=""
              draggable={false}
              className="size-[17px] shrink-0 rounded-[5px] object-cover ring-1 ring-foreground/10 ring-inset"
            />
          ) : (
            <LayoutTemplate
              aria-hidden="true"
              className="size-[13px] shrink-0"
            />
          )}
          <span>
            {isCustomTemplate
              ? pick(NEW_BOT_TEMPLATE_LABELS[template])
              : pick(NEW_BOT_COPY.fromTemplate)}
          </span>
          <ChevronDown
            aria-hidden="true"
            className="size-3 shrink-0 text-muted-foreground opacity-80"
          />
        </button>
      </PopoverTrigger>
      <PopoverContent
        align="end"
        sideOffset={6}
        data-testid="new-bot-template-popover"
        className="w-[236px] origin-(--radix-popover-content-transform-origin) rounded-[10px] border-border bg-popover p-[5px] shadow-lg data-[state=closed]:duration-110 data-[state=closed]:ease-[var(--ease-out)] data-[state=closed]:zoom-out-[0.96] data-[state=open]:duration-150 data-[state=open]:ease-[var(--ease-out)] data-[state=open]:zoom-in-[0.96]"
      >
        <div
          role="listbox"
          aria-label={pick(NEW_BOT_COPY.fromTemplate)}
          className="flex flex-col gap-0.5"
        >
          {BOT_TEMPLATES.map((tpl, idx) => {
            const selected = template === tpl.key;
            const avatarSrc = resolveBotAvatarSrc(
              NEW_BOT_TEMPLATE_AVATARS[tpl.key],
            );
            return (
              <div key={tpl.key}>
                {idx === 1 && (
                  <div
                    role="separator"
                    className="mx-1 my-1 h-px bg-border/75"
                  />
                )}
                <button
                  type="button"
                  role="option"
                  aria-selected={selected}
                  data-template-key={tpl.key}
                  onClick={() => {
                    onSelectTemplate(tpl.key);
                    onOpenChange(false);
                  }}
                  className={cn(
                    'flex h-[34px] w-full items-center gap-2.5 rounded-[6px] px-2 text-left transition-colors duration-[90ms] outline-none focus-visible:bg-accent pointer-hover:bg-accent',
                    selected && 'bg-accent/80',
                  )}
                >
                  {tpl.key === 'blank' ? (
                    <span className="grid size-[22px] shrink-0 place-items-center rounded-[6px] border border-dashed border-foreground/25 bg-muted text-muted-foreground">
                      <Plus aria-hidden="true" className="size-3" />
                    </span>
                  ) : (
                    <img
                      src={avatarSrc ?? undefined}
                      alt=""
                      draggable={false}
                      className="size-[22px] shrink-0 rounded-[6px] object-cover ring-1 ring-foreground/10 ring-inset"
                    />
                  )}
                  <span className="min-w-0 flex-1 truncate text-[12.5px] font-medium text-foreground">
                    {pick(NEW_BOT_TEMPLATE_LABELS[tpl.key])}
                  </span>
                  <span className="inline-flex shrink-0 items-center gap-1.5 text-muted-foreground">
                    {tpl.key !== 'blank' && (
                      <HarnessIcon engine={tpl.engine} size={13} />
                    )}
                    {selected && (
                      <Check
                        aria-hidden="true"
                        className="size-3.5 text-foreground"
                      />
                    )}
                  </span>
                </button>
              </div>
            );
          })}
        </div>
      </PopoverContent>
    </Popover>
  );
}
