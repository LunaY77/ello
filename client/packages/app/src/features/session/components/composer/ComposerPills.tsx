import { EFFORT_LEVELS, type EffortLevel } from '@ello/client';
import type { ModelList } from '@ello/protocol';
import { Brain, ChevronDown, Cpu } from 'lucide-react';

import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuLabel,
  DropdownMenuRadioGroup,
  DropdownMenuRadioItem,
  DropdownMenuTrigger,
} from '@/components/ui/dropdown-menu';
import { messageText } from '@/features/commands';

export const pillClass =
  'inline-flex h-6 max-w-48 items-center gap-1 rounded-full bg-secondary px-2.5 text-2xs text-secondary-foreground transition-colors duration-[120ms] hover:bg-accent focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-ring disabled:opacity-50';

export function EffortPill({
  level,
  disabled,
  onSelect,
}: {
  level: EffortLevel;
  disabled?: boolean;
  onSelect(level: EffortLevel): void;
}) {
  const label = messageText({ key: `effort.${level}` });
  return (
    <DropdownMenu>
      <DropdownMenuTrigger asChild>
        <button
          type="button"
          className={pillClass}
          aria-label={`思考强度：${label}`}
          disabled={disabled}
        >
          <Brain aria-hidden className="size-3" />
          <span className="truncate">{label}</span>
          <ChevronDown aria-hidden className="size-3 opacity-60" />
        </button>
      </DropdownMenuTrigger>
      <DropdownMenuContent align="end" side="top" className="w-40">
        <DropdownMenuLabel className="text-2xs text-muted-foreground">
          思考强度
        </DropdownMenuLabel>
        <DropdownMenuRadioGroup
          value={level}
          onValueChange={(value) => onSelect(value as EffortLevel)}
        >
          {EFFORT_LEVELS.map((value) => (
            <DropdownMenuRadioItem key={value} value={value}>
              {messageText({ key: `effort.${value}` })}
            </DropdownMenuRadioItem>
          ))}
        </DropdownMenuRadioGroup>
      </DropdownMenuContent>
    </DropdownMenu>
  );
}

export function ModelPill({
  model,
  models,
  disabled,
  onSelect,
}: {
  model: string | null;
  models: ModelList | null;
  disabled?: boolean;
  onSelect(model: string): void;
}) {
  const name = model ?? '模型';
  return (
    <DropdownMenu>
      <DropdownMenuTrigger asChild>
        <button
          type="button"
          className={pillClass}
          aria-label={`模型：${name}`}
          disabled={disabled}
        >
          <Cpu aria-hidden className="size-3" />
          <span className="truncate">{name}</span>
          <ChevronDown aria-hidden className="size-3 opacity-60" />
        </button>
      </DropdownMenuTrigger>
      <DropdownMenuContent align="end" side="top" className="w-60">
        <DropdownMenuLabel className="text-2xs text-muted-foreground">
          模型
        </DropdownMenuLabel>
        {models === null ? (
          <div className="px-2 py-1.5 text-sm text-muted-foreground">
            加载中…
          </div>
        ) : (
          <DropdownMenuRadioGroup value={model ?? ''} onValueChange={onSelect}>
            {models.models.map((item) => (
              <DropdownMenuRadioItem key={item.name} value={item.name}>
                <span className="min-w-0 flex-1 truncate">{item.name}</span>
                {!item.image_input && (
                  <span className="ml-2 shrink-0 rounded-sm bg-muted px-1 text-2xs text-muted-foreground">
                    不支持图片
                  </span>
                )}
              </DropdownMenuRadioItem>
            ))}
          </DropdownMenuRadioGroup>
        )}
      </DropdownMenuContent>
    </DropdownMenu>
  );
}
