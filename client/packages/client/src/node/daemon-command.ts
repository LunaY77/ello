import type { ErrorInfo, OpenSession } from '@ello/protocol';
import type { ElloClient } from '../client.js';
import { ClientError, RpcError } from '../errors.js';
import { connectLocalDaemon, DaemonNotRunningError, DaemonUnresponsiveError, LauncherError } from './launcher.js';
import { isAlive, logPath, readIdentity, resolveLocalDaemon, type DaemonIdentity } from './target.js';

const USAGE = `usage: ello daemon start
       ello daemon status
       ello daemon stop [--drain | --force]
`;
const POLL_MS = 100;
const FORCE_GRACE_MS = 10_000;
const SERVER_BUSY = 'B2012';

interface Io {
  stdout: NodeJS.WritableStream;
  stderr: NodeJS.WritableStream;
  env?: NodeJS.ProcessEnv;
}

/** `ello daemon <args>` 的实现；返回退出码。 */
export async function runDaemonCommand(argv: readonly string[], io: Io): Promise<number> {
  const [command, ...rest] = argv;
  const env = io.env ?? process.env;
  try {
    if (command === 'start' && rest.length === 0) return await start(io, env);
    if (command === 'status' && rest.length === 0) return await status(io, env);
    if (command === 'stop') {
      const drain = rest.includes('--drain');
      const force = rest.includes('--force');
      if (rest.length === Number(drain) + Number(force) && !(drain && force)) {
        return await stop(io, env, force ? 'force' : drain ? 'drain' : 'reject');
      }
    }
  } catch (error) {
    if (!(error instanceof LauncherError)) throw error;
    io.stderr.write(`${error.message}\n`);
    return 1;
  }
  io.stderr.write(USAGE);
  return 2;
}

async function start(io: Io, env: NodeJS.ProcessEnv): Promise<number> {
  const client = await connectLocalDaemon({ env, reconnect: false });
  const identity = matchingIdentity(client, env);
  await client.close();
  io.stdout.write(`daemon running (pid ${identity?.pid ?? 'unknown'})\n`);
  return 0;
}

async function status(io: Io, env: NodeJS.ProcessEnv): Promise<number> {
  const target = resolveLocalDaemon(env);
  let client: ElloClient;
  try {
    client = await connectLocalDaemon({ env, start: false, reconnect: false });
  } catch (error) {
    if (!(error instanceof DaemonNotRunningError)) throw error;
    io.stdout.write('daemon not running\n');
    const identity = readIdentity(target);
    if (identity !== null && isAlive(identity.pid)) {
      io.stdout.write(`lock held by pid ${identity.pid} (starting or stuck); see ${logPath(target)}\n`);
    }
    return 3;
  }
  try {
    const { handshake } = client.getSnapshot();
    const info = await client.request('server.info', {});
    const identity = matchingIdentity(client, env);
    const running = info.sessions.filter((session) => session.status.state !== 'idle').length;
    const rows: [string, string][] = [
      ['pid', identity ? String(identity.pid) : 'unknown'],
      ['daemon id', handshake!.daemon_id],
      ['server', `${handshake!.server_version} (protocol ${handshake!.protocol_version})`],
      ['home', target.home],
      ['socket', target.socket],
      ['uptime', identity ? formatUptime(Date.now() - Date.parse(identity.started_at)) : 'unknown'],
      ['sessions', `${info.sessions.length} open, ${running} running`],
    ];
    io.stdout.write(`daemon running\n${rows.map(([key, value]) => `  ${key.padEnd(10)} ${value}\n`).join('')}`);
    return 0;
  } finally {
    await client.close();
  }
}

async function stop(io: Io, env: NodeJS.ProcessEnv, mode: 'reject' | 'drain' | 'force'): Promise<number> {
  let client: ElloClient;
  try {
    client = await connectLocalDaemon({ env, start: false, reconnect: false });
  } catch (error) {
    if (error instanceof DaemonNotRunningError) {
      io.stdout.write('daemon not running\n');
      return 0;
    }
    if (!(error instanceof DaemonUnresponsiveError)) throw error;
    if (mode === 'reject' || error.identity === null) {
      io.stderr.write(`${error.message}\nuse --drain to wait or --force to interrupt\n`);
      return 1;
    }
    // 握手失败时只能依据锁文件 pid：它的写入早于监听，socket 可连接说明持有者存活。
    const pid = error.identity.pid;
    process.kill(pid, 'SIGTERM');
    if (mode === 'force') process.kill(pid, 'SIGTERM');
    return await waitExit(io, pid, mode, Promise.resolve());
  }
  const identity = matchingIdentity(client, env);
  const closed = connectionClosed(client);
  try {
    if (mode === 'drain') {
      const info = await client.request('server.info', {});
      const active = info.sessions.filter((session) => session.status.state !== 'idle');
      if (active.length) {
        io.stdout.write(listSessions(active));
        io.stdout.write(`waiting for ${active.length} running session${active.length === 1 ? '' : 's'}…\n`);
      }
    }
    await client.request('server.shutdown', { mode });
  } catch (error) {
    if (error instanceof RpcError && error.code === SERVER_BUSY) {
      const sessions = ((error.data ?? {}) as { sessions?: OpenSession[] }).sessions ?? [];
      io.stderr.write(`${listSessions(sessions)}sessions are still running; use --drain to wait or --force to interrupt\n`);
      await client.close();
      return 1;
    }
    // 关闭可能先于响应到达：之后以进程是否退出为准
    if (!(error instanceof ClientError && error.kind === 'lost')) {
      await client.close();
      if (error instanceof RpcError) {
        io.stderr.write(`${describeError(error)}\n`);
        return 1;
      }
      throw error;
    }
  }
  if (identity === null) {
    await closed;
    io.stdout.write('daemon stopped\n');
    return 0;
  }
  return await waitExit(io, identity.pid, mode, closed);
}

/** 先等连接关闭，再每 100 ms 检查进程；force 的期限到期后 SIGKILL。Ctrl-C 只停止等待。 */
async function waitExit(io: Io, pid: number, mode: 'reject' | 'drain' | 'force', closed: Promise<void>): Promise<number> {
  const deadline = mode === 'force' ? Date.now() + FORCE_GRACE_MS : Infinity;
  let interrupted = false;
  let disconnected = false;
  void closed.then(() => {
    disconnected = true;
  });
  const onInterrupt = () => {
    interrupted = true;
  };
  process.once('SIGINT', onInterrupt);
  try {
    while (!disconnected || isAlive(pid)) {
      if (interrupted) {
        io.stderr.write(`stopped waiting; the daemon keeps draining (pid ${pid})\n`);
        return 130;
      }
      if (Date.now() >= deadline) {
        process.kill(pid, 'SIGKILL');
        io.stderr.write(`daemon did not exit within ${FORCE_GRACE_MS / 1000}s; killed (pid ${pid})\n`);
        return 0;
      }
      await sleep(POLL_MS);
    }
    io.stdout.write(`daemon stopped (pid ${pid})\n`);
    return 0;
  } finally {
    process.removeListener('SIGINT', onInterrupt);
  }
}

function matchingIdentity(client: ElloClient, env: NodeJS.ProcessEnv): DaemonIdentity | null {
  const identity = readIdentity(resolveLocalDaemon(env));
  return identity !== null && identity.daemon_id === client.getSnapshot().handshake?.daemon_id ? identity : null;
}

function connectionClosed(client: ElloClient): Promise<void> {
  return new Promise((resolve) => {
    const check = () => {
      const status = client.getSnapshot().connection.status;
      if (status === 'closed' || status === 'unavailable') {
        unsubscribe();
        resolve();
      }
    };
    const unsubscribe = client.subscribe(check);
  });
}

function listSessions(sessions: readonly OpenSession[]): string {
  return sessions.map((session) => `  ${session.session_id}  ${session.title ?? '(untitled)'}  ${session.cwd}\n`).join('');
}

function describeError(error: Pick<ErrorInfo, 'code' | 'message'>): string {
  return `${error.message} (${error.code})`;
}

function formatUptime(ms: number): string {
  const minutes = Math.max(0, Math.floor(ms / 60_000));
  const days = Math.floor(minutes / 1440);
  const hours = Math.floor((minutes % 1440) / 60);
  if (days) return `${days}d ${hours}h`;
  if (hours) return `${hours}h ${minutes % 60}m`;
  return `${minutes}m`;
}

function sleep(ms: number): Promise<void> {
  return new Promise((resolve) => setTimeout(resolve, ms));
}
