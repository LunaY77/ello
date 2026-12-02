import type { Meta, StoryObj } from '@storybook/react-vite';
import { useState } from 'react';

import { ImageLightboxModal } from './ImageLightboxModal';

import { Button } from '@/components/ui/button';

const SAMPLE_PREVIEW =
  'data:image/svg+xml;utf8,' +
  encodeURIComponent(
    '<svg xmlns="http://www.w3.org/2000/svg" width="800" height="450" viewBox="0 0 800 450"><rect width="800" height="450" fill="#181a20"/><rect x="80" y="60" width="640" height="330" rx="16" fill="#232631" stroke="#3b82f6" stroke-width="2"/><text x="400" y="235" text-anchor="middle" fill="#f4f4f5" font-family="sans-serif" font-size="28">Ello Embedded Browser Screenshot</text></svg>',
  );

function LightboxStoryHost({ defaultOpen = true }: { defaultOpen?: boolean }) {
  const [open, setOpen] = useState(defaultOpen);
  return (
    <div className="flex min-h-[240px] items-center justify-center p-6">
      <Button
        type="button"
        onClick={() => {
          setOpen(true);
        }}
      >
        打开图片预览
      </Button>
      <ImageLightboxModal
        src={open ? SAMPLE_PREVIEW : null}
        fileName="screenshot-www.baidu.com-180500.png"
        onClose={() => {
          setOpen(false);
        }}
      />
    </div>
  );
}

const meta: Meta<typeof LightboxStoryHost> = {
  title: 'Components/ImageLightboxModal',
  component: LightboxStoryHost,
  parameters: { layout: 'centered' },
};

export default meta;
type Story = StoryObj<typeof LightboxStoryHost>;

export const TriggerClosed: Story = {
  args: { defaultOpen: false },
};

export const OpenPreview: Story = {
  args: { defaultOpen: true },
};
