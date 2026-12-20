import { screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { beforeEach, describe, expect, it } from 'vitest';

import { BotInfoPanel } from './BotInfoPanel';

import { getPrefsActions } from '@/store/prefs';
import { patchWorkbenchState } from '@/store/workbench';
import { FakeBackend, SEED_BOT_IDS } from '@/testing/fake-backend';
import {
  createTestShell,
  renderWithProviders,
} from '@/testing/RenderWithProviders';

describe('BotInfoPanel lifecycle, revision serialization & topic memory CRUD', () => {
  beforeEach(() => {
    getPrefsActions().setLocale('zh-CN');
    patchWorkbenchState({
      botDrill: null,
      selectedInboxId: null,
      selectedItemId: null,
    });
  });

  it('renders running avatar indicator when active_run_count > 0 and serializes rapid pause + mute toggles without 409 conflict', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    // Clear seeded needs_you items so running indicator takes effect
    backend.inbox = [];
    backend.workItems = [];
    const targetBot = backend.bots.find((b) => b.id === SEED_BOT_IDS.devLead);
    if (!targetBot) throw new Error('missing seeded devLead bot');
    targetBot.runtime_summary.active_run_count = 1;
    targetBot.runtime_summary.pending_inbox_count = 0;

    renderWithProviders(<BotInfoPanel botId={SEED_BOT_IDS.devLead} />, {
      shell: createTestShell(backend),
    });

    const dot = await screen.findByTestId('bot-home-avatar-dot');
    expect(dot).toHaveAttribute('title', '运行中');

    // Open settings and rapidly click Pause + Mute before queries settle
    await user.click(screen.getByRole('button', { name: 'Bot Settings' }));
    const pauseSwitch = await screen.findByRole('switch', { name: '暂停 Bot' });
    const muteSwitch = screen.getByRole('switch', { name: '静音通知' });

    await Promise.all([user.click(pauseSwitch), user.click(muteSwitch)]);

    await waitFor(() => {
      const updated = backend.bots.find((b) => b.id === SEED_BOT_IDS.devLead);
      expect(updated?.paused).toBe(true);
      expect(updated?.muted).toBe(true);
    });
  });

  it('supports Topic Memory view, create, edit, manual protection, candidate approval, and manual tidy + undo', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    backend.inbox.push({
      id: 'inb_mem_cand_1',
      bot_id: SEED_BOT_IDS.devLead,
      session_id: null,
      kind: 'memory_candidate',
      state: 'pending',
      title: 'Prefer table-driven Go tests with synctest',
      summary: 'Use Go 1.25 testing/synctest instead of fixed sleeps.',
      payload: {
        topic: 'go-synctest-rule',
        type: 'feedback',
        description: 'Prefer table-driven Go tests with synctest',
        body: 'Always use testing/synctest virtual clocks instead of time.Sleep.',
      },
      revision: 1,
      created_at: '2026-12-20T01:00:00.000Z',
    });

    renderWithProviders(
      <BotInfoPanel botId={SEED_BOT_IDS.devLead} mode="memory" />,
      { shell: createTestShell(backend) },
    );

    // Switch from SOUL.md to MEMORY.md tab
    await user.click(await screen.findByTestId('bot-memory-tab-topics'));
    expect(await screen.findByTestId('bot-memory-panel')).toBeInTheDocument();

    // Preview read-only MEMORY.md index
    await user.click(screen.getByTestId('bot-memory-index-toggle'));
    expect(
      await screen.findByTestId('bot-memory-index-preview'),
    ).toHaveTextContent('# Memory');

    // Approve pending memory_candidate -> resolves inbox item & persists topic
    const candidateBox = await screen.findByTestId(
      'bot-memory-candidate-inb_mem_cand_1',
    );
    await user.click(
      within(candidateBox).getByRole('button', { name: '批准' }),
    );
    await waitFor(() => {
      expect(backend.inbox.find((i) => i.id === 'inb_mem_cand_1')?.state).toBe(
        'resolved',
      );
      expect(
        backend.memoryTopics[SEED_BOT_IDS.devLead]?.some(
          (t) => t.name === 'go-synctest-rule',
        ),
      ).toBe(true);
    });

    // Create a new topic
    await user.click(screen.getByTestId('bot-memory-new-btn'));
    const editor = await screen.findByTestId('bot-memory-topic-editor');
    await user.type(
      within(editor).getByLabelText('主题文件名'),
      'release-gates',
    );
    await user.type(
      within(editor).getByLabelText('摘要说明'),
      'Pre-PR dual-OS verification checklist',
    );
    await user.type(
      within(editor).getByLabelText('正文（Markdown）'),
      'Run check_arch.sh and dual-OS golangci-lint before opening a PR.',
    );
    await user.click(screen.getByTestId('bot-memory-save-btn'));

    // Lands on Single Topic Detail view showing body & manual protection switch
    const detailView = await screen.findByTestId('bot-memory-topic-detail');
    expect(
      within(detailView).getByTestId('bot-memory-topic-body'),
    ).toHaveTextContent('Run check_arch.sh');
    expect(
      within(detailView).getByRole('switch', { name: '手动维护保护' }),
    ).toHaveAttribute('aria-checked', 'true');

    // Edit existing topic body
    await user.click(screen.getByTestId('bot-memory-edit-btn'));
    const editForm = await screen.findByTestId('bot-memory-topic-editor');
    const bodyTextarea = within(editForm).getByLabelText('正文（Markdown）');
    await user.clear(bodyTextarea);
    await user.type(bodyTextarea, 'Updated release gate checklist v2.');
    await user.click(screen.getByTestId('bot-memory-save-btn'));

    await waitFor(() => {
      expect(screen.getByTestId('bot-memory-topic-body')).toHaveTextContent(
        'Updated release gate checklist v2.',
      );
    });

    // Return to list, trigger manual tidy, then undo last tidy
    await user.click(screen.getByRole('button', { name: '返回记忆列表' }));
    await user.click(await screen.findByTestId('bot-memory-tidy-btn'));

    const undoBtn = await screen.findByTestId('bot-memory-undo-tidy-btn');
    expect(screen.getByTestId('bot-memory-tidy-status')).toHaveTextContent(
      '上次整理',
    );

    await user.click(undoBtn);
    await waitFor(() => {
      expect(backend.memoryTidyRuns[SEED_BOT_IDS.devLead]?.[0]?.status).toBe(
        'undone',
      );
    });
  });

  it('approves real backend memory_candidate payloads using full proposed_diff and summary, writes topic before resolving, and avoids 404 GET probes', async () => {
    const user = userEvent.setup();
    const backend = new FakeBackend();
    const fullProposedDiff = [
      '- Always use compact markdown tables when summarizing multi-track release status.',
      '- Preserve exact commit SHAs and link every modified file path directly.',
    ].join('\n');
    const realSummary = 'Use compact markdown tables in release summaries';

    backend.inbox.push({
      id: 'inb_real_backend_cand',
      bot_id: SEED_BOT_IDS.devLead,
      session_id: 'home-dev-lead',
      kind: 'memory_candidate',
      state: 'pending',
      title: 'Review inferred memory: compact-tables-pref',
      summary: realSummary,
      payload: {
        bot_id: SEED_BOT_IDS.devLead,
        topic_name: 'compact-tables-pref',
        proposed_diff: fullProposedDiff,
        confidence: 0.72,
        source_session_id: 'home-dev-lead',
      },
      revision: 1,
      created_at: '2026-12-20T05:00:00.000Z',
    });

    renderWithProviders(
      <BotInfoPanel botId={SEED_BOT_IDS.devLead} mode="memory" />,
      { shell: createTestShell(backend) },
    );

    await user.click(await screen.findByTestId('bot-memory-tab-topics'));
    const candidateBox = await screen.findByTestId(
      'bot-memory-candidate-inb_real_backend_cand',
    );

    // Card renders real summary instead of generic English title
    expect(candidateBox).toHaveTextContent(realSummary);
    expect(candidateBox).not.toHaveTextContent('Review inferred memory:');

    backend.requests.length = 0;
    await user.click(
      within(candidateBox).getByRole('button', { name: '批准' }),
    );

    await waitFor(() => {
      expect(
        backend.inbox.find((i) => i.id === 'inb_real_backend_cand')?.state,
      ).toBe('resolved');
    });

    const savedTopic = backend.memoryTopics[SEED_BOT_IDS.devLead]?.find(
      (t) => t.name === 'compact-tables-pref',
    );
    expect(savedTopic).toBeDefined();
    expect(savedTopic?.description).toBe(realSummary);
    expect(savedTopic?.body).toBe(fullProposedDiff);

    // Verify no 404 GET probe for the new topic and PUT occurs strictly before inbox resolve
    const topicPath = `/v1/bots/${SEED_BOT_IDS.devLead}/memory/compact-tables-pref`;
    const resolvePath = '/v1/inbox/inb_real_backend_cand/resolve';
    expect(
      backend.requests.some(
        (req) => req.method === 'GET' && req.path === topicPath,
      ),
    ).toBe(false);
    const putIdx = backend.requests.findIndex(
      (req) => req.method === 'PUT' && req.path === topicPath,
    );
    const resolveIdx = backend.requests.findIndex(
      (req) => req.method === 'POST' && req.path === resolvePath,
    );
    expect(putIdx).toBeGreaterThanOrEqual(0);
    expect(resolveIdx).toBeGreaterThan(putIdx);
  });
});
