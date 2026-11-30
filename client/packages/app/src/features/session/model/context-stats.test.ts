import { describe, expect, it } from 'vitest';

import {
  computeContextStats,
  formatContextK,
  formatContextPct,
} from './context-stats';
import { baseName, resolveSessionContext } from './session-meta';

import { FakeBackend } from '@/testing/fake-backend';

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
    backend.workbench.setSessionMeta({
      sessionId: 's-mismatch',
      botId: 'researcher', // agy engine
      projectId: 'ello',
      branch: 'master',
      pinned: false,
      unread: false,
      muted: false,
      archived: false,
      model: 'Claude Opus 5.5', // does not belong to agy!
      effort: 'low',
      fast: true,
      perm: 'ask',
      ctxTokens: 80,
      ctxPrevTokens: 70,
    });
    const ctx = resolveSessionContext(
      backend.workbench.snapshot(),
      's-mismatch',
    );
    expect(ctx.bot?.id).toBe('researcher');
    expect(ctx.engine).toBe('agy');
    expect(ctx.model).toBe('Gemini 4 Hydrogen');
    expect(ctx.effort).toBe('high');
    expect(ctx.project?.name).toBe('ello');
    expect(ctx.isHome).toBe(false);
  });

  it('detects home chat sessions from home-<botId> prefix', () => {
    const backend = new FakeBackend();
    const ctx = resolveSessionContext(
      backend.workbench.snapshot(),
      'home-qa-watch',
    );
    expect(ctx.isHome).toBe(true);
    expect(ctx.bot?.id).toBe('qa-watch');
    expect(ctx.engine).toBe('codex');
  });

  it('extracts file base names', () => {
    expect(baseName('python/ello/agents/__init__.py')).toBe('__init__.py');
    expect(baseName('README.md')).toBe('README.md');
  });
});
