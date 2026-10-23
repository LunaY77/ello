import {
  appendFileSync,
  mkdirSync,
  readFileSync,
  writeFileSync,
} from 'node:fs';
import { dirname } from 'node:path';

const LIMIT = 500;

/** 输入历史：`ELLO_HOME/tui/history.jsonl`，每行 `{"text", "cwd"}`，最多 500 条；只取当前执行目录的条目。 */
export class InputHistory {
  private entries: string[];
  private index: number | null = null;
  private draft = '';
  private failed = false;

  constructor(
    private readonly path: string | null,
    private cwd: string,
    entries?: string[],
  ) {
    this.entries = entries ?? (path ? load(path, cwd) : []);
  }

  /** 切换会话后以新 cwd 为准。 */
  setCwd(cwd: string): void {
    if (cwd === this.cwd) return;
    this.cwd = cwd;
    this.entries = this.path ? load(this.path, cwd) : [];
    this.index = null;
  }

  /** 追加；与上一条相同时不重复。返回写入失败的原因（只报告一次）。 */
  push(text: string): string | null {
    const value = text.trim();
    this.index = null;
    if (!value || this.entries.at(-1) === value) return null;
    this.entries.push(value);
    if (this.entries.length > LIMIT)
      this.entries.splice(0, this.entries.length - LIMIT);
    if (!this.path) return null;
    try {
      mkdirSync(dirname(this.path), { recursive: true });
      appendFileSync(
        this.path,
        JSON.stringify({ text: value, cwd: this.cwd }) + '\n',
      );
      trim(this.path);
      return null;
    } catch (error) {
      if (this.failed) return null;
      this.failed = true;
      return (error as Error).message;
    }
  }

  /** 上一条；首次进入浏览时记下草稿。 */
  previous(draft: string): string | null {
    if (!this.entries.length) return null;
    if (this.index === null) {
      this.draft = draft;
      this.index = this.entries.length;
    }
    if (this.index === 0) return null;
    this.index -= 1;
    return this.entries[this.index]!;
  }

  /** 下一条；越过最新一条时恢复浏览前的草稿。 */
  next(): string | null {
    if (this.index === null) return null;
    this.index += 1;
    if (this.index >= this.entries.length) {
      this.index = null;
      return this.draft;
    }
    return this.entries[this.index]!;
  }

  get browsing(): boolean {
    return this.index !== null;
  }

  reset(): void {
    this.index = null;
  }
}

function load(path: string, cwd: string): string[] {
  let text: string;
  try {
    text = readFileSync(path, 'utf8');
  } catch {
    return [];
  }
  const out: string[] = [];
  for (const line of text.split('\n')) {
    try {
      const value = JSON.parse(line) as { text?: unknown; cwd?: unknown };
      if (typeof value.text === 'string' && value.cwd === cwd)
        out.push(value.text);
    } catch {
      // 损坏的行跳过
    }
  }
  return out.slice(-LIMIT);
}

/** 超过上限时只保留最后 500 行。 */
function trim(path: string): void {
  const lines = readFileSync(path, 'utf8').split('\n').filter(Boolean);
  if (lines.length > LIMIT)
    writeFileSync(path, lines.slice(-LIMIT).join('\n') + '\n');
}
