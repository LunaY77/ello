import {
  Box,
  Code2,
  Cpu,
  Newspaper,
  ShieldCheck,
  Sparkles,
  Telescope,
  Terminal,
} from 'lucide-react';

import { resolveBotAvatarSrc } from './avatar-presets';

import {
  isBotColorToken,
  isBotIconName,
  type BotColorToken,
  type BotIconName,
} from '@/lib/api';
import { cn } from '@/utils/cn';

const COLOR_STYLES: Record<BotColorToken, string> = {
  indigo: 'bg-bot-indigo/15 text-bot-indigo border-bot-indigo/30',
  cerulean: 'bg-bot-cerulean/15 text-bot-cerulean border-bot-cerulean/30',
  jade: 'bg-bot-jade/15 text-bot-jade border-bot-jade/30',
  iris: 'bg-bot-iris/15 text-bot-iris border-bot-iris/30',
};

const SIZE_STYLES = {
  xs: 'size-[18px] rounded-[5px] [&>svg]:size-[11px]',
  sm: 'size-[22px] rounded-[6px] [&>svg]:size-[13px]',
  md: 'size-9 rounded-[9px] [&>svg]:size-4.5',
  lg: 'size-12 rounded-[12px] [&>svg]:size-6',
} as const;

export function BotIconGlyph({
  name,
  className,
}: {
  name: string;
  className?: string;
}) {
  const safe: BotIconName = isBotIconName(name) ? name : 'spark';
  switch (safe) {
    case 'code':
      return <Code2 aria-hidden className={className} />;
    case 'news':
      return <Newspaper aria-hidden className={className} />;
    case 'telescope':
      return <Telescope aria-hidden className={className} />;
    case 'shield':
      return <ShieldCheck aria-hidden className={className} />;
    case 'spark':
      return <Sparkles aria-hidden className={className} />;
    case 'cube':
      return <Box aria-hidden className={className} />;
  }
}

export function BotAvatar({
  icon,
  color,
  avatar,
  size = 'sm',
  className,
}: {
  icon: string;
  color: string;
  avatar?: string | null;
  size?: keyof typeof SIZE_STYLES;
  className?: string;
}) {
  const imageSrc = resolveBotAvatarSrc(avatar ?? undefined);
  const safeColor: BotColorToken = isBotColorToken(color) ? color : 'indigo';

  if (imageSrc) {
    return (
      <span
        className={cn(
          'inline-grid shrink-0 place-items-center overflow-hidden border border-border/60 bg-muted',
          SIZE_STYLES[size],
          className,
        )}
      >
        <img
          src={imageSrc}
          alt=""
          draggable={false}
          className="size-full object-cover"
        />
      </span>
    );
  }

  return (
    <span
      className={cn(
        'inline-grid shrink-0 place-items-center border',
        COLOR_STYLES[safeColor],
        SIZE_STYLES[size],
        className,
      )}
    >
      <BotIconGlyph name={icon} />
    </span>
  );
}

export function HarnessIcon({
  engine,
  className,
}: {
  engine: string;
  className?: string;
}) {
  switch (engine) {
    case 'claude':
      return <Sparkles aria-hidden className={cn('size-3.5', className)} />;
    case 'agy':
      return <Cpu aria-hidden className={cn('size-3.5', className)} />;
    case 'codex':
      return <Terminal aria-hidden className={cn('size-3.5', className)} />;
    default:
      return <Box aria-hidden className={cn('size-3.5', className)} />;
  }
}
