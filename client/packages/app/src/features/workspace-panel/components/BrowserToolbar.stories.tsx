import type { Meta, StoryObj } from '@storybook/react-vite';
import { useState } from 'react';

import { BrowserToolbar, type BrowserToolbarProps } from './BrowserToolbar';

interface BrowserToolbarStoryHostProps extends Omit<
  BrowserToolbarProps,
  | 'urlInput'
  | 'committedUrl'
  | 'onUrlInputChange'
  | 'onUrlSubmit'
  | 'onUrlBlur'
  | 'onBack'
  | 'onForward'
  | 'onReloadOrStop'
  | 'onToggleInspect'
  | 'onAddScreenshot'
  | 'onOpenExternal'
> {
  initialUrl: string;
  widthClass?: string;
}

function BrowserToolbarStoryHost({
  initialUrl,
  widthClass = 'w-[520px]',
  inspectMode: initialInspect,
  devtoolsOpen: initialDevTools = false,
  ...props
}: BrowserToolbarStoryHostProps) {
  const [urlInput, setUrlInput] = useState(initialUrl);
  const [committedUrl, setCommittedUrl] = useState(initialUrl);
  const [inspectMode, setInspectMode] = useState(initialInspect);
  const [devtoolsOpen, setDevtoolsOpen] = useState(initialDevTools);

  return (
    <div
      className={`max-w-full overflow-hidden rounded-lg border border-border bg-card ${widthClass}`}
    >
      <BrowserToolbar
        {...props}
        urlInput={urlInput}
        committedUrl={committedUrl}
        inspectMode={inspectMode}
        devtoolsOpen={devtoolsOpen}
        onUrlInputChange={setUrlInput}
        onUrlSubmit={() => {
          setCommittedUrl(urlInput);
        }}
        onUrlBlur={() => undefined}
        onBack={() => undefined}
        onForward={() => undefined}
        onReloadOrStop={() => undefined}
        onToggleInspect={() => {
          setInspectMode((prev) => !prev);
        }}
        onAddScreenshot={() => undefined}
        onOpenExternal={() => undefined}
        onToggleDevTools={() => {
          setDevtoolsOpen((prev) => !prev);
        }}
        onNewSubTab={() => undefined}
      />
    </div>
  );
}

const meta: Meta<typeof BrowserToolbarStoryHost> = {
  title: 'Features/WorkspacePanel/BrowserToolbar',
  component: BrowserToolbarStoryHost,
  parameters: { layout: 'centered' },
};

export default meta;
type Story = StoryObj<typeof BrowserToolbarStoryHost>;

export const Default: Story = {
  args: {
    initialUrl: 'http://localhost:5173/dashboard',
    urlError: null,
    canGoBack: true,
    canGoForward: false,
    loading: false,
    inspectMode: false,
    capturingScreenshot: false,
  },
};

export const Narrow320px: Story = {
  args: {
    widthClass: 'w-[320px]',
    initialUrl:
      'https://docs.github.com/en/authentication/securing-your-account',
    urlError: null,
    canGoBack: true,
    canGoForward: true,
    loading: false,
    inspectMode: false,
    capturingScreenshot: false,
  },
};

export const InspectActive: Story = {
  args: {
    initialUrl: 'https://staging.ello.dev/sessions/42',
    urlError: null,
    canGoBack: true,
    canGoForward: false,
    loading: false,
    inspectMode: true,
    capturingScreenshot: false,
  },
};

export const LoadingAndError: Story = {
  args: {
    initialUrl: 'not a valid url',
    urlError:
      '请输入有效的网址，例如 http://localhost:5173 或 https://example.com',
    canGoBack: false,
    canGoForward: false,
    loading: true,
    inspectMode: false,
    capturingScreenshot: false,
  },
};

export const DarkMode: Story = {
  globals: { theme: 'dark' },
  args: {
    widthClass: 'w-[420px]',
    initialUrl: 'https://github.com/LunaY77/ello/issues/82',
    urlError: null,
    canGoBack: true,
    canGoForward: false,
    loading: false,
    inspectMode: false,
    capturingScreenshot: false,
    devtoolsOpen: true,
  },
};

export const WorstCase: Story = {
  args: {
    widthClass: 'w-[320px]',
    initialUrl:
      'https://very-long-staging-subdomain.internal.ello-workbench.example.com/organizations/platform-engineering/deployments/2026-12-06/preview?tab=diagnostics&region=ap-northeast-1&trace=9988776655',
    urlError: null,
    canGoBack: true,
    canGoForward: true,
    loading: true,
    inspectMode: true,
    capturingScreenshot: true,
  },
};
