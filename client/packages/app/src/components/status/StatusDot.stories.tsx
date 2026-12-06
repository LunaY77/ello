import type { Meta, StoryObj } from '@storybook/react-vite';
import { useState } from 'react';

import { BotItemStatusIcon } from './BotItemStatusIcon';
import { Breathing } from './Breathing';
import {
  BOT_ITEM_STATUS_TEXT,
  STATUS_TEXT,
  type BotItemStatus,
  type RunStatus,
} from './status-text';
import { StatusDot } from './StatusDot';
import { NeedsYouBadge, UnreadCount } from './UnreadIndicator';

import { BotAvatar } from '@/components/bot-avatar';
import { Switch } from '@/components/ui/switch';

const meta = {
  title: 'Shared/StatusDot',
  component: StatusDot,
  args: { status: 'running' },
} satisfies Meta<typeof StatusDot>;

export default meta;
type Story = StoryObj<typeof meta>;

export const Running: Story = {};

/** 空闲不显示点：只有例外才占用注意力。 */
export const AllStates: Story = {
  render: () => (
    <ul className="flex flex-col gap-2 text-sm">
      {(Object.keys(STATUS_TEXT) as RunStatus[]).map((status) => (
        <li key={status} className="flex items-center gap-2">
          <StatusDot status={status} />
          <span>{STATUS_TEXT[status] || '空闲（不显示）'}</span>
        </li>
      ))}
      <li className="flex items-center gap-2">
        <StatusDot status="needs_you" />
        <span>Needs you（P0 暖琥珀点）</span>
      </li>
      <li className="flex items-center gap-2">
        <Breathing label="正在工作" />
        <span>正在工作的统一符号（静蓝呼吸）</span>
      </li>
    </ul>
  ),
};

/** C03 三层单色注意力阶梯与 DND 切换对比。 */
export const ThreeTierAttention: Story = {
  render: function Render() {
    const [dnd, setDnd] = useState(false);
    return (
      <div className="flex max-w-sm flex-col gap-3 rounded-lg border border-border bg-sidebar p-3">
        <label className="flex items-center justify-between border-b border-border pb-2 text-xs text-foreground">
          <span>勿扰模式（DND：P0 穿透 / Tier 2 降噪为 Tier 3）</span>
          <Switch checked={dnd} onCheckedChange={setDnd} />
        </label>

        <div className="flex items-center justify-between rounded-md px-2 py-1.5 hover:bg-accent">
          <div className="flex items-center gap-2">
            <StatusDot status="needs_you" />
            <span className="text-xs font-semibold text-foreground">
              Tier 1 · SessionRow（Needs you）
            </span>
          </div>
          <NeedsYouBadge count={2} />
        </div>

        <div className="flex items-center justify-between rounded-md px-2 py-1.5 hover:bg-accent">
          <span
            className={
              dnd
                ? 'text-xs font-normal text-muted-foreground'
                : 'text-xs font-semibold text-foreground'
            }
          >
            Tier 2 · 未静音未读（纯单色去红噪）
          </span>
          <UnreadCount count={12} dnd={dnd} />
        </div>

        <div className="flex items-center justify-between rounded-md px-2 py-1.5 hover:bg-accent">
          <span className="text-xs text-muted-foreground">
            Tier 3 · 静音未读（雾灰 + BellOff）
          </span>
          <UnreadCount count={8} muted dnd={dnd} />
        </div>

        <div className="flex items-center justify-between rounded-md px-2 py-1.5 hover:bg-accent">
          <div className="flex items-center gap-2">
            <Breathing label="运行中" />
            <span className="text-xs text-foreground">
              Running（静蓝呼吸，不受 DND 影响）
            </span>
          </div>
        </div>
      </div>
    );
  },
};

/** md (32px) & lg (48px) 严格同心 2px 径向镂空透底验证 + xs/sm 禁叠加同行 sibling。 */
export const ConcentricMaskHoverProof: Story = {
  render: () => (
    <div className="flex max-w-md flex-col gap-4">
      <div className="flex flex-col gap-1.5">
        <span className="text-xs font-medium text-muted-foreground">
          md (32px) / lg (48px) 在 normal / hover (bg-accent) / selected
          底色下透出真实 2px 缝隙
        </span>
        {(
          [
            { label: 'Normal (bg-sidebar)', rowCls: 'bg-sidebar' },
            { label: 'Hover (bg-accent)', rowCls: 'bg-accent' },
            { label: 'Canvas (bg-background)', rowCls: 'bg-background' },
          ] as const
        ).map((row) => (
          <div
            key={row.label}
            className={`flex items-center justify-between rounded-md border border-border px-3 py-2 ${row.rowCls}`}
          >
            <span className="text-xs text-foreground">{row.label}</span>
            <div className="flex items-center gap-3">
              <BotAvatar
                avatar="preset:turtle"
                name="Lead"
                size="md"
                status="needs_you"
              />
              <BotAvatar
                avatar="preset:astronaut"
                name="Frontend"
                size="md"
                status="running"
              />
              <BotAvatar
                avatar="preset:fox"
                name="Designer"
                size="lg"
                status="needs_you"
              />
              <BotAvatar
                avatar="preset:studio"
                name="Reviewer"
                size="lg"
                status="running"
              />
            </div>
          </div>
        ))}
      </div>

      <div className="flex flex-col gap-1.5">
        <span className="text-xs font-medium text-muted-foreground">
          xs (18px) &amp; sm (22px) 严禁叠加角标，强制同行 flex sibling 排布
        </span>
        <div className="flex items-center gap-5 rounded-md border border-border bg-sidebar px-3 py-2">
          <BotAvatar
            avatar="preset:turtle"
            name="Lead"
            size="xs"
            status="needs_you"
          />
          <BotAvatar
            avatar="preset:owl"
            name="Researcher"
            size="xs"
            status="running"
          />
          <BotAvatar
            avatar="preset:fox"
            name="Designer"
            size="sm"
            status="needs_you"
          />
          <BotAvatar
            avatar="preset:panda"
            name="Backend"
            size="sm"
            status="running"
          />
        </div>
      </div>
    </div>
  ),
};

/** C03 BotItemStatusIcon (10×10px) 五态精确几何 SVG。 */
export const BotItemStatusIcons: Story = {
  render: () => {
    const statuses: readonly BotItemStatus[] = [
      'needs_you',
      'in_progress',
      'waiting',
      'done',
      'canceled',
    ];
    return (
      <div className="flex flex-col gap-2 rounded-lg border border-border bg-card p-3 sm:max-w-xs">
        {statuses.map((status) => (
          <div key={status} className="flex items-center gap-2 text-xs">
            <BotItemStatusIcon status={status} />
            <span
              className={
                status === 'needs_you'
                  ? 'font-medium text-warning'
                  : status === 'canceled'
                    ? 'text-muted-foreground line-through'
                    : 'text-foreground'
              }
            >
              {BOT_ITEM_STATUS_TEXT[status]}
            </span>
          </div>
        ))}
      </div>
    );
  },
};

export const WorstCase: Story = {
  render: () => (
    <div className="flex w-64 flex-col gap-2 rounded-lg border border-border bg-sidebar p-2.5">
      <div className="flex items-center gap-2 rounded-md bg-accent px-2 py-1.5">
        <BotAvatar
          avatar={null}
          name="超长无图降级机器人"
          size="md"
          status="needs_you"
        />
        <div className="min-w-0 flex-1">
          <div className="truncate text-xs font-semibold text-foreground">
            SuperLongWorkspaceBotName_WithZeroAvatarFallback_2026
          </div>
          <div className="truncate text-2xs text-warning">
            128 need you · 待审批高危终端命令
          </div>
        </div>
        <NeedsYouBadge count={128} />
      </div>

      <div className="flex items-center gap-2 rounded-md px-2 py-1.5">
        <BotAvatar
          avatar="preset:unknown-legacy"
          name="Orchestrator"
          size="md"
          status="running"
        />
        <span className="min-w-0 flex-1 truncate text-xs font-semibold text-foreground">
          极高未读计数溢出验证_OverflowTest
        </span>
        <UnreadCount count={1204} />
      </div>

      <div className="flex items-center gap-2 rounded-md px-2 py-1.5">
        <BotAvatar avatar={undefined} size="sm" status="failed" />
        <span className="min-w-0 flex-1 truncate text-xs text-muted-foreground">
          静音通道超大未读计数与无名降级图标
        </span>
        <UnreadCount count={999} muted />
      </div>
    </div>
  ),
};
