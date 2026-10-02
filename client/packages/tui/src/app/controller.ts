import { RpcError, type ConnectionState, type ElloClient, type SessionState } from '@ello/client';
import type { ModelList } from '@ello/protocol';
import * as buffer from '../composer/buffer.js';
import type { InputHistory } from '../composer/history.js';
import type { Item, Printed } from '../entries/items.js';
import { renderItem, type RenderContext } from '../entries/render.js';
import { footerItems } from '../footer/items.js';
import type { KeyEvent } from '../input/keys.js';
import { connectionStatus, renderFrame, sessionStatus, type Frame } from '../screen/frame.js';
import { Transcript, type LiveContent } from '../state/transcript.js';
import { GLYPHS, SPINNER_FRAMES, SPINNER_INTERVAL_MS } from '../theme/glyphs.js';
import type { Theme } from '../theme/tokens.js';

const EXIT_ARM_MS = 1500;
const TRANSIENT_MS = 1500;
const DELETE_WAIT_MS = 1000;

export interface ControllerOptions {
  client: ElloClient;
  sessionId: string;
  theme: Theme;
  version: string;
  home: string;
  history: InputHistory;
  reducedMotion: boolean;
  columns: number;
  rows: number;
  /** 清屏并清除 scrollback（含 Ink 的动态帧）；之后 Static 以新 key 重放。 */
  resetScreen(): void;
  /** 关闭之后的收尾：卸载 Ink、打印退出行。 */
  onExit(result: { sessionId: string; empty: boolean }): void;
  now?(): number;
}

export interface Snapshot {
  epoch: number;
  printed: readonly Printed[];
  frame: Frame;
}

/** TUI 的全部状态与按键处理；React 只经 subscribe/getSnapshot 渲染它。 */
export class Controller {
  private readonly client: ElloClient;
  private sessionId: string;
  private theme: Theme;
  private columns: number;
  private rows: number;
  private epoch = 0;
  private sessionEpoch: number | null = null;
  private transcript = new Transcript();
  private printed: Printed[] = [];
  private composer: buffer.Buffer = buffer.EMPTY;
  private interrupting = false;
  private exitArmedUntil = 0;
  private transient: { text: string; until: number } | null = null;
  private models: ModelList | null = null;
  private lastRevision = -1;
  private lastActivity: number;
  private lastConnection: ConnectionState['status'] = 'connected';
  private tick = 0;
  private ticker: ReturnType<typeof setInterval> | null = null;
  private timers = new Set<ReturnType<typeof setTimeout>>();
  private listeners = new Set<() => void>();
  private snapshot: Snapshot;
  private unsubscribe: (() => void) | null = null;
  private exiting = false;
  private readonly now: () => number;

  constructor(private readonly options: ControllerOptions) {
    this.client = options.client;
    this.sessionId = options.sessionId;
    this.theme = options.theme;
    this.columns = options.columns;
    this.rows = options.rows;
    this.now = options.now ?? Date.now;
    this.lastActivity = this.now();
    this.snapshot = { epoch: 0, printed: [], frame: { lines: [], cursor: null } };
  }

  // 生命周期

  start(): void {
    this.unsubscribe = this.client.subscribe(() => this.sync());
    this.sync();
    const session = this.session();
    if (session) {
      this.client
        .request('model.list', { cwd: session.cwd })
        .then((models) => {
          this.models = models;
          this.render();
        })
        .catch(() => undefined);
    }
  }

  dispose(): void {
    this.unsubscribe?.();
    this.stopTicker();
    for (const timer of this.timers) clearTimeout(timer);
    this.timers.clear();
  }

  subscribe = (listener: () => void): (() => void) => {
    this.listeners.add(listener);
    return () => this.listeners.delete(listener);
  };

  getSnapshot = (): Snapshot => this.snapshot;

  resize(columns: number, rows: number): void {
    if (columns <= 0 || rows <= 0) return;
    this.columns = columns;
    this.rows = rows;
    this.render();
  }

  // 会话状态

  private session(): SessionState | null {
    return this.client.getSnapshot().sessions[this.sessionId] ?? null;
  }

  private ctx(): RenderContext {
    return { theme: this.theme, columns: this.columns, home: this.options.home };
  }

  /** Client 状态变化：epoch 变化时清屏重放，否则只提交新增条目。 */
  private sync(): void {
    const state = this.client.getSnapshot();
    const session = this.session();
    const connection = state.connection.status;
    if (session) {
      if (this.sessionEpoch !== session.epoch) this.replay(session);
      else this.commit(this.transcript.advance(session));
      if (session.revision !== this.lastRevision) {
        this.lastRevision = session.revision;
        this.lastActivity = this.now();
      }
      if (session.status.state === 'idle') this.interrupting = false;
    }
    if (connection !== this.lastConnection) {
      if (connection === 'connected' && this.lastConnection === 'reconnecting') this.local(`${GLYPHS.notice} Reconnected`);
      if (connection === 'closed' && state.connection.status === 'closed' && state.connection.failure && !this.exiting) {
        this.local(`${GLYPHS.failed} Lost connection to the daemon`, 'error');
      }
      this.lastConnection = connection;
    }
    this.render();
  }

  private replay(session: SessionState): void {
    if (this.sessionEpoch !== null) this.options.resetScreen();
    this.sessionEpoch = session.epoch;
    this.epoch += 1;
    this.transcript = new Transcript();
    this.printed = [];
    const handshake = this.client.getSnapshot().handshake;
    const head: Item = {
      kind: 'header',
      key: `header:${this.epoch}`,
      version: handshake?.server_version ?? this.options.version,
      cwd: session.cwd,
      model: session.params.model,
      agent: session.agent,
      sessionId: session.sessionId,
    };
    const items: Item[] = [head];
    if (hasEarlier(session)) items.push({ kind: 'earlier', key: `earlier:${this.epoch}` });
    this.commit([...items, ...this.transcript.advance(session)]);
  }

  private commit(items: readonly Item[]): void {
    if (!items.length) return;
    const ctx = this.ctx();
    this.printed = [...this.printed, ...items.map((item) => ({ key: `${this.epoch}:${item.key}`, lines: renderItem(item, ctx) }))];
  }

  private local(text: string, tone: 'muted' | 'error' | 'warning' = 'muted'): void {
    this.commit([{ kind: 'local', key: `local:${this.now()}:${this.printed.length}`, text, tone }]);
  }

  // 渲染

  private render(): void {
    const session = this.session();
    const now = this.now();
    const live: LiveContent = session ? this.transcript.live(session) : { thinking: null, tail: null, tools: [] };
    const connection = this.client.getSnapshot().connection;
    if (this.transient && this.transient.until <= now) this.transient = null;
    const spinner = this.options.reducedMotion ? GLYPHS.assistant : SPINNER_FRAMES[this.tick % SPINNER_FRAMES.length]!;
    const ctx = this.ctx();
    const status =
      connectionStatus(connection, ctx) ??
      (this.interrupting ? `${this.theme.accent(spinner)} Interrupting…` : session ? sessionStatus(session, spinner, now, ctx, this.lastActivity) : '');
    const running = !!session && session.status.state !== 'idle';
    const frame = renderFrame({
      ctx,
      rows: this.rows,
      session,
      live,
      connection,
      composer: this.composer,
      spinner,
      now,
      status,
      footer: footerItems({
        session,
        models: this.models,
        connection,
        defaultAgent: this.client.getSnapshot().server?.default_agent ?? null,
        home: this.options.home,
        transient: this.transient?.text ?? null,
        composer: this.composer.text,
        suggestions: false,
      }),
      panel: [],
      suggestions: [],
      activeBorder: false,
      placeholder: running ? 'Steer the current run, or tab to queue' : 'Ask anything · / for commands',
    });
    this.updateTicker(running || this.interrupting || connection.status === 'reconnecting');
    this.snapshot = { epoch: this.epoch, printed: this.printed, frame };
    for (const listener of this.listeners) listener();
  }

  private updateTicker(active: boolean): void {
    if (!active) return this.stopTicker();
    if (this.ticker) return;
    this.ticker = setInterval(
      () => {
        this.tick += 1;
        this.render();
      },
      this.options.reducedMotion ? 1000 : SPINNER_INTERVAL_MS,
    );
  }

  private stopTicker(): void {
    if (this.ticker) clearInterval(this.ticker);
    this.ticker = null;
  }

  private later(ms: number, fn: () => void): void {
    const timer = setTimeout(() => {
      this.timers.delete(timer);
      fn();
    }, ms);
    this.timers.add(timer);
  }

  private flash(text: string): void {
    this.transient = { text, until: this.now() + TRANSIENT_MS };
    this.later(TRANSIENT_MS, () => this.render());
  }

  // 输入

  onKey(event: KeyEvent): void {
    if (this.exiting) return;
    if (event.type === 'text') {
      this.edit(event.paste ? buffer.paste(this.composer, event.text) : buffer.insert(this.composer, event.text));
      return;
    }
    const textColumns = Math.max(1, this.columns - 6);
    switch (event.name) {
      case 'enter':
        return this.submitOrContinue('steer');
      case 'tab':
        return this.submit('follow_up');
      case 'newline':
        return this.edit(buffer.insert(this.composer, '\n'));
      case 'backspace':
        return this.edit(event.meta ? buffer.deleteWord(this.composer) : buffer.backspace(this.composer));
      case 'delete':
        return this.edit(buffer.deleteForward(this.composer));
      case 'left':
        return this.edit(buffer.left(this.composer), false);
      case 'right':
        return this.edit(buffer.right(this.composer), false);
      case 'home':
      case 'ctrl-a':
        return this.edit(buffer.lineStart(this.composer), false);
      case 'end':
      case 'ctrl-e':
        return this.edit(buffer.lineEnd(this.composer), false);
      case 'ctrl-k':
        return this.edit(buffer.killToEnd(this.composer));
      case 'ctrl-u':
        return this.edit(buffer.killToStart(this.composer));
      case 'ctrl-w':
        return this.edit(buffer.deleteWord(this.composer));
      case 'ctrl-j':
        return this.edit(buffer.insert(this.composer, '\n'));
      case 'up':
      case 'down': {
        const direction = event.name === 'up' ? -1 : 1;
        const moved = buffer.vertical(this.composer, textColumns, direction);
        if (moved) return this.edit(moved, false);
        const recalled = direction < 0 ? this.options.history.previous(this.composer.text) : this.options.history.next();
        if (recalled !== null) this.edit(buffer.fromText(recalled), false);
        return;
      }
      case 'escape':
        return this.escape();
      case 'ctrl-c':
        return this.ctrlC();
      default:
        return;
    }
  }

  private edit(next: buffer.Buffer, resetHistory = true): void {
    this.composer = next;
    if (resetHistory) this.options.history.reset();
    this.render();
  }

  /** Enter：行尾 `\` 续行；否则提交。 */
  private submitOrContinue(kind: 'steer'): void {
    const { text, cursor } = this.composer;
    if (cursor > 0 && text[cursor - 1] === '\\' && (cursor === text.length || text[cursor] === '\n')) {
      const removed = { ...this.composer, text: text.slice(0, cursor - 1) + text.slice(cursor), cursor: cursor - 1 };
      return this.edit(buffer.insert(removed, '\n'));
    }
    this.submit(kind);
  }

  private submit(kind: 'steer' | 'follow_up'): void {
    const session = this.session();
    const raw = buffer.expand(this.composer);
    const text = raw.trim();
    if (!text || !session) return;
    if (kind === 'follow_up' && session.status.state === 'idle') kind = 'steer';
    if (this.client.getSnapshot().connection.status !== 'connected') {
      this.local(`${GLYPHS.failed} Not connected; message kept in the input`, 'error');
      return this.render();
    }
    this.composer = buffer.EMPTY;
    this.remember(text);
    this.render();
    this.client.submit(this.sessionId, text, { kind }).catch((error: unknown) => {
      if (!this.composer.text) this.composer = buffer.fromText(raw);
      else this.local(`${GLYPHS.failed} Not sent: ${describe(error)}`, 'error');
      this.render();
    });
  }

  private remember(text: string): void {
    const failure = this.options.history.push(text);
    if (failure) this.local(`${GLYPHS.failed} Could not save input history: ${failure}`, 'error');
  }

  private escape(): void {
    if (this.running()) this.interrupt();
  }

  private running(): boolean {
    const session = this.session();
    return !!session && session.status.state !== 'idle';
  }

  /** Ctrl+C：运行中中断；空闲时清空草稿；空草稿时 1.5 s 内再按一次退出。 */
  private ctrlC(): void {
    if (this.running()) return this.interrupt();
    if (this.composer.text) {
      this.remember(this.composer.text);
      return this.edit(buffer.EMPTY);
    }
    const now = this.now();
    if (now < this.exitArmedUntil) return void this.exit();
    this.exitArmedUntil = now + EXIT_ARM_MS;
    this.flash('ctrl+c again to exit');
    this.render();
  }

  /** 中断当前运行；被撤回的未交付输入按接收顺序放回草稿之前。 */
  private interrupt(): void {
    const session = this.session();
    if (!session || this.interrupting) return;
    this.interrupting = true;
    this.render();
    const runId = session.status.run_id;
    this.client
      .request('session.interrupt', { session_id: this.sessionId, ...(runId ? { run_id: runId } : {}) })
      .then(({ withdrawn }) => {
        if (!withdrawn.length) return;
        const texts = withdrawn.map((item) => (typeof item.content === 'string' ? item.content : item.content.filter((c) => typeof c === 'string').join('\n')));
        const draft = this.composer.text;
        this.composer = buffer.fromText([...texts, ...(draft ? [draft] : [])].join('\n\n'));
        const count = withdrawn.length;
        this.local(`${GLYPHS.notice} ${count} queued message${count === 1 ? '' : 's'} returned to the input`);
      })
      .catch((error: unknown) => {
        this.interrupting = false;
        this.local(`${GLYPHS.failed} ${describe(error)}`, 'error');
      })
      .finally(() => this.render());
  }

  /** 退出：空会话先删除（最多等 1 s），然后关闭连接。 */
  async exit(): Promise<void> {
    if (this.exiting) return;
    this.exiting = true;
    const empty = this.isEmpty();
    if (empty) {
      await Promise.race([
        this.client.request('session.delete', { session_id: this.sessionId }).catch(() => undefined),
        new Promise((resolve) => setTimeout(resolve, DELETE_WAIT_MS)),
      ]);
    }
    this.dispose();
    await this.client.close();
    this.options.onExit({ sessionId: this.sessionId, empty });
  }

  /** 空会话：已加载记录中没有 ModelRequest，队列为空，没有活动运行。 */
  isEmpty(): boolean {
    const session = this.session();
    if (!session || hasEarlier(session)) return false;
    if (session.queue.length || session.status.state !== 'idle') return false;
    return !session.records.some((record) => record.kind === 'message' && record.data.kind === 'request');
  }
}

/** 已加载的记录之前还有头记录之外的记录。 */
function hasEarlier(session: SessionState): boolean {
  return !session.history.complete && session.history.earliestSeq > 1;
}

export function describe(error: unknown): string {
  if (error instanceof RpcError) return `${error.message} (${error.code})`;
  return error instanceof Error ? error.message : String(error);
}
