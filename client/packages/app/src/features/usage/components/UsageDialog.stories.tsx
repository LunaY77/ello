import type { Meta, StoryObj } from '@storybook/react-vite';
import { fn } from 'storybook/test';

import { UsageDialog } from './UsageDialog';

const meta = {
  title: 'Usage/UsageDialog',
  component: UsageDialog,
  args: {
    openOverride: true,
    onOpenChangeOverride: fn(),
  },
  decorators: [
    (Story) => (
      <div className="min-h-[120px] p-4">
        <Story />
      </div>
    ),
  ],
} satisfies Meta<typeof UsageDialog>;

export default meta;
type Story = StoryObj<typeof meta>;

export const Default: Story = {};

export const Empty: Story = {
  args: {
    emptyOverride: true,
  },
};

export const Loading: Story = {
  args: {
    loadingOverride: true,
  },
};

export const Error: Story = {
  args: {
    errorOverride:
      'GET /v1/usage returned 503: SQLite usage ledger unavailable',
  },
};

export const Overflow: Story = {
  args: {
    initialRange: '90d',
    overflowOverride: true,
  },
};

export const TokensView: Story = {
  args: {
    initialTab: 'tokens',
  },
};

export const LimitsView: Story = {
  args: {
    initialTab: 'limits',
  },
};

export const LimitsEmpty: Story = {
  args: {
    initialTab: 'limits',
    emptyOverride: true,
  },
};
