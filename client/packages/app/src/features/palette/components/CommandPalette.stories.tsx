import type { Meta, StoryObj } from '@storybook/react-vite';
import { useEffect } from 'react';

import { CommandPalette } from './CommandPalette';

import { getUiState } from '@/store/ui';

function OpenPalette() {
  useEffect(() => getUiState().openPalette(), []);
  return <CommandPalette />;
}

const meta = {
  title: 'Palette/CommandPalette',
  component: OpenPalette,
  parameters: { layout: 'fullscreen' },
} satisfies Meta<typeof OpenPalette>;

export default meta;

/** ⌘J：只回答“去哪”——打开会话、新建、切换连接、设置与外观。 */
export const Root: StoryObj<typeof meta> = {};
