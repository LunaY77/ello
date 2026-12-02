import { describe, expect, it } from 'vitest';

import {
  computeContextStats,
  formatContextK,
  formatContextPct,
} from './context-stats';
import { baseName, resolveSessionContext } from './session-meta';

import { FakeBackend } from '@/testing/fake-backend';
import { SEED_BOT_IDS, SEED_PROJECT_IDS } from '@/testing/fake-v2-seed';

describe('context-stats', () => {
  it('computes 7-row idle breakdown and switches to prev tokens while running', () => {
    const idle = computeContextStats(52.8, 47.5, false);
    expect(idle.tok).toBe(52.8);
    expect(idle.usedPct).toBeCloseTo(5.28, 2);
    expect(idle.hot).toBe(false);
    expect(idle.rows.map((row) => row.key)).toEqual([
      'ctx.free',
      'ctx.buffer',
      'ctx.tools',
      'ctx.prompt',
      'ctx.msgs',
      'ctx.skills',
      'ctx.memory',
    ]);

    const running = computeContextStats(52.8, 47.5, true);
    expect(running.tok).toBe(47.5);
    expect(running.usedPct).toBeCloseTo(4.75, 2);
  });

  it('marks hot when usage reaches 60%', () => {
    expect(computeContextStats(600, 580, false).hot).toBe(true);
    expect(computeContextStats(599.9, 580, false).hot).toBe(false);
  });

  it('formats token counts and percentages cleanly', () => {
    expect(formatContextK(52.8)).toBe('52.8k');
    expect(formatContextK(1000)).toBe('1.0M');
    expect(formatContextPct(0)).toBe('0%');
    expect(formatContextPct(0.02)).toBe('<0.1%');
    expect(formatContextPct(3.3)).toBe('3.3%');
    expect(formatContextPct(5.0)).toBe('5%');
  });
});

describe('resolveSessionContext', () => {
  it('strictly scopes model to the owning bot harness', () => {
    const backend = new FakeBackend();
    const session = backend.addSession({
      id: 's-mismatch',
      bot_id: SEED_BOT_IDS.researcher, // agy engine
      project_id: SEED_PROJECT_IDS.ello,
      harness_id: 'agy',
      effective_config: {
        model: 'claude-opus-4-6', // does not belong to agy!
        effort: 'low',
        fast: true,
        permission_mode: 'ask',
        computer_target: 'local',
      },
      context: { tokens: 80_000, prev_tokens: 70_000, window: 1_000_000 },
    });
    const ctx = resolveSessionContext({
      session,
      bots: backend.bots,
      projects: backend.projects,
      harnesses: backend.harnesses,
      sessionId: 's-mismatch',
    });
    expect(ctx.bot?.id).toBe(SEED_BOT_IDS.researcher);
    expect(ctx.bot?.handle).toBe('researcher');
    expect(ctx.engine).toBe('agy');
    expect(ctx.model).toBe(ctx.bot?.default_model);
    expect(ctx.effort).toBe('low');
    expect(ctx.project?.name).toBe('ello');
    expect(ctx.isHome).toBe(false);
  });

  it('detects home chat sessions from session_kind or home-<botId> prefix', () => {
    const backend = new FakeBackend();
    const ctx = resolveSessionContext({
      session: null,
      bots: backend.bots,
      projects: backend.projects,
      harnesses: backend.harnesses,
      sessionId: `home-${SEED_BOT_IDS.qaWatch}`,
    });
    expect(ctx.isHome).toBe(true);
    expect(ctx.bot?.id).toBe(SEED_BOT_IDS.qaWatch);
    expect(ctx.bot?.handle).toBe('qa-watch');
    expect(ctx.engine).toBe('codex');
  });

  it('extracts file base names', () => {
    expect(baseName('python/ello/agents/__init__.py')).toBe('__init__.py');
    expect(baseName('README.md')).toBe('README.md');
  });
});
