import { Clock } from 'lucide-react';
import { useEffect, useRef, useState } from 'react';

import { normalizeTimeInput } from './notifications-schedule';

import {
  Popover,
  PopoverAnchor,
  PopoverContent,
  PopoverTrigger,
} from '@/components/ui/popover';
import { useI18n } from '@/hooks/use-i18n';
import { cn } from '@/utils/cn';

const HOURS: readonly string[] = Array.from({ length: 24 }, (_, idx) =>
  String(idx).padStart(2, '0'),
);

const MINUTES: readonly string[] = Array.from({ length: 60 }, (_, idx) =>
  String(idx).padStart(2, '0'),
);

export interface TimePickerInputProps {
  /** 当前合法时间值（`HH:MM`）。 */
  value: string;
  /** 用户提交合法时间或点选滚轮/预设时触发。 */
  onChange: (value: string) => void;
  /** 本地格式校验状态变更时通知父组件（如非法格式展示内联轻提示并阻断保存）。 */
  onFormatInvalidChange?: (invalid: boolean) => void;
  disabled?: boolean;
  /** 外部语义校验错误（如起止时间相同）。 */
  invalid?: boolean;
  ariaLabel: string;
  testId?: string;
  /** 底部快捷预设微钮（如 `['22:00', '23:00']` 或 `['07:00', '08:00']`）。 */
  presets?: readonly string[];
  className?: string;
}

function splitTime(value: string): { hour: string; minute: string } {
  const normalized = normalizeTimeInput(value);
  if (!normalized) return { hour: '00', minute: '00' };
  const [hour = '00', minute = '00'] = normalized.split(':');
  return { hour, minute };
}

/**
 * 紧凑型等宽时间输入 + 双列「时 / 分」滚轮 Popover：
 * - 支持键盘直输任意 `HH:MM`（如 `23:15`、`8:05` 自动补零为 `08:05`）；
 * - 右侧 `Clock` 触发钮与 `Alt+ArrowDown` 打开约 222px 高双列独立滚动列表；
 * - 复用 Radix `Popover`（非锁滚，零水平抖动），`Esc` 仅关闭弹层不退出外层页面。
 */
export function TimePickerInput({
  value,
  onChange,
  onFormatInvalidChange,
  disabled = false,
  invalid = false,
  ariaLabel,
  testId,
  presets = [],
  className,
}: TimePickerInputProps) {
  const { pick } = useI18n();
  const [open, setOpen] = useState(false);
  const [inputText, setInputText] = useState(value);
  const [formatInvalid, setFormatInvalid] = useState(false);

  const inputRef = useRef<HTMLInputElement>(null);
  const activeHourRef = useRef<HTMLButtonElement>(null);
  const activeMinuteRef = useRef<HTMLButtonElement>(null);
  const openedByKeyboardRef = useRef(false);
  const onFormatInvalidChangeRef = useRef(onFormatInvalidChange);
  useEffect(() => {
    onFormatInvalidChangeRef.current = onFormatInvalidChange;
  }, [onFormatInvalidChange]);

  useEffect(() => {
    setInputText(value);
    setFormatInvalid(false);
    onFormatInvalidChangeRef.current?.(false);
  }, [value]);

  useEffect(() => {
    if (!open) return;
    const raf = window.requestAnimationFrame(() => {
      if (typeof activeHourRef.current?.scrollIntoView === 'function') {
        activeHourRef.current.scrollIntoView({ block: 'center' });
      }
      if (typeof activeMinuteRef.current?.scrollIntoView === 'function') {
        activeMinuteRef.current.scrollIntoView({ block: 'center' });
      }
    });
    return () => {
      window.cancelAnimationFrame(raf);
    };
  }, [open]);

  const { hour: selectedHour, minute: selectedMinute } = splitTime(
    normalizeTimeInput(inputText) ?? value,
  );
  const isInvalid = invalid || formatInvalid;

  const updateFormatInvalid = (nextInvalid: boolean) => {
    setFormatInvalid(nextInvalid);
    onFormatInvalidChangeRef.current?.(nextInvalid);
  };

  const commitInput = () => {
    const normalized = normalizeTimeInput(inputText);
    if (!normalized) {
      updateFormatInvalid(true);
      return;
    }
    setInputText(normalized);
    updateFormatInvalid(false);
    if (normalized !== value) {
      onChange(normalized);
    }
  };

  const applyWheelTime = (nextValue: string, closeAfter: boolean) => {
    setInputText(nextValue);
    updateFormatInvalid(false);
    onChange(nextValue);
    if (closeAfter) {
      setOpen(false);
    }
  };

  const handleOpenChange = (nextOpen: boolean) => {
    if (disabled && nextOpen) return;
    setOpen(nextOpen);
  };

  return (
    <Popover open={open} onOpenChange={handleOpenChange}>
      <PopoverAnchor asChild>
        <div
          className={cn(
            'inline-flex h-7 w-[100px] items-center rounded-[6px] border border-border bg-background pr-0.5 pl-2 font-mono text-[12px] text-foreground tabular-nums transition-[border-color,box-shadow] duration-[120ms] ease-[var(--ease-out)] focus-within:border-[var(--ring)] focus-within:ring-1 focus-within:ring-ring hover:border-[var(--input)]',
            disabled && 'cursor-not-allowed opacity-50',
            isInvalid &&
              'border-destructive focus-within:border-destructive focus-within:ring-destructive/30',
            className,
          )}
        >
          <input
            ref={inputRef}
            type="text"
            inputMode="numeric"
            maxLength={5}
            placeholder="HH:MM"
            aria-label={ariaLabel}
            aria-invalid={isInvalid || undefined}
            data-testid={testId}
            disabled={disabled}
            value={inputText}
            onChange={(event) => {
              const nextRaw = event.target.value;
              setInputText(nextRaw);
              if (formatInvalid && normalizeTimeInput(nextRaw)) {
                updateFormatInvalid(false);
              }
            }}
            onBlur={commitInput}
            onKeyDown={(event) => {
              if (event.key === 'Enter') {
                event.preventDefault();
                commitInput();
                return;
              }
              if (event.altKey && event.key === 'ArrowDown') {
                event.preventDefault();
                if (!disabled) {
                  openedByKeyboardRef.current = true;
                  setOpen(true);
                }
                return;
              }
              if (event.key === 'Escape' && open) {
                event.preventDefault();
                event.stopPropagation();
                setOpen(false);
              }
            }}
            className="h-full min-w-0 flex-1 bg-transparent font-mono text-[12px] text-foreground tabular-nums outline-none placeholder:text-muted-foreground disabled:cursor-not-allowed"
          />

          <PopoverTrigger asChild>
            <button
              type="button"
              disabled={disabled}
              aria-label={pick({
                zh: `选择${ariaLabel}`,
                en: `Pick ${ariaLabel}`,
              })}
              data-testid={testId ? `${testId}-trigger` : undefined}
              onClick={() => {
                openedByKeyboardRef.current = false;
              }}
              className="inline-flex size-6 shrink-0 items-center justify-center rounded-[4px] text-muted-foreground transition-colors hover:bg-accent hover:text-foreground focus-visible:ring-1 focus-visible:ring-ring focus-visible:outline-none disabled:pointer-events-none"
            >
              <Clock aria-hidden="true" className="size-3.5" />
            </button>
          </PopoverTrigger>
        </div>
      </PopoverAnchor>

      <PopoverContent
        align="start"
        sideOffset={4}
        collisionPadding={8}
        data-testid={testId ? `${testId}-popover` : undefined}
        onCloseAutoFocus={(event) => {
          if (openedByKeyboardRef.current) {
            event.preventDefault();
            inputRef.current?.focus();
            openedByKeyboardRef.current = false;
          }
        }}
        className="w-[176px] rounded-[8px] border border-border bg-popover p-1.5 text-popover-foreground shadow-none"
      >
        <div className="grid grid-cols-2 pb-1 text-center text-[11px] font-medium text-muted-foreground">
          <span>{pick({ zh: '时', en: 'Hr' })}</span>
          <span>{pick({ zh: '分', en: 'Min' })}</span>
        </div>

        <div className="grid grid-cols-2">
          <div
            role="listbox"
            aria-label={pick({ zh: '小时', en: 'Hours' })}
            className="h-[168px] overflow-y-auto border-r border-border/60 pr-1"
          >
            {HOURS.map((hour) => {
              const selected = hour === selectedHour;
              return (
                <button
                  key={hour}
                  ref={selected ? activeHourRef : undefined}
                  type="button"
                  role="option"
                  aria-selected={selected}
                  onClick={() => {
                    applyWheelTime(`${hour}:${selectedMinute}`, false);
                  }}
                  className={cn(
                    'flex h-7 w-full items-center justify-center rounded-[5px] font-mono text-[12px] tabular-nums transition-colors outline-none focus-visible:ring-1 focus-visible:ring-ring',
                    selected
                      ? 'bg-accent font-medium text-foreground'
                      : 'text-muted-foreground hover:bg-accent/60 hover:text-foreground',
                  )}
                >
                  {hour}
                </button>
              );
            })}
          </div>

          <div
            role="listbox"
            aria-label={pick({ zh: '分钟', en: 'Minutes' })}
            className="h-[168px] overflow-y-auto pl-1"
          >
            {MINUTES.map((minute) => {
              const selected = minute === selectedMinute;
              return (
                <button
                  key={minute}
                  ref={selected ? activeMinuteRef : undefined}
                  type="button"
                  role="option"
                  aria-selected={selected}
                  onClick={() => {
                    applyWheelTime(`${selectedHour}:${minute}`, false);
                  }}
                  className={cn(
                    'flex h-7 w-full items-center justify-center rounded-[5px] font-mono text-[12px] tabular-nums transition-colors outline-none focus-visible:ring-1 focus-visible:ring-ring',
                    selected
                      ? 'bg-accent font-medium text-foreground'
                      : 'text-muted-foreground hover:bg-accent/60 hover:text-foreground',
                  )}
                >
                  {minute}
                </button>
              );
            })}
          </div>
        </div>

        {presets.length > 0 && (
          <div className="mt-1 flex items-center gap-1 border-t border-border/60 pt-1">
            {presets.map((preset) => {
              const isCurrent = value === preset && !formatInvalid;
              return (
                <button
                  key={preset}
                  type="button"
                  onClick={() => {
                    applyWheelTime(preset, true);
                  }}
                  className={cn(
                    'inline-flex h-[22px] flex-1 items-center justify-center rounded-[5px] px-1.5 font-mono text-[11px] tabular-nums transition-colors outline-none focus-visible:ring-1 focus-visible:ring-ring',
                    isCurrent
                      ? 'bg-accent font-medium text-foreground'
                      : 'text-muted-foreground hover:bg-accent/60 hover:text-foreground',
                  )}
                >
                  {preset}
                </button>
              );
            })}
          </div>
        )}
      </PopoverContent>
    </Popover>
  );
}
