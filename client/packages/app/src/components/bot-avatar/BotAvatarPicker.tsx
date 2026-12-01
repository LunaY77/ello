import { Upload } from 'lucide-react';
import { useRef } from 'react';
import { toast } from 'sonner';

import { BOT_AVATAR_PRESETS } from './avatar-presets';
import { BotIconGlyph } from './BotAvatar';

import { Button } from '@/components/ui/button';
import { useI18n } from '@/hooks/use-i18n';
import type { BotColorToken, BotIconName } from '@/lib/api';
import { cn } from '@/utils/cn';

const ICONS: readonly BotIconName[] = [
  'code',
  'news',
  'telescope',
  'shield',
  'spark',
  'cube',
];

const COLORS: readonly { token: BotColorToken; swatchClass: string }[] = [
  { token: 'indigo', swatchClass: 'bg-bot-indigo' },
  { token: 'cerulean', swatchClass: 'bg-bot-cerulean' },
  { token: 'jade', swatchClass: 'bg-bot-jade' },
  { token: 'iris', swatchClass: 'bg-bot-iris' },
];

const MAX_AVATAR_BYTES = 2 * 1024 * 1024;

export interface BotAvatarPickerProps {
  avatar?: string;
  icon: BotIconName;
  color: BotColorToken;
  onChange: (patch: {
    avatar?: string;
    icon?: BotIconName;
    color?: BotColorToken;
  }) => void;
}

/** 头像选择面板：8 款内置插画头像 + 上传自定义图片 + 图标/颜色降级选择。 */
export function BotAvatarPicker({
  avatar,
  icon,
  color,
  onChange,
}: BotAvatarPickerProps) {
  const { t, pick } = useI18n();
  const fileRef = useRef<HTMLInputElement>(null);

  const handleFileChange = (file: File | undefined) => {
    if (!file) return;
    if (file.size > MAX_AVATAR_BYTES) {
      toast.error(t('bot.avatarTooLarge'));
      return;
    }
    const reader = new FileReader();
    reader.onload = () => {
      if (typeof reader.result === 'string') {
        onChange({ avatar: reader.result });
      }
    };
    reader.readAsDataURL(file);
  };

  return (
    <div className="flex flex-col gap-3">
      <div className="flex flex-col gap-1.5">
        <div className="flex items-center justify-between gap-2">
          <span className="text-2xs font-medium text-muted-foreground">
            {t('bot.avatarPresets')}
          </span>
          <input
            ref={fileRef}
            type="file"
            accept="image/*"
            className="hidden"
            onChange={(event) => {
              handleFileChange(event.target.files?.[0]);
              event.target.value = '';
            }}
          />
          <Button
            type="button"
            variant="ghost"
            size="xs"
            className="h-6 gap-1 px-1.5 text-2xs"
            onClick={() => {
              fileRef.current?.click();
            }}
          >
            <Upload aria-hidden className="size-3" />
            {t('bot.uploadAvatar')}
          </Button>
        </div>

        <div className="grid grid-cols-4 gap-1.5">
          {BOT_AVATAR_PRESETS.map((preset) => {
            const active = avatar === preset.key;
            return (
              <button
                key={preset.key}
                type="button"
                aria-label={pick(preset.label)}
                aria-pressed={active}
                onClick={() => {
                  onChange({ avatar: preset.key });
                }}
                className={cn(
                  'aspect-square overflow-hidden rounded-lg border p-0.5 transition-transform hover:scale-105 focus-visible:outline-2 focus-visible:outline-ring',
                  active
                    ? 'border-primary ring-2 ring-primary/40'
                    : 'border-border/70',
                )}
              >
                <img
                  src={preset.src}
                  alt=""
                  draggable={false}
                  className="size-full rounded-[6px] object-cover"
                />
              </button>
            );
          })}
        </div>
      </div>

      <div className="flex flex-col gap-1.5 border-t border-border pt-2.5">
        <div className="flex items-center justify-between">
          <span className="text-2xs font-medium text-muted-foreground">
            {t('bot.icon')}
          </span>
          {avatar && (
            <button
              type="button"
              onClick={() => {
                onChange({ avatar: '' });
              }}
              className="text-2xs text-muted-foreground underline-offset-2 hover:text-foreground hover:underline"
            >
              {t('bot.clearAvatar')}
            </button>
          )}
        </div>
        <div className="grid grid-cols-6 gap-1">
          {ICONS.map((iconName) => {
            const active = !avatar && icon === iconName;
            return (
              <button
                key={iconName}
                type="button"
                aria-label={iconName}
                aria-pressed={active}
                onClick={() => {
                  onChange({ avatar: '', icon: iconName });
                }}
                className={cn(
                  'inline-grid size-7 place-items-center rounded-md border transition-colors',
                  active
                    ? 'border-primary bg-primary/10 text-primary'
                    : 'border-transparent text-muted-foreground hover:bg-accent hover:text-foreground',
                )}
              >
                <BotIconGlyph name={iconName} className="size-4" />
              </button>
            );
          })}
        </div>
        <div className="mt-1 flex items-center gap-2">
          {COLORS.map((opt) => (
            <button
              key={opt.token}
              type="button"
              aria-label={opt.token}
              aria-pressed={color === opt.token}
              onClick={() => {
                onChange({ color: opt.token });
              }}
              className={cn(
                'size-5 rounded-full transition-transform hover:scale-110',
                opt.swatchClass,
                color === opt.token &&
                  'ring-2 ring-ring ring-offset-2 ring-offset-popover',
              )}
            />
          ))}
        </div>
      </div>
    </div>
  );
}
