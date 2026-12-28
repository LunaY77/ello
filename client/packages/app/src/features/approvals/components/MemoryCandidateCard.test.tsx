import { screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { beforeEach, describe, expect, it, vi } from 'vitest';

import type { MemoryCandidateData } from '../model/memory-candidate';

import { MemoryCandidateCard } from './MemoryCandidateCard';

import { getPrefsActions } from '@/store/prefs';
import { renderWithProviders } from '@/testing/RenderWithProviders';

const SAMPLE_CANDIDATE: MemoryCandidateData = {
  inboxItemId: 'inb_mem_1',
  botId: 'bot_dev',
  botName: 'developer',
  scope: 'project',
  projectId: 'proj_ello',
  projectName: 'ello',
  topicName: 'deploy-window',
  description: 'Connector deployment schedule proposal',
  proposedBody: 'Deploy window moved to Tuesday 10:00 UTC.',
  memoryType: 'project',
  source: 'untrusted:connector',
  sourceSessionId: 'ses_1',
  confidence: 0.9,
  status: 'pending',
  revision: 1,
};

describe('MemoryCandidateCard', () => {
  beforeEach(() => {
    getPrefsActions().setLocale('zh-CN');
  });

  it('supports approve, edit_accept, and reject workflows cleanly', async () => {
    const user = userEvent.setup();
    const onResolve = vi.fn().mockResolvedValue(undefined);

    const { unmount } = renderWithProviders(
      <MemoryCandidateCard
        candidate={SAMPLE_CANDIDATE}
        onResolve={onResolve}
      />,
    );

    expect(
      screen.getByTestId('memory-candidate-card-inb_mem_1'),
    ).toBeInTheDocument();
    expect(
      screen.getByTestId('memory-candidate-source-inb_mem_1'),
    ).toHaveTextContent('外部来源 · connector');
    expect(
      screen.getByTestId('memory-candidate-scope-inb_mem_1'),
    ).toHaveTextContent('项目 · ello');

    // Edit & approve flow
    await user.click(screen.getByTestId('memory-candidate-edit-inb_mem_1'));
    const editor = screen.getByTestId('memory-candidate-editor-inb_mem_1');
    await user.clear(editor);
    await user.type(editor, 'Confirmed Tuesday 10:00 UTC.');
    await user.click(
      screen.getByTestId('memory-candidate-save-approve-inb_mem_1'),
    );

    expect(onResolve).toHaveBeenCalledWith(
      'edit_accept',
      'Confirmed Tuesday 10:00 UTC.',
    );
    expect(
      await screen.findByTestId('memory-candidate-resolved-inb_mem_1'),
    ).toHaveAttribute('data-candidate-status', 'approved');
    unmount();

    // Reject flow
    const onReject = vi.fn().mockResolvedValue(undefined);
    renderWithProviders(
      <MemoryCandidateCard
        candidate={{ ...SAMPLE_CANDIDATE, inboxItemId: 'inb_mem_2' }}
        onResolve={onReject}
      />,
    );
    await user.click(screen.getByTestId('memory-candidate-reject-inb_mem_2'));
    expect(onReject).toHaveBeenCalledWith('reject', undefined);
    expect(
      await screen.findByTestId('memory-candidate-resolved-inb_mem_2'),
    ).toHaveAttribute('data-candidate-status', 'rejected');
  });
});
