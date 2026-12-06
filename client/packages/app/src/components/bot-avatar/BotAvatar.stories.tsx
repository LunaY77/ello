import type { Meta, StoryObj } from '@storybook/react-vite';
import { useState } from 'react';

import { BOT_AVATAR_PRESETS } from './avatar-presets';
import { BotAvatar } from './BotAvatar';
import { BotAvatarPicker } from './BotAvatarPicker';

const meta = {
  title: 'Shared/BotAvatar',
  component: BotAvatar,
} satisfies Meta<typeof BotAvatar>;

export default meta;
type Story = StoryObj<typeof meta>;

/** C04 · 9 枚既有 Orca 团队默认头像在 Sidebar 底色下的清晰度与 Dark 防融边校验。 */
export const NinePresetsGallery: Story = {
  render: () => (
    <div className="grid max-w-lg grid-cols-3 gap-3 rounded-xl border border-border bg-sidebar p-4">
      {BOT_AVATAR_PRESETS.map((preset) => (
        <div
          key={preset.key}
          className="flex items-center gap-2.5 rounded-lg border border-border bg-card p-2"
        >
          <BotAvatar avatar={preset.key} name={preset.label.en} size="md" />
          <div className="min-w-0 flex-1">
            <div className="truncate text-xs font-medium text-foreground">
              {preset.label.zh}
            </div>
            <div className="truncate font-mono text-[10px] text-muted-foreground">
              {preset.key}
            </div>
          </div>
        </div>
      ))}
    </div>
  ),
};

/** 四尺寸标尺：xs(18) / sm(22) / md(32) / lg(48) 及状态角标规则。 */
export const SizeScaleAndStatus: Story = {
  render: () => (
    <div className="flex flex-col gap-4 rounded-xl border border-border bg-sidebar p-4">
      <div className="flex flex-wrap items-end gap-5">
        <div className="flex flex-col items-center gap-1.5">
          <BotAvatar
            avatar="preset:lead"
            name="Lead"
            size="xs"
            status="needs_you"
          />
          <span className="font-mono text-[10px] text-muted-foreground">
            xs (18px)
          </span>
        </div>
        <div className="flex flex-col items-center gap-1.5">
          <BotAvatar
            avatar="preset:designer"
            name="Designer"
            size="sm"
            status="running"
          />
          <span className="font-mono text-[10px] text-muted-foreground">
            sm (22px)
          </span>
        </div>
        <div className="flex flex-col items-center gap-1.5">
          <BotAvatar
            avatar="preset:frontend"
            name="Frontend"
            size="md"
            status="needs_you"
          />
          <span className="font-mono text-[10px] text-muted-foreground">
            md (32px)
          </span>
        </div>
        <div className="flex flex-col items-center gap-1.5">
          <BotAvatar
            avatar="preset:studio"
            name="Reviewer"
            size="lg"
            status="running"
          />
          <span className="font-mono text-[10px] text-muted-foreground">
            lg (48px)
          </span>
        </div>
      </div>
    </div>
  ),
};

/** 3×3 规整静音头像选择器（44×44px 按钮内嵌 32px 裸图 + 纯中性选中圈）。 */
export const PickerInteractive: Story = {
  render: function Render() {
    const [avatar, setAvatar] = useState<string>('preset:turtle');
    return (
      <div className="flex max-w-xs flex-col gap-4 rounded-xl border border-border bg-popover p-4">
        <div className="flex items-center gap-2.5">
          <BotAvatar avatar={avatar || null} name="Ello Bot" size="lg" />
          <div className="min-w-0 flex-1">
            <div className="text-xs font-medium text-foreground">当前预览</div>
            <div className="truncate font-mono text-[10px] text-muted-foreground">
              {avatar || 'null（中性首字母降级）'}
            </div>
          </div>
        </div>
        <BotAvatarPicker
          avatar={avatar}
          onChange={(patch) => {
            if (patch.avatar !== undefined) {
              setAvatar(patch.avatar);
            }
          }}
        />
      </div>
    );
  },
};

export const WorstCase: Story = {
  render: () => (
    <div className="flex max-w-md flex-col gap-3 rounded-xl border border-border bg-sidebar p-4">
      <div className="flex flex-wrap items-center gap-3">
        <BotAvatar avatar={null} name="alpha-bot" size="md" />
        <BotAvatar avatar={undefined} name="中文领航员" size="md" />
        <BotAvatar avatar="preset:nonexistent" name="   spaced" size="md" />
        <BotAvatar avatar={null} icon="code" size="md" />
        <BotAvatar avatar={null} icon="shield" size="lg" status="needs_you" />
        <BotAvatar avatar={null} name="🚀" size="lg" status="running" />
      </div>
      <p className="text-2xs text-muted-foreground">
        覆盖 avatar=null/undefined/未知 key
        中性单色首字母降级、无名回退线性图标、Emoji 与中英文首字。
      </p>
    </div>
  ),
};
