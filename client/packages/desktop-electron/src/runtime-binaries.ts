import { spawn } from 'node:child_process';
import { existsSync } from 'node:fs';
import path from 'node:path';

/** Electron 桌面壳层内置或开发期加载的 Go 运行时二进制名称（不含 ello-node）。 */
export type BundledGoBinaryName = 'ello-server' | 'ello';

export interface ResolveRuntimeBinaryOptions {
  /** 目标平台（默认 `process.platform`）。 */
  platform?: NodeJS.Platform;
  /** 目标 CPU 架构（默认 `process.arch`）。 */
  arch?: string;
  /** 环境变量表（默认 `process.env`）。 */
  env?: NodeJS.ProcessEnv;
  /** Electron 打包后的 `process.resourcesPath`（可选）。 */
  resourcesPath?: string;
  /** `@ello/desktop-electron` 包根目录（用于开发期 `resources/bin/` 寻址）。 */
  packageRoot?: string;
  /** 仓库根目录（用于开发期 `dist/bin/` 寻址）。 */
  repoRoot?: string;
  /** 存在性探测函数（单测可注入）。 */
  fileExists?: (candidatePath: string) => boolean;
}

const ENV_VAR_BY_BINARY: Record<BundledGoBinaryName, readonly string[]> = {
  'ello-server': ['ELLO_SERVER_BIN', 'ELLO_GO_SERVER_BIN'],
  ello: ['ELLO_CLI_BIN', 'ELLO_BIN'],
};

function getPlatformPath(platform: NodeJS.Platform): path.PlatformPath {
  return platform === 'win32' ? path.win32 : path.posix;
}

/** 将 Node `process.platform` 映射为 Go `GOOS`。 */
export function nodePlatformToGoOS(platform: NodeJS.Platform): string {
  switch (platform) {
    case 'win32':
      return 'windows';
    case 'darwin':
      return 'darwin';
    case 'linux':
      return 'linux';
    default:
      return platform;
  }
}

/** 将 Node `process.arch` 映射为 Go `GOARCH`。 */
export function nodeArchToGoArch(arch: string): string {
  switch (arch) {
    case 'x64':
      return 'amd64';
    case 'arm64':
      return 'arm64';
    default:
      return arch;
  }
}

/** 返回指定平台的可执行文件名（Windows 自动附加 `.exe`）。 */
export function formatBinaryFilename(
  name: BundledGoBinaryName,
  platform: NodeJS.Platform = process.platform,
): string {
  return platform === 'win32' ? `${name}.exe` : name;
}

/**
 * 列出编译版 Go `ello-server` / `ello` 的候选搜索路径（按优先级排序）：
 * 1. 显式环境变量覆盖（`ELLO_SERVER_BIN` / `ELLO_CLI_BIN`）；
 * 2. Electron 打包 `extraResources`（`<resourcesPath>/bin/<platform>-<arch>/`、`darwin-universal`、`<resourcesPath>/bin/`）；
 * 3. 开发期 `--stage-electron` 产物（`<packageRoot>/resources/bin/<platform>-<arch>/`）；
 * 4. 仓库 `server/script/build.sh` 产物（`<repoRoot>/dist/bin/<goos>-<goarch>/`）。
 */
export function listRuntimeBinaryCandidates(
  name: BundledGoBinaryName,
  options: ResolveRuntimeBinaryOptions = {},
): string[] {
  const platform = options.platform ?? process.platform;
  const pathImpl = getPlatformPath(platform);
  const arch = options.arch ?? process.arch;
  const env = options.env ?? process.env;
  const filename = formatBinaryFilename(name, platform);
  const nodeTriple = `${platform}-${arch}`;
  const goTriple = `${nodePlatformToGoOS(platform)}-${nodeArchToGoArch(arch)}`;

  const candidates: string[] = [];
  const pushUnique = (candidate: string | undefined) => {
    const trimmed = candidate?.trim();
    if (!trimmed || candidates.includes(trimmed)) return;
    candidates.push(trimmed);
  };

  for (const envKey of ENV_VAR_BY_BINARY[name]) {
    pushUnique(env[envKey]);
  }

  if (options.resourcesPath) {
    pushUnique(
      pathImpl.join(options.resourcesPath, 'bin', nodeTriple, filename),
    );
    if (platform === 'darwin') {
      pushUnique(
        pathImpl.join(
          options.resourcesPath,
          'bin',
          'darwin-universal',
          filename,
        ),
      );
    }
    pushUnique(pathImpl.join(options.resourcesPath, 'bin', filename));
  }

  if (options.packageRoot) {
    pushUnique(
      pathImpl.join(
        options.packageRoot,
        'resources',
        'bin',
        nodeTriple,
        filename,
      ),
    );
    if (platform === 'darwin') {
      pushUnique(
        pathImpl.join(
          options.packageRoot,
          'resources',
          'bin',
          'darwin-universal',
          filename,
        ),
      );
    }
    pushUnique(
      pathImpl.join(options.packageRoot, 'resources', 'bin', filename),
    );
  }

  if (options.repoRoot) {
    pushUnique(
      pathImpl.join(options.repoRoot, 'dist', 'bin', goTriple, filename),
    );
    if (platform === 'darwin') {
      pushUnique(
        pathImpl.join(
          options.repoRoot,
          'dist',
          'bin',
          'darwin-universal',
          filename,
        ),
      );
    }
  }

  return candidates;
}

/** 解析第一个已存在的编译版 Go 运行时二进制路径；全部缺失时返回 `null`。 */
export function resolveRuntimeBinary(
  name: BundledGoBinaryName,
  options: ResolveRuntimeBinaryOptions = {},
): string | null {
  const fileExists = options.fileExists ?? existsSync;
  for (const candidate of listRuntimeBinaryCandidates(name, options)) {
    if (fileExists(candidate)) {
      return candidate;
    }
  }
  return null;
}

export interface BuildBundledServerEnvOptions extends ResolveRuntimeBinaryOptions {
  /**
   * 已定位的 `ello-server` 二进制路径（可选）：
   * 当标准候选路径中未找到 `ello` 时，回退探测其同目录下的 `ello` / `ello.exe`，
   * 并将其所在目录去重前置到 `PATH`。
   */
  serverBinPath?: string;
  /** 合并到目标子进程环境的额外覆盖键值（值为 `undefined` 时删除该键）。 */
  overrides?: Readonly<Record<string, string | undefined>>;
}

function normalizePathEntryForCompare(
  entry: string,
  platform: NodeJS.Platform,
): string {
  let trimmed = entry.trim();
  if (
    platform === 'win32' &&
    trimmed.length >= 2 &&
    trimmed.startsWith('"') &&
    trimmed.endsWith('"')
  ) {
    trimmed = trimmed.slice(1, -1).trim();
  }
  const pathImpl = getPlatformPath(platform);
  const normalized = pathImpl.normalize(trimmed);
  const root = pathImpl.parse(normalized).root;
  const stripped =
    normalized.length > root.length
      ? normalized.replace(/[\\/]+$/, '')
      : normalized;
  return platform === 'win32' ? stripped.toLowerCase() : stripped;
}

function prependUniquePathDir(
  env: NodeJS.ProcessEnv,
  binDir: string,
  platform: NodeJS.Platform,
): void {
  const delimiter = getPlatformPath(platform).delimiter;

  let targetKey = 'PATH';
  const rawValues: string[] = [];

  if (platform === 'win32') {
    const pathKeys = Object.keys(env).filter((key) => /^path$/i.test(key));
    if (pathKeys.length > 0) {
      targetKey = pathKeys.includes('Path') ? 'Path' : (pathKeys[0] ?? 'PATH');
      for (const key of pathKeys) {
        const val = env[key];
        if (typeof val === 'string' && val.length > 0) {
          rawValues.push(val);
        }
        if (key !== targetKey) {
          Reflect.deleteProperty(env, key);
        }
      }
    }
  } else {
    const val = env.PATH;
    if (typeof val === 'string' && val.length > 0) {
      rawValues.push(val);
    }
  }

  const targetNormalized = normalizePathEntryForCompare(binDir, platform);
  const remaining: string[] = [];
  for (const raw of rawValues) {
    for (const segment of raw.split(delimiter)) {
      if (!segment.trim()) continue;
      if (
        normalizePathEntryForCompare(segment, platform) === targetNormalized
      ) {
        continue;
      }
      remaining.push(segment);
    }
  }

  env[targetKey] = [binDir, ...remaining].join(delimiter);
}

/**
 * 构造拉起随包 `ello-server` 时的子进程环境变量（与后端 #294 形成双保险）：
 * 1. 优先解析随包 `ello` 二进制（未命中时回退探测 `serverBinPath` 同目录的 `ello` / `ello.exe`）；
 * 2. 若命中随包 `ello`（或存在有效的 `serverBinPath`），将其所在目录去重前置至 `PATH`
 *    （按目标平台使用 `:` / `;` 分隔符，Windows 兼容并保留 `Path` / `PATH` 大小写键名且消除重复键）；
 * 3. 若命中真实存在的 `ello` 二进制，同时写入 `ELLO_CLI_BIN`，确保子进程无需依赖宿主机全局安装。
 */
export function buildBundledServerEnv(
  options: BuildBundledServerEnvOptions = {},
): NodeJS.ProcessEnv {
  const platform = options.platform ?? process.platform;
  const pathImpl = getPlatformPath(platform);
  const fileExists = options.fileExists ?? existsSync;

  const nextEnv: NodeJS.ProcessEnv = { ...(options.env ?? process.env) };
  if (options.overrides) {
    for (const [key, value] of Object.entries(options.overrides)) {
      if (value === undefined) {
        Reflect.deleteProperty(nextEnv, key);
      } else {
        nextEnv[key] = value;
      }
    }
  }

  let cliBin = resolveRuntimeBinary('ello', {
    platform,
    arch: options.arch,
    env: nextEnv,
    resourcesPath: options.resourcesPath,
    packageRoot: options.packageRoot,
    repoRoot: options.repoRoot,
    fileExists,
  });

  const trimmedServerBin = options.serverBinPath?.trim() ?? '';
  if (!cliBin && trimmedServerBin) {
    const serverDir = pathImpl.dirname(trimmedServerBin);
    const siblingCli = pathImpl.join(
      serverDir,
      formatBinaryFilename('ello', platform),
    );
    if (fileExists(siblingCli)) {
      cliBin = siblingCli;
    }
  }

  let binDir: string | null = null;
  if (cliBin) {
    binDir = pathImpl.dirname(cliBin);
  } else if (trimmedServerBin && fileExists(trimmedServerBin)) {
    binDir = pathImpl.dirname(trimmedServerBin);
  }

  if (binDir && binDir !== '.') {
    prependUniquePathDir(nextEnv, binDir, platform);
  }

  if (cliBin) {
    nextEnv.ELLO_CLI_BIN = cliBin;
  }

  return nextEnv;
}

const LOGIN_ENV_START_MARKER = '__ELLO_LOGIN_SHELL_ENV_START__';
const LOGIN_ENV_END_MARKER = '__ELLO_LOGIN_SHELL_ENV_END__';
const DEFAULT_LOGIN_SHELL_TIMEOUT_MS = 3_000;

export interface CaptureLoginShellEnvOptions {
  platform?: NodeJS.Platform;
  env?: NodeJS.ProcessEnv;
  shellOverride?: string | null;
  timeoutMs?: number;
  /** 禁用缓存并强制重新探测（单测使用）。 */
  skipCache?: boolean;
  /** 可选自定义登录 Shell 探测执行器（供单测确定性注入）。 */
  shellProbeRunner?: (
    shell: string,
    env: NodeJS.ProcessEnv,
    timeoutMs: number,
  ) => Promise<NodeJS.ProcessEnv | null>;
}

const cachedLoginShellEnvs = new Map<string, Promise<NodeJS.ProcessEnv>>();

/** 清空登录 Shell 环境探测缓存（仅用于单元测试隔离）。 */
export function resetLoginShellEnvCacheForTests(): void {
  cachedLoginShellEnvs.clear();
}

/** 解析 POSIX 登录 Shell 输出的 `\0` 分隔环境变量块。 */
export function parsePosixLoginShellEnv(
  output: Buffer,
): NodeJS.ProcessEnv | null {
  const startMarker = Buffer.from(`\0${LOGIN_ENV_START_MARKER}\0`, 'utf8');
  const endMarker = Buffer.from(`\0${LOGIN_ENV_END_MARKER}\0`, 'utf8');
  const start = output.indexOf(startMarker);
  if (start === -1) return null;
  const bodyStart = start + startMarker.length;
  const end = output.indexOf(endMarker, bodyStart);
  if (end === -1) return null;

  const entries = output.subarray(bodyStart, end).toString('utf8').split('\0');
  const parsed: NodeJS.ProcessEnv = {};
  for (const entry of entries) {
    const eqIdx = entry.indexOf('=');
    if (eqIdx > 0) {
      parsed[entry.slice(0, eqIdx)] = entry.slice(eqIdx + 1);
    }
  }
  return Object.keys(parsed).length > 0 ? parsed : null;
}

function defaultPosixShellProbeRunner(
  shell: string,
  env: NodeJS.ProcessEnv,
  timeoutMs: number,
): Promise<NodeJS.ProcessEnv | null> {
  const command = `printf '\\0${LOGIN_ENV_START_MARKER}\\0'; /usr/bin/env -0; printf '\\0${LOGIN_ENV_END_MARKER}\\0'`;
  return new Promise((resolve) => {
    let settled = false;
    const chunks: Buffer[] = [];
    let child;
    try {
      child = spawn(shell, ['-ilc', command], {
        env,
        stdio: ['ignore', 'pipe', 'ignore'],
      });
    } catch {
      resolve(null);
      return;
    }

    const finish = (result: NodeJS.ProcessEnv | null) => {
      if (settled) return;
      settled = true;
      clearTimeout(timer);
      resolve(result);
    };

    const timer = setTimeout(() => {
      try {
        child.kill('SIGKILL');
      } catch {
        // ignore
      }
      finish(null);
    }, timeoutMs);

    child.stdout.on('data', (chunk: Buffer | string) => {
      chunks.push(
        typeof chunk === 'string' ? Buffer.from(chunk, 'utf8') : chunk,
      );
    });
    child.stdout.on('error', () => {
      finish(null);
    });
    child.on('error', () => {
      finish(null);
    });
    child.on('close', () => {
      finish(parsePosixLoginShellEnv(Buffer.concat(chunks)));
    });
  });
}

function mergeCapturedLoginEnv(
  captured: NodeJS.ProcessEnv,
  baseEnv: NodeJS.ProcessEnv,
  platform: NodeJS.Platform,
): NodeJS.ProcessEnv {
  const delimiter = getPlatformPath(platform).delimiter;
  const merged: NodeJS.ProcessEnv = { ...baseEnv, ...captured };

  // 登录 Shell PATH 优先（确保发现 Homebrew / ~/.local/bin 下的 claude / codex / agy / gh），
  // 同时保留当前进程 PATH 中尚未包含的条目，杜绝丢失启动路径。
  const seenNormalized = new Set<string>();
  const combinedPathSegments: string[] = [];
  for (const rawPath of [captured.PATH, baseEnv.PATH]) {
    if (typeof rawPath !== 'string' || !rawPath) continue;
    for (const seg of rawPath.split(delimiter)) {
      const trimmed = seg.trim();
      if (!trimmed) continue;
      const norm = normalizePathEntryForCompare(trimmed, platform);
      if (seenNormalized.has(norm)) continue;
      seenNormalized.add(norm);
      combinedPathSegments.push(trimmed);
    }
  }
  if (combinedPathSegments.length > 0) {
    merged.PATH = combinedPathSegments.join(delimiter);
  }

  // 显式传入当前进程的 ELLO_* 覆盖变量优先级始终高于用户 Shell rc 文件
  for (const [key, value] of Object.entries(baseEnv)) {
    if (key.startsWith('ELLO_') && value !== undefined) {
      merged[key] = value;
    }
  }

  return merged;
}

/**
 * 捕获用户登录 Shell 环境（尤其在 macOS / Linux Finder / Dock 启动 GUI 时补齐 `PATH`，
 * 以便托管 `ello-server` 正常发现 `claude` / `codex` / `agy` / `gh` 等外部 CLI）。
 * Windows 或探测超时/失败时安全回退到当前进程环境副本，绝不阻塞桌面启动。
 */
export async function captureLoginShellEnv(
  options: CaptureLoginShellEnvOptions = {},
): Promise<NodeJS.ProcessEnv> {
  const platform = options.platform ?? process.platform;
  const baseEnv: NodeJS.ProcessEnv = { ...(options.env ?? process.env) };
  if (platform === 'win32') {
    return baseEnv;
  }

  const shell =
    options.shellOverride !== undefined
      ? options.shellOverride
      : baseEnv.SHELL?.trim() ||
        (platform === 'darwin' ? '/bin/zsh' : '/bin/bash');
  if (!shell) {
    return baseEnv;
  }

  const timeoutMs = Math.max(
    200,
    options.timeoutMs ?? DEFAULT_LOGIN_SHELL_TIMEOUT_MS,
  );
  const runner = options.shellProbeRunner ?? defaultPosixShellProbeRunner;
  const useCache =
    !options.skipCache &&
    options.env === undefined &&
    options.shellProbeRunner === undefined;

  if (useCache) {
    const cached = cachedLoginShellEnvs.get(shell);
    if (cached) {
      const resolved = await cached;
      return mergeCapturedLoginEnv(resolved, baseEnv, platform);
    }
  }

  const probePromise = runner(shell, baseEnv, timeoutMs).then(
    (captured) => captured ?? baseEnv,
    () => baseEnv,
  );

  if (useCache) {
    cachedLoginShellEnvs.set(shell, probePromise);
  }

  const captured = await probePromise;
  if (captured === baseEnv) {
    return { ...baseEnv };
  }
  return mergeCapturedLoginEnv(captured, baseEnv, platform);
}
