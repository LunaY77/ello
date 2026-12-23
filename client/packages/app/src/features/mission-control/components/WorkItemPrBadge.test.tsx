import { render, screen } from '@testing-library/react';
import { describe, expect, it } from 'vitest';

import { WorkItemPrBadge } from './WorkItemPrBadge';

import { TooltipProvider } from '@/components/ui/tooltip';
import type { GitHubLinkSnapshotView } from '@/lib/api';

const SAMPLE: GitHubLinkSnapshotView = {
  host: 'github.com',
  owner: 'LunaY77',
  repo: 'ello',
  kind: 'pr',
  number: 145,
  title: 'feat(github): connector',
  url: 'https://github.com/LunaY77/ello/pull/145',
  state: 'open',
  mergeable: 'mergeable',
  ci_status: 'passed',
  ci_summary: '5/5 passed',
  unresolved_threads: 0,
  head_sha: '9d19146e',
  base_branch: 'dev',
  synced_at: '2026-12-13T08:00:00Z',
};

describe('WorkItemPrBadge', () => {
  it('renders open, mergeable, and passed CI state', () => {
    render(
      <TooltipProvider>
        <WorkItemPrBadge snapshot={SAMPLE} />
      </TooltipProvider>,
    );
    const badge = screen
      .getByText('#145')
      .closest('[data-slot="work-item-pr-badge"]');
    expect(badge).not.toBeNull();
    expect(badge).toHaveTextContent('OPEN');
    expect(badge).toHaveTextContent('MERGEABLE');
    const ciChip = screen.getByLabelText('CI passed');
    expect(ciChip).toHaveTextContent(/^CI$/);
  });

  it('renders conflict, failed CI, and unresolved threads count', () => {
    render(
      <TooltipProvider>
        <WorkItemPrBadge
          snapshot={{
            ...SAMPLE,
            mergeable: 'conflicted',
            ci_status: 'failed',
            unresolved_threads: 2,
          }}
        />
      </TooltipProvider>,
    );
    expect(screen.getByText('CONFLICT')).toBeInTheDocument();
    expect(screen.getByLabelText('CI failed')).toHaveTextContent(/^CI$/);
    expect(screen.getByText('2')).toBeInTheDocument();
  });

  it('hides CI badge when PR is already merged', () => {
    render(
      <TooltipProvider>
        <WorkItemPrBadge
          snapshot={{
            ...SAMPLE,
            state: 'merged',
            ci_status: 'passed',
          }}
        />
      </TooltipProvider>,
    );
    expect(screen.getByText('MERGED')).toBeInTheDocument();
    expect(screen.queryByLabelText('CI passed')).not.toBeInTheDocument();
  });
});
