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
    pushUnique(path.join(options.resourcesPath, 'bin', nodeTriple, filename));
    if (platform === 'darwin') {
      pushUnique(
        path.join(options.resourcesPath, 'bin', 'darwin-universal', filename),
      );
    }
    pushUnique(path.join(options.resourcesPath, 'bin', filename));
  }

  if (options.packageRoot) {
    pushUnique(
      path.join(options.packageRoot, 'resources', 'bin', nodeTriple, filename),
    );
    if (platform === 'darwin') {
      pushUnique(
        path.join(
          options.packageRoot,
          'resources',
          'bin',
          'darwin-universal',
          filename,
        ),
      );
    }
    pushUnique(path.join(options.packageRoot, 'resources', 'bin', filename));
  }

  if (options.repoRoot) {
    pushUnique(path.join(options.repoRoot, 'dist', 'bin', goTriple, filename));
    if (platform === 'darwin') {
      pushUnique(
        path.join(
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
