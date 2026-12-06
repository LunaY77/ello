import { FilePenLine, Hand, ShieldAlert, ShieldCheck } from 'lucide-react';
import {
  type KeyboardEvent,
  type ReactNode,
  useEffect,
  useRef,
  useState,
} from 'react';

import { usePaneActive } from '@/components/layouts';
import {
  Popover,
  PopoverContent,
  PopoverTrigger,
} from '@/components/ui/popover';
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip';
import { useI18n } from '@/hooks/use-i18n';
import {
  COMPOSER_PERMISSION_SPECS,
  getPermissionSpec,
  type ComposerPermissionMode,
} from '@/lib/composer';
import { cn } from '@/utils/cn';

function permissionIcon(
  mode: ComposerPermissionMode,
  sizeClass = 'size-4',
): ReactNode {
  switch (mode) {
    case 'ask':
      return <Hand aria-hidden className={cn(sizeClass, 'shrink-0')} />;
    case 'accept_edits':
      return <FilePenLine aria-hidden className={cn(sizeClass, 'shrink-0')} />;
    case 'smart_auto':
      return <ShieldCheck aria-hidden className={cn(sizeClass, 'shrink-0')} />;
    case 'full_access':
      return <ShieldAlert aria-hidden className={cn(sizeClass, 'shrink-0')} />;
  }
}

export interface PermissionPopoverProps {
  value: ComposerPermissionMode;
  disabled?: boolean;
  /** 当前 Harness 是否原生支持智能代审（不支持时在菜单项中展示回退说明）。 */
  supportsSmartAuto?: boolean;
  onChange: (next: ComposerPermissionMode) => void;
  /** 仅用于 Storybook/测试默认展开弹窗。 */
  defaultOpen?: boolean;
}

/**
 * Orca 风格单图标权限切换弹窗：
 * 位于 Context 占比环右侧，点击展开四级竖向菜单（左侧圆点标示当前态、Full access 使用语义琥珀警示 Token）。
 */
export function PermissionPopover({
  value,
  disabled = false,
  supportsSmartAuto = true,
  onChange,
  defaultOpen = false,
}: PermissionPopoverProps) {
  const { t } = useI18n();
  const paneActive = usePaneActive();
  const [open, setOpen] = useState(defaultOpen);
  const triggerRef = useRef<HTMLButtonElement>(null);
  const itemRefs = useRef<(HTMLButtonElement | null)[]>([]);

  useEffect(() => {
    if (!paneActive) {
      setOpen(false);
    }
  }, [paneActive]);

  const activeSpec = getPermissionSpec(value);
  const activeLabel = t(activeSpec.labelKey);
  const activeIsCaution = activeSpec.caution === true;

  const focusItemAt = (index: number) => {
    const count = COMPOSER_PERMISSION_SPECS.length;
    const normalized = ((index % count) + count) % count;
    itemRefs.current[normalized]?.focus();
  };

  const selectMode = (mode: ComposerPermissionMode) => {
    if (mode !== value) {
      onChange(mode);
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
      focusItemAt(
        currentIdx < 0 ? COMPOSER_PERMISSION_SPECS.length - 1 : currentIdx - 1,
      );
      return;
    }
    if (event.key === 'Home') {
      event.preventDefault();
      focusItemAt(0);
      return;
    }
    if (event.key === 'End') {
      event.preventDefault();
      focusItemAt(COMPOSER_PERMISSION_SPECS.length - 1);
      return;
    }
    if (event.key === 'Escape') {
      event.preventDefault();
      setOpen(false);
      triggerRef.current?.focus();
    }
  };

  return (
    <Popover open={open} onOpenChange={setOpen}>
      <Tooltip open={open ? false : undefined}>
        <TooltipTrigger asChild>
          <PopoverTrigger asChild>
            <button
              ref={triggerRef}
              type="button"
              disabled={disabled}
              aria-haspopup="menu"
              aria-expanded={open}
              aria-label={`${t('composer.perm')}: ${activeLabel}`}
              data-testid="permission-trigger"
              data-perm-mode={value}
              className={cn(
                'flex size-7 shrink-0 items-center justify-center rounded-md border border-transparent transition-[background-color,color,border-color] duration-[120ms] focus-visible:outline-2 focus-visible:outline-offset-1 focus-visible:outline-ring disabled:pointer-events-none disabled:opacity-50',
                activeIsCaution
                  ? 'border-[var(--warning-dot)]/40 bg-[var(--warning-surface)] text-[var(--warning)] hover:opacity-90'
                  : open
                    ? 'bg-accent text-foreground'
                    : 'text-muted-foreground hover:bg-accent hover:text-foreground',
              )}
            >
              {permissionIcon(value, 'size-4')}
            </button>
          </PopoverTrigger>
        </TooltipTrigger>
        <TooltipContent side="top" className="max-w-60">
          <div className="flex flex-col gap-0.5">
            <span className="font-medium">{activeLabel}</span>
            <span className="text-2xs opacity-90">{t(activeSpec.descKey)}</span>
          </div>
        </TooltipContent>
      </Tooltip>

      <PopoverContent
        side="top"
        align="end"
        sideOffset={8}
        collisionPadding={8}
        onOpenAutoFocus={(event) => {
          event.preventDefault();
          const activeIndex = COMPOSER_PERMISSION_SPECS.findIndex(
            (spec) => spec.id === value,
          );
          focusItemAt(activeIndex >= 0 ? activeIndex : 0);
        }}
        className="w-auto max-w-[280px] min-w-[216px] rounded-[8px] border border-border bg-popover p-1.5 text-popover-foreground shadow-none"
      >
        <div
          role="menu"
          aria-label={t('composer.perm')}
          data-testid="permission-menu"
          onKeyDown={handleMenuKeyDown}
          className="flex flex-col gap-0.5"
        >
          {COMPOSER_PERMISSION_SPECS.map((spec, idx) => {
            const active = value === spec.id;
            const label = t(spec.labelKey);
            const isCaution = spec.caution === true;
            const showFallbackNote =
              spec.fallbackNoteKey !== undefined && !supportsSmartAuto;

            const menuItem = (
              <button
                key={spec.id}
                ref={(el) => {
                  itemRefs.current[idx] = el;
                }}
                type="button"
                role="menuitemradio"
                aria-checked={active}
                data-perm-mode={spec.id}
                onClick={() => {
                  selectMode(spec.id);
                }}
                className={cn(
                  'flex w-full items-center gap-2.5 rounded-[6px] px-2.5 py-1.5 text-left transition-colors duration-[120ms] hover:bg-accent focus-visible:bg-accent focus-visible:ring-2 focus-visible:ring-ring focus-visible:outline-none focus-visible:ring-inset',
                  isCaution ? 'text-[var(--warning)]' : 'text-foreground',
                )}
              >
                <span
                  aria-hidden="true"
                  className="flex w-3 shrink-0 items-center justify-center"
                >
                  {active && (
                    <span
                      data-testid="permission-active-dot"
                      className={cn(
                        'size-1.5 rounded-full',
                        isCaution ? 'bg-[var(--warning-dot)]' : 'bg-primary',
                      )}
                    />
                  )}
                </span>

                <span
                  className={cn(
                    'inline-flex shrink-0',
                    isCaution
                      ? 'text-[var(--warning)]'
                      : 'text-muted-foreground',
                  )}
                >
                  {permissionIcon(spec.id, 'size-4')}
                </span>

                <span className="flex min-w-0 flex-1 flex-col">
                  <span className="truncate text-sm leading-snug font-medium">
                    {label}
                  </span>
                  {showFallbackNote && spec.fallbackNoteKey && (
                    <span className="mt-0.5 text-2xs leading-tight text-muted-foreground">
                      {t(spec.fallbackNoteKey)}
                    </span>
                  )}
                </span>
              </button>
            );

            if (spec.fallbackNoteKey && supportsSmartAuto) {
              return (
                <Tooltip key={spec.id}>
                  <TooltipTrigger asChild>{menuItem}</TooltipTrigger>
                  <TooltipContent side="left" className="max-w-56">
                    <div className="flex flex-col gap-0.5">
                      <span className="text-2xs">{t(spec.descKey)}</span>
                      <span className="text-2xs opacity-80">
                        {t(spec.fallbackNoteKey)}
                      </span>
                    </div>
                  </TooltipContent>
                </Tooltip>
              );
            }

            return menuItem;
          })}
        </div>
      </PopoverContent>
    </Popover>
  );
}
