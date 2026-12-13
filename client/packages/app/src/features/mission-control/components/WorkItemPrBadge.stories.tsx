import type { Meta, StoryObj } from '@storybook/react-vite';

import { WorkItemPrBadge } from './WorkItemPrBadge';

import type { GitHubLinkSnapshotView } from '@/lib/api';

const BASE_SNAPSHOT: GitHubLinkSnapshotView = {
  host: 'github.com',
  owner: 'LunaY77',
  repo: 'ello',
  kind: 'pr',
  number: 145,
  title: 'feat(github): zero-config gh connector and ETag 304 polling',
  url: 'https://github.com/LunaY77/ello/pull/145',
  state: 'open',
  mergeable: 'mergeable',
  ci_status: 'passed',
  ci_summary: '5/5 passed',
  unresolved_threads: 0,
  head_sha: '9d19146ea023',
  base_branch: 'dev',
  synced_at: '2026-12-13T08:00:00Z',
};

const meta = {
  title: 'MissionControl/WorkItemPrBadge',
  component: WorkItemPrBadge,
  parameters: { layout: 'centered' },
} satisfies Meta<typeof WorkItemPrBadge>;

export default meta;
type Story = StoryObj<typeof meta>;

export const OpenCiPassed: Story = {
  args: {
    snapshot: BASE_SNAPSHOT,
    compact: false,
  },
};

export const ConflictAndCiFailed: Story = {
  args: {
    snapshot: {
      ...BASE_SNAPSHOT,
      number: 146,
      mergeable: 'conflicted',
      ci_status: 'failed',
      ci_summary: '1 failed (4/5 passed)',
      unresolved_threads: 3,
    },
    compact: false,
  },
};

export const CiPendingCompact: Story = {
  args: {
    snapshot: {
      ...BASE_SNAPSHOT,
      number: 147,
      mergeable: 'unknown',
      ci_status: 'pending',
      ci_summary: '2/5 passed (3 running)',
    },
    compact: true,
  },
};

export const Merged: Story = {
  args: {
    snapshot: {
      ...BASE_SNAPSHOT,
      number: 144,
      state: 'merged',
      ci_status: 'passed',
    },
    compact: false,
  },
};

export const DraftNeutral: Story = {
  args: {
    snapshot: {
      ...BASE_SNAPSHOT,
      number: 148,
      state: 'draft',
      mergeable: 'unknown',
      ci_status: 'neutral',
      ci_summary: '0 checks',
    },
    compact: false,
  },
};

export const WorstCaseOverflow: Story = {
  args: {
    snapshot: {
      ...BASE_SNAPSHOT,
      owner: 'very-long-enterprise-organization-name-that-overflows',
      repo: 'monorepo-service-platform-with-extremely-long-repository-slug',
      number: 999999,
      title:
        'feat(ultra-long): 极长标题测试包含中文、English、emoji 🚀 与不可断行标识符_aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa',
      mergeable: 'conflicted',
      ci_status: 'failed',
      ci_summary: '12 failed (108/120 passed)',
      unresolved_threads: 42,
    },
    compact: false,
  },
};
