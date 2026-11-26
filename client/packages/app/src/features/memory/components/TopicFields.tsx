import { useId } from 'react';

import { KNOWN_TYPES, typeInfo } from '../model/types';
import {
  bodyProblem,
  descriptionProblem,
  LIMITS,
  type TopicDraft,
} from '../model/validate';

import { Input } from '@/components/ui/input';
import { Label } from '@/components/ui/label';
import { RadioGroup, RadioGroupItem } from '@/components/ui/radio-group';
import { Textarea } from '@/components/ui/textarea';
import { cn } from '@/utils/cn';

/** 编辑一条记忆的三个字段：类型、描述、正文（Markdown 纯文本，等宽字体）。 */
export function TopicFields({
  draft,
  onChange,
  disabled = false,
  showProblems,
}: {
  draft: TopicDraft;
  onChange: (next: TopicDraft) => void;
  disabled?: boolean;
  /** 点过保存之后才显示字段的问题，免得一进来就一片红。 */
  showProblems: boolean;
}) {
  const id = useId();
  const types: string[] = [...KNOWN_TYPES];
  if (!types.includes(draft.type)) types.push(draft.type);
  const description = showProblems
    ? descriptionProblem(draft.description)
    : null;
  const body = showProblems ? bodyProblem(draft.body) : null;
  return (
    <div className="flex flex-col gap-5">
      <fieldset className="flex flex-col gap-2" disabled={disabled}>
        <legend className="pb-2 text-sm font-medium">类型</legend>
        <RadioGroup
          value={draft.type}
          onValueChange={(type) => {
            onChange({ ...draft, type });
          }}
          className="grid-cols-1 gap-2 sm:grid-cols-2"
          aria-label="类型"
        >
          {types.map((type) => {
            const info = typeInfo(type);
            return (
              <label
                key={type}
                htmlFor={`${id}-type-${type}`}
                className={cn(
                  'flex cursor-pointer items-start gap-2.5 rounded-lg border border-border px-3 py-2.5 text-sm transition-colors duration-[120ms] hover:bg-accent',
                  draft.type === type && 'border-foreground/40 bg-accent/60',
                )}
              >
                <RadioGroupItem
                  id={`${id}-type-${type}`}
                  value={type}
                  className="mt-0.5"
                />
                <span className="flex flex-col gap-0.5">
                  <span className="font-medium">
                    {info.label}
                    <span className="ml-1.5 font-mono text-2xs font-normal text-muted-foreground">
                      {type}
                    </span>
                  </span>
                  <span className="text-xs text-muted-foreground">
                    {info.hint}
                  </span>
                </span>
              </label>
            );
          })}
        </RadioGroup>
      </fieldset>
      <div className="flex flex-col gap-1.5">
        <div className="flex items-baseline justify-between">
          <Label htmlFor={`${id}-description`}>描述</Label>
          <Counter value={draft.description} max={LIMITS.description} />
        </div>
        <Input
          id={`${id}-description`}
          value={draft.description}
          disabled={disabled}
          aria-invalid={description ? true : undefined}
          aria-describedby={
            description ? `${id}-description-problem` : undefined
          }
          placeholder="一句话说明这条记忆是什么，列表里显示它"
          onChange={(event) => {
            onChange({ ...draft, description: event.target.value });
          }}
        />
        {description && (
          <p
            id={`${id}-description-problem`}
            role="alert"
            className="text-xs text-destructive"
          >
            {description}
          </p>
        )}
      </div>
      <div className="flex flex-col gap-1.5">
        <div className="flex items-baseline justify-between">
          <Label htmlFor={`${id}-body`}>正文</Label>
          <Counter value={draft.body} max={LIMITS.body} />
        </div>
        <Textarea
          id={`${id}-body`}
          value={draft.body}
          disabled={disabled}
          aria-invalid={body ? true : undefined}
          aria-describedby={body ? `${id}-body-problem` : undefined}
          spellCheck={false}
          placeholder="Markdown 纯文本。写清楚是什么，以及为什么、怎么用。"
          onChange={(event) => {
            onChange({ ...draft, body: event.target.value });
          }}
          className="min-h-64 resize-y font-mono text-[calc(13rem/14)] leading-relaxed"
        />
        {body && (
          <p
            id={`${id}-body-problem`}
            role="alert"
            className="text-xs text-destructive"
          >
            {body}
          </p>
        )}
      </div>
    </div>
  );
}

function Counter({ value, max }: { value: string; max: number }) {
  const length = value.trim().length;
  return (
    <span
      className={cn(
        'text-2xs text-muted-foreground tabular-nums',
        length > max && 'text-destructive',
      )}
    >
      {length} / {max}
    </span>
  );
}
