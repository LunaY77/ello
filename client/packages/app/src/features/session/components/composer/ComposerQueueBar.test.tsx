import { screen } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { describe, expect, it, vi } from 'vitest';

import { ComposerQueueBar } from './ComposerQueueBar';
import { isHumanComposerQueueItem } from './queue-filter';

import type { QueuedComposerItem } from '@/lib/composer';
import { renderWithProviders } from '@/testing/RenderWithProviders';

function makeQueued(id: string, plainText: string): QueuedComposerItem {
  return {
    id,
    segments: [{ type: 'text', text: plainText }],
    plainText,
    attachments: [],
    deliveryMode: 'queue',
    createdAt: Date.now(),
  };
}

describe('ComposerQueueBar internal wakeup isolation', () => {
  it('excludes mailbox/swarm/workflow source_kind and [mail:*]/[swarm:*] prefixes while keeping app messages', () => {
    expect(
      isHumanComposerQueueItem({ source_kind: 'app', text: '继续分析下一步' }),
    ).toBe(true);
    expect(
      isHumanComposerQueueItem({
        source_kind: 'mailbox',
        text: '[mail:reply] from=原生 质检员 msg_id=bmsg_1\n已完成',
      }),
    ).toBe(false);
    expect(
      isHumanComposerQueueItem({
        source_kind: 'swarm',
        text: '[swarm:task] task_id=stsk_1 dispatch_id=sdsp_1',
      }),
    ).toBe(false);
    expect(
      isHumanComposerQueueItem({
        source_kind: 'workflow',
        text: 'cron trigger',
      }),
    ).toBe(false);
    // 缺少 source_kind 时也按协议前缀兜底过滤
    expect(
      isHumanComposerQueueItem({
        text: '[mail:reply] from=原生 质检员 msg_id=bmsg_1',
      }),
    ).toBe(false);
    expect(
      isHumanComposerQueueItem({
        text: '[swarm:task] task_id=stsk_1 dispatch_id=sdsp_1',
      }),
    ).toBe(false);
  });

  it('hides queue bar completely when only internal wakeups are present and recalls only human items', async () => {
    const user = userEvent.setup();
    const onRecallItem = vi.fn();

    const onlyInternal = renderWithProviders(
      <ComposerQueueBar
        items={[
          makeQueued('rq_mail', '[mail:reply] from=原生 质检员 msg_id=bmsg_1'),
        ]}
        onPromoteHead={vi.fn()}
        onRecallItem={onRecallItem}
        onRemoveItem={vi.fn()}
      />,
    );
    expect(
      onlyInternal.container.querySelector(
        '[data-testid="composer-queue-bar"]',
      ),
    ).toBeNull();
    onlyInternal.unmount();

    renderWithProviders(
      <ComposerQueueBar
        items={[
          makeQueued('rq_human', '顺便帮我整理一下结论'),
          makeQueued('rq_mail', '[mail:reply] from=原生 质检员 msg_id=bmsg_1'),
        ]}
        onPromoteHead={vi.fn()}
        onRecallItem={onRecallItem}
        onRemoveItem={vi.fn()}
      />,
    );

    expect(screen.getByText('顺便帮我整理一下结论')).toBeInTheDocument();
    expect(screen.queryByText(/\[mail:reply\]/)).not.toBeInTheDocument();

    await user.click(screen.getByTestId('composer-queue-recall-last'));
    expect(onRecallItem).toHaveBeenCalledWith('rq_human');
  });
});
