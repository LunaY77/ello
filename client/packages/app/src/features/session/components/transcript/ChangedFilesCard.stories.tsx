import type { Meta, StoryObj } from '@storybook/react-vite';
import { fn } from 'storybook/test';

import { ChangedFilesCard, type ChangedFileItem } from './ChangedFilesCard';

const meta = {
  title: 'Transcript/ChangedFilesCard',
  component: ChangedFilesCard,
  parameters: { layout: 'padded' },
  args: {
    onOpenFile: fn(),
  },
  decorators: [
    (Story) => <div className="w-[720px] max-w-full">{Story()}</div>,
  ],
} satisfies Meta<typeof ChangedFilesCard>;

export default meta;
type Story = StoryObj<typeof meta>;

const SAMPLE_FILES: ChangedFileItem[] = [
  {
    path: 'client/packages/app/src/features/session/components/transcript/ChangedFilesCard.tsx',
    added: 184,
    deleted: 0,
  },
  {
    path: 'client/packages/app/src/features/session/components/transcript/TurnRail.tsx',
    added: 112,
    deleted: 48,
  },
  {
    path: 'client/packages/app/src/index.css',
    added: 24,
    deleted: 6,
  },
  {
    path: 'client/packages/desktop-electron/src/desktop-ipc.ts',
    added: 92,
    deleted: 4,
  },
];

export const Default: Story = {
  args: {
    files: SAMPLE_FILES,
    defaultExpanded: true,
  },
};

export const Collapsed: Story = {
  args: {
    files: SAMPLE_FILES,
    defaultExpanded: false,
  },
};

export const OverflowFolded: Story = {
  args: {
    files: [
      ...SAMPLE_FILES,
      {
        path: 'client/packages/app/src/features/session/components/transcript/SelectionActionToolbar.tsx',
        added: 210,
        deleted: 0,
      },
      {
        path: 'client/packages/app/src/features/session/components/composer/ComposerQuoteChip.tsx',
        added: 145,
        deleted: 0,
      },
      {
        path: 'docs/very/deeply/nested/workspace/architecture/uat-polish-checklist-2026-final.md',
        added: 36,
        deleted: 12,
      },
    ],
    defaultExpanded: true,
  },
};

export const WithInlinePatches: Story = {
  args: {
    files: [
      {
        path: 'index.html',
        changeType: 'modified',
        added: 2,
        deleted: 1,
        patch: [
          '--- a/index.html',
          '+++ b/index.html',
          '@@ -1,3 +1,4 @@',
          ' <html>',
          '-  <title>Old</title>',
          '+  <title>New Ello UI</title>',
          '+  <meta charset="utf-8" />',
          ' </html>',
        ].join('\n'),
      },
      {
        path: 'src/deprecated.ts',
        changeType: 'deleted',
        added: 0,
        deleted: 2,
        patch: [
          '--- a/src/deprecated.ts',
          '+++ /dev/null',
          '@@ -1,2 +0,0 @@',
          '-export const deprecatedFlag = true;',
          '-export const unused = 42;',
        ].join('\n'),
      },
    ],
    defaultExpanded: true,
  },
};

export const HtmlDiffWithPreviewAction: Story = {
  args: {
    onPreviewHtml: fn(),
    files: [
      {
        path: 'prototypes/dashboard.html',
        changeType: 'modified',
        added: 42,
        deleted: 8,
      },
      {
        path: 'client/packages/app/src/features/code-review/components/CodeBrowserPanel.tsx',
        changeType: 'modified',
        added: 85,
        deleted: 12,
      },
    ],
    defaultExpanded: true,
  },
};
