import { Users } from 'lucide-react';
import { memo } from 'react';

import { botDisplayName } from '../model/workbench-sessions';

import { BotIconGlyph } from '@/components/bot-avatar';
import { resolveBotAvatarSrc } from '@/components/bot-avatar/avatar-presets';
import type { Bot } from '@/lib/api';
import { cn } from '@/utils/cn';

interface FaceSlot {
  x: number;
  y: number;
  size: number;
}

/**
 * 1:1 复刻 Orca `bot-group-face-layout.ts` `LOOSE` 槽位坐标（基准 28px，按 slot / 28 等比缩放）：
 * - 1 人：居中单圆 (4, 4, 20)
 * - 2 人：右上 second (11, 0, 17)、左下 first (0, 10, 18)，不显示 +N
 * - 3 人：右上 second (14, 0, 14)、左偏上 first (0, 3, 15)、下方居中 third (5, 15, 13)，不显示 +N
 * - >= 4 人：前 2 头像 (second, first) + 第 3 槽 +N 圆标 (5, 15, 13)
 */
const LOOSE_1: readonly FaceSlot[] = [{ x: 4, y: 4, size: 20 }];
const LOOSE_2: readonly FaceSlot[] = [
  { x: 11, y: 0, size: 17 },
  { x: 0, y: 10, size: 18 },
];
const LOOSE_3: readonly FaceSlot[] = [
  { x: 14, y: 0, size: 14 },
  { x: 0, y: 3, size: 15 },
  { x: 5, y: 15, size: 13 },
];

export interface BotGroupFacesProps {
  members: readonly Bot[];
  /** 容器尺寸（侧栏默认 32px，居中弹窗 108px）。 */
  size?: number;
  /** 切缝分隔环背景变量（对齐所在表面，确保重叠圆之间呈现干净切缝）。 */
  ringBg?: 'sidebar' | 'accent' | 'popover' | 'background';
  className?: string;
}

function ringShadow(
  ringBg: NonNullable<BotGroupFacesProps['ringBg']>,
  ringPx: number,
): string {
  const varName =
    ringBg === 'sidebar'
      ? 'var(--sidebar)'
      : ringBg === 'accent'
        ? 'var(--accent)'
        : ringBg === 'popover'
          ? 'var(--popover)'
          : 'var(--background)';
  return `0 0 0 ${ringPx}px ${varName}`;
}

function FaceCircle({
  bot,
  slot,
  scale,
  ringStyle,
  zIndex,
}: {
  bot: Bot;
  slot: FaceSlot;
  scale: number;
  ringStyle: string;
  zIndex: number;
}) {
  const name = botDisplayName(bot);
  const src = resolveBotAvatarSrc(bot.avatar_ref);
  const initial = Array.from(name.trim())[0]?.toUpperCase() ?? null;
  const px = slot.size * scale;

  return (
    <span
      data-slot="group-face"
      style={{
        left: `${slot.x * scale}px`,
        top: `${slot.y * scale}px`,
        width: `${px}px`,
        height: `${px}px`,
        zIndex,
        boxShadow: ringStyle,
      }}
      className={cn(
        'absolute flex items-center justify-center overflow-hidden rounded-full select-none',
        src
          ? 'bg-muted'
          : 'border border-border bg-secondary font-semibold text-foreground/80',
      )}
    >
      {src ? (
        <img
          src={src}
          alt=""
          draggable={false}
          className="size-full object-cover"
        />
      ) : initial ? (
        <span
          aria-hidden="true"
          style={{ fontSize: `${Math.max(8, Math.round(px * 0.44))}px` }}
          className="leading-none"
        >
          {initial}
        </span>
      ) : (
        <BotIconGlyph
          name={bot.icon}
          className="size-[55%] text-muted-foreground"
        />
      )}
    </span>
  );
}

/**
 * R3.5.2 叠放圆形头像簇：
 * - 1/2/3 人不显示 `+N`；
 * - >= 4 人显示前 2 枚头像 + `+N` 圆标（`N = members.length - 2`）；
 * - 各重叠圆间保持 1.5px（侧栏）或 3.5px（弹窗）干净切缝。
 */
export const BotGroupFaces = memo(function BotGroupFaces({
  members,
  size = 32,
  ringBg = 'sidebar',
  className,
}: BotGroupFacesProps) {
  const scale = size / 28;
  const ringPx = size >= 72 ? 3.5 : 1.5;
  const ringStyle = ringShadow(ringBg, ringPx);

  if (members.length === 0) {
    return (
      <span
        data-slot="bot-group-faces"
        aria-hidden="true"
        style={{ width: `${size}px`, height: `${size}px` }}
        className={cn(
          'relative inline-flex shrink-0 items-center justify-center rounded-full border border-dashed border-border bg-secondary/60 text-muted-foreground',
          className,
        )}
      >
        <Users
          style={{
            width: `${Math.round(size * 0.42)}px`,
            height: `${Math.round(size * 0.42)}px`,
          }}
        />
      </span>
    );
  }

  if (members.length === 1) {
    const [first] = members;
    const slot = LOOSE_1[0];
    if (!first || !slot) return null;
    return (
      <span
        data-slot="bot-group-faces"
        aria-hidden="true"
        style={{ width: `${size}px`, height: `${size}px` }}
        className={cn('relative inline-block shrink-0', className)}
      >
        <FaceCircle
          bot={first}
          slot={slot}
          scale={scale}
          ringStyle={ringStyle}
          zIndex={1}
        />
      </span>
    );
  }

  if (members.length === 2) {
    const [first, second] = members;
    const secondSlot = LOOSE_2[0];
    const firstSlot = LOOSE_2[1];
    if (!first || !second || !secondSlot || !firstSlot) return null;
    return (
      <span
        data-slot="bot-group-faces"
        aria-hidden="true"
        style={{ width: `${size}px`, height: `${size}px` }}
        className={cn('relative inline-block shrink-0', className)}
      >
        <FaceCircle
          bot={second}
          slot={secondSlot}
          scale={scale}
          ringStyle={ringStyle}
          zIndex={1}
        />
        <FaceCircle
          bot={first}
          slot={firstSlot}
          scale={scale}
          ringStyle={ringStyle}
          zIndex={2}
        />
      </span>
    );
  }

  const [first, second, third] = members;
  const secondSlot = LOOSE_3[0];
  const firstSlot = LOOSE_3[1];
  const thirdSlot = LOOSE_3[2];
  if (!first || !second || !secondSlot || !firstSlot || !thirdSlot) return null;

  const extraCount = members.length >= 4 ? members.length - 2 : 0;
  const morePx = thirdSlot.size * scale;

  return (
    <span
      data-slot="bot-group-faces"
      aria-hidden="true"
      style={{ width: `${size}px`, height: `${size}px` }}
      className={cn('relative inline-block shrink-0', className)}
    >
      <FaceCircle
        bot={second}
        slot={secondSlot}
        scale={scale}
        ringStyle={ringStyle}
        zIndex={1}
      />
      <FaceCircle
        bot={first}
        slot={firstSlot}
        scale={scale}
        ringStyle={ringStyle}
        zIndex={2}
      />
      {extraCount > 0 ? (
        <span
          data-slot="group-face-more"
          style={{
            left: `${thirdSlot.x * scale}px`,
            top: `${thirdSlot.y * scale}px`,
            width: `${morePx}px`,
            height: `${morePx}px`,
            zIndex: 3,
            boxShadow: ringStyle,
            fontSize: `${Math.max(8.5, Math.round(morePx * 0.44))}px`,
          }}
          className="absolute flex items-center justify-center rounded-full border border-foreground/[0.08] bg-secondary font-semibold text-muted-foreground tabular-nums select-none"
        >
          +{extraCount}
        </span>
      ) : third ? (
        <FaceCircle
          bot={third}
          slot={thirdSlot}
          scale={scale}
          ringStyle={ringStyle}
          zIndex={3}
        />
      ) : null}
    </span>
  );
});
