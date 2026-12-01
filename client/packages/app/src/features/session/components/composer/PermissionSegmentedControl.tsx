import {
  FilePenLine,
  Shield,
  ShieldAlert,
  SlidersHorizontal,
} from 'lucide-react';
import type { ReactNode } from 'react';

import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip';
import { useI18n } from '@/hooks/use-i18n';
import {
  COMPOSER_PERMISSION_SPECS,
  type ComposerPermissionMode,
} from '@/lib/composer';
import { cn } from '@/utils/cn';

function permissionIcon(mode: ComposerPermissionMode): ReactNode {
  switch (mode) {
    case 'ask':
      return <Shield aria-hidden className="size-3.5 shrink-0" />;
    case 'accept_edits':
      return <FilePenLine aria-hidden className="size-3.5 shrink-0" />;
    case 'smart_auto':
      return <SlidersHorizontal aria-hidden className="size-3.5 shrink-0" />;
    case 'full_access':
      return <ShieldAlert aria-hidden className="size-3.5 shrink-0" />;
  }
}

export interface PermissionSegmentedControlProps {
  value: ComposerPermissionMode;
  disabled?: boolean;
  /** 当前 Harness 是否原生支持智能代审（用于提示回退说明）。 */
  supportsSmartAuto?: boolean;
  onChange: (next: ComposerPermissionMode) => void;
}

/**
 * 四级权限紧凑分段条（Ask / Accept edits / Auto / Full access）：
 * 窄视口（1024×720）无裁切；Full access 采用语义琥珀警示 Token，Auto 悬停提示回退策略。
 */
export function PermissionSegmentedControl({
  value,
  disabled = false,
  supportsSmartAuto = true,
  onChange,
}: PermissionSegmentedControlProps) {
  const { t } = useI18n();

  return (
    <div
      role="radiogroup"
      aria-label={t('composer.perm')}
      data-testid="permission-segmented"
      className={cn(
        'inline-flex h-7 shrink-0 items-center rounded-lg border border-border bg-muted/65 p-0.5',
        disabled && 'pointer-events-none opacity-50',
      )}
    >
      {COMPOSER_PERMISSION_SPECS.map((spec) => {
        const active = value === spec.id;
        const label = t(spec.labelKey);
        const shortLabel = t(spec.shortLabelKey);
        const isCaution = spec.caution === true;

        return (
          <Tooltip key={spec.id}>
            <TooltipTrigger asChild>
              <button
                type="button"
                role="radio"
                aria-checked={active}
                aria-label={`${t('composer.perm')}: ${label}`}
                data-perm-mode={spec.id}
                disabled={disabled}
                onClick={() => {
                  if (!active) onChange(spec.id);
                }}
                className={cn(
                  'ello-composer-perm-btn inline-flex h-6 items-center gap-1 rounded-md border border-transparent px-1.5 text-2xs font-medium whitespace-nowrap transition-[background-color,color,border-color] duration-[120ms] focus-visible:outline-2 focus-visible:outline-offset-1 focus-visible:outline-ring',
                  active && isCaution
                    ? 'ello-composer-caution-active shadow-sm'
                    : active
                      ? 'border-border/80 bg-card text-foreground shadow-sm'
                      : isCaution
                        ? 'text-muted-foreground hover:bg-accent/70 hover:text-foreground'
                        : 'text-muted-foreground hover:bg-accent/70 hover:text-foreground',
                )}
              >
                <span
                  className={cn(
                    'inline-flex shrink-0',
                    isCaution && active && 'ello-composer-caution-text',
                  )}
                >
                  {permissionIcon(spec.id)}
                </span>
                {active && (
                  <span className="ello-composer-perm-label leading-none">
                    {shortLabel}
                  </span>
                )}
              </button>
            </TooltipTrigger>
            <TooltipContent side="top" className="max-w-64">
              <div className="flex flex-col gap-0.5">
                <span className="font-medium">{label}</span>
                <span className="text-2xs opacity-90">{t(spec.descKey)}</span>
                {spec.fallbackNoteKey && (
                  <span className="mt-0.5 text-2xs opacity-75">
                    {t(spec.fallbackNoteKey)}
                    {!supportsSmartAuto
                      ? ` · ${t('composer.permAskLabel')}`
                      : ''}
                  </span>
                )}
              </div>
            </TooltipContent>
          </Tooltip>
        );
      })}
    </div>
  );
}
