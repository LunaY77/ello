import type { Meta, StoryObj } from '@storybook/react-vite';

import { Kbd } from './Kbd';

const meta = {
  title: 'UI/Kbd',
  component: Kbd,
  args: { children: '⌘J' },
} satisfies Meta<typeof Kbd>;

export default meta;
export const Default: StoryObj<typeof meta> = {};
