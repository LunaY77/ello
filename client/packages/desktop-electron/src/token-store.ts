import {
  closeSync,
  constants as fsConstants,
  fstatSync,
  lstatSync,
  mkdirSync,
  openSync,
  readSync,
  realpathSync,
  renameSync,
  unlinkSync,
  writeFileSync,
} from 'node:fs';
import { homedir } from 'node:os';
import path from 'node:path';

import type { ElectronSafeStorage } from './electron-types.js';

/** 与旧 Tauri 壳保持一致的 Token 最大字节数上限（4096B）。 */
export const MAX_TOKEN_BYTES = 4096;

/** 本机 Ello API 服务默认监听端口。 */
export const DEFAULT_LOCAL_API_PORT = 8765;

/** v5 -> v6 平滑迁移遗留单远端连接的固定书签 ID，用于安全读取旧版 `remote-token.enc`。 */
export const LEGACY_REMOTE_PROFILE_ID = 'host_legacy_remote';

const PROFILE_ID_SAFE_PATTERN = /^[A-Za-z0-9_-]{1,96}$/;
const WINDOWS_RESERVED_DEVICE_NAME_PATTERN =
  /^(?:CON|PRN|AUX|NUL|COM[1-9]|LPT[1-9])(?:\..*)?$/i;
const MAX_CONFIG_TOML_BYTES = 256 * 1024;

/**
 * 严格校验多主机书签 ID：
 * - 不做静默 `trim()`，直接拒绝任何前导/尾部空白与末尾点号；
 * - 仅允许 `[A-Za-z0-9_-]{1,96}`，阻断路径穿越、ADS 与非法字符；
 * - 显式拒绝 Windows 保留设备名（`CON`/`PRN`/`AUX`/`NUL`/`COM1-9`/`LPT1-9`，大小写不敏感）。
 */
export function validateProfileId(raw: string): string {
  if (
    typeof raw !== 'string' ||
    !PROFILE_ID_SAFE_PATTERN.test(raw) ||
    WINDOWS_RESERVED_DEVICE_NAME_PATTERN.test(raw)
  ) {
    throw new Error('profileId 不合法');
  }
  return raw;
}

/** 校验并修剪 Token：非空、<= 4096 字节、禁止 CR/LF。 */
export function validateToken(raw: string): string {
  if (typeof raw !== 'string') {
    throw new Error('token 不合法');
  }
  const trimmed = raw.trim();
  if (
    !trimmed ||
    Buffer.byteLength(trimmed, 'utf8') > MAX_TOKEN_BYTES ||
    trimmed.includes('\n') ||
    trimmed.includes('\r')
  ) {
    throw new Error('token 不合法');
  }
  return trimmed;
}

/** 计算本机服务 Token 文件路径：优先 `$ELLO_HOME/run/api.token`，否则 `~/.ello/run/api.token`。 */
export function resolveLocalTokenPath(
  elloHome: string | undefined = process.env.ELLO_HOME,
  homeDirectory: string | undefined = homedir(),
): string | null {
  const custom = elloHome?.trim();
  const root = custom
    ? custom
    : homeDirectory
      ? path.join(homeDirectory, '.ello')
      : null;
  if (!root) return null;
  return path.join(root, 'run', 'api.token');
}

/** 计算本机配置文件路径：优先 `$ELLO_HOME/config.toml`，否则 `~/.ello/config.toml`。 */
export function resolveLocalConfigPath(
  elloHome: string | undefined = process.env.ELLO_HOME,
  homeDirectory: string | undefined = homedir(),
): string | null {
  const custom = elloHome?.trim();
  const root = custom
    ? custom
    : homeDirectory
      ? path.join(homeDirectory, '.ello')
      : null;
  if (!root) return null;
  return path.join(root, 'config.toml');
}

/** 从 TOML 文本解析 `[api].port`（也兼容顶层 `api.port`）；缺失或越界时返回 null。 */
export function parseApiPortFromToml(content: string): number | null {
  let section = '';
  for (const rawLine of content.split(/\r?\n/)) {
    // 去掉行尾注释（端口和表头本身不带引号）
    const noComment = rawLine.replace(/#.*$/, '').trim();
    if (!noComment) continue;

    const sectionMatch = /^\[\s*([^\]]+?)\s*\]$/.exec(noComment);
    if (sectionMatch?.[1]) {
      section = sectionMatch[1].trim();
      continue;
    }

    const kvMatch =
      section === 'api'
        ? /^port\s*=\s*([0-9_]+)$/.exec(noComment)
        : section === ''
          ? /^api\.port\s*=\s*([0-9_]+)$/.exec(noComment)
          : null;
    if (kvMatch?.[1]) {
      const parsed = Number.parseInt(kvMatch[1].replace(/_/g, ''), 10);
      if (Number.isInteger(parsed) && parsed >= 1 && parsed <= 65535) {
        return parsed;
      }
      return null;
    }
  }
  return null;
}

/**
 * 安全读取 `$ELLO_HOME/config.toml` 中的 `[api].port`，缺失、不可读或非法时回退 `8765`。
 */
export function readLocalApiPort(options?: {
  elloHome?: string;
  homeDirectory?: string;
}): number {
  const configPath = resolveLocalConfigPath(
    options?.elloHome ?? process.env.ELLO_HOME,
    options?.homeDirectory ?? homedir(),
  );
  if (!configPath) return DEFAULT_LOCAL_API_PORT;

  let stat;
  try {
    stat = lstatSync(configPath);
  } catch {
    return DEFAULT_LOCAL_API_PORT;
  }
  if (
    stat.isSymbolicLink() ||
    !stat.isFile() ||
    stat.size <= 0 ||
    stat.size > MAX_CONFIG_TOML_BYTES
  ) {
    return DEFAULT_LOCAL_API_PORT;
  }

  let fd: number;
  try {
    fd = openSync(
      configPath,
      fsConstants.O_RDONLY | fsConstants.O_NOFOLLOW | fsConstants.O_NONBLOCK,
    );
  } catch {
    return DEFAULT_LOCAL_API_PORT;
  }

  try {
    const opened = fstatSync(fd);
    if (
      !opened.isFile() ||
      opened.size <= 0 ||
      opened.size > MAX_CONFIG_TOML_BYTES
    ) {
      return DEFAULT_LOCAL_API_PORT;
    }
    const buf = Buffer.alloc(opened.size);
    let offset = 0;
    while (offset < buf.length) {
      const read = readSync(fd, buf, offset, buf.length - offset, null);
      if (read === 0) break;
      offset += read;
    }
    const text = new TextDecoder('utf-8').decode(buf.subarray(0, offset));
    return parseApiPortFromToml(text) ?? DEFAULT_LOCAL_API_PORT;
  } catch {
    return DEFAULT_LOCAL_API_PORT;
  } finally {
    closeSync(fd);
  }
}

function isErrnoCode(err: unknown, code: string): boolean {
  return (
    typeof err === 'object' &&
    err !== null &&
    'code' in err &&
    (err as { code?: unknown }).code === code
  );
}

/**
 * 安全读取本机服务 Token 文件（完整保留原 `token.rs` 安全红线）：
 * 1. `lstat` 校验直接父目录与目标文件均非符号链接；
 * 2. POSIX 下以 `O_RDONLY | O_NOFOLLOW | O_NONBLOCK` 打开并对比 `dev`/`ino` 防 TOCTOU；
 * 3. 限制最大 4096 字节，严格 UTF-8 解码，拒绝空值与换行符。
 */
export function readLocalTokenFile(tokenPath: string): string {
  const parentDir = path.dirname(tokenPath);
  let parentStat;
  try {
    parentStat = lstatSync(parentDir);
  } catch (err) {
    throw new Error(`读不到 ${tokenPath}`, { cause: err });
  }
  if (parentStat.isSymbolicLink()) {
    throw new Error(`${tokenPath} 是符号链接，不读取`);
  }
  if (!parentStat.isDirectory()) {
    throw new Error(`${tokenPath} 不是 token 文件`);
  }

  let beforeStat;
  try {
    beforeStat = lstatSync(tokenPath);
  } catch (err) {
    throw new Error(`读不到 ${tokenPath}`, { cause: err });
  }
  if (beforeStat.isSymbolicLink()) {
    throw new Error(`${tokenPath} 是符号链接，不读取`);
  }
  if (!beforeStat.isFile()) {
    throw new Error(`${tokenPath} 不是 token 文件`);
  }

  const openFlags =
    fsConstants.O_RDONLY | fsConstants.O_NOFOLLOW | fsConstants.O_NONBLOCK;

  let fd: number;
  try {
    fd = openSync(tokenPath, openFlags);
  } catch (err) {
    if (isErrnoCode(err, 'ELOOP')) {
      throw new Error(`${tokenPath} 是符号链接，不读取`, { cause: err });
    }
    throw new Error(`读不到 ${tokenPath}`, { cause: err });
  }

  try {
    const openedStat = fstatSync(fd);
    if (
      !openedStat.isFile() ||
      (process.platform !== 'win32' &&
        (openedStat.dev !== beforeStat.dev ||
          openedStat.ino !== beforeStat.ino))
    ) {
      throw new Error(`${tokenPath} 不是 token 文件`);
    }
    if (openedStat.size > MAX_TOKEN_BYTES) {
      throw new Error(`${tokenPath} 不是有效的 token`);
    }

    const buf = Buffer.alloc(MAX_TOKEN_BYTES + 1);
    let totalRead = 0;
    while (totalRead < buf.length) {
      const bytesRead = readSync(
        fd,
        buf,
        totalRead,
        buf.length - totalRead,
        null,
      );
      if (bytesRead === 0) break;
      totalRead += bytesRead;
    }
    if (totalRead > MAX_TOKEN_BYTES) {
      throw new Error(`${tokenPath} 不是有效的 token`);
    }

    const slice = buf.subarray(0, totalRead);
    let decoded: string;
    try {
      decoded = new TextDecoder('utf-8', { fatal: true }).decode(slice);
    } catch {
      throw new Error(`${tokenPath} 不是有效的 token`);
    } finally {
      buf.fill(0);
    }

    const trimmed = decoded.trim();
    if (
      !trimmed ||
      Buffer.byteLength(trimmed, 'utf8') > MAX_TOKEN_BYTES ||
      trimmed.includes('\n') ||
      trimmed.includes('\r')
    ) {
      throw new Error(`${tokenPath} 不是有效的 token`);
    }
    return trimmed;
  } finally {
    closeSync(fd);
  }
}

export interface DesktopTokenStoreOptions {
  userDataDir: string;
  safeStorage?: ElectronSafeStorage;
  elloHome?: string;
  homeDirectory?: string;
}

/**
 * 桌面端主进程 Token 存储：
 * - 本机连接：只读 `$ELLO_HOME/run/api.token`（不跟随 symlink、上限 4096B）；
 * - 远端/配对连接：经 Electron `safeStorage` 加密后按 `profileId` 隔离并以 `0o600` 原子写入
 *   `<userData>/profile-tokens/<profileId>.enc`（同时兼容旧版 `<userData>/remote-token.enc`）。
 */
export class DesktopTokenStore {
  private readonly userDataDir: string;
  private readonly safeStorage?: ElectronSafeStorage;
  private readonly elloHome?: string;
  private readonly homeDirectory?: string;

  constructor(options: DesktopTokenStoreOptions) {
    this.userDataDir = options.userDataDir;
    this.safeStorage = options.safeStorage;
    this.elloHome = options.elloHome;
    this.homeDirectory = options.homeDirectory;
  }

  get remoteTokenPath(): string {
    return path.join(this.userDataDir, 'remote-token.enc');
  }

  get profileTokensDir(): string {
    return path.join(this.userDataDir, 'profile-tokens');
  }

  /** 解析指定多主机书签对应的密文文件路径（严格校验 `profileId` 防穿越）。 */
  resolveProfileTokenPath(profileId: string): string {
    const safeId = validateProfileId(profileId);
    return path.join(this.profileTokensDir, `${safeId}.enc`);
  }

  /** 读取本机服务 Token（优先 `$ELLO_HOME/run/api.token`，不存在时回退 `$ELLO_HOME/api.token`）。 */
  readLocalToken(): string {
    const elloHome = this.elloHome ?? process.env.ELLO_HOME;
    const homeDir = this.homeDirectory ?? homedir();
    const tokenPath = resolveLocalTokenPath(elloHome, homeDir);
    if (!tokenPath) {
      throw new Error('找不到用户目录');
    }
    try {
      return readLocalTokenFile(tokenPath);
    } catch (err) {
      const cause = err instanceof Error ? err.cause : undefined;
      if (isErrnoCode(cause, 'ENOENT')) {
        const directTokenPath = path.join(
          path.dirname(path.dirname(tokenPath)),
          'api.token',
        );
        try {
          return readLocalTokenFile(directTokenPath);
        } catch (directErr) {
          const directCause =
            directErr instanceof Error ? directErr.cause : undefined;
          if (!isErrnoCode(directCause, 'ENOENT')) {
            throw directErr;
          }
        }
      }
      throw err;
    }
  }

  /** 读取本机 `$ELLO_HOME/config.toml` 中 `[api].port`，缺失时回退 8765。 */
  readLocalApiPort(): number {
    return readLocalApiPort({
      elloHome: this.elloHome ?? process.env.ELLO_HOME,
      homeDirectory: this.homeDirectory ?? homedir(),
    });
  }

  /**
   * 读取并解密远端/配对主机 Token；不存在时返回 null。
   * - 传入 `profileId` 时优先读取 `<userData>/profile-tokens/<profileId>.enc`；
   * - 仅当 `profileId === LEGACY_REMOTE_PROFILE_ID` 且新文件不存在时回退读取旧版 `remote-token.enc`，杜绝跨主机串用。
   */
  loadRemoteToken(profileId?: string): string | null {
    if (profileId !== undefined) {
      const safeId = validateProfileId(profileId);
      const profilePath = this.resolveProfileTokenPath(safeId);
      const loaded = this.readEncryptedTokenFile(profilePath);
      if (loaded !== null) {
        return loaded;
      }
      if (safeId === LEGACY_REMOTE_PROFILE_ID) {
        return this.readEncryptedTokenFile(this.remoteTokenPath);
      }
      return null;
    }
    return this.readEncryptedTokenFile(this.remoteTokenPath);
  }

  /** 校验、加密并以 `0o600` 原子写入远端/配对主机 Token（按 `profileId` 隔离落盘）。 */
  saveRemoteToken(token: string, profileId?: string): void {
    const valid = validateToken(token);
    const storage = this.requireSafeStorage();
    let encrypted: Buffer;
    try {
      encrypted = storage.encryptString(valid);
    } catch (err) {
      throw new Error(
        '无法将远端 Token 写入系统安全加密存储，请检查系统钥匙串权限后重试',
        { cause: err },
      );
    }

    const targetPath =
      profileId !== undefined
        ? this.resolveProfileTokenPath(profileId)
        : this.remoteTokenPath;
    const parentDir = path.dirname(targetPath);
    this.assertNotSymlink(this.userDataDir, '拒绝写入符号链接目录');
    mkdirSync(parentDir, { recursive: true, mode: 0o700 });
    this.assertNotSymlink(parentDir, '拒绝写入符号链接目录');
    this.assertNotSymlink(targetPath, '拒绝写入符号链接目标');
    this.assertWithinUserDataDir(parentDir, '拒绝写入越界目录');

    const tmpPath = `${targetPath}.tmp-${process.pid}-${Date.now()}-${Math.random().toString(16).slice(2, 8)}`;
    writeFileSync(tmpPath, encrypted, { mode: 0o600 });
    renameSync(tmpPath, targetPath);
  }

  /**
   * 清除指定主机（或旧版单连接）已保存的加密 Token 文件；不存在时静默成功，绝不影响其他主机。
   * 删除前强制校验 `userDataDir`、`profile-tokens` 父目录与目标文件均非符号链接/Windows NTFS Junction 且位于 `userDataDir` 内。
   */
  clearRemoteToken(profileId?: string): void {
    if (profileId !== undefined) {
      const safeId = validateProfileId(profileId);
      this.unlinkIfPresent(this.resolveProfileTokenPath(safeId));
      if (safeId === LEGACY_REMOTE_PROFILE_ID) {
        this.unlinkIfPresent(this.remoteTokenPath);
      }
      return;
    }
    this.unlinkIfPresent(this.remoteTokenPath);
  }

  private assertNotSymlink(targetPath: string, message: string): void {
    try {
      const existing = lstatSync(targetPath);
      if (existing.isSymbolicLink()) {
        throw new Error(message);
      }
    } catch (err) {
      if (!isErrnoCode(err, 'ENOENT')) {
        throw err;
      }
    }
  }

  /** 校验已存在的目录路径非符号链接/NTFS Junction 且确实为目录；目录不存在时返回 false。 */
  private assertSafeExistingDirectory(
    dirPath: string,
    message: string,
  ): boolean {
    let stat;
    try {
      stat = lstatSync(dirPath);
    } catch (err) {
      if (isErrnoCode(err, 'ENOENT')) {
        return false;
      }
      throw err;
    }
    if (stat.isSymbolicLink() || !stat.isDirectory()) {
      throw new Error(message);
    }
    return true;
  }

  /** 通过 `realpathSync` 验证父目录真实路径严格落于 `userDataDir` 边界之内，阻断任意重解析点逃逸。 */
  private assertWithinUserDataDir(parentDir: string, message: string): void {
    const realRoot = realpathSync(this.userDataDir);
    const realParent = realpathSync(parentDir);
    const rel = path.relative(realRoot, realParent);
    if (rel.startsWith('..') || path.isAbsolute(rel)) {
      throw new Error(message);
    }
  }

  private unlinkIfPresent(targetPath: string): void {
    const parentDir = path.dirname(targetPath);
    // 1. 校验 userDataDir 与直接父目录均非符号链接/Windows NTFS Junction
    if (
      !this.assertSafeExistingDirectory(
        this.userDataDir,
        '拒绝在符号链接目录中清除远端 token',
      )
    ) {
      return;
    }
    if (
      parentDir !== this.userDataDir &&
      !this.assertSafeExistingDirectory(
        parentDir,
        '拒绝在符号链接目录中清除远端 token',
      )
    ) {
      return;
    }
    // 2. realpath 边界兜底，绝不沿 Junction/挂载点删除 userDataDir 外部文件
    this.assertWithinUserDataDir(parentDir, '拒绝清除越界目录中的远端 token');

    // 3. 校验目标文件本身非符号链接且为普通文件
    let targetStat;
    try {
      targetStat = lstatSync(targetPath);
    } catch (err) {
      if (isErrnoCode(err, 'ENOENT')) {
        return;
      }
      throw new Error('清除远端 token 失败', { cause: err });
    }
    if (targetStat.isSymbolicLink() || !targetStat.isFile()) {
      throw new Error('拒绝清除符号链接目标');
    }

    try {
      unlinkSync(targetPath);
    } catch (err) {
      if (!isErrnoCode(err, 'ENOENT')) {
        throw new Error('清除远端 token 失败', { cause: err });
      }
    }
  }

  private readEncryptedTokenFile(targetPath: string): string | null {
    const parentDir = path.dirname(targetPath);
    try {
      const parentStat = lstatSync(parentDir);
      if (parentStat.isSymbolicLink()) {
        throw new Error('远端 token 目录异常');
      }
    } catch (err) {
      if (isErrnoCode(err, 'ENOENT')) {
        return null;
      }
      throw err;
    }

    let stat;
    try {
      stat = lstatSync(targetPath);
    } catch (err) {
      if (isErrnoCode(err, 'ENOENT')) {
        return null;
      }
      throw new Error('读取远端 token 失败', { cause: err });
    }
    if (stat.isSymbolicLink() || !stat.isFile()) {
      throw new Error('远端 token 文件异常');
    }
    if (stat.size === 0 || stat.size > MAX_TOKEN_BYTES * 8) {
      return null;
    }

    const storage = this.requireSafeStorage();

    const openFlags = fsConstants.O_RDONLY | fsConstants.O_NOFOLLOW;
    const fd = openSync(targetPath, openFlags);
    let encrypted: Buffer;
    try {
      const opened = fstatSync(fd);
      if (
        !opened.isFile() ||
        (process.platform !== 'win32' &&
          (opened.dev !== stat.dev || opened.ino !== stat.ino))
      ) {
        throw new Error('远端 token 文件异常');
      }
      encrypted = Buffer.alloc(opened.size);
      let offset = 0;
      while (offset < encrypted.length) {
        const read = readSync(
          fd,
          encrypted,
          offset,
          encrypted.length - offset,
          null,
        );
        if (read === 0) break;
        offset += read;
      }
    } finally {
      closeSync(fd);
    }

    try {
      const plain = storage.decryptString(encrypted);
      return validateToken(plain);
    } catch {
      return null;
    }
  }

  private requireSafeStorage(): ElectronSafeStorage {
    if (!this.safeStorage || !this.safeStorage.isEncryptionAvailable()) {
      throw new Error('系统安全加密存储（safeStorage）当前不可用');
    }
    return this.safeStorage;
  }
}
