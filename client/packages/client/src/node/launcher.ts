import { spawn } from 'node:child_process';
import { statSync } from 'node:fs';
import { dirname } from 'node:path';
import { PROTOCOL_VERSION } from '@ello/protocol';
import { ElloClient } from '../client.js';
import { ConnectError } from '../errors.js';
import type { ConnectFailure } from '../state/types.js';
import { findServerCommand } from './server-command.js';
import { readIdentity, resolveLocalDaemon, socketPathProblem, type DaemonIdentity, type LocalDaemonTarget } from './target.js';
import { unixConnector } from './unix.js';

/** 连接加握手的期限。 */
const PROBE_TIMEOUT = 2_000;

/** 根因可以直接打印的 Launcher 失败；message 不含堆栈，可能多行（附 daemon 日志尾部）。 */
export class LauncherError extends Error {
  override name = 'LauncherError';
}

/** 探测得到 ENOENT/ECONNREFUSED 且没有要求启动。 */
export class DaemonNotRunningError extends LauncherError {
  constructor(readonly target: LocalDaemonTarget) {
    super(`daemon not running (${target.socket})`);
  }
}

/** socket 可连接但握手超时或协议不兼容：只能依据锁文件 pid 用信号停止。 */
export class DaemonUnresponsiveError extends LauncherError {
  constructor(
    message: string,
    readonly identity: DaemonIdentity | null,
  ) {
    super(message);
  }
}

export interface ConnectLocalOptions {
  readonly env?: NodeJS.ProcessEnv;
  /** 缺省 true；ello daemon status/stop 传 false。 */
  readonly start?: boolean;
  /** 缺省 true；透传给 ElloClient。 */
  readonly reconnect?: boolean;
}

/** 连接本机 daemon 并完成握手；必要时启动它。失败只抛 LauncherError。 */
export async function connectLocalDaemon(options: ConnectLocalOptions = {}): Promise<ElloClient> {
  const env = options.env ?? process.env;
  const target = resolveLocalDaemon(env);
  const problem = socketPathProblem(target.socket);
  if (problem !== null) throw new LauncherError(problem);
  const client = new ElloClient({
    connector: unixConnector(target.socket),
    reconnect: options.reconnect ?? true,
    connectTimeoutMs: PROBE_TIMEOUT,
  });
  try {
    let failure = await probe(() => client.connect());
    if (failure !== null && notRunning(failure)) {
      if (options.start === false) throw new DaemonNotRunningError(target);
      await startDaemon(env, target);
      failure = await probe(() => client.retry());
      if (failure !== null && notRunning(failure)) {
        throw new LauncherError(`daemon reported ready but ${target.socket} refuses connections`);
      }
    }
    if (failure !== null) throw explain(failure, target);
    const home = client.getSnapshot().handshake?.ello_home;
    if (home !== target.home) throw new LauncherError(`${target.socket} is served by a daemon for ${home ?? 'a remote home'}`);
    return client;
  } catch (error) {
    await client.close();
    throw error;
  }
}

async function probe(connect: () => Promise<void>): Promise<ConnectFailure | null> {
  try {
    await connect();
    return null;
  } catch (error) {
    if (error instanceof ConnectError) return error.failure;
    throw error;
  }
}

function notRunning(failure: ConnectFailure): boolean {
  return failure.kind === 'transport' && (failure.code === 'ENOENT' || failure.code === 'ECONNREFUSED');
}

function explain(failure: ConnectFailure, target: LocalDaemonTarget): LauncherError {
  const socket = target.socket;
  switch (failure.kind) {
    case 'rejected': {
      if (failure.error.code !== 'A0010') break;
      const data = (failure.error.data ?? {}) as { protocol_version?: unknown; server_version?: unknown };
      return new DaemonUnresponsiveError(
        `daemon at ${socket} speaks protocol ${String(data.protocol_version)} (server ${String(data.server_version)}); ` +
          `this client needs ${PROTOCOL_VERSION}. Run "ello daemon stop --drain" and retry.`,
        readIdentity(target),
      );
    }
    case 'timeout': {
      const identity = readIdentity(target);
      return new DaemonUnresponsiveError(
        `daemon at ${socket} (pid ${identity?.pid ?? 'unknown'}) is not responding; run "ello daemon stop --force"`,
        identity,
      );
    }
    case 'transport':
      if (failure.code === 'EACCES' || failure.code === 'EPERM') {
        return new LauncherError(`permission denied: ${socket}${ownerOf(dirname(socket))}`);
      }
      return new LauncherError(`cannot connect to ${socket}: ${failure.code ?? 'error'} ${failure.message}`);
    default:
      break;
  }
  return new LauncherError(`cannot connect to ${socket}: ${describeFailure(failure)}`);
}

function describeFailure(failure: ConnectFailure): string {
  switch (failure.kind) {
    case 'rejected':
      return `${failure.error.code} ${failure.error.message}`;
    case 'closed':
      return `connection closed (${failure.code ?? 'no code'}) ${failure.reason}`.trim();
    case 'protocol':
      return `protocol error: ${failure.message}`;
    case 'timeout':
      return 'timed out';
    case 'transport':
      return `${failure.code ?? 'error'} ${failure.message}`;
  }
}

function ownerOf(dir: string): string {
  try {
    const info = statSync(dir);
    return `\n${dir} is owned by uid ${info.uid} with mode ${(info.mode & 0o777).toString(8).padStart(4, '0')}`;
  } catch {
    return '';
  }
}

/** 执行启动器 `ello-server daemon` 并等它退出；它自带启动期限，这里不设超时。 */
async function startDaemon(env: NodeJS.ProcessEnv, target: LocalDaemonTarget): Promise<void> {
  let command;
  try {
    command = findServerCommand(env);
  } catch (error) {
    throw new LauncherError((error as Error).message);
  }
  const child = spawn(command.command, [...command.args, 'daemon'], {
    env: { ...env, ELLO_HOME: target.home },
    stdio: ['ignore', 'ignore', 'pipe'],
  });
  const stderr: Buffer[] = [];
  child.stderr.on('data', (chunk: Buffer) => stderr.push(chunk));
  const code = await new Promise<number | null>((resolve, reject) => {
    child.once('error', (error: NodeJS.ErrnoException) =>
      reject(new LauncherError(`cannot find ello-server: ${command.command} (${error.code ?? error.message})`)),
    );
    child.once('close', (exit) => resolve(exit));
  });
  if (code !== 0) {
    const text = Buffer.concat(stderr).toString('utf8').trim();
    throw new LauncherError(text || `ello-server daemon exited with ${code ?? 'a signal'}`);
  }
}
