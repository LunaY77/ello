import { describe, expect, it } from 'vitest';

import { placeOutbox } from './outbox-placement';
import type { Step } from './steps';

import type { OutboxRow } from '@/lib/api';

const start = (runId: string, at: string, key: string): Step => ({
  kind: 'run.started',
  key,
  turn: false,
  runId,
  at,
});
const end = (runId: string, at: string, key: string): Step => ({
  kind: 'run.ended',
  key,
  turn: false,
  runId,
  at,
  startedAt: null,
  status: 'completed',
  errorCode: null,
  errorMessage: null,
  text: '',
});
const row = (id: number, created_at: string, run_id: string | null = null) =>
  ({
    id,
    created_at,
    run_id,
    kind: 'proactive',
    channel: 'app',
    status: 'sent',
    parts: [],
  }) as unknown as OutboxRow;

const steps: Step[] = [
  start('r1', '2026-11-23T01:00:00.000Z', 'a'),
  end('r1', '2026-11-23T01:01:00.000Z', 'b'),
  start('r2', '2026-11-23T02:00:00.000Z', 'c'),
  end('r2', '2026-11-23T02:01:00.000Z', 'd'),
  start('r3', '2026-11-23T03:00:00.000Z', 'e'),
];

describe('placeOutbox', () => {
  it('puts a row after the end of its run, or last while the run is open', () => {
    const placement = placeOutbox(steps, [
      row(1, '2026-11-23T01:00:30.000Z', 'r1'),
      row(2, '2026-11-23T03:00:30.000Z', 'r3'),
    ]);
    expect(placement.after.get('b')?.map((r) => r.id)).toEqual([1]);
    expect(placement.tail.map((r) => r.id)).toEqual([2]);
  });

  it('places a row without a loaded run by its time', () => {
    const placement = placeOutbox(steps, [
      row(1, '2026-11-23T00:00:00.000Z'),
      row(2, '2026-11-23T01:30:00.000Z'),
      row(3, '2026-11-23T04:00:00.000Z'),
    ]);
    expect(placement.leading.map((r) => r.id)).toEqual([1]);
    expect(placement.after.get('b')?.map((r) => r.id)).toEqual([2]);
    expect(placement.tail.map((r) => r.id)).toEqual([3]);
  });

  it('returns an empty placement for no rows', () => {
    const placement = placeOutbox(steps, []);
    expect(placement.leading).toEqual([]);
    expect(placement.tail).toEqual([]);
    expect(placement.after.size).toBe(0);
  });
});
