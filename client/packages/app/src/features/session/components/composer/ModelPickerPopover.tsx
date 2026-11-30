import { Check, ChevronDown, Search, Zap } from 'lucide-react';
import { useMemo, useState } from 'react';

import { HarnessIcon } from '@/components/bot-avatar';
import {
  Popover,
  PopoverContent,
  PopoverTrigger,
} from '@/components/ui/popover';
import { useI18n } from '@/hooks/use-i18n';
import {
  EFFORT_SHORT,
  HARNESSES,
  REASONING_EFFORTS,
  type HarnessId,
  type ReasoningEffort,
} from '@/lib/api';
import { cn } from '@/utils/cn';

export interface ModelSelection {
  model: string;
  effort: ReasoningEffort;
  fast: boolean;
}

export interface ModelPickerPopoverProps {
  /** 严格限定为当前负责 Bot 绑定的 Harness 引擎。 */
  engine: HarnessId;
  model: string;
  effort: ReasoningEffort;
  fast: boolean;
  disabled?: boolean;
  onChange: (next: ModelSelection) => void;
  /** 仅用于 Storybook/测试默认展开浮层。 */
  defaultOpen?: boolean;
}

/** 严格按负责 Bot 所属 Harness 限定范围的模型 + 思考强度 + Fast 选择器。 */
export function ModelPickerPopover({
  engine,
  model,
  effort,
  fast,
  disabled = false,
  onChange,
  defaultOpen = false,
}: ModelPickerPopoverProps) {
  const { t, pick } = useI18n();
  const [open, setOpen] = useState(defaultOpen);
  const [query, setQuery] = useState('');
  const [activeIndex, setActiveIndex] = useState(-1);

  const spec = HARNESSES[engine];
  const filteredModels = useMemo(() => {
    const q = query.trim().toLowerCase();
    if (!q) return [...spec.models];
    return spec.models.filter((item) => item.toLowerCase().includes(q));
  }, [query, spec.models]);

  const handleOpenChange = (nextOpen: boolean) => {
    setOpen(nextOpen);
    if (!nextOpen) {
      setQuery('');
      setActiveIndex(-1);
    }
  };

  const selectModel = (nextModel: string) => {
    onChange({ model: nextModel, effort, fast });
    handleOpenChange(false);
  };

  const handleSearchKeyDown = (
    event: React.KeyboardEvent<HTMLInputElement>,
  ) => {
    if (event.key === 'ArrowDown' || event.key === 'ArrowUp') {
      if (filteredModels.length === 0) return;
      event.preventDefault();
      const delta = event.key === 'ArrowDown' ? 1 : -1;
      setActiveIndex((prev) =>
        prev < 0
          ? event.key === 'ArrowDown'
            ? 0
            : filteredModels.length - 1
          : (prev + delta + filteredModels.length) % filteredModels.length,
      );
      return;
    }
    if (event.key === 'Enter') {
      const picked = filteredModels[activeIndex >= 0 ? activeIndex : 0] ?? null;
      if (picked) {
        event.preventDefault();
        selectModel(picked);
      }
    }
  };

  return (
    <Popover open={open} onOpenChange={handleOpenChange}>
      <PopoverTrigger asChild>
        <button
          type="button"
          disabled={disabled}
          className="inline-flex h-7 max-w-[240px] items-center gap-1 rounded-md px-2 text-xs text-foreground transition-colors hover:bg-accent focus-visible:outline-2 focus-visible:outline-ring disabled:pointer-events-none disabled:opacity-50"
        >
          <span className="sr-only">{t('composer.model')}:</span>{' '}
          <span className="truncate font-medium">{model}</span>{' '}
          <span className="shrink-0 text-2xs text-muted-foreground">
            {EFFORT_SHORT[effort]}
          </span>
          {fast && (
            <Zap
              aria-hidden
              className="size-3 shrink-0 fill-primary text-primary"
            />
          )}
          <ChevronDown
            aria-hidden
            className="size-3 shrink-0 text-muted-foreground"
          />
        </button>
      </PopoverTrigger>
      <PopoverContent side="top" align="start" className="w-[296px] p-0">
        <div className="flex items-center justify-between gap-2 border-b border-border px-3 py-2">
          <span className="flex items-center gap-1.5 text-xs font-medium text-foreground">
            <HarnessIcon engine={engine} className="text-muted-foreground" />
            <span>{pick(spec.label)}</span>
          </span>
          <span className="font-mono text-2xs text-muted-foreground">
            {spec.version}
          </span>
        </div>

        <div className="flex items-center gap-1.5 border-b border-border px-2.5 py-1.5">
          <Search
            aria-hidden
            className="size-3.5 shrink-0 text-muted-foreground"
          />
          <input
            type="text"
            value={query}
            onChange={(event) => {
              setQuery(event.target.value);
              setActiveIndex(-1);
            }}
            onKeyDown={handleSearchKeyDown}
            aria-label={t('composer.searchModels', { harness: spec.short })}
            placeholder={t('composer.searchModels', { harness: spec.short })}
            autoComplete="off"
            spellCheck={false}
            className="w-full bg-transparent text-xs text-foreground outline-none placeholder:text-muted-foreground"
          />
        </div>

        <div
          role="listbox"
          aria-label={t('composer.model')}
          className="max-h-48 overflow-y-auto p-1"
        >
          {filteredModels.length === 0 ? (
            <p className="px-2 py-4 text-center text-xs text-muted-foreground">
              {t('composer.noModels')}
            </p>
          ) : (
            filteredModels.map((item, idx) => {
              const selected = item === model;
              return (
                <button
                  key={item}
                  type="button"
                  role="option"
                  aria-selected={selected}
                  onClick={() => {
                    selectModel(item);
                  }}
                  className={cn(
                    'flex w-full items-center justify-between gap-2 rounded-md px-2 py-1.5 text-left text-xs transition-colors hover:bg-accent focus-visible:bg-accent focus-visible:outline-none',
                    idx === activeIndex && 'bg-accent',
                    selected
                      ? 'font-medium text-foreground'
                      : 'text-foreground/90',
                  )}
                >
                  <span className="truncate">{item}</span>
                  {selected && (
                    <Check
                      aria-hidden
                      className="size-3.5 shrink-0 text-primary"
                    />
                  )}
                </button>
              );
            })
          )}
        </div>

        <div className="flex flex-col gap-2 border-t border-border p-2">
          <div className="flex items-center justify-between gap-1.5">
            <div
              role="group"
              aria-label={t('composer.effort')}
              className="grid flex-1 grid-cols-6 rounded-md bg-muted p-0.5"
            >
              {REASONING_EFFORTS.map((level) => {
                const active = effort === level;
                return (
                  <button
                    key={level}
                    type="button"
                    aria-pressed={active}
                    onClick={() => {
                      onChange({ model, effort: level, fast });
                    }}
                    className={cn(
                      'rounded-sm px-1 py-1 text-2xs font-medium transition-colors focus-visible:outline-2 focus-visible:outline-ring',
                      active
                        ? 'bg-card text-foreground shadow-sm'
                        : 'text-muted-foreground hover:text-foreground',
                    )}
                  >
                    {EFFORT_SHORT[level]}
                  </button>
                );
              })}
            </div>
          </div>

          <div className="flex items-center justify-end">
            <button
              type="button"
              aria-pressed={fast}
              onClick={() => {
                onChange({ model, effort, fast: !fast });
              }}
              className={cn(
                'inline-flex h-6 items-center gap-1 rounded-full border px-2.5 text-2xs font-medium transition-colors focus-visible:outline-2 focus-visible:outline-ring',
                fast
                  ? 'border-primary/40 bg-primary/10 text-primary'
                  : 'border-border bg-background text-muted-foreground hover:bg-accent hover:text-foreground',
              )}
            >
              <Zap
                aria-hidden
                className={cn('size-3', fast && 'fill-current')}
              />
              <span>{t('composer.fast')}</span>
            </button>
          </div>
        </div>
      </PopoverContent>
    </Popover>
  );
}
