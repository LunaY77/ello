import { realpathSync, statSync } from 'node:fs';
import { resolve } from 'node:path';

import { ClientError, RpcError, type ElloClient } from '@ello/client';
import { connectLocalDaemon, LauncherError } from '@ello/client/node';
import type {
  ErrorInfo,
  PendingRequest,
  PrintResult,
  SessionEvent,
  SessionSnapshot,
  StreamHeader,
} from '@ello/protocol';

import { USAGE, UsageError, parsePrintArgs, type PrintArgs } from './args';
import {
  bindEvent,
  initialBinding,
  responseText,
  usageSince,
  type Binding,
} from './binding';

/** 第一次中断后等待本次运行结束的期限。 */
const INTERRUPT_WAIT_MS = 25_000;

export interface PrintIo {
  stdout: NodeJS.WritableStream;
  stderr: NodeJS.WritableStream;
  stdin: NodeJS.ReadableStream & { isTTY?: boolean };
  env: NodeJS.ProcessEnv;
  cwd: string;
  /** 注册 SIGINT/SIGTERM 的处理；返回注销函数。 */
  onSignal(handler: () => void): () => void;
  /** 缺省为 connectLocalDaemon({reconnect: false})；测试注入 fake connector 的 Client。 */
  connect?(): Promise<ElloClient>;
}

/** `ello -p` 的入口：返回退出码（见 stream-json 的退出码表）。 */
export async function runPrint(
  argv: readonly string[],
  io: PrintIo,
): Promise<number> {
  let args: PrintArgs;
  let prompt: string;
  let cwd: string | null = null;
  try {
    args = parsePrintArgs(argv);
    if (args.resume === null) cwd = resolveCwd(args.cwd, io.cwd);
    prompt = await readPrompt(args.prompt, io.stdin);
  } catch (error) {
    if (!(error instanceof UsageError)) throw error;
    io.stderr.write(
      `ello: ${error.message}\n${error.showUsage ? `${USAGE}\n` : ''}`,
    );
    return 2;
  }
  return await new PrintRun(args, prompt, cwd, io).run();
}

function resolveCwd(given: string | null, base: string): string {
  const dir = resolve(base, given ?? '.');
  try {
    if (statSync(dir).isDirectory()) return realpathSync(dir);
  } catch {
    // 下面统一报错
  }
  throw new UsageError(`--cwd ${given ?? dir}: not a directory`);
}

async function readPrompt(
  given: string | null,
  stdin: PrintIo['stdin'],
): Promise<string> {
  let prompt = given;
  if (prompt === null) {
    if (stdin.isTTY)
      throw new UsageError('-p needs a prompt argument or input on stdin');
    const chunks: Buffer[] = [];
    for await (const chunk of stdin)
      chunks.push(Buffer.isBuffer(chunk) ? chunk : Buffer.from(String(chunk)));
    prompt = Buffer.concat(chunks).toString('utf8');
  }
  if (!prompt.trim()) throw new UsageError('the prompt is empty');
  return prompt;
}

class PrintRun {
  private client: ElloClient | null = null;
  private sessionId: string | null = null;
  private snapshot: SessionSnapshot | null = null;
  private readonly inputId = crypto.randomUUID();
  private binding: Binding = initialBinding(this.inputId);
  /** 头行写出之前到达的事件（会话 ID 未知时也在这里）。 */
  private pending: SessionEvent[] | null = [];
  private submitted = false;
  private interrupts = 0;
  private stdoutBroken = false;
  private done = false;
  private resolve!: (code: number) => void;
  private readonly finished = new Promise<number>((resolve) => {
    this.resolve = resolve;
  });
  private readonly cleanups: (() => void)[] = [];

  constructor(
    private readonly args: PrintArgs,
    private readonly prompt: string,
    private readonly cwd: string | null,
    private readonly io: PrintIo,
  ) {}

  async run(): Promise<number> {
    this.cleanups.push(this.io.onSignal(() => this.interrupt()));
    const onStdoutError = () => {
      // 读取方已关闭 stdout：不再写出，停止本次运行。
      this.stdoutBroken = true;
      this.interrupt();
    };
    this.io.stdout.on('error', onStdoutError);
    this.cleanups.push(() =>
      this.io.stdout.removeListener('error', onStdoutError),
    );
    void this.start();
    const code = await this.finished;
    for (const cleanup of this.cleanups.splice(0)) cleanup();
    await this.client?.close();
    await new Promise<void>((resolve) =>
      this.stdoutBroken ? resolve() : this.io.stdout.write('', () => resolve()),
    );
    return code;
  }

  private async start(): Promise<void> {
    try {
      this.client = await (
        this.io.connect ??
        (() => connectLocalDaemon({ env: this.io.env, reconnect: false }))
      )();
    } catch (error) {
      if (!(error instanceof LauncherError)) throw error;
      this.io.stderr.write(`${error.message}\n`);
      this.finish(3);
      return;
    }
    if (this.interrupts > 0) return this.finish(130);
    const client = this.client;
    this.cleanups.push(
      client.onNotification((notification) => {
        if (notification.method === 'session.event')
          this.onEvent(notification.params);
        else if (
          notification.method === 'session.unsubscribed' &&
          notification.params.session_id === this.sessionId
        ) {
          this.fail(
            `the session subscription ended (${notification.params.reason})`,
          );
        }
      }),
    );
    this.cleanups.push(client.subscribe(() => this.watch()));
    try {
      const snapshot = await this.open(client);
      this.sessionId = snapshot.session_id;
      this.snapshot = snapshot;
      if (this.interrupts > 0) return this.finish(130);
      this.writeHeader(client, snapshot);
      await client.submit(snapshot.session_id, this.prompt, {
        kind: 'follow_up',
        inputId: this.inputId,
      });
      this.submitted = true;
    } catch (error) {
      if (error instanceof RpcError) {
        this.io.stderr.write(`ello: ${error.message} (${error.code})\n`);
        this.finish(2);
      } else if (error instanceof ClientError) {
        this.fail(`lost connection to the daemon: ${error.kind}`);
      } else {
        throw error;
      }
    }
  }

  private async open(client: ElloClient): Promise<SessionSnapshot> {
    const { resume, model } = this.args;
    if (resume === null) {
      return await client.createSession(
        { cwd: this.cwd!, interactive: false, ...(model ? { model } : {}) },
        { history: 0 },
      );
    }
    // 先改模型再订阅：头行的 snapshot.params.model 就是本次运行使用的模型。
    if (model)
      await client.request('session.update', { session_id: resume, model });
    return await client.openSession(resume, { history: 0 });
  }

  private writeHeader(client: ElloClient, snapshot: SessionSnapshot): void {
    const handshake = client.getSnapshot().handshake!;
    if (this.args.format === 'stream-json') {
      const header: StreamHeader = {
        type: 'stream_header',
        protocol_version: 1,
        server_version: handshake.server_version,
        git_commit: handshake.git_commit,
        snapshot,
      };
      this.write(header);
    }
    const pending = this.pending ?? [];
    this.pending = null;
    for (const event of pending) this.onEvent(event);
  }

  private onEvent(event: SessionEvent): void {
    if (this.pending !== null) {
      this.pending.push(event);
      return;
    }
    if (
      event.session_id !== this.sessionId ||
      event.revision <= this.snapshot!.revision ||
      this.binding.ended
    )
      return;
    const asked = this.binding.asked;
    this.binding = bindEvent(this.binding, event);
    if (this.args.format === 'stream-json') this.write(event);
    if (!asked && this.binding.asked) this.refuseQuestion(this.binding.asked);
    if (this.binding.ended) this.complete();
  }

  /** 连接断开或订阅被重建：事件流不再连续。 */
  private watch(): void {
    const state = this.client!.getSnapshot();
    if (
      state.connection.status === 'closed' &&
      state.connection.failure !== null
    ) {
      this.fail('lost connection to the daemon');
    } else if (
      this.sessionId !== null &&
      state.sessions[this.sessionId]?.resync
    ) {
      this.fail(
        `the session subscription was reset (${state.sessions[this.sessionId]!.resync})`,
      );
    }
  }

  /** 只有第一次调用生效：之后到达的失败（例如关闭连接引起的请求失败）不再输出。 */
  private finish(code: number): void {
    if (this.done) return;
    this.done = true;
    this.resolve(code);
  }

  private fail(reason: string): void {
    if (this.done) return;
    this.io.stderr.write(`ello: ${reason}\n`);
    this.finish(3);
  }

  private interrupt(): void {
    this.interrupts += 1;
    const client = this.client;
    const sessionId = this.sessionId;
    if (
      this.interrupts > 1 ||
      client === null ||
      sessionId === null ||
      !this.submitted
    ) {
      // 第二次中断，或输入还没提交：立即退出；还在连接时由 start 在连接之后退出。
      if (this.interrupts > 1 || client !== null) this.finish(130);
      return;
    }
    const timer = setTimeout(() => this.finish(130), INTERRUPT_WAIT_MS);
    this.cleanups.push(() => clearTimeout(timer));
    const runId = this.binding.runId;
    client
      .request('session.interrupt', {
        session_id: sessionId,
        ...(runId ? { run_id: runId } : {}),
      })
      .then((result) => {
        // 未绑定且本次输入已被撤回：不会再有本次运行。
        if (
          !this.binding.runId &&
          result.withdrawn.some((input) => input.id === this.inputId)
        )
          this.finish(130);
      })
      .catch(() => undefined);
  }

  /** 交互会话中模型提问：ello -p 不能回答，中断本次运行，输出 run.ended 后以 1 退出。 */
  private refuseQuestion(request: PendingRequest): void {
    for (const question of request.params.questions)
      this.io.stderr.write(`ello: the model asked: ${question.question}\n`);
    this.io.stderr.write(
      'ello: ello -p cannot answer questions; continue this session in the TUI or App\n',
    );
    void this.client
      ?.request('session.interrupt', {
        session_id: this.sessionId!,
        run_id: request.run_id,
      })
      .catch(() => undefined);
  }

  private complete(): void {
    const ended = this.binding.ended!.data;
    const sessionId = this.sessionId!;
    const status = ended.status === 'interrupted' ? 'failed' : ended.status;
    const text =
      status === 'completed' ? responseText(this.binding.lastResponse) : null;
    // ErrorInfo.data 是任意 JSON，生成的类型把它写成了对象；这里固定为 null。
    const error =
      ended.status === 'failed' && ended.error_code
        ? ({
            code: ended.error_code,
            message: ended.error_message ?? '',
            data: null,
          } as unknown as ErrorInfo)
        : null;
    if (this.args.format === 'json') {
      const result: PrintResult = {
        session_id: sessionId,
        run_id: ended.run_id,
        status,
        result: text,
        error,
        usage: usageSince(this.binding.usage, this.snapshot!.usage.total),
      };
      this.write(result);
    } else if (this.args.format === 'text') {
      if (text) this.writeRaw(text.endsWith('\n') ? text : `${text}\n`);
      if (error)
        this.io.stderr.write(`ello: ${error.message} (${error.code})\n`);
      else if (status === 'cancelled' && !this.binding.asked)
        this.io.stderr.write('ello: run cancelled\n');
      else if (ended.status === 'interrupted')
        this.io.stderr.write('ello: run interrupted\n');
      this.io.stderr.write(`session ${sessionId}\n`);
    }
    if (this.binding.asked) this.finish(1);
    else
      this.finish(
        status === 'completed' ? 0 : status === 'cancelled' ? 130 : 1,
      );
  }

  private write(value: unknown): void {
    this.writeRaw(`${JSON.stringify(value)}\n`);
  }

  private writeRaw(text: string): void {
    if (!this.stdoutBroken) this.io.stdout.write(text);
  }
}
