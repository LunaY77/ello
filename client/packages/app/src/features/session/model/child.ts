import type { EventInput } from './event-input';
import type { Step } from './steps';

import type { Timestamp } from '@/lib/api';

/** 子会话里 Ello 交代的一件任务（`delegation.task`），以及它叫起的那次运行。 */
export interface ChildTask {
  key: string;
  /** 交付这件任务的运行；还没开始运行时为 null。 */
  runId: string | null;
  input: EventInput;
  at: Timestamp;
}

export interface ChildRuns {
  tasks: ChildTask[];
  /** 已经结束的运行。 */
  ended: Set<string>;
  /** 最近一次运行的开始、结束时间（还在跑时结束为 null）。 */
  startedAt: Timestamp | null;
  endedAt: Timestamp | null;
}

/**
 * 子会话的记录 -> 交代过的任务、结束了的运行、最近一次运行的起止。外部 Harness 的子会话
 * 过程在原始记录里，这里给它配上“Ello 交代的任务”和耗时。
 */
export function childRuns(steps: readonly Step[]): ChildRuns {
  const tasks: ChildTask[] = [];
  const ended = new Set<string>();
  let run: string | null = null;
  let startedAt: Timestamp | null = null;
  let endedAt: Timestamp | null = null;
  for (const step of steps) {
    if (step.kind === 'run.started') {
      run = step.runId;
      startedAt = step.at;
      endedAt = null;
    } else if (step.kind === 'run.ended') {
      ended.add(step.runId);
      if (step.runId === run) endedAt = step.at;
      run = null;
    } else if (
      (step.kind === 'event' || step.kind === 'owner') &&
      step.input.kind === 'delegation.task'
    ) {
      tasks.push({ key: step.key, runId: run, input: step.input, at: step.at });
    }
  }
  return { tasks, ended, startedAt, endedAt };
}
