import type { ToolView } from '@ello/client';

/** 进入 scrollback 的一条 transcript 条目（TUI 私有）；`key` 稳定，渐进提交的块追加块序号。 */
export type Item =
  | {
      kind: 'header';
      key: string;
      version: string;
      cwd: string;
      model: string;
      agent: string;
      sessionId: string;
    }
  | { kind: 'earlier'; key: string }
  | { kind: 'user'; key: string; text: string; images: number }
  | { kind: 'notice-input'; key: string; text: string }
  | { kind: 'assistant'; key: string; markdown: string; first: boolean }
  | { kind: 'thinking'; key: string; lines: number }
  | { kind: 'tool'; key: string; view: ToolView }
  | { kind: 'compaction'; key: string; before: number; after: number | null }
  | {
      kind: 'compaction-failed';
      key: string;
      message: string;
      code: string;
      disabled: boolean;
    }
  | { kind: 'retry'; key: string; attempt: number }
  | {
      kind: 'run-end';
      key: string;
      status: 'completed' | 'failed' | 'cancelled' | 'interrupted';
      error: { code: string; message: string } | null;
      ms: number | null;
    }
  | {
      kind: 'shell';
      key: string;
      command: string;
      exitCode: number;
      text: string;
    }
  | { kind: 'param'; key: string; label: 'Model' | 'Effort'; value: string }
  | { kind: 'output'; key: string; title: string; markdown: string }
  | {
      kind: 'local';
      key: string;
      text: string;
      tone: 'muted' | 'error' | 'warning';
    };

/** 已写入 scrollback 的条目：提交时以当时的宽度渲染一次。 */
export interface Printed {
  key: string;
  lines: readonly string[];
}
