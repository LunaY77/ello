import { describe, expect, it } from 'vitest';

import {
  resolveDefaultSessionWorkspace,
  resolveSessionContext,
} from './session-meta';

import type { Bot } from '@/lib/api';
import { FakeBackend } from '@/testing/fake-backend';

function makeBot(
  backend: FakeBackend,
  overrides: Partial<Bot> & Pick<Bot, 'id' | 'name'>,
): Bot {
  const seed = backend.bots[0];
  if (!seed) throw new Error('expected seed bot');
  return {
    ...seed,
    ...overrides,
  };
}

describe('resolveSessionContext (P1-2 non-first bot draft sub-session)', () => {
  it('resolves target bot engine, model, and effort instead of falling back to bots[0]', () => {
    const backend = new FakeBackend();
    const agyHarness = backend.harnesses.find((h) => h.harness_id === 'agy');
    const claudeHarness = backend.harnesses.find(
      (h) => h.harness_id === 'claude',
    );
    const agyModelId = agyHarness?.models[0]?.model_id ?? 'gemini-4-neon';
    const claudeModelId =
      claudeHarness?.models[0]?.model_id ?? 'kimi-code-cn/k3[1m]';

    const bots = [
      makeBot(backend, {
        id: 'bot_agy_first',
        name: 'Agy First',
        default_harness_id: 'agy',
        default_model: agyModelId,
        default_effort: 'high',
      }),
      makeBot(backend, {
        id: 'bot_claude_second',
        name: 'Claude Second',
        default_harness_id: 'claude',
        default_model: claudeModelId,
        default_effort: 'low',
      }),
    ];

    const ctx = resolveSessionContext({
      session: null,
      sessionId: null,
      botId: 'bot_claude_second',
      bots,
      projects: [],
      harnesses: backend.harnesses,
    });

    expect(ctx.bot?.id).toBe('bot_claude_second');
    expect(ctx.engine).toBe('claude');
    expect(ctx.model).toBe(claudeModelId);
    expect(ctx.effort).toBe('low');
    expect(ctx.isHome).toBe(false);
  });

  it('prefers model catalog context_window over stale session.context.window so ContextPopover and PromptContextTab agree', () => {
    const backend = new FakeBackend();
    const codexHarness = backend.harnesses.find(
      (h) => h.harness_id === 'codex',
    );
    const seedModel = codexHarness?.models[0];
    if (codexHarness && seedModel) {
      codexHarness.models.push({
        ...seedModel,
        model_id: 'gpt-5.4',
        context_window: 400_000,
      });
    }
    const session = backend.addSession({
      title: '窗口统一',
      harness_id: 'codex',
      context: { tokens: 46_200, prev_tokens: 46_200, window: 200_000 },
    });
    session.effective_config.model = 'gpt-5.4';

    const ctx = resolveSessionContext({
      session,
      sessionId: session.id,
      bots: backend.bots,
      projects: backend.projects,
      harnesses: backend.harnesses,
    });

    expect(ctx.ctxWindow).toBe(400_000);
  });
});

describe('resolveDefaultSessionWorkspace', () => {
  const worktrees = [
    { id: 'wt_ello_feat', project_id: 'proj_ello', is_primary: false },
    { id: 'wt_ello_dev', project_id: 'proj_ello', is_primary: true },
    { id: 'wt_docs_main', project_id: 'proj_docs', is_primary: true },
  ];

  it('prefers explicit worktreeId, then explicit projectId primary worktree, then bot bound project primary worktree', () => {
    expect(
      resolveDefaultSessionWorkspace({
        bot: { project_ids: ['proj_docs'] },
        worktrees,
        preferredWorktreeId: 'wt_ello_feat',
      }),
    ).toEqual({ projectId: 'proj_ello', worktreeId: 'wt_ello_feat' });

    expect(
      resolveDefaultSessionWorkspace({
        bot: { project_ids: ['proj_docs'] },
        worktrees,
        preferredProjectId: 'proj_ello',
      }),
    ).toEqual({ projectId: 'proj_ello', worktreeId: 'wt_ello_dev' });

    expect(
      resolveDefaultSessionWorkspace({
        bot: { project_ids: ['proj_ello'] },
        worktrees,
      }),
    ).toEqual({ projectId: 'proj_ello', worktreeId: 'wt_ello_dev' });
  });

  it('returns null projectId and worktreeId when bot has no bound project (never fakes projects[0])', () => {
    expect(
      resolveDefaultSessionWorkspace({
        bot: { project_ids: [] },
        worktrees,
      }),
    ).toEqual({ projectId: null, worktreeId: null });
  });
});
