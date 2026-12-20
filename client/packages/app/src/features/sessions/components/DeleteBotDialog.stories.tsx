import type { Meta, StoryObj } from '@storybook/react-vite';
import { fn } from 'storybook/test';

import { DeleteBotDialog } from './DeleteBotDialog';

import { createDefaultBots } from '@/testing/fake-seed';

const seedBots = createDefaultBots('2026-11-23T08:00:00.000Z');
const [primaryBot] = seedBots;
if (!primaryBot) {
  throw new Error('Missing seed bots for DeleteBotDialog stories');
}

const meta = {
  title: 'Sessions/DeleteBotDialog',
  component: DeleteBotDialog,
  args: {
    open: true,
    bot: primaryBot,
    allBots: seedBots,
    ownedWorktreeCount: 2,
    onOpenChange: fn(),
    onHardDelete: fn(() => Promise.resolve()),
  },
  decorators: [
    (Story) => <div className="min-h-[360px] w-[520px]">{Story()}</div>,
  ],
} satisfies Meta<typeof DeleteBotDialog>;

export default meta;
type Story = StoryObj<typeof meta>;

export const ReassignToCandidate: Story = {};

export const SingleBotOrphanDelete: Story = {
  args: {
    allBots: [primaryBot],
    ownedWorktreeCount: 0,
  },
};
