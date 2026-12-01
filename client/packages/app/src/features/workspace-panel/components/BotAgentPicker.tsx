import { Check, ChevronDown, Search, Zap } from 'lucide-react';
import { useState } from 'react';

import { HarnessIcon } from '@/components/bot-avatar';
import {
  Popover,
  PopoverContent,
  PopoverTrigger,
} from '@/components/ui/popover';
import { useI18n } from '@/hooks/use-i18n';
import {
  EFFORT_SHORT,
  HARNESS_ORDER,
  HARNESSES,
  REASONING_EFFORTS,
  type HarnessId,
  type ReasoningEffort,
  type WorkbenchBot,
} from '@/lib/api';
import { cn } from '@/utils/cn';

export interface BotAgentPickerProps {
  bot: WorkbenchBot;
  onUpdate: (patch: Partial<WorkbenchBot>) => Promise<void>;
}

export function BotAgentPicker({ bot, onUpdate }: BotAgentPickerProps) {
  const { t, pick } = useI18n();
  const [open, setOpen] = useState(false);
  const [activeHarness, setActiveHarness] = useState<HarnessId>(bot.engine);
  const [query, setQuery] = useState('');

  const currentSpec = HARNESSES[bot.engine];
  const viewingSpec = HARNESSES[activeHarness];
  const trimmed = query.trim().toLowerCase();
  const models = viewingSpec.models.filter(
    (name) => !trimmed || name.toLowerCase().includes(trimmed),
  );

  const handleOpenChange = (nextOpen: boolean) => {
    setOpen(nextOpen);
    if (nextOpen) {
      setActiveHarness(bot.engine);
      setQuery('');
    }
  };

  const handleSelectModel = (model: string) => {
    void onUpdate({ engine: activeHarness, model });
  };

  const handleSelectEffort = (effort: ReasoningEffort) => {
    void onUpdate({ effort });
  };

  const handleToggleFast = () => {
    void onUpdate({ fast: !bot.fast });
  };

  return (
    <div className="grid gap-2">
      <h3 className="text-sm font-semibold text-foreground">
        {t('bot.agent')}
      </h3>
      <p className="max-w-[52ch] text-xs leading-relaxed text-muted-foreground">
        {t('bot.agentDesc')}
      </p>

      <Popover open={open} onOpenChange={handleOpenChange}>
        <PopoverTrigger asChild>
          <button
            type="button"
            className="mt-1.5 flex h-10 w-full min-w-0 items-center gap-2 rounded-lg border border-border bg-card px-2.5 text-left text-sm text-foreground shadow-sm transition-colors hover:bg-accent/50"
          >
            <span className="inline-grid size-5.5 shrink-0 place-items-center rounded-md border border-border bg-muted text-foreground">
              <HarnessIcon engine={bot.engine} />
            </span>
            <span className="min-w-0 flex-1 truncate">
              <span>{currentSpec.short}</span>
              <span className="mx-1.5 text-muted-foreground">·</span>
              <span>{bot.model}</span>
              <span className="mx-1.5 text-muted-foreground">·</span>
              <span className="text-muted-foreground">
                {EFFORT_SHORT[bot.effort]}
              </span>
            </span>
            {bot.fast ? (
              <Zap
                aria-label={t('composer.fast')}
                className="size-3.5 shrink-0 text-link"
              />
            ) : null}
            <ChevronDown
              aria-hidden
              className="size-4 shrink-0 text-muted-foreground"
            />
          </button>
        </PopoverTrigger>

        <PopoverContent
          align="start"
          className="w-[340px] max-w-[calc(100vw-2rem)] overflow-hidden p-0"
        >
          {/* 4 Harness Icon Tabs */}
          <div
            role="tablist"
            aria-label={t('bot.agent')}
            className="grid grid-cols-4 border-b border-border bg-muted/40"
          >
            {HARNESS_ORDER.map((id) => {
              const spec = HARNESSES[id];
              const isSelected = activeHarness === id;
              return (
                <button
                  key={id}
                  type="button"
                  role="tab"
                  aria-selected={isSelected}
                  onClick={() => {
                    setActiveHarness(id);
                    setQuery('');
                  }}
                  className={cn(
                    'relative flex flex-col items-center justify-center gap-1 border-b-2 px-1.5 py-2 text-2xs font-medium transition-colors',
                    isSelected
                      ? 'border-primary bg-card text-foreground'
                      : 'border-transparent text-muted-foreground hover:text-foreground',
                  )}
                >
                  <HarnessIcon engine={id} className="size-3.5" />
                  <span className="max-w-full truncate">
                    {pick(spec.label)}
                  </span>
                </button>
              );
            })}
          </div>

          {/* Live model search */}
          <div className="border-b border-border px-2.5 py-2">
            <label className="flex items-center gap-2 rounded-md border border-border bg-muted/50 px-2.5 py-1.5 text-xs text-muted-foreground focus-within:border-primary focus-within:ring-2 focus-within:ring-ring/30">
              <Search aria-hidden className="size-3.5 shrink-0" />
              <span className="sr-only">
                {t('composer.searchModels', {
                  harness: pick(viewingSpec.label),
                })}
              </span>
              <input
                type="text"
                value={query}
                onChange={(event) => {
                  setQuery(event.target.value);
                }}
                placeholder={t('composer.searchModels', {
                  harness: pick(viewingSpec.label),
                })}
                spellCheck={false}
                autoComplete="off"
                className="min-w-0 flex-1 border-0 bg-transparent text-xs text-foreground placeholder:text-muted-foreground focus:outline-none"
              />
            </label>
          </div>

          {/* Model list */}
          {models.length > 0 ? (
            <div
              role="listbox"
              aria-label={t('composer.model')}
              className="max-h-48 overflow-y-auto p-1.5"
            >
              {models.map((model) => {
                const isSelected =
                  bot.engine === activeHarness && bot.model === model;
                return (
                  <button
                    key={model}
                    type="button"
                    role="option"
                    aria-selected={isSelected}
                    onClick={() => {
                      handleSelectModel(model);
                    }}
                    className={cn(
                      'flex w-full items-center justify-between gap-2 rounded-md px-2.5 py-1.5 text-left text-xs transition-colors',
                      isSelected
                        ? 'bg-accent font-medium text-foreground'
                        : 'text-foreground/90 hover:bg-accent/60',
                    )}
                  >
                    <span className="truncate">{model}</span>
                    {isSelected ? (
                      <Check
                        aria-hidden
                        className="size-3.5 shrink-0 text-link"
                      />
                    ) : null}
                  </button>
                );
              })}
            </div>
          ) : (
            <p className="px-2.5 py-4 text-center text-xs text-muted-foreground">
              {t('composer.noModels')}
            </p>
          )}

          {/* Effort segmented strip + Fast pill toggle */}
          <div className="grid gap-2 border-t border-border bg-muted/30 p-2.5">
            <div className="flex items-center justify-between gap-2">
              <span className="text-2xs font-medium text-muted-foreground">
                {t('composer.effort')}
              </span>
              <button
                type="button"
                aria-pressed={bot.fast}
                onClick={handleToggleFast}
                className={cn(
                  'inline-flex h-6 items-center gap-1 rounded-full border px-2 text-2xs font-medium transition-colors',
                  bot.fast
                    ? 'border-primary/40 bg-primary/15 text-link'
                    : 'border-border bg-card text-muted-foreground hover:text-foreground',
                )}
              >
                <Zap aria-hidden className="size-3" />
                {t('composer.fast')}
              </button>
            </div>

            <div
              role="group"
              aria-label={t('composer.effort')}
              className="grid grid-cols-6 gap-0.5 rounded-md border border-border bg-muted p-0.5"
            >
              {REASONING_EFFORTS.map((effort) => {
                const isSelected = bot.effort === effort;
                return (
                  <button
                    key={effort}
                    type="button"
                    aria-pressed={isSelected}
                    onClick={() => {
                      handleSelectEffort(effort);
                    }}
                    className={cn(
                      'h-6 rounded-[4px] px-1 text-2xs font-medium transition-colors',
                      isSelected
                        ? 'bg-card text-foreground shadow-sm'
                        : 'text-muted-foreground hover:text-foreground',
                    )}
                  >
                    {EFFORT_SHORT[effort]}
                  </button>
                );
              })}
            </div>
          </div>
        </PopoverContent>
      </Popover>
    </div>
  );
}
