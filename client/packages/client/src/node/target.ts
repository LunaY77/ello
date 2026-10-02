import { readFileSync, realpathSync } from 'node:fs';
import { homedir } from 'node:os';
import { join, resolve } from 'node:path';

/** 本机 daemon 的位置；与 Python 的 Paths 使用同一布局。 */
export interface LocalDaemonTarget {
  /** ELLO_HOME 的绝对路径（realpath；不存在时为 path.resolve 的结果）。 */
  readonly home: string;
  readonly socket: string;
  readonly lock: string;
}

/** 锁文件第一行：持有锁的 daemon。 */
export interface DaemonIdentity {
  pid: number;
  daemon_id: string;
  started_at: string;
}

const MAX_SOCKET_PATH = 103;

/** ELLO_HOME（非空时）或 ~/.ello；只读环境变量，不访问文件系统以外的状态。 */
export function resolveLocalDaemon(env: NodeJS.ProcessEnv = process.env): LocalDaemonTarget {
  let home = resolve(env.ELLO_HOME || join(env.HOME || homedir(), '.ello'));
  try {
    home = realpathSync(home);
  } catch {
    // 尚未创建：沿用 resolve 的结果，与 daemon 创建后的 realpath 相同（除非路径中有符号链接）
  }
  return { home, socket: join(home, 'run', 'daemon.sock'), lock: join(home, 'run', 'daemon.lock') };
}

/** 与 Python prepare_socket_path 相同的长度检查；超过时返回文案。 */
export function socketPathProblem(socket: string): string | null {
  const size = Buffer.byteLength(socket);
  return size > MAX_SOCKET_PATH
    ? `socket path ${socket} is ${size} bytes, longer than the ${MAX_SOCKET_PATH}-byte limit; use a shorter ELLO_HOME`
    : null;
}

/** 锁文件中的身份；文件不存在、为空或只写了半行时为 null。 */
export function readIdentity(target: LocalDaemonTarget): DaemonIdentity | null {
  try {
    const line = readFileSync(target.lock, 'utf8').split('\n')[0] ?? '';
    const value = JSON.parse(line) as Partial<DaemonIdentity>;
    return typeof value.pid === 'number' && typeof value.daemon_id === 'string' && typeof value.started_at === 'string'
      ? (value as DaemonIdentity)
      : null;
  } catch {
    return null;
  }
}

export function isAlive(pid: number): boolean {
  try {
    process.kill(pid, 0);
    return true;
  } catch (error) {
    return (error as NodeJS.ErrnoException).code === 'EPERM';
  }
}

export function logPath(target: LocalDaemonTarget): string {
  return join(target.home, 'logs', 'ello.log');
}
