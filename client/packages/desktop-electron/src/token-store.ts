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
  type Stats,
  unlinkSync,
  writeFileSync,
} from 'node:fs';
import { homedir } from 'node:os';
import path from 'node:path';

import type { ElectronSafeStorage } from './electron-types.js';

/** Token 最大字节数上限（4096B）。 */
export const MAX_TOKEN_BYTES = 4096;

/** 本机 Ello API 服务默认监听端口（全端统一 18421）。 */
export const DEFAULT_LOCAL_API_PORT = 18421;

/** 本机 Ello API 服务默认回环端点。 */
export const DEFAULT_LOCAL_API_URL = `http://127.0.0.1:${DEFAULT_LOCAL_API_PORT}`;

/** v5 -> v6 平滑迁移遗留单远端连接的固定书签 ID，用于安全读取旧版 `remote-token.enc`。 */
export const LEGACY_REMOTE_PROFILE_ID = 'host_legacy_remote';

const PROFILE_ID_SAFE_PATTERN = /^[A-Za-z0-9_-]{1,96}$/;
const WINDOWS_RESERVED_DEVICE_NAME_PATTERN =
  /^(?:CON|PRN|AUX|NUL|COM[1-9]|LPT[1-9])(?:\..*)?$/i;
const MAX_SERVER_DISCOVERY_BYTES = 64 * 1024;

/** `$ELLO_HOME/run/server.json` 解析出的本机活跃服务发现记录。 */
export interface LocalServerDiscoveryRecord {
  url: string;
  port: number;
  pid: number;
  startedAt?: string;
}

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

function isErrnoCode(err: unknown, code: string): boolean {
  return (
    typeof err === 'object' &&
    err !== null &&
    'code' in err &&
    (err as { code?: unknown }).code === code
  );
}

function isLoopbackDiscoveryHostname(hostname: string): boolean {
  const lower = hostname.trim().toLowerCase();
  if (lower === 'localhost' || lower === '::1' || lower === '[::1]') {
    return true;
  }
  const parts = lower.split('.');
  if (parts.length !== 4) return false;
  const octets: number[] = [];
  for (const part of parts) {
    if (!/^(?:0|[1-9]\d{0,2})$/.test(part)) return false;
    const value = Number(part);
    if (value < 0 || value > 255) return false;
    octets.push(value);
  }
  return octets[0] === 127;
}

/** 解析本机 Ello 数据根目录：优先显式非空 `elloHome` -> `ELLO_DATA_DIR` / `ELLO_HOME` -> `~/.ello`。 */
export function resolveElloHomeDir(
  elloHome?: string,
  homeDirectory: string | undefined = homedir(),
): string | null {
  const custom = elloHome?.trim();
  if (custom) return custom;
  const envRoot =
    process.env.ELLO_DATA_DIR?.trim() || process.env.ELLO_HOME?.trim();
  if (envRoot) return envRoot;
  return homeDirectory ? path.join(homeDirectory, '.ello') : null;
}

/** 计算本机服务 Token 文件路径：优先 `$ELLO_HOME/api.token`，否则 `~/.ello/api.token`（与 `ello-server` 及 `ello` CLI 一致）。 */
export function resolveLocalTokenPath(
  elloHome?: string,
  homeDirectory: string | undefined = homedir(),
): string | null {
  const root = resolveElloHomeDir(elloHome, homeDirectory);
  if (!root) return null;
  return path.join(root, 'api.token');
}

/** 计算本机服务发现文件路径：优先 `$ELLO_HOME/run/server.json`，否则 `~/.ello/run/server.json`。 */
export function resolveServerDiscoveryPath(
  elloHome?: string,
  homeDirectory: string | undefined = homedir(),
): string | null {
  const root = resolveElloHomeDir(elloHome, homeDirectory);
  if (!root) return null;
  return path.join(root, 'run', 'server.json');
}

/** 检测给定本机 PID 是否真实存活（`kill(pid, 0)` 返回 `EPERM` 亦视为存活）。 */
export function isProcessAlive(pid: number): boolean {
  if (!Number.isSafeInteger(pid) || pid <= 0) {
    return false;
  }
  try {
    process.kill(pid, 0);
    return true;
  } catch (err) {
    return isErrnoCode(err, 'EPERM');
  }
}

/**
 * 解析并严格校验 `run/server.json` 文本：
 * - 仅接受指向本机回环地址（`127.0.0.0/8` / `localhost` / `::1`）的 `http(s)` 根 URL，防止伪造发现文件将本机 `api.token` 导向外部主机；
 * - 要求正整数 `pid` 与合法端口 `1..65535`。
 */
export function parseServerDiscoveryJson(
  content: string,
): LocalServerDiscoveryRecord | null {
  let parsedJson: unknown;
  try {
    parsedJson = JSON.parse(content);
  } catch {
    return null;
  }
  if (
    !parsedJson ||
    typeof parsedJson !== 'object' ||
    Array.isArray(parsedJson)
  ) {
    return null;
  }
  const record = parsedJson as {
    url?: unknown;
    pid?: unknown;
    started_at?: unknown;
  };
  if (
    typeof record.pid !== 'number' ||
    !Number.isSafeInteger(record.pid) ||
    record.pid <= 0
  ) {
    return null;
  }
  if (typeof record.url !== 'string') {
    return null;
  }
  const rawUrl = record.url.trim();
  if (
    !rawUrl ||
    rawUrl.includes('?') ||
    rawUrl.includes('#') ||
    rawUrl.includes('\\')
  ) {
    return null;
  }

  let urlObj: URL;
  try {
    urlObj = new URL(rawUrl);
  } catch {
    return null;
  }
  if (urlObj.protocol !== 'http:' && urlObj.protocol !== 'https:') {
    return null;
  }
  if (
    urlObj.username ||
    urlObj.password ||
    urlObj.search !== '' ||
    urlObj.hash !== '' ||
    (urlObj.pathname !== '/' && urlObj.pathname !== '')
  ) {
    return null;
  }
  if (!isLoopbackDiscoveryHostname(urlObj.hostname)) {
    return null;
  }

  const port = urlObj.port
    ? Number.parseInt(urlObj.port, 10)
    : urlObj.protocol === 'https:'
      ? 443
      : 80;
  if (!Number.isInteger(port) || port < 1 || port > 65535) {
    return null;
  }

  const startedAt =
    typeof record.started_at === 'string' && record.started_at.trim()
      ? record.started_at.trim()
      : undefined;

  return {
    url: urlObj.origin,
    port,
    pid: record.pid,
    ...(startedAt ? { startedAt } : {}),
  };
}

/**
 * 安全读取 `$ELLO_HOME/run/server.json` 并校验记录的 PID 真实存活：
 * - 严格拒绝符号链接 / Windows NTFS Junction（覆盖 `<elloHome>`、`run/` 与 `server.json`）；
 * - 以 `O_NOFOLLOW` 打开并做 `dev`/`ino` 校验；
 * - 文件缺失、格式非法或对应 PID 已退出时返回 `null`。
 */
export function readLocalServerDiscovery(options?: {
  elloHome?: string;
  homeDirectory?: string;
  isPidAlive?: (pid: number) => boolean;
}): LocalServerDiscoveryRecord | null {
  const discoveryPath = resolveServerDiscoveryPath(
    options?.elloHome,
    options?.homeDirectory ?? homedir(),
  );
  if (!discoveryPath) return null;

  const runDir = path.dirname(discoveryPath);
  const elloRoot = path.dirname(runDir);
  try {
    const rootStat = lstatSync(elloRoot);
    if (rootStat.isSymbolicLink() || !rootStat.isDirectory()) {
      return null;
    }
    const runStat = lstatSync(runDir);
    if (runStat.isSymbolicLink() || !runStat.isDirectory()) {
      return null;
    }
  } catch {
    return null;
  }

  let beforeStat;
  try {
    beforeStat = lstatSync(discoveryPath);
  } catch {
    return null;
  }
  if (
    beforeStat.isSymbolicLink() ||
    !beforeStat.isFile() ||
    beforeStat.size <= 0 ||
    beforeStat.size > MAX_SERVER_DISCOVERY_BYTES
  ) {
    return null;
  }

  let fd: number;
  try {
    fd = openSync(
      discoveryPath,
      fsConstants.O_RDONLY | fsConstants.O_NOFOLLOW | fsConstants.O_NONBLOCK,
    );
  } catch {
    return null;
  }

  try {
    const opened = fstatSync(fd);
    if (
      !opened.isFile() ||
      opened.size <= 0 ||
      opened.size > MAX_SERVER_DISCOVERY_BYTES ||
      (process.platform !== 'win32' &&
        (opened.dev !== beforeStat.dev || opened.ino !== beforeStat.ino))
    ) {
      return null;
    }
    const buf = Buffer.alloc(opened.size);
    let offset = 0;
    while (offset < buf.length) {
      const bytesRead = readSync(fd, buf, offset, buf.length - offset, null);
      if (bytesRead === 0) break;
      offset += bytesRead;
    }
    const text = new TextDecoder('utf-8', { fatal: true }).decode(
      buf.subarray(0, offset),
    );
    const parsed = parseServerDiscoveryJson(text);
    if (!parsed) return null;
    const checkAlive = options?.isPidAlive ?? isProcessAlive;
    if (!checkAlive(parsed.pid)) {
      return null;
    }
    return parsed;
  } catch {
    return null;
  } finally {
    closeSync(fd);
  }
}

/**
 * 从 `$ELLO_HOME/run/server.json` 解析本机活跃 `ello-server` 端口；未发现或进程已退出时统一回退 `18421`。
 */
export function readLocalApiPort(options?: {
  elloHome?: string;
  homeDirectory?: string;
  isPidAlive?: (pid: number) => boolean;
}): number {
  return readLocalServerDiscovery(options)?.port ?? DEFAULT_LOCAL_API_PORT;
}

interface LocalTokenReadResult {
  token: string;
  parentStat: Stats;
  fileStat: Stats;
}

/**
 * 内部安全读取本机 Token 文件并同步返回父目录与打开文件描述符的 `Stats` 元数据，
 * 供 `DesktopTokenStore` 基于 `(dev, ino, mtimeMs, size)` 缓存并保留全部权限/归属/符号链接校验。
 */
function readLocalTokenFileWithMeta(tokenPath: string): LocalTokenReadResult {
  const parentDir = path.dirname(tokenPath);
  let parentStat: Stats;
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

  let beforeStat: Stats;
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
    return {
      token: trimmed,
      parentStat,
      fileStat: openedStat,
    };
  } finally {
    closeSync(fd);
  }
}

/**
 * 安全读取本机服务 Token 文件：
 * 1. `lstat` 校验直接父目录与目标文件均非符号链接；
 * 2. POSIX 下以 `O_RDONLY | O_NOFOLLOW | O_NONBLOCK` 打开并对比 `dev`/`ino` 防 TOCTOU；
 * 3. 限制最大 4096 字节，严格 UTF-8 解码，拒绝空值与换行符。
 */
export function readLocalTokenFile(tokenPath: string): string {
  return readLocalTokenFileWithMeta(tokenPath).token;
}

export interface DesktopTokenStoreOptions {
  userDataDir: string;
  safeStorage?: ElectronSafeStorage;
  elloHome?: string;
  homeDirectory?: string;
  /** 可选钩子：当 `readLocalToken()` 触发实际磁盘读取（缓存未命中或失效重读）时回调，便于诊断与单测观测。 */
  onLocalTokenDiskRead?: (tokenPath: string) => void;
}

interface LocalTokenCacheEntry {
  tokenPath: string;
  isFallback: boolean;
  rootDev: number;
  rootIno: number;
  parentDev: number;
  parentIno: number;
  dev: number;
  ino: number;
  mtimeMs: number;
  ctimeMs: number;
  size: number;
  mode: number;
  uid: number;
  gid: number;
  token: string;
}

/**
 * 桌面端主进程 Token 存储：
 * - 本机连接：优先读取 `$ELLO_HOME/api.token`，缺失时回退 `$ELLO_HOME/run/api.token`（不跟随 symlink、上限 4096B），
 *   并在内存维护基于 `(dev, ino, mtimeMs, size)` 与权限/归属校验的轻量缓存，文件删除或变更时 fail-closed 立即失效；
 * - 远端/配对连接：经 Electron `safeStorage` 加密后按 `profileId` 隔离并以 `0o600` 原子写入
 *   `<userData>/profile-tokens/<profileId>.enc`。
 */
export class DesktopTokenStore {
  private readonly userDataDir: string;
  private readonly safeStorage?: ElectronSafeStorage;
  private readonly elloHome?: string;
  private readonly homeDirectory?: string;
  private readonly onLocalTokenDiskRead?: (tokenPath: string) => void;
  private localTokenCache: LocalTokenCacheEntry | null = null;

  constructor(options: DesktopTokenStoreOptions) {
    this.userDataDir = options.userDataDir;
    this.safeStorage = options.safeStorage;
    this.elloHome = options.elloHome;
    this.homeDirectory = options.homeDirectory;
    this.onLocalTokenDiskRead = options.onLocalTokenDiskRead;
  }

  /** 主动清空本机 Token 内存缓存。 */
  invalidateLocalTokenCache(): void {
    this.localTokenCache = null;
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

  /**
   * 读取本机服务 Token（优先 `$ELLO_HOME/api.token`，不存在时回退 `$ELLO_HOME/run/api.token`）。
   * 命中 `(dev, ino, mtimeMs, ctimeMs, size, mode, uid, gid)` 且父目录与文件均非符号链接时直接复用缓存，
   * 避免每条代理请求重复触发 `open`/`fstat`/`read`/`close`；任意元数据变动或文件删除立即 fail-closed 失效。
   */
  readLocalToken(): string {
    const homeDir = this.homeDirectory ?? homedir();
    const tokenPath = resolveLocalTokenPath(this.elloHome, homeDir);
    if (!tokenPath) {
      this.localTokenCache = null;
      throw new Error('找不到用户目录');
    }
    const rootDir = path.dirname(tokenPath);
    let rootStat: Stats | null = null;
    try {
      rootStat = lstatSync(rootDir);
      if (rootStat.isSymbolicLink()) {
        this.localTokenCache = null;
        throw new Error(`${tokenPath} 是符号链接，不读取`);
      }
      if (!rootStat.isDirectory()) {
        this.localTokenCache = null;
        throw new Error(`${tokenPath} 不是 token 文件`);
      }
    } catch (err) {
      this.localTokenCache = null;
      if (!isErrnoCode(err, 'ENOENT')) {
        throw err;
      }
    }

    const cached = this.localTokenCache;
    if (cached && rootStat) {
      const hit = this.tryReadCachedLocalToken(cached, tokenPath, rootStat);
      if (hit !== null) {
        return hit;
      }
      this.localTokenCache = null;
    }

    try {
      const result = readLocalTokenFileWithMeta(tokenPath);
      this.onLocalTokenDiskRead?.(tokenPath);
      if (rootStat) {
        this.storeLocalTokenCache(tokenPath, false, rootStat, result);
      }
      return result.token;
    } catch (err) {
      const cause = err instanceof Error ? err.cause : undefined;
      if (isErrnoCode(cause, 'ENOENT')) {
        const runTokenPath = path.join(rootDir, 'run', 'api.token');
        try {
          const fallbackResult = readLocalTokenFileWithMeta(runTokenPath);
          this.onLocalTokenDiskRead?.(runTokenPath);
          if (rootStat) {
            this.storeLocalTokenCache(
              runTokenPath,
              true,
              rootStat,
              fallbackResult,
            );
          }
          return fallbackResult.token;
        } catch (runErr) {
          this.localTokenCache = null;
          const runCause = runErr instanceof Error ? runErr.cause : undefined;
          if (!isErrnoCode(runCause, 'ENOENT')) {
            throw runErr;
          }
        }
      }
      this.localTokenCache = null;
      throw err;
    }
  }

  private storeLocalTokenCache(
    tokenPath: string,
    isFallback: boolean,
    rootStat: Stats,
    result: LocalTokenReadResult,
  ): void {
    this.localTokenCache = {
      tokenPath,
      isFallback,
      rootDev: rootStat.dev,
      rootIno: rootStat.ino,
      parentDev: result.parentStat.dev,
      parentIno: result.parentStat.ino,
      dev: result.fileStat.dev,
      ino: result.fileStat.ino,
      mtimeMs: result.fileStat.mtimeMs,
      ctimeMs: result.fileStat.ctimeMs,
      size: result.fileStat.size,
      mode: result.fileStat.mode,
      uid: result.fileStat.uid,
      gid: result.fileStat.gid,
      token: result.token,
    };
  }

  private tryReadCachedLocalToken(
    cached: LocalTokenCacheEntry,
    primaryPath: string,
    rootStat: Stats,
  ): string | null {
    const expectedPath = cached.isFallback
      ? path.join(path.dirname(primaryPath), 'run', 'api.token')
      : primaryPath;
    if (
      cached.tokenPath !== expectedPath ||
      rootStat.dev !== cached.rootDev ||
      rootStat.ino !== cached.rootIno
    ) {
      return null;
    }

    if (cached.isFallback) {
      // 若高优 `$ELLO_HOME/api.token` 现已出现（或出现非 ENOENT 错误如符号链接），立即失效并重走完整读取
      try {
        lstatSync(primaryPath);
        return null;
      } catch (err) {
        if (!isErrnoCode(err, 'ENOENT')) {
          return null;
        }
      }
      try {
        const runDirStat = lstatSync(path.dirname(expectedPath));
        if (
          runDirStat.isSymbolicLink() ||
          !runDirStat.isDirectory() ||
          runDirStat.dev !== cached.parentDev ||
          runDirStat.ino !== cached.parentIno
        ) {
          return null;
        }
      } catch {
        return null;
      }
    }

    let currentStat: Stats;
    try {
      currentStat = lstatSync(cached.tokenPath);
    } catch {
      return null;
    }
    if (
      currentStat.isSymbolicLink() ||
      !currentStat.isFile() ||
      currentStat.dev !== cached.dev ||
      currentStat.ino !== cached.ino ||
      currentStat.mtimeMs !== cached.mtimeMs ||
      currentStat.ctimeMs !== cached.ctimeMs ||
      currentStat.size !== cached.size ||
      currentStat.mode !== cached.mode ||
      currentStat.uid !== cached.uid ||
      currentStat.gid !== cached.gid
    ) {
      return null;
    }
    return cached.token;
  }

  /** 读取 `$ELLO_HOME/run/server.json` 中存活的本机服务发现记录；不存在或已退出时返回 `null`。 */
  readLocalServerDiscovery(
    isPidAlive?: (pid: number) => boolean,
  ): LocalServerDiscoveryRecord | null {
    return readLocalServerDiscovery({
      elloHome: this.elloHome,
      homeDirectory: this.homeDirectory ?? homedir(),
      isPidAlive,
    });
  }

  /** 从 `$ELLO_HOME/run/server.json` 解析本机活跃服务端口，缺失时回退 `18421`。 */
  readLocalApiPort(isPidAlive?: (pid: number) => boolean): number {
    return readLocalApiPort({
      elloHome: this.elloHome,
      homeDirectory: this.homeDirectory ?? homedir(),
      isPidAlive,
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
