import { accessSync, constants, existsSync } from 'node:fs';
import { delimiter, dirname, join } from 'node:path';
import { fileURLToPath } from 'node:url';

export interface ServerCommand {
  command: string;
  args: readonly string[];
}

const PACKAGE_DIR = dirname(fileURLToPath(import.meta.url));

/**
 * `ello-server` 的查找顺序：环境变量 `ELLO_SERVER`（可执行文件的路径）、开发检出（`uv run --project <root>/python`）、
 * PATH。找不到时抛 Error，message 列出尝试过的位置。
 */
export function findServerCommand(env: NodeJS.ProcessEnv = process.env, from: string = PACKAGE_DIR): ServerCommand {
  const explicit = env.ELLO_SERVER;
  if (explicit) {
    if (!executable(explicit)) throw new Error(`cannot find ello-server: ELLO_SERVER=${explicit} is not executable`);
    return { command: explicit, args: [] };
  }
  const root = checkoutRoot(from);
  if (root !== null) {
    const uv = onPath('uv', env);
    if (uv === null) throw new Error(`cannot find ello-server: uv is not installed (dev checkout at ${root})`);
    return { command: uv, args: ['run', '--project', join(root, 'python'), 'ello-server'] };
  }
  const installed = onPath('ello-server', env);
  if (installed !== null) return { command: installed, args: [] };
  throw new Error(`cannot find ello-server: no dev checkout above ${from}, and ello-server is not on PATH`);
}

function checkoutRoot(from: string): string | null {
  for (let dir = from; ; dir = dirname(dir)) {
    if (existsSync(join(dir, 'python', 'pyproject.toml'))) return dir;
    if (dirname(dir) === dir) return null;
  }
}

function executable(path: string): boolean {
  try {
    accessSync(path, constants.X_OK);
    return true;
  } catch {
    return false;
  }
}

function onPath(name: string, env: NodeJS.ProcessEnv): string | null {
  for (const dir of (env.PATH ?? '').split(delimiter)) {
    if (!dir) continue;
    const candidate = join(dir, name);
    try {
      accessSync(candidate, constants.X_OK);
      return candidate;
    } catch {
      // 下一个
    }
  }
  return null;
}
