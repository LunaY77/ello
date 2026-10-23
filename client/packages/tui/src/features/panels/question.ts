import type { PendingRequest } from '@ello/protocol';

import { describeError } from './select';

import { LineInput } from '@/components/panel/line-input';
import {
  hintLine,
  ListCursor,
  listRow,
  titleLine,
  type Panel,
  type PanelContext,
  type PanelHost,
  type PanelRender,
} from '@/components/panel/panel';
import type { KeyEvent } from '@/lib/input/keys';
import { panelVisibleRows } from '@/lib/screen/layout';
import { truncateEnd, wrapAnsi } from '@/lib/text/ansi';
import { formatDuration } from '@/lib/text/format';

type Question = PendingRequest['params']['questions'][number];

interface QuestionState {
  list: ListCursor;
  checked: Set<number>;
  other: LineInput;
  answer: string[] | null;
}

export interface QuestionCallbacks {
  respond(answers: string[][]): Promise<void>;
  interrupt(): void;
  /** 应答得到 B2013：已被别处回答或运行已结束。 */
  answeredElsewhere(): void;
}

/** request_user_input 的问题面板：逐题回答，每个选项题末尾都有 `Other…`；Esc 与 Ctrl+C 中断运行。 */
export class QuestionPanel implements Panel {
  readonly id = 'question';
  private index = 0;
  private summary = false;
  private error: string | null = null;
  private sending = false;
  private readonly states: QuestionState[];
  /** 本面板发出、尚未返回的应答：区分“自己回答”与“他人先回答”。 */
  sent = false;

  constructor(
    private readonly host: PanelHost,
    readonly request: PendingRequest,
    private readonly callbacks: QuestionCallbacks,
  ) {
    this.states = request.params.questions.map(() => ({
      list: new ListCursor(),
      checked: new Set(),
      other: new LineInput(),
      answer: null,
    }));
  }

  private get question(): Question {
    return this.request.params.questions[this.index]!;
  }

  private get state(): QuestionState {
    return this.states[this.index]!;
  }

  /** 选项题的行数：选项加 `Other…`。 */
  private rowCount(question: Question): number {
    return question.options.length ? question.options.length + 1 : 0;
  }

  private onOther(question: Question, state: QuestionState): boolean {
    return (
      question.options.length > 0 &&
      state.list.selected === question.options.length
    );
  }

  render(ctx: PanelContext): PanelRender {
    const { theme, columns } = ctx;
    const questions = this.request.params.questions;
    const waited = formatDuration(
      ctx.now - Date.parse(this.request.created_at),
    );
    if (this.summary) {
      const lines = [titleLine(theme, columns, 'Questions', waited)];
      questions.forEach((question, i) =>
        lines.push(
          truncateEnd(
            `  ${theme.accent(question.header)}  ${this.states[i]!.answer?.join(', ') ?? ''}`,
            columns,
          ),
        ),
      );
      if (this.error) lines.push(theme.error(`  ✗ ${this.error}`));
      lines.push(
        hintLine(
          theme,
          columns,
          this.sending
            ? `${ctx.spinner} sending…`
            : 'Send answers? enter to send · ←→ review · esc stop the run',
        ),
      );
      return { lines };
    }
    const question = this.question;
    const state = this.state;
    const title = `Question ${this.index + 1} of ${questions.length} · ${question.header}`;
    const lines = [titleLine(theme, columns, title, waited)];
    lines.push(
      ...wrapAnsi(question.question, columns - 2)
        .slice(0, 3)
        .map((line) => `  ${line}`),
    );
    let cursor: PanelRender['cursor'];
    if (question.options.length) {
      const rows = this.rowCount(question);
      const visible = panelVisibleRows(
        ctx.rows,
        lines.length + 2,
        ctx.composerRows,
      );
      const [start, end] = state.list.window(rows, visible);
      for (let i = start; i < end; i++) {
        const option = question.options[i];
        const box =
          question.multi_select && option
            ? state.checked.has(i)
              ? '☑ '
              : '☐ '
            : '';
        const content = option
          ? `${theme.muted(String(i + 1))}  ${box}${option.label}${option.description ? theme.muted(`  ${option.description}`) : ''}`
          : `${theme.muted(String(i + 1))}  Other…`;
        lines.push(listRow(theme, columns, i === state.list.selected, content));
      }
      if (this.onOther(question, state)) {
        const input = state.other.render(
          theme,
          columns - 2,
          'type your answer',
        );
        cursor = { row: lines.length, column: input.column + 2 };
        lines.push(`  ${input.line}`);
      }
    } else {
      const input = state.other.render(theme, columns - 2, 'type your answer');
      cursor = { row: lines.length, column: input.column + 2 };
      lines.push(`  ${input.line}`);
    }
    if (this.error) lines.push(theme.error(`  ✗ ${this.error}`));
    const pick = question.multi_select
      ? 'space toggle · enter confirm'
      : '↑↓ select · 1-9 pick · enter confirm';
    const nav = questions.length > 1 ? ' · ←→ question' : '';
    lines.push(
      hintLine(
        theme,
        columns,
        this.sending
          ? `${ctx.spinner} sending…`
          : `${pick}${nav} · esc stop the run`,
      ),
    );
    return { lines, ...(cursor ? { cursor } : {}) };
  }

  onKey(event: KeyEvent): 'handled' | 'close' | 'pass' {
    if (
      event.type === 'key' &&
      (event.name === 'escape' || event.name === 'ctrl-c')
    ) {
      this.callbacks.interrupt();
      return 'handled';
    }
    if (this.sending) return 'handled';
    const questions = this.request.params.questions;
    if (this.summary) {
      if (event.type === 'key' && event.name === 'enter') this.send();
      else if (event.type === 'key' && event.name === 'left')
        this.summary = false;
      return 'handled';
    }
    const question = this.question;
    const state = this.state;
    const typing = !question.options.length || this.onOther(question, state);
    if (event.type === 'key' && event.name === 'enter') return this.confirm();
    if (
      event.type === 'key' &&
      (event.name === 'left' || event.name === 'right') &&
      (!typing || !state.other.text)
    ) {
      const next = this.index + (event.name === 'left' ? -1 : 1);
      if (
        next >= 0 &&
        next < questions.length &&
        (event.name === 'left' || state.answer)
      )
        this.index = next;
      else if (
        event.name === 'right' &&
        next === questions.length &&
        this.states.every((s) => s.answer)
      )
        this.summary = true;
      return 'handled';
    }
    if (
      question.options.length &&
      state.list.key(event, this.rowCount(question), 8)
    )
      return 'handled';
    if (typing && state.other.key(event)) return 'handled';
    if (event.type === 'text' && question.options.length) {
      if (/^[1-9]$/.test(event.text)) {
        const n = Number(event.text) - 1;
        if (n < this.rowCount(question)) {
          state.list.set(n, this.rowCount(question));
          if (!question.multi_select && n < question.options.length)
            return this.confirm();
        }
        return 'handled';
      }
      if (
        event.text === ' ' &&
        question.multi_select &&
        state.list.selected < question.options.length
      ) {
        const i = state.list.selected;
        if (state.checked.has(i)) state.checked.delete(i);
        else state.checked.add(i);
        return 'handled';
      }
    }
    return 'handled';
  }

  private confirm(): 'handled' {
    const question = this.question;
    const state = this.state;
    const other = state.other.text.trim();
    let answer: string[] | null;
    if (!question.options.length) answer = other ? [other] : null;
    else if (question.multi_select) {
      const picked = question.options
        .filter((_, i) => state.checked.has(i))
        .map((o) => o.label);
      answer = [
        ...picked,
        ...(this.onOther(question, state) && other
          ? [other]
          : other && picked.length === 0
            ? [other]
            : []),
      ];
      if (!answer.length) answer = null;
    } else if (this.onOther(question, state)) answer = other ? [other] : null;
    else answer = [question.options[state.list.selected]!.label];
    if (!answer) return 'handled';
    state.answer = answer;
    this.error = null;
    const questions = this.request.params.questions;
    if (this.index < questions.length - 1) this.index += 1;
    else if (questions.length === 1) this.send();
    else this.summary = true;
    return 'handled';
  }

  private send(): void {
    this.sending = true;
    this.sent = true;
    const answers = this.states.map((state) => state.answer ?? []);
    this.callbacks
      .respond(answers)
      .then(() => this.host.close(this))
      .catch((error: unknown) => {
        this.sent = false;
        if ((error as { code?: string }).code === 'B2013') {
          this.callbacks.answeredElsewhere();
          this.host.close(this);
          return;
        }
        this.error = describeError(error);
      })
      .finally(() => {
        this.sending = false;
        this.host.render();
      });
  }
}
