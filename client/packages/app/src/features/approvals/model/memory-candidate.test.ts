import { describe, expect, it } from 'vitest';

import {
  extractMemoryCandidateFromInbox,
  formatMemorySourceTrustLabel,
  isMemoryCandidateInboxItem,
  parseMemoryCandidateStatus,
} from './memory-candidate';

import type { InboxItem } from '@/lib/api';

function makeCandidateInboxItem(overrides: Partial<InboxItem> = {}): InboxItem {
  return {
    id: 'inb_cand_1',
    kind: 'memory_candidate',
    state: 'pending',
    outcome: null,
    bot_id: 'bot_dev',
    session_id: 'ses_1',
    run_id: 'run_1',
    call_id: null,
    title: 'Deploy schedule note',
    summary: 'Proposed project memory',
    payload: {
      bot_id: 'bot_dev',
      scope: 'project',
      project_id: 'proj_ello',
      topic_name: 'deploy-schedule',
      description: 'Deploy window confirmed',
      proposed_diff: 'Deploy window is Tuesday 10:00 UTC.',
      memory_type: 'project',
      source: 'untrusted:connector',
      confidence: 0.9,
    },
    resolution: null,
    args_hash: 'hash_abc',
    revision: 2,
    expires_at: null,
    resolved_at: null,
    created_at: '2026-12-27T00:00:00Z',
    ...overrides,
  };
}

describe('memory-candidate helpers', () => {
  it('identifies memory_candidate items and normalizes project-scoped payload', () => {
    const item = makeCandidateInboxItem();
    expect(isMemoryCandidateInboxItem(item)).toBe(true);
    expect(isMemoryCandidateInboxItem({ kind: 'choice' })).toBe(false);

    const parsed = extractMemoryCandidateFromInbox(item, {
      botName: '@developer',
      projectName: 'ello',
    });
    expect(parsed.botName).toBe('developer');
    expect(parsed.scope).toBe('project');
    expect(parsed.projectId).toBe('proj_ello');
    expect(parsed.projectName).toBe('ello');
    expect(parsed.topicName).toBe('deploy-schedule');
    expect(parsed.proposedBody).toBe('Deploy window is Tuesday 10:00 UTC.');
    expect(parsed.source).toBe('untrusted:connector');
    expect(parsed.status).toBe('pending');
  });

  it('normalizes status transitions and source trust labels accurately', () => {
    expect(parseMemoryCandidateStatus('pending')).toBe('pending');
    expect(parseMemoryCandidateStatus('resolved', 'approved')).toBe('approved');
    expect(parseMemoryCandidateStatus('resolved', 'denied')).toBe('rejected');
    expect(parseMemoryCandidateStatus('rejected')).toBe('rejected');
    expect(parseMemoryCandidateStatus('expired')).toBe('expired');

    const untrusted = formatMemorySourceTrustLabel('untrusted:webhook');
    expect(untrusted.untrusted).toBe(true);
    expect(untrusted.label.en).toBe('External · webhook');

    const owner = formatMemorySourceTrustLabel('owner');
    expect(owner.untrusted).toBe(false);
    expect(owner.label.en).toBe('Owner');
  });
});
