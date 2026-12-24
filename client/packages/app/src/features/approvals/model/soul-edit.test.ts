import { describe, expect, it } from 'vitest';

import {
  countUnifiedDiffChanges,
  extractSoulEditProposalFromInbox,
  extractSoulEditProposalFromNotice,
  isSoulEditInboxItem,
  parseSoulProposalStatus,
  parseUnifiedDiffLines,
} from './soul-edit';

import type { InboxItem } from '@/lib/api';

const SAMPLE_DIFF = [
  '--- a/SOUL.md',
  '+++ b/SOUL.md',
  '@@ -10,4 +10,5 @@',
  ' ## Coding Style',
  '-Always use tabs.',
  '+Always use 2-space indentation.',
  '+Write thorough TSDoc comments.',
  ' Keep functions concise.',
].join('\n');

describe('soul-edit pure helpers', () => {
  it('parses unified diff lines with accurate old/new line numbers and skips file headers', () => {
    const lines = parseUnifiedDiffLines(SAMPLE_DIFF);
    expect(lines).toEqual([
      {
        kind: 'hunk',
        oldLine: null,
        newLine: null,
        marker: '',
        text: '@@ -10,4 +10,5 @@',
      },
      {
        kind: 'context',
        oldLine: 10,
        newLine: 10,
        marker: ' ',
        text: '## Coding Style',
      },
      {
        kind: 'del',
        oldLine: 11,
        newLine: null,
        marker: '-',
        text: 'Always use tabs.',
      },
      {
        kind: 'add',
        oldLine: null,
        newLine: 11,
        marker: '+',
        text: 'Always use 2-space indentation.',
      },
      {
        kind: 'add',
        oldLine: null,
        newLine: 12,
        marker: '+',
        text: 'Write thorough TSDoc comments.',
      },
      {
        kind: 'context',
        oldLine: 12,
        newLine: 13,
        marker: ' ',
        text: 'Keep functions concise.',
      },
    ]);
    expect(countUnifiedDiffChanges(SAMPLE_DIFF)).toEqual({
      added: 2,
      removed: 1,
    });
  });

  it('extracts normalized proposal from InboxItem(kind === soul_edit) and strips @ from bot_name', () => {
    const item = {
      id: 'inb_soul_1',
      kind: 'soul_edit',
      state: 'pending',
      bot_id: 'bot_coder',
      session_id: 'ses_1',
      run_id: 'run_1',
      title: 'SOUL.md edit proposal',
      summary: 'Align style rules',
      payload: {
        bot_id: 'bot_coder',
        bot_name: '@coder',
        base_sha256: 'abc123',
        proposed_sha256: 'def456',
        unified_diff: SAMPLE_DIFF,
        reason: '对齐团队 2 空格缩进与注释规范',
      },
      resolution: null,
      created_at: '2026-12-20T00:00:00Z',
      resolved_at: null,
      expires_at: null,
      revision: 1,
    } as unknown as InboxItem;

    expect(isSoulEditInboxItem(item)).toBe(true);
    const extracted = extractSoulEditProposalFromInbox(item);
    expect(extracted).toMatchObject({
      inboxItemId: 'inb_soul_1',
      botId: 'bot_coder',
      botName: 'coder',
      addedLines: 2,
      removedLines: 1,
      reason: '对齐团队 2 空格缩进与注释规范',
      status: 'pending',
    });
  });

  it('normalizes status transitions from system.notice metadata and inbox resolutions without falling back cancelled/ignored/unknown to pending', () => {
    expect(parseSoulProposalStatus('pending')).toBe('pending');
    expect(parseSoulProposalStatus('resolved', 'allow')).toBe('approved');
    expect(parseSoulProposalStatus('rejected', 'deny')).toBe('rejected');
    expect(parseSoulProposalStatus('approved')).toBe('approved');
    expect(parseSoulProposalStatus('cancelled')).toBe('cancelled');
    expect(parseSoulProposalStatus('ignored')).toBe('ignored');
    expect(parseSoulProposalStatus('expired')).toBe('expired');
    expect(parseSoulProposalStatus('superseded')).toBe('superseded');
    expect(parseSoulProposalStatus('unexpected_terminal')).toBe('ignored');
    expect(parseSoulProposalStatus('unexpected_terminal')).not.toBe('pending');

    const fromNotice = extractSoulEditProposalFromNotice(
      {
        inbox_item_id: 'inb_soul_2',
        bot_id: 'bot_reviewer',
        bot_name: '@reviewer',
        unified_diff: SAMPLE_DIFF,
        added_lines: 6,
        removed_lines: 2,
        status: 'pending',
      },
      'fallback',
    );
    expect(fromNotice).toMatchObject({
      inboxItemId: 'inb_soul_2',
      botName: 'reviewer',
      addedLines: 6,
      removedLines: 2,
      status: 'pending',
    });
  });
});
