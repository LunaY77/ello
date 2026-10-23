import {
  parseSlash,
  RpcError,
  type CommandSpec,
  type ConfirmRequest,
  type ConnectionState,
  type ElloClient,
  type ExportFormat,
  type Message,
  type OpenTarget,
  type SessionState,
  type UserInput,
} from '@ello/client';
import type {
  ModelList,
  Params,
  SessionSummary,
  ShellResult,
} from '@ello/protocol';

import {
  composerRowCount,
  connectionStatus,
  renderFrame,
  sessionStatus,
  shortCommand,
  type Frame,
} from './frame';

import type { Panel, PanelContext, PanelHost } from '@/components/panel/panel';
import {
  createRegistry,
  exportFormat,
  label,
  messageText,
  writeExportFile,
  type TuiCommandHost,
} from '@/features/commands';
import {
  CompletionHost,
  argumentProvider,
  commandProvider,
  fileProvider,
  skillProvider,
} from '@/features/completion';
import type { InputHistory } from '@/features/composer';
import { footerItems } from '@/features/footer';
import {
  QuestionPanel,
  ResumePicker,
  SelectPanel,
  ConfirmPanel,
  HelpPanel,
  InputPanel,
  type HelpGroup,
} from '@/features/panels';
import type { Item, Printed } from '@/features/transcript';
import {
  renderItem,
  type RenderContext,
  Transcript,
  type LiveContent,
} from '@/features/transcript';
import * as buffer from '@/lib/editor/buffer';
import type { KeyEvent } from '@/lib/input/keys';
import { saveSettings, type Settings } from '@/lib/settings';
import { truncateEnd } from '@/lib/text/ansi';
import { formatDuration } from '@/lib/text/format';
import {
  GLYPHS,
  SPINNER_FRAMES,
  SPINNER_INTERVAL_MS,
} from '@/lib/theme/glyphs';
import { createTheme, type Theme, type ThemeName } from '@/lib/theme/tokens';

const EXIT_ARM_MS = 1500;
const TRANSIENT_MS = 1500;
const DELETE_WAIT_MS = 1000;
const RECENT_RECORDS = 200;
const SHELL_TIMEOUT_S = 600;
const INTERRUPT_WAIT_MS = 10_000;

export interface ControllerOptions {
  client: ElloClient;
  /** null：`ello -r` 不带 ID，启动后只显示 resume picker。 */
  sessionId: string | null;
  /** 没有会话时 picker 的执行目录。 */
  cwd: string;
  settings: Settings;
  /** settings.json 的路径；null 时 /theme 不写文件。 */
  settingsPath: string | null;
  theme?: Theme;
  version: string;
  home: string;
  history: InputHistory;
  reducedMotion: boolean;
  columns: number;
  rows: number;
  /** 清屏并清除 scrollback（含 Ink 的动态帧）；之后 Static 以新 key 重放。 */
  resetScreen(): void;
  /** 关闭之后的收尾：卸载 Ink、打印退出行。 */
  onExit(result: { sessionId: string | null; empty: boolean }): void;
  now?(): number;
}

export interface Snapshot {
  epoch: number;
  printed: readonly Printed[];
  frame: Frame;
}

interface ShellRun {
  command: string;
  startedAt: number;
  /** 运行中发起：结果排队到下一次模型请求。 */
  result: ShellResult | null;
}

/** TUI 的全部状态与按键处理；React 只经 subscribe/getSnapshot 渲染它。 */
export class Controller implements PanelHost {
  private readonly client: ElloClient;
  private sessionId: string | null;
  private theme: Theme;
  private settings: Settings;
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
  private unsubscribe: (() => void)[] = [];
  private exiting = false;
  private readonly now: () => number;
  private readonly registry = createRegistry();
  private readonly completion: CompletionHost;
  private panel: Panel | null = null;
  /** 面板被 Esc 关闭时放回 composer 的原文。 */
  private restore: string | null = null;
  private command: string | null = null;
  private rawArgs = '';
  private shell: ShellRun | null = null;
  private resolved = new Map<string, 'answered' | 'cancelled'>();
  private readonly host: TuiCommandHost;

  constructor(private readonly options: ControllerOptions) {
    this.client = options.client;
    this.sessionId = options.sessionId;
    this.settings = options.settings;
    this.theme = options.theme ?? createTheme(options.settings.theme);
    this.columns = options.columns;
    this.rows = options.rows;
    this.now = options.now ?? Date.now;
    this.lastActivity = this.now();
    this.snapshot = {
      epoch: 0,
      printed: [],
      frame: { lines: [], cursor: null },
    };
    this.host = this.createHost();
    const hostRef = () => this.host;
    this.completion = new CompletionHost(
      [
        argumentProvider(this.registry, hostRef),
        commandProvider(this.registry, hostRef),
        fileProvider((query, signal) =>
          this.client.request(
            'fs.search',
            { cwd: this.cwd(), query },
            { signal },
          ),
        ),
        skillProvider((signal) =>
          this.client.request('skill.list', { cwd: this.cwd() }, { signal }),
        ),
      ],
      () => this.render(),
    );
  }

  // 生命周期

  start(): void {
    this.unsubscribe.push(this.client.subscribe(() => this.sync()));
    this.unsubscribe.push(
      this.client.onNotification((notification) => {
        if (notification.method !== 'session.event') return;
        const body = notification.params.body;
        if (body.type === 'request.resolved')
          this.resolved.set(body.request_id, body.outcome);
      }),
    );
    if (this.sessionId === null) this.openPicker(null);
    this.sync();
    this.loadModels();
  }

  dispose(): void {
    for (const unsubscribe of this.unsubscribe.splice(0)) unsubscribe();
    this.stopTicker();
    this.completion.dispose();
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

  private loadModels(): void {
    const session = this.session();
    if (!session) return;
    this.client
      .request('model.list', { cwd: session.cwd })
      .then((models) => {
        this.models = models;
        this.render();
      })
      .catch(() => undefined);
  }

  // 会话状态

  private session(): SessionState | null {
    return this.sessionId === null
      ? null
      : (this.client.getSnapshot().sessions[this.sessionId] ?? null);
  }

  private cwd(): string {
    return this.session()?.cwd ?? this.options.cwd;
  }

  private ctx(): RenderContext {
    return {
      theme: this.theme,
      columns: this.columns,
      home: this.options.home,
    };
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
      this.syncShell(session);
      this.syncQuestions(session);
    }
    if (connection !== this.lastConnection) {
      if (connection === 'connected' && this.lastConnection === 'reconnecting')
        this.local(`${GLYPHS.notice} Reconnected`);
      if (
        connection === 'closed' &&
        state.connection.status === 'closed' &&
        state.connection.failure &&
        !this.exiting
      ) {
        this.local(`${GLYPHS.failed} Lost connection to the daemon`, 'error');
      }
      this.lastConnection = connection;
    }
    this.render();
  }

  private replay(session: SessionState): void {
    if (this.sessionEpoch !== null) this.options.resetScreen();
    this.sessionEpoch = session.epoch;
    this.rebuild(session);
  }

  /** 以当前宽度与主题重建全部已提交条目（重置之后调用）。 */
  private rebuild(session: SessionState): void {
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
    if (hasEarlier(session))
      items.push({ kind: 'earlier', key: `earlier:${this.epoch}` });
    this.commit([...items, ...this.transcript.advance(session)]);
  }

  private commit(items: readonly Item[]): void {
    if (!items.length) return;
    const ctx = this.ctx();
    this.printed = [
      ...this.printed,
      ...items.map((item) => ({
        key: `${this.epoch}:${item.key}`,
        lines: renderItem(item, ctx),
      })),
    ];
  }

  private local(
    text: string,
    tone: 'muted' | 'error' | 'warning' = 'muted',
  ): void {
    this.commit([
      {
        kind: 'local',
        key: `local:${this.now()}:${this.printed.length}`,
        text,
        tone,
      },
    ]);
  }

  /** 运行中发起的 `!` 命令：同一 id 的记录到达后从队列中移出。 */
  private syncShell(session: SessionState): void {
    const result = this.shell?.result;
    if (
      result &&
      session.entries.some(
        (entry) => entry.kind === 'shell' && entry.inputId === result.id,
      )
    )
      this.shell = null;
  }

  /** 挂起的请求自动打开问题面板；请求结束时面板关闭，他人先回答时提示。 */
  private syncQuestions(session: SessionState): void {
    const panel = this.panel;
    if (
      panel instanceof QuestionPanel &&
      !session.requests.some((request) => request.id === panel.request.id)
    ) {
      this.panel = null;
      if (!panel.sent && this.resolved.get(panel.request.id) === 'answered')
        this.local(`${GLYPHS.notice} Answered in another client`);
    }
    const pending = session.requests[0];
    if (pending && !(this.panel instanceof QuestionPanel)) {
      this.setPanel(
        new QuestionPanel(this, pending, {
          respond: (answers) =>
            this.client
              .request('session.respond', {
                session_id: session.sessionId,
                request_id: pending.id,
                response: { answers },
              })
              .then(() => undefined),
          interrupt: () => this.interrupt(),
          answeredElsewhere: () =>
            this.local(`${GLYPHS.notice} Answered in another client`),
        }),
        null,
      );
    }
  }

  // 渲染

  render(): void {
    const session = this.session();
    const now = this.now();
    const live: LiveContent = session
      ? this.transcript.live(session)
      : { thinking: null, tail: null, tools: [] };
    const connection = this.client.getSnapshot().connection;
    if (this.transient && this.transient.until <= now) this.transient = null;
    const spinner = this.options.reducedMotion
      ? GLYPHS.assistant
      : SPINNER_FRAMES[this.tick % SPINNER_FRAMES.length]!;
    const ctx = this.ctx();
    const running = !!session && session.status.state !== 'idle';
    const composerRows = composerRowCount(
      this.composer.text,
      this.composer.cursor,
      this.columns,
      this.rows,
    );
    const panelCtx: PanelContext = {
      theme: this.theme,
      columns: this.columns,
      rows: this.rows,
      composerRows,
      spinner,
      now,
    };
    const panel = this.panel ? this.panel.render(panelCtx) : { lines: [] };
    const frame = renderFrame({
      ctx,
      rows: this.rows,
      session,
      live,
      connection,
      composer: this.composer,
      spinner,
      now,
      status: this.status(session, spinner, now, connection),
      footer: footerItems({
        session,
        models: this.models,
        connection,
        defaultAgent: this.client.getSnapshot().server?.default_agent ?? null,
        home: this.options.home,
        transient: this.transient?.text ?? null,
        composer: this.composer.text,
        suggestions: this.completion.open,
      }),
      panel,
      suggestions: this.panel
        ? []
        : this.completion.render(this.theme, this.columns),
      queueExtra: this.shellQueue(session, now),
      activeBorder: this.panel !== null,
      placeholder: !session
        ? 'Pick a session to resume'
        : running
          ? 'Steer the current run, or tab to queue'
          : 'Ask anything · / for commands',
    });
    const animated =
      running ||
      this.interrupting ||
      connection.status === 'reconnecting' ||
      this.command !== null ||
      this.shell !== null;
    this.updateTicker(animated);
    this.snapshot = { epoch: this.epoch, printed: this.printed, frame };
    for (const listener of this.listeners) listener();
  }

  /** 状态行优先级：重连 > TUI 命令 > 中断中 > 重试 > compaction > 等待回答 > `!` 命令 > 运行中。 */
  private status(
    session: SessionState | null,
    spinner: string,
    now: number,
    connection: ConnectionState,
  ): string {
    const ctx = this.ctx();
    const spin = this.theme.accent(spinner);
    const reconnect = connectionStatus(connection, ctx);
    if (reconnect) return reconnect;
    if (this.command) return `${spin} ${this.command}…`;
    if (this.interrupting) return `${spin} Interrupting…`;
    if (!session) return '';
    const base = sessionStatus(session, spinner, now, ctx, this.lastActivity);
    if (base.includes('Retrying') || base.includes('Compacting')) return base;
    if (
      this.panel instanceof QuestionPanel &&
      session.status.state !== 'idle'
    ) {
      return `${spin} Waiting for your answer · ${formatDuration(now - Date.parse(this.panel.request.created_at))}`;
    }
    if (this.shell && !this.shell.result && session.status.state === 'idle') {
      const command = shortCommand(
        this.shell.command,
        Math.max(8, this.columns - 30),
      );
      return `${spin} ${GLYPHS.shell} ${command} · ${formatDuration(now - this.shell.startedAt)} ${this.theme.muted('· esc to stop')}`;
    }
    return base;
  }

  /** 运行中发起的 `!` 命令在队列里的行：执行中 `running 3s`，已有结果 `exit 0 · next request` 加至多 2 行预览。 */
  private shellQueue(session: SessionState | null, now: number): string[] {
    const shell = this.shell;
    if (!shell || !session || session.status.state === 'idle') return [];
    const theme = this.theme;
    const state = shell.result
      ? `exit ${shell.result.exit_code} · next request`
      : `running ${formatDuration(now - shell.startedAt)}`;
    const room = this.columns - 6 - state.length;
    const lines = [
      `  ${theme.warning(GLYPHS.shell)} ${shortCommand(shell.command, Math.max(4, room))}  ${theme.muted(state)}`,
    ];
    if (shell.result) {
      const preview = shell.result.text
        .split('\n')
        .slice(1)
        .filter(
          (line) =>
            line.trim() && !line.startsWith('$ ') && !/^\[exit code/.test(line),
        );
      for (const line of preview.slice(0, 2))
        lines.push(`    ${theme.muted(truncateEnd(line, this.columns - 4))}`);
    }
    return lines;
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

  // 面板

  /** 打开面板（替换当前面板）；restore 为 Esc 关闭时放回 composer 的原文。 */
  private setPanel(panel: Panel, restore: string | null): void {
    const previous = this.panel;
    this.panel = panel;
    this.restore = restore;
    if (previous && previous !== panel) previous.onDismiss?.();
    this.completion.dismiss();
    this.render();
  }

  close(panel: Panel): void {
    if (this.panel !== panel) return;
    this.panel = null;
    this.restore = null;
    this.render();
  }

  private dismissPanel(): void {
    const panel = this.panel;
    if (!panel) return;
    this.panel = null;
    panel.onDismiss?.();
    if (this.restore !== null && !this.composer.text)
      this.composer = buffer.fromText(this.restore);
    this.restore = null;
    if (!this.sessionId) return void this.exit();
    this.render();
  }

  private openHelp(): void {
    const shortcuts: [string, string][] = [
      ['enter', 'send; steer the current run'],
      ['tab', 'queue for the next turn; accept a suggestion'],
      ['ctrl+j, shift+enter', 'new line (or end the line with \\)'],
      ['esc', 'close the panel or suggestions; interrupt the run'],
      ['ctrl+c', 'interrupt; clear the input; press twice to exit'],
      ['↑ ↓', 'suggestions, lines, then input history'],
      ['ctrl+a / ctrl+e', 'start / end of line'],
      ['ctrl+k / ctrl+u / ctrl+w', 'delete to end / to start / previous word'],
      ['/  @  $  !', 'commands, files, skills, shell commands'],
    ];
    const commands = this.registry.list().map((spec): [string, string] => {
      const info = label(spec.id);
      return [
        `/${spec.slash}${info.args ? ` ${info.args}` : ''}`,
        info.description,
      ];
    });
    const groups: HelpGroup[] = [
      { title: 'Shortcuts', rows: shortcuts },
      { title: 'Commands', rows: commands },
    ];
    this.setPanel(new HelpPanel(groups), null);
  }

  private openPicker(current: string | null): void {
    const picker = new ResumePicker(
      this,
      this.client,
      {
        cwd: this.cwd(),
        agent: this.client.getSnapshot().server?.default_agent ?? null,
        current,
        home: this.options.home,
      },
      {
        open: async (summary) => {
          await this.openSession(summary.id, summary.title);
          this.close(picker);
        },
        remove: async (summary) => {
          const confirmed = await this.confirm({
            title: {
              key: 'delete.confirm.title',
              params: { title: summary.title ?? '(untitled)' },
            },
            body: { key: 'delete.confirm.body' },
            confirmLabel: { key: 'delete.confirm.action' },
            destructive: true,
          });
          this.setPanel(picker, null);
          if (!confirmed) return false;
          await this.deleteOther(summary);
          return true;
        },
        notice: (text) => {
          this.local(text, 'error');
          this.render();
        },
      },
    );
    this.setPanel(picker, null);
  }

  /** 删除另一个会话：运行中的先中断，最多等 10 s。 */
  private async deleteOther(summary: SessionSummary): Promise<void> {
    const deadline = this.now() + INTERRUPT_WAIT_MS;
    for (;;) {
      try {
        await this.client.request('session.delete', { session_id: summary.id });
        return;
      } catch (error) {
        if (
          !(error instanceof RpcError) ||
          error.code !== 'B2002' ||
          this.now() > deadline
        ) {
          this.local(`${GLYPHS.failed} ${describe(error)}`, 'error');
          this.render();
          return;
        }
        await this.client
          .request('session.interrupt', { session_id: summary.id })
          .catch(() => undefined);
        await new Promise((resolve) => setTimeout(resolve, 200));
      }
    }
  }

  private confirm(request: ConfirmRequest): Promise<boolean> {
    return new Promise((resolve) =>
      this.setPanel(new ConfirmPanel(this, request, resolve), null),
    );
  }

  // 命令宿主

  private createHost(): TuiCommandHost {
    // getter 每次读取 Controller 的当前状态（会话切换后 sessionId 随之变化）。
    // eslint-disable-next-line @typescript-eslint/no-this-alias
    const controller = this;
    return {
      get client() {
        return controller.client;
      },
      get sessionId() {
        return controller.sessionId;
      },
      get rawArgs() {
        return controller.rawArgs;
      },
      get theme() {
        return controller.theme.name;
      },
      newSession: () => this.newSession(),
      openSession: (id) => this.openSession(id, null),
      pickSession: () => this.openPicker(this.sessionId),
      setComposer: (content) => this.setComposer(content),
      confirm: (request) => this.confirm(request),
      saveExport: (file) => this.saveExport(file),
      notify: (message: Message, level?: 'info' | 'error') => {
        const text = messageText(message);
        this.local(
          level === 'error'
            ? `${GLYPHS.failed} ${text}`
            : `${GLYPHS.notice} ${text}`,
          level === 'error' ? 'error' : 'muted',
        );
        this.render();
      },
      openHelp: () => this.openHelp(),
      setTheme: (name) => this.setTheme(name),
      exit: () => void this.exit(),
    };
  }

  /** §15.3：在当前执行目录新建并切换，沿用模型与 effort；空会话上不新建。 */
  private async newSession(): Promise<void> {
    const session = this.session();
    if (!session) return;
    if (this.isEmpty()) {
      this.local(`${GLYPHS.notice} Already in a new session`);
      return this.render();
    }
    const params: Params<'session.create'> = {
      cwd: session.cwd,
      agent: session.agent,
      model: session.params.model,
    };
    await this.switchTo({ create: params }, null);
    const created = this.sessionId;
    const effort = session.params.model_settings.reasoning_effort;
    if (created && effort !== null) {
      await this.client
        .request('session.update', {
          session_id: created,
          model_settings: { reasoning_effort: effort },
        })
        .catch(() => undefined);
    }
  }

  private async openSession(id: string, title: string | null): Promise<void> {
    await this.switchTo({ sessionId: id }, title);
  }

  /** §15.1：快照与最近一页就绪后一次性切换；失败时留在原会话，屏幕不变。 */
  private async switchTo(
    target: OpenTarget,
    title: string | null,
  ): Promise<void> {
    const previous = this.sessionId;
    const leaveEmpty = previous !== null && this.isEmpty();
    const command = this.command;
    this.command =
      'sessionId' in target
        ? `Opening ${title ?? '(untitled)'}`
        : 'Starting a new session';
    this.render();
    try {
      const snapshot = await this.client.switchSession(previous, target, {
        history: RECENT_RECORDS,
      });
      this.sessionId = snapshot.session_id;
      this.shell = null;
      this.options.history.setCwd(snapshot.cwd);
      if (leaveEmpty && previous)
        this.client
          .request('session.delete', { session_id: previous })
          .catch(() => undefined);
      this.loadModels();
    } catch (error) {
      this.local(`${GLYPHS.failed} ${describe(error)}`, 'error');
      throw error;
    } finally {
      this.command = command;
      this.sync();
    }
  }

  private setComposer(content: UserInput): void {
    if (this.composer.text) this.remember(this.composer.text);
    if (typeof content === 'string') {
      this.composer = buffer.fromText(content);
    } else {
      const text = content
        .map((item) => (item.type === 'text' ? item.text : ''))
        .filter(Boolean);
      this.composer = buffer.fromText(text.join('\n'));
      if (content.some((item) => item.type !== 'text')) {
        this.local(
          `${GLYPHS.warning} Images from the original message are not restored`,
          'warning',
        );
      }
    }
    this.render();
  }

  /** §12.3：路径取自 rawArgs；缺省路径已存在时追加 -2、-3…；同目录临时文件加 rename。 */
  private async saveExport(file: {
    name: string;
    content: string;
    format: ExportFormat;
  }): Promise<string> {
    return writeExportFile(file, {
      rawArgs: this.rawArgs,
      cwd: this.cwd(),
      home: this.options.home,
    });
  }

  private setTheme(name: ThemeName): void {
    this.theme = createTheme(name);
    this.settings = { ...this.settings, theme: name };
    if (this.options.settingsPath) {
      try {
        saveSettings(this.options.settingsPath, this.settings);
      } catch (error) {
        this.local(
          `${GLYPHS.failed} Could not save settings: ${(error as Error).message}`,
          'error',
        );
      }
    }
    const session = this.session();
    this.options.resetScreen();
    if (session) this.rebuild(session);
    this.render();
  }

  // 输入

  onKey(event: KeyEvent): void {
    if (this.exiting) return;
    if (this.panel) return this.panelKey(event);
    if (!this.sessionId) return;
    if (this.completion.open) {
      const result = this.completion.key(event);
      if (result) {
        if (result.accept) {
          const { provider, from, to, insert, submit, reopen } = result.accept;
          const text = this.composer.text;
          this.composer = {
            ...this.composer,
            text: text.slice(0, from) + insert + text.slice(to),
            cursor: from + insert.length,
          };
          // 在命令名上按 Enter：有参数的命令打开选择面板（§13.1），没有参数的直接执行
          const enterOnCommand =
            event.type === 'key' &&
            event.name === 'enter' &&
            provider === 'command';
          if (submit || enterOnCommand) return this.submit('steer');
          if (reopen)
            this.completion.update(this.composer.text, this.composer.cursor);
        }
        return this.render();
      }
    }
    if (event.type === 'text') {
      if (event.text === '?' && !this.composer.text) return this.openHelp();
      return this.edit(
        event.paste
          ? buffer.paste(this.composer, event.text)
          : buffer.insert(this.composer, event.text),
      );
    }
    const textColumns = Math.max(1, this.columns - 6);
    switch (event.name) {
      case 'enter':
        return this.submitOrContinue();
      case 'tab':
        return this.submit('follow_up');
      case 'newline':
      case 'ctrl-j':
        return this.edit(buffer.insert(this.composer, '\n'));
      case 'backspace':
        return this.edit(
          event.meta
            ? buffer.deleteWord(this.composer)
            : buffer.backspace(this.composer),
        );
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
      case 'up':
      case 'down': {
        const direction = event.name === 'up' ? -1 : 1;
        const moved = buffer.vertical(this.composer, textColumns, direction);
        if (moved) return this.edit(moved, false);
        const recalled =
          direction < 0
            ? this.options.history.previous(this.composer.text)
            : this.options.history.next();
        if (recalled !== null) this.edit(buffer.fromText(recalled), false);
        return;
      }
      case 'escape':
        if (this.running() || this.shell) this.interrupt();
        return;
      case 'ctrl-c':
        return this.ctrlC();
      default:
        return;
    }
  }

  private panelKey(event: KeyEvent): void {
    const panel = this.panel!;
    const result = panel.onKey(event);
    if (result === 'close') {
      this.panel = null;
      this.restore = null;
      if (!this.sessionId) return void this.exit();
    } else if (
      result === 'pass' &&
      event.type === 'key' &&
      (event.name === 'escape' || event.name === 'ctrl-c')
    ) {
      this.dismissPanel();
      return;
    }
    this.render();
  }

  private edit(next: buffer.Buffer, resetHistory = true): void {
    this.composer = next;
    if (resetHistory) this.options.history.reset();
    this.completion.update(next.text, next.cursor);
    this.render();
  }

  /** Enter：行尾 `\` 续行；否则提交。 */
  private submitOrContinue(): void {
    const { text, cursor } = this.composer;
    if (
      cursor > 0 &&
      text[cursor - 1] === '\\' &&
      (cursor === text.length || text[cursor] === '\n')
    ) {
      const removed = {
        ...this.composer,
        text: text.slice(0, cursor - 1) + text.slice(cursor),
        cursor: cursor - 1,
      };
      return this.edit(buffer.insert(removed, '\n'));
    }
    this.submit('steer');
  }

  /** §9.1 提交路由：命令 → `!` 命令 → 连接检查 → steer / follow_up。 */
  private submit(kind: 'steer' | 'follow_up'): void {
    const session = this.session();
    const raw = buffer.expand(this.composer);
    const text = raw.trim();
    if (!text || !session) return;
    this.completion.dismiss();
    if (text.startsWith('/') && this.runSlash(text)) return this.render();
    if (text.startsWith('!')) return this.runShell(text);
    if (kind === 'follow_up' && session.status.state === 'idle') kind = 'steer';
    if (this.client.getSnapshot().connection.status !== 'connected') {
      this.local(
        `${GLYPHS.failed} Not connected; message kept in the input`,
        'error',
      );
      return this.render();
    }
    this.composer = buffer.EMPTY;
    this.remember(text);
    this.render();
    this.client
      .submit(session.sessionId, text, { kind })
      .catch((error: unknown) => {
        if (!this.composer.text) this.composer = buffer.fromText(raw);
        else
          this.local(`${GLYPHS.failed} Not sent: ${describe(error)}`, 'error');
        this.render();
      });
  }

  /** §12.2：命中命令时执行并返回 true；不命中的 `/xxx` 按普通输入发送。 */
  private runSlash(text: string): boolean {
    const parsed = parseSlash(text);
    if (!parsed) return false;
    const spec = this.registry.bySlash(parsed.name);
    if (!spec) return false;
    if (
      !spec.id.startsWith('tui.') &&
      this.client.getSnapshot().connection.status !== 'connected'
    ) {
      this.local(
        `${GLYPHS.failed} Not connected; command kept in the input`,
        'error',
      );
      return true;
    }
    if (this.command) {
      this.local(`${GLYPHS.failed} Another command is running`, 'error');
      return true;
    }
    const enabled = spec.enabled?.(this.host) ?? true;
    if (enabled !== true) {
      this.local(`${GLYPHS.failed} ${messageText(enabled)}`, 'error');
      return true;
    }
    this.rawArgs = parsed.rawArgs;
    const param = spec.param;
    if (!param) {
      void this.execute(spec, undefined, text);
      return true;
    }
    if (spec.id === 'session.export') {
      const format = exportFormat(parsed.rawArgs);
      if (format) void this.execute(spec, format, text);
      else this.openChoice(spec, text, '');
      return true;
    }
    if (param.kind === 'text') {
      if (!parsed.rawArgs && param.optional) {
        void this.execute(spec, undefined, text);
        return true;
      }
      if (!parsed.rawArgs) {
        this.setPanel(
          new InputPanel(this, {
            title: label(spec.id).title,
            initial: param.initial?.(this.host) ?? '',
            ...(param.validate ? { validate: param.validate } : {}),
            onSubmit: (value) => this.execute(spec, value, text, true),
          }),
          text,
        );
        this.composer = buffer.EMPTY;
        return true;
      }
      const valid = param.validate ? param.validate(parsed.rawArgs) : true;
      if (valid !== true) {
        this.local(
          `${GLYPHS.failed} ${messageText(valid)} · usage: /${spec.slash} ${label(spec.id).args ?? ''}`.trimEnd(),
          'error',
        );
        return true;
      }
      void this.execute(spec, parsed.rawArgs, text);
      return true;
    }
    // choice：rawArgs 的第一个词按 value 不区分大小写精确匹配；不命中时打开预填过滤词的选择面板
    const word = parsed.rawArgs.split(/\s+/)[0] ?? '';
    if (!word) {
      this.openChoice(spec, text, '');
      return true;
    }
    const controller = new AbortController();
    Promise.resolve(param.options(this.host, controller.signal))
      .then((options) => {
        const hit = options.find(
          (option) =>
            option.value.toLowerCase() === word.toLowerCase() &&
            !option.disabled,
        );
        if (hit) void this.execute(spec, hit.value, text);
        else this.openChoice(spec, text, parsed.rawArgs, options);
      })
      .catch((error: unknown) => {
        this.local(`${GLYPHS.failed} ${describe(error)}`, 'error');
        this.render();
      });
    this.composer = buffer.EMPTY;
    return true;
  }

  private openChoice(
    spec: CommandSpec<TuiCommandHost>,
    text: string,
    filter: string,
    preloaded?: Awaited<
      ReturnType<Extract<CommandSpec['param'], { kind: 'choice' }>['options']>
    >,
  ): void {
    const param = spec.param;
    if (param?.kind !== 'choice') return;
    this.setPanel(
      new SelectPanel(this, {
        title: label(spec.id).title,
        load: (signal) => preloaded ?? param.options(this.host, signal),
        filter,
        ...(spec.id === 'session.rewind'
          ? { loading: 'Loading earlier messages…' }
          : {}),
        onSelect: (value) => this.execute(spec, value, text, true),
      }),
      text,
    );
    this.composer = buffer.EMPTY;
  }

  /** 进入 run 时清空 composer、写入历史；同一时刻只执行一条命令。panel 为 true 时错误交给面板显示。 */
  private async execute(
    spec: CommandSpec<TuiCommandHost>,
    arg: string | undefined,
    text: string,
    panel = false,
  ): Promise<void> {
    if (this.composer.text === text || !panel) this.composer = buffer.EMPTY;
    this.remember(text);
    this.command = label(spec.id).progress;
    this.render();
    try {
      await spec.run(this.host, arg);
    } catch (error) {
      if (panel) throw error;
      this.local(`${GLYPHS.failed} ${describe(error)}`, 'error');
    } finally {
      this.command = null;
      this.rawArgs = '';
      this.render();
    }
  }

  /** §13.4：`!` 命令在会话的执行目录中由 Server 执行；本 TUI 同时只有一条。 */
  private runShell(text: string): void {
    const session = this.session()!;
    const command = text.slice(1).trim();
    if (!command) return;
    if (this.shell && !this.shell.result) {
      this.local(
        `${GLYPHS.failed} A shell command is already running; wait or press esc`,
        'error',
      );
      return this.render();
    }
    this.composer = buffer.EMPTY;
    this.remember(text);
    const run: ShellRun = { command, startedAt: this.now(), result: null };
    this.shell = run;
    this.render();
    this.client
      .request('shell.run', {
        session_id: session.sessionId,
        command,
        timeout: SHELL_TIMEOUT_S,
      })
      .then((result) => {
        if (this.shell !== run) return;
        if (result.delivery === 'history') this.shell = null;
        else {
          run.result = result;
          this.syncShell(this.session() ?? session);
        }
      })
      .catch((error: unknown) => {
        if (this.shell === run) this.shell = null;
        const code = error instanceof RpcError ? error.code : null;
        if (code === 'B2003')
          this.local(
            `${GLYPHS.cancelled} ${GLYPHS.shell} ${command} · stopped`,
          );
        else if (code === 'B2102')
          this.local(
            `${GLYPHS.cancelled} ${GLYPHS.shell} ${command} · timed out after 10m`,
          );
        else {
          if (!this.composer.text) this.composer = buffer.fromText(text);
          this.local(`${GLYPHS.failed} ${describe(error)}`, 'error');
        }
      })
      .finally(() => this.render());
  }

  private remember(text: string): void {
    const failure = this.options.history.push(text);
    if (failure)
      this.local(
        `${GLYPHS.failed} Could not save input history: ${failure}`,
        'error',
      );
  }

  private running(): boolean {
    const session = this.session();
    return !!session && session.status.state !== 'idle';
  }

  /** Ctrl+C：运行中中断；空闲时清空草稿；空草稿时 1.5 s 内再按一次退出。 */
  private ctrlC(): void {
    if (this.running() || (this.shell && !this.shell.result))
      return this.interrupt();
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

  /** 中断当前运行；本 TUI 有 `!` 命令在执行时不带 run_id，与命令一起停下。被撤回的输入放回草稿之前。 */
  private interrupt(): void {
    const session = this.session();
    if (!session || this.interrupting) return;
    this.interrupting = true;
    this.render();
    const runId =
      this.shell && !this.shell.result ? null : session.status.run_id;
    this.client
      .request('session.interrupt', {
        session_id: session.sessionId,
        ...(runId ? { run_id: runId } : {}),
      })
      .then(({ withdrawn }) => {
        if (!session.status.run_id || this.session()?.status.state === 'idle')
          this.interrupting = false;
        if (!withdrawn.length) return;
        const texts = withdrawn.map((item) =>
          typeof item.content === 'string'
            ? item.content
            : item.content.filter((c) => typeof c === 'string').join('\n'),
        );
        const draft = this.composer.text;
        this.composer = buffer.fromText(
          [...texts, ...(draft ? [draft] : [])].join('\n\n'),
        );
        const count = withdrawn.length;
        this.local(
          `${GLYPHS.notice} ${count} queued message${count === 1 ? '' : 's'} returned to the input`,
        );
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
    if (empty && this.sessionId) {
      await Promise.race([
        this.client
          .request('session.delete', { session_id: this.sessionId })
          .catch(() => undefined),
        new Promise((resolve) => setTimeout(resolve, DELETE_WAIT_MS)),
      ]);
    }
    this.dispose();
    await this.client.close();
    this.options.onExit({
      sessionId: this.sessionId,
      empty: empty || this.sessionId === null,
    });
  }

  /** 空会话：已加载记录中没有 user 消息（`!` 命令的输出也算），队列为空，没有活动运行。 */
  isEmpty(): boolean {
    const session = this.session();
    if (!session || hasEarlier(session)) return false;
    if (session.queue.length || session.status.state !== 'idle') return false;
    return !session.records.some(
      (record) => record.kind === 'message' && record.data.chat.role === 'user',
    );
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
