import { randomBytes } from 'node:crypto';
import { lstatSync, realpathSync } from 'node:fs';
import { homedir } from 'node:os';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

import {
  DESKTOP_IPC_CHANNELS,
  clampZoomFactor,
  type BrowserCaptureFreezeFrameResult,
  type BrowserScreenshotResult,
  type BrowserTabBounds,
  type BrowserTabLoadError,
  type BrowserTabSnapshot,
  type DesktopBrowserDownloadDecision,
  type DesktopLocale,
  type DesktopResolveBrowserDownloadResult,
} from '@ello/desktop-contract';

import { ElectronDebuggerLease, type CdpTargetResolver } from './cdp-proxy.js';
import {
  resolveDesktopLocale,
  resolveStartupBackgroundColor,
  type ElectronBrowserWindow,
  type ElectronDownloadItem,
  type ElectronRectangle,
  type ElectronRuntime,
  type ElectronSession,
  type ElectronWebContents,
  type ElectronWebContentsView,
  type ElectronWindowCloseEvent,
} from './electron-types.js';
import { attachElloVisualFrameGuard } from './visual-frame-guard.js';
import {
  DEFAULT_CAPTURE_LOAD_WAIT_TIMEOUT_MS,
  DEFAULT_LOAD_SETTLE_AFTER_COMMIT_MS,
  DEFAULT_OFFSCREEN_CAPTURE_HEIGHT,
  DEFAULT_OFFSCREEN_CAPTURE_WIDTH,
  FIRST_PAINT_RAF_TIMEOUT_MS,
  UNPAINTED_FRAME_RETRY_DELAY_MS,
  isLikelyUnpaintedSolidPng,
  isMainFrameFatalLoadFailure,
  isWebContentsLoading,
  parsePngDimensions,
  sleepCancellable,
  waitForWebContentsFirstPaint,
  waitForWebContentsLoadSettle,
} from './screenshot-readiness.js';
import {
  DEFAULT_MAX_IDLE_VIEWS,
  WebContentsViewPool,
  disposeWebContentsView,
  getWebContentsSafe,
  isInternalBlankUrl,
  isWebContentsDestroyed,
  type WebContentsViewPoolStats,
} from './webcontents-pool.js';

import type {
  BrowserElementCommentDeletedPayload,
  BrowserElementCommentPayload,
  BrowserElementCommentUpdatedPayload,
  BrowserSyncedCommentPin,
  InspectUiLabels,
} from './inspect-script.js';

type InspectScriptModule = typeof import('./inspect-script.js');

const PROFILE_ID_PATTERN = /^[a-zA-Z0-9_-]{1,64}$/;
const DEFAULT_PROFILE_ID = 'default';

/** 跨多 Bot Space 后台隐藏保活的原生 `WebContentsView` 最大数量（超出按 LRU 回收）。 */
export const MAX_HIDDEN_KEEP_ALIVE_TABS = 6;

/** 过渡动画冻结帧单次 `capturePage()` 兜底超时上限（ms），兼顾 Retina 5K 首帧采集与侧栏动画流畅度。 */
export const DEFAULT_FREEZE_FRAME_CAPTURE_TIMEOUT_MS = 250;

/** 过渡动画冻结帧 JPEG 压缩质量（0–100，在 Retina 视口下兼顾编码延迟与画面清晰度）。 */
export const FREEZE_FRAME_JPEG_QUALITY = 85;

/** `captureTabScreenshotResult` 与 `captureTabFreezeFrame` 返回的截图载荷。 */
export type {
  BrowserCaptureFreezeFrameResult,
  BrowserScreenshotResult,
  BrowserTabLoadError,
  BrowserTabSnapshot,
};

export type BrowserTabBoundsInput = BrowserTabBounds;

interface ManagedBrowserTab {
  browserTabId: string;
  profileId: string;
  partitionKey: string;
  view: ElectronWebContentsView;
  lease: ElectronDebuggerLease;
  attachedToWindow: boolean;
  visible: boolean;
  /** 渲染进程上报的未乘缩放 CSS 逻辑像素矩形（用于缩放倍率变更或切分区时无损重算）。 */
  cssBounds: ElectronRectangle;
  /** 换算后的主窗口原生 DIP 布局矩形（仅在 `visible === true` 且宽高 `> 0` 时非零）。 */
  bounds: ElectronRectangle;
  lastUrl: string;
  faviconUrl: string;
  isLoading: boolean;
  loadError: BrowserTabLoadError | null;
  inspectMode: boolean;
  inspectNonce: string | null;
  pinNonce: string | null;
  syncedComments: BrowserSyncedCommentPin[];
  commentLabels?: InspectUiLabels;
  pendingFocusCommentId: string | null;
  /** 受控本地 `file://` 工作区根路径（经 `realpathSync` 校验，严禁越界或进入敏感目录）。 */
  allowedLocalRoot: string | null;
  /** 单调递增访问序号，用于跨 Bot Space 隐藏保活池 6-LRU 回收。 */
  lastAccessedSeq: number;
  /** 视图来自池回收（曾导航空白页）时为 `true`，首次导航真实目标页后裁剪内部空白历史。 */
  clearHistoryOnFirstNav: boolean;
  /** 当前在途受管导航（`createTab` / `navigate` / `switchProfile`）加载 Promise，供截图前等待落地。 */
  activeLoadPromise: Promise<void> | null;
  /** 标记最近一次导航尚未完成首帧绘制校验（完成首次截图校验后置 `false`）。 */
  needsFirstPaintSync: boolean;
  /** 正在等待该标签页加载或首帧就绪的全部取消/解绑钩子（销毁或切分区时统一回收防泄漏）。 */
  pendingWaitCleanups: Set<() => void>;
  /** 最近一次经 HostBridge 驱动该标签页的 Agent 归属上下文（用于将 `will-download` 下载拦截归属到发起 Bot）。 */
  lastAgentAction: {
    action: string;
    selector?: string;
    botId?: string;
    botName?: string;
    recordedAt: number;
  } | null;
  detachWebContentsListeners: () => void;
}

/** `will-download` 拦截后归属给最近 Agent 动作的时间窗（毫秒）。 */
const AGENT_DOWNLOAD_ATTRIBUTION_WINDOW_MS = 15_000;

/** 将内部中性空白地址（`about:blank` / 空白 `data:text/html,...`）归一为空串，绝不泄露到对外快照或校验流程。 */
function normalizeTabUrl(url: string | null | undefined): string {
  if (!url || isInternalBlankUrl(url)) return '';
  return url;
}

const ALWAYS_FORBIDDEN_LOCAL_SEGMENTS_RE =
  /^(\.ssh|\.gnupg|\.aws|\.kube|\.docker|\.secrets|\.claude|\.codex|\.gemini|keychains?|keyrings|com\.apple\.tcc|com\.1password|bitwarden|keepassxc)$/i;
const ELLO_SEGMENT_RE = /^\.ello$/i;
const SAFE_MANAGED_ENTITY_ID_RE = /^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$/;
const WINDOWS_RESERVED_DEVICE_RE =
  /^(?:CON|PRN|AUX|NUL|COM[1-9]|LPT[1-9])(?:\..*)?$/i;
const SENSITIVE_LOCAL_FILE_PATTERNS = [
  /^\.env/i,
  /^\.(?:npmrc|pypirc|netrc|git-credentials|htpasswd)$/i,
  /\.(?:pem|key|p12|pfx|jks|keystore|kdbx|keychain(?:-db)?)$/i,
  /^ello\.db(?:[.-](?:wal|shm|journal)|\.|$)/i,
  /^tcc\.db(?:-(?:wal|shm|journal))?$/i,
  /^ntuser\.dat(?:\.log\d?)?$/i,
  /^(?:server_identity\.json|connector\.key|api\.token)$/i,
  /(?:^|[._-])(?:id_rsa|id_ed25519|id_dsa|id_ecdsa|credentials?|secrets?|api\.token|master\.key|private[_-]?key)(?:[._-]|$)/i,
  /^(?:shadow|gshadow|passwd|sudoers)$/i,
];
/**
 * Windows DPAPI / Credential Manager / Vault 敏感目录片段序列（匹配任意盘符或路径前缀，不区分大小写）。
 */
const FORBIDDEN_WINDOWS_CREDENTIAL_SUBPATHS = [
  '/appdata/roaming/microsoft/protect',
  '/appdata/roaming/microsoft/credentials',
  '/appdata/local/microsoft/credentials',
  '/appdata/local/microsoft/vault',
];
const FORBIDDEN_SYSTEM_ROOTS = [
  '/etc',
  '/private/etc',
  '/System',
  '/var/db',
  '/private/var/db',
  '/var/root',
  '/private/var/root',
  '/proc',
  '/sys',
];
/** Windows 系统敏感目录前缀（匹配任意盘符，不区分大小写）。 */
const FORBIDDEN_WINDOWS_SYSTEM_ROOTS = [
  'windows',
  'program files',
  'program files (x86)',
  'programdata',
  'system volume information',
  '$recycle.bin',
];
const WIN_DRIVE_PATH_RE = /^[a-zA-Z]:(?:[\\/]|$)/;
const WIN_UNC_PATH_RE = /^\\\\[^\\/]+[\\/][^\\/]+/;
const WIN_EXTENDED_UNC_PREFIX_RE = /^(?:\\\\|\/\/)\?[\\/]UNC[\\/]/i;
const WIN_EXTENDED_DEVICE_PREFIX_RE = /^(?:\\\\|\/\/)[?.][\\/]/;

/**
 * 剥离 Windows 扩展长度/设备路径前缀（`\\?\UNC\...` -> `\\...`、`\\?\`、`\\.\` 及其 `/` 变体），
 * 防止使用设备前缀绕过系统根目录、主目录或 `$ELLO_HOME` 校验。
 */
function stripWindowsExtendedPrefix(rawPath: string): string {
  if (WIN_EXTENDED_UNC_PREFIX_RE.test(rawPath)) {
    return `\\\\${rawPath.replace(WIN_EXTENDED_UNC_PREFIX_RE, '')}`;
  }
  if (WIN_EXTENDED_DEVICE_PREFIX_RE.test(rawPath)) {
    return rawPath.replace(WIN_EXTENDED_DEVICE_PREFIX_RE, '');
  }
  return rawPath;
}

function isWindowsStylePath(rawPath: string): boolean {
  const stripped = stripWindowsExtendedPrefix(rawPath);
  return WIN_DRIVE_PATH_RE.test(stripped) || WIN_UNC_PATH_RE.test(stripped);
}

/**
 * 规范化本地校验路径：先剥离 Windows 扩展/设备前缀，再按平台语义执行 `normalize`
 * 折叠 `..`、`.` 与重复斜杠，最后统一为 `/` 分隔并去除尾部斜杠（根路径 `/` 保留）。
 */
function canonicalizeLocalPath(rawPath: string): string {
  const stripped = stripWindowsExtendedPrefix(rawPath);
  if (WIN_DRIVE_PATH_RE.test(stripped) || WIN_UNC_PATH_RE.test(stripped)) {
    return path.win32
      .normalize(stripped)
      .replaceAll('\\', '/')
      .replace(/\/+$/, '');
  }
  return (
    path.posix.normalize(stripped.replaceAll('\\', '/')).replace(/\/+$/, '') ||
    '/'
  );
}

/** 本地路径安全校验附加配置（支持显式注入隔离 `elloHome` 与目标平台语义）。 */
export interface LocalPathGuardOptions {
  elloHome?: string;
  platform?: NodeJS.Platform;
}

function resolveNativeRealpath(rawPath: string): string {
  const nativeFn =
    typeof realpathSync.native === 'function'
      ? realpathSync.native
      : realpathSync;
  return nativeFn(rawPath);
}

function safeRealpath(rawPath: string): string | null {
  try {
    return resolveNativeRealpath(rawPath);
  } catch {
    return null;
  }
}

function hasControlChar(value: string): boolean {
  for (let i = 0; i < value.length; i += 1) {
    const code = value.charCodeAt(i);
    if (code <= 0x1f || code === 0x7f) {
      return true;
    }
  }
  return false;
}

function isCaseInsensitivePathPlatform(
  targetPath: string,
  otherPath: string,
  platform: NodeJS.Platform = process.platform,
): boolean {
  return (
    platform === 'darwin' ||
    platform === 'win32' ||
    isWindowsStylePath(targetPath) ||
    isWindowsStylePath(otherPath)
  );
}

function relativeSegmentsInsideRoot(
  targetPath: string,
  rootPath: string,
  platform: NodeJS.Platform = process.platform,
): string[] | null {
  const cleanTarget = stripWindowsExtendedPrefix(targetPath);
  const cleanRoot = stripWindowsExtendedPrefix(rootPath);
  if (isWindowsStylePath(cleanTarget) || isWindowsStylePath(cleanRoot)) {
    const normTarget = path.win32.normalize(cleanTarget);
    const normRoot = path.win32.normalize(cleanRoot);
    const rel = path.win32.relative(normRoot, normTarget);
    if (!rel) return [];
    if (
      rel === '..' ||
      rel.startsWith(`..${path.win32.sep}`) ||
      path.win32.isAbsolute(rel)
    ) {
      return null;
    }
    return rel.split(path.win32.sep).filter(Boolean);
  }

  const normTarget = canonicalizeLocalPath(cleanTarget);
  const normRoot = canonicalizeLocalPath(cleanRoot);
  const caseInsensitive = isCaseInsensitivePathPlatform(
    cleanTarget,
    cleanRoot,
    platform,
  );
  const cmpTarget = caseInsensitive ? normTarget.toLowerCase() : normTarget;
  const cmpRoot = caseInsensitive ? normRoot.toLowerCase() : normRoot;
  if (cmpTarget === cmpRoot) {
    return [];
  }
  const rootPrefix = cmpRoot === '/' ? '/' : `${cmpRoot}/`;
  if (!cmpTarget.startsWith(rootPrefix)) {
    return null;
  }
  return normTarget.slice(rootPrefix.length).split('/').filter(Boolean);
}

function isPathInsideRoot(
  targetPath: string,
  rootPath: string,
  platform: NodeJS.Platform = process.platform,
): boolean {
  return relativeSegmentsInsideRoot(targetPath, rootPath, platform) !== null;
}

function resolveCandidateElloHomes(
  homeDirectory: string,
  isWindowsTarget: boolean,
  options?: LocalPathGuardOptions,
): string[] {
  const platform = options?.platform ?? process.platform;
  const candidates: string[] = [];
  const seenKeys = new Set<string>();
  const pushUnique = (raw: string | undefined) => {
    const trimmed = raw?.trim();
    if (!trimmed) return;
    const stripped = stripWindowsExtendedPrefix(trimmed);
    const resolved =
      safeRealpath(trimmed) ??
      (isWindowsStylePath(stripped) || stripped.startsWith('/')
        ? stripped
        : path.resolve(stripped));
    const canonical = canonicalizeLocalPath(resolved);
    const key =
      platform === 'darwin' ||
      platform === 'win32' ||
      isWindowsTarget ||
      isWindowsStylePath(resolved)
        ? canonical.toLowerCase()
        : canonical;
    if (!seenKeys.has(key)) {
      seenKeys.add(key);
      candidates.push(resolved);
    }
  };

  if (homeDirectory.trim()) {
    const realHome = safeRealpath(homeDirectory) ?? homeDirectory;
    const useWin = isWindowsTarget || isWindowsStylePath(realHome);
    pushUnique(
      useWin
        ? path.win32.join(stripWindowsExtendedPrefix(realHome), '.ello')
        : path.posix.join(realHome.replaceAll('\\', '/'), '.ello'),
    );
  }
  pushUnique(options?.elloHome);
  pushUnique(process.env.ELLO_DATA_DIR);
  pushUnique(process.env.ELLO_HOME);
  return candidates;
}

function hasUnsafePathSegment(seg: string): boolean {
  if (!seg || seg === '.' || seg === '..') return true;
  if (seg.includes(':') || /[. ]$/.test(seg)) return true;
  return WINDOWS_RESERVED_DEVICE_RE.test(seg);
}

function hasUnsafeLocalSyntax(rawPath: string): boolean {
  const stripped = stripWindowsExtendedPrefix(rawPath);
  const withoutDrive = /^[a-zA-Z]:[\\/]/.test(stripped)
    ? stripped.slice(2)
    : stripped;
  const segments = withoutDrive
    .replaceAll('\\', '/')
    .split('/')
    .filter(Boolean);
  return segments.some((seg) => hasUnsafePathSegment(seg));
}

function isAllowedManagedElloSubtreeRelSegments(
  relSegments: readonly string[],
  caseInsensitive: boolean,
): boolean {
  if (relSegments.length < 3) {
    return false;
  }
  const eq = (a: string | undefined, b: string): boolean =>
    a !== undefined &&
    (caseInsensitive ? a.toLowerCase() === b.toLowerCase() : a === b);

  const first = relSegments[0];
  const second = relSegments[1] ?? '';
  const third = relSegments[2];
  const isWorktreesSubtree = eq(first, 'worktrees');
  const isBotWorkspaceSubtree =
    eq(first, 'bots') &&
    SAFE_MANAGED_ENTITY_ID_RE.test(second) &&
    eq(third, 'workspace');
  const isItemArtifactsSubtree =
    eq(first, 'items') &&
    SAFE_MANAGED_ENTITY_ID_RE.test(second) &&
    eq(third, 'artifacts');

  if (
    !isWorktreesSubtree &&
    !isBotWorkspaceSubtree &&
    !isItemArtifactsSubtree
  ) {
    return false;
  }
  return !relSegments
    .slice(1)
    .some(
      (seg) =>
        hasUnsafePathSegment(seg) ||
        ELLO_SEGMENT_RE.test(seg) ||
        ALWAYS_FORBIDDEN_LOCAL_SEGMENTS_RE.test(seg),
    );
}

/**
 * 判断真实路径是否命中敏感目录或敏感系统根：
 * - 严拦文件系统根、用户主目录根、系统目录（`/etc`、`C:\Windows` 等）与 `.ssh`/`.gnupg`/`.aws` 等凭据目录；
 * - 对 `~/.ello` / `$ELLO_HOME` / `$ELLO_DATA_DIR`，严拦根目录及 `ello.db*`、`api.token`、`connector.key`、
 *   `server_identity.json`、`run/`、`chat-scratch/`、`sessions/`、`traces/`、`bots/<id>/SOUL.md` 等全部控制面路径，
 *   仅在经 `realpathSync.native` 消除符号链接/重解析点与 APFS 大小写伪装后精准放行以下受管子树：
 *   `<realpath($ELLO_HOME)>/worktrees/<project>/<wt>/`、
 *   `<realpath($ELLO_HOME)>/bots/<bot_id>/workspace/` 与
 *   `<realpath($ELLO_HOME)>/items/<item_id>/artifacts/`。
 */
export function isForbiddenLocalRoot(
  resolvedPath: string,
  homeDirectory: string = homedir(),
  options?: LocalPathGuardOptions,
): boolean {
  const platform = options?.platform ?? process.platform;
  const effectiveTarget = safeRealpath(resolvedPath) ?? resolvedPath;
  const normalized = canonicalizeLocalPath(effectiveTarget);
  if (normalized === '/' || /^[a-zA-Z]:$/.test(normalized)) {
    return true;
  }

  const normalizedLower = normalized.toLowerCase();
  const realHome = safeRealpath(homeDirectory) ?? homeDirectory;
  const normalizedHome = realHome ? canonicalizeLocalPath(realHome) : '';
  const isWindowsPath =
    isWindowsStylePath(effectiveTarget) || isWindowsStylePath(realHome);
  const caseInsensitive = isCaseInsensitivePathPlatform(
    effectiveTarget,
    realHome,
    platform,
  );
  if (
    normalizedHome &&
    (caseInsensitive
      ? normalizedLower === normalizedHome.toLowerCase()
      : normalized === normalizedHome)
  ) {
    return true;
  }

  for (const sysRoot of FORBIDDEN_SYSTEM_ROOTS) {
    const sysLower = sysRoot.toLowerCase();
    if (
      normalizedLower === sysLower ||
      normalizedLower.startsWith(`${sysLower}/`)
    ) {
      return true;
    }
  }

  if (/^[a-zA-Z]:\//.test(normalized)) {
    const winSubPath = normalizedLower.slice(3);
    for (const winSysRoot of FORBIDDEN_WINDOWS_SYSTEM_ROOTS) {
      if (
        winSubPath === winSysRoot ||
        winSubPath.startsWith(`${winSysRoot}/`)
      ) {
        return true;
      }
    }
  }

  const segments = normalized.split('/').filter(Boolean);
  if (segments.some((seg) => ALWAYS_FORBIDDEN_LOCAL_SEGMENTS_RE.test(seg))) {
    return true;
  }

  const normalizedForSubpath = `/${segments.map((seg) => seg.toLowerCase()).join('/')}`;
  if (
    FORBIDDEN_WINDOWS_CREDENTIAL_SUBPATHS.some(
      (sub) =>
        normalizedForSubpath.includes(`${sub}/`) ||
        normalizedForSubpath.endsWith(sub),
    )
  ) {
    return true;
  }

  let matchedManagedSubtree = false;
  const candidateElloHomes = resolveCandidateElloHomes(
    homeDirectory,
    isWindowsPath,
    options,
  );
  for (const elloHome of candidateElloHomes) {
    // 禁止将 $ELLO_HOME 本身或其祖先目录授权为本地访问根
    if (
      relativeSegmentsInsideRoot(elloHome, effectiveTarget, platform) !== null
    ) {
      return true;
    }
    const relSegments = relativeSegmentsInsideRoot(
      effectiveTarget,
      elloHome,
      platform,
    );
    if (relSegments !== null) {
      if (
        !isAllowedManagedElloSubtreeRelSegments(
          relSegments,
          caseInsensitive || isWindowsStylePath(elloHome),
        )
      ) {
        return true;
      }
      matchedManagedSubtree = true;
    }
  }

  if (
    !matchedManagedSubtree &&
    segments.some((seg) => ELLO_SEGMENT_RE.test(seg))
  ) {
    return true;
  }

  return false;
}

/**
 * 判断本地文件路径是否命中敏感凭据目录或敏感文件名（用于 `file://` 与 `upload` 双向门禁）。
 */
export function isSensitiveLocalFilePath(
  resolvedFilePath: string,
  homeDirectory: string = homedir(),
  options?: LocalPathGuardOptions,
): boolean {
  if (hasUnsafeLocalSyntax(resolvedFilePath)) {
    return true;
  }
  if (isForbiddenLocalRoot(resolvedFilePath, homeDirectory, options)) {
    return true;
  }
  const normalized = canonicalizeLocalPath(resolvedFilePath);
  const base = normalized.split('/').filter(Boolean).at(-1) ?? '';
  return SENSITIVE_LOCAL_FILE_PATTERNS.some((re) => re.test(base));
}

function hasUnsafeUploadPathSyntax(rawPath: string): string | null {
  const trimmed = rawPath.trim();
  if (!trimmed || hasControlChar(trimmed)) {
    return 'Upload file path must be a valid non-empty path without control characters';
  }
  const stripped = stripWindowsExtendedPrefix(trimmed);
  // Reject NTFS Alternate Data Streams (e.g. file.txt:stream or ::$DATA) after optional drive prefix.
  const withoutDrive = WIN_DRIVE_PATH_RE.test(stripped)
    ? stripped.slice(2)
    : stripped;
  if (withoutDrive.includes(':')) {
    return 'Upload file path must not contain NTFS alternate data streams or colons';
  }
  const segments = stripped.split(/[\\/]+/).filter(Boolean);
  for (const seg of segments) {
    if (WINDOWS_RESERVED_DEVICE_RE.test(seg)) {
      return `Upload file path contains reserved device name "${seg}"`;
    }
    if (/[. ]$/.test(seg) && seg !== '.' && seg !== '..') {
      return `Upload file path segment "${seg}" must not end with a trailing dot or space`;
    }
  }
  return null;
}

/**
 * 校验浏览器 `upload` 动作待上传的本地文件路径：
 * - 拒绝空值、控制字符、NTFS ADS、尾部点/空格与 Windows 保留设备名；
 * - 经 `realpathSync.native` 消除符号链接/重解析点与大小写伪装并确认目标为真实存在的常规文件；
 * - 复用 `isSensitiveLocalFilePath` 与 `isForbiddenLocalRoot` 严拦 `.ssh`/`.aws`/Keychain/`ello.db*`/`api.token`/`connector.key`/`$ELLO_HOME/run/` 等全部敏感路径。
 */
export function validateLocalUploadFilePath(
  rawPath: string,
  homeDirectory: string = homedir(),
  options?: LocalPathGuardOptions,
): string {
  const syntaxErr = hasUnsafeUploadPathSyntax(rawPath);
  if (syntaxErr) {
    throw new Error(syntaxErr);
  }
  const trimmed = rawPath.trim();
  const stripped = stripWindowsExtendedPrefix(trimmed);
  if (isSensitiveLocalFilePath(stripped, homeDirectory, options)) {
    throw new Error(`Refused to upload sensitive local file: "${rawPath}"`);
  }
  let resolved: string;
  try {
    resolved = resolveNativeRealpath(trimmed);
  } catch {
    throw new Error(
      `Upload file does not exist or is inaccessible: "${rawPath}"`,
    );
  }
  let stat: ReturnType<typeof lstatSync>;
  try {
    stat = lstatSync(resolved);
  } catch {
    throw new Error(`Upload file cannot be inspected: "${rawPath}"`);
  }
  if (!stat.isFile()) {
    throw new Error(`Upload target must be a regular file: "${rawPath}"`);
  }
  if (isSensitiveLocalFilePath(resolved, homeDirectory, options)) {
    throw new Error(`Refused to upload sensitive local file: "${rawPath}"`);
  }
  return resolved;
}

/**
 * 校验并规范化浏览器 Tab 允许访问的本地工作区根目录：
 * - 拒绝空值、控制字符、不存在路径与非目录；
 * - 经 `realpathSync.native` 消除符号链接与大小写伪装；
 * - 严拒 `~/.ello`、`~/.ssh`、`~/.aws`、`$ELLO_HOME`、用户主目录根与系统配置目录。
 */
export function normalizeAllowedLocalRoot(
  rawRoot: string,
  homeDirectory: string = homedir(),
  options?: LocalPathGuardOptions,
): string {
  const trimmed = rawRoot.trim();
  if (!trimmed || hasControlChar(trimmed)) {
    throw new Error(
      'allowedLocalRoot must be a valid non-empty directory path',
    );
  }
  const resolved = resolveNativeRealpath(trimmed);
  const stat = lstatSync(resolved);
  if (!stat.isDirectory()) {
    throw new Error('allowedLocalRoot must point to an existing directory');
  }
  if (isForbiddenLocalRoot(resolved, homeDirectory, options)) {
    throw new Error(
      `Refused to authorize sensitive local directory: "${rawRoot}"`,
    );
  }
  return resolved;
}

/**
 * 校验本地 `file://` URL 是否在指定 `allowedLocalRoot` 安全围栏内（含 `realpathSync.native` 防符号链接/大小写逃逸与敏感凭据拦截）。
 */
export function isLocalFileUrlAllowed(
  rawUrl: string,
  allowedLocalRoot: string | null,
  homeDirectory: string = homedir(),
  options?: LocalPathGuardOptions,
): boolean {
  if (!allowedLocalRoot) return false;
  let parsed: URL;
  try {
    parsed = new URL(rawUrl);
  } catch {
    return false;
  }
  if (parsed.protocol !== 'file:') {
    return false;
  }
  let localPath: string;
  try {
    localPath = fileURLToPath(parsed);
  } catch {
    return false;
  }
  if (isSensitiveLocalFilePath(localPath, homeDirectory, options)) {
    return false;
  }
  const realTarget = safeRealpath(localPath);
  if (!realTarget) return false;
  const realAllowedRoot = safeRealpath(allowedLocalRoot) ?? allowedLocalRoot;
  if (isSensitiveLocalFilePath(realTarget, homeDirectory, options)) {
    return false;
  }
  return isPathInsideRoot(
    realTarget,
    realAllowedRoot,
    options?.platform ?? process.platform,
  );
}

/** 校验并构造 Electron 隔离会话分区键：`persist:ello-profile-<profileId>`。 */
export function buildProfilePartitionKey(profileId: string): {
  profileId: string;
  partitionKey: string;
} {
  const normalized = profileId.trim() || DEFAULT_PROFILE_ID;
  if (!PROFILE_ID_PATTERN.test(normalized)) {
    throw new Error(
      `Invalid browser profile id: "${profileId}". Use 1-64 alphanumeric, hyphen, or underscore characters.`,
    );
  }
  return {
    profileId: normalized,
    partitionKey: `persist:ello-profile-${normalized}`,
  };
}

/**
 * 校验内嵌浏览器允许加载的 URL：
 * - 默认放行 `http:` 与 `https:` 协议；
 * - 受控放行工作区安全围栏内的 `file:` 协议（必须提供并通过 `normalizeAllowedLocalRoot` 校验，且目标经 `realpathSync` 落于围栏内、非敏感文件）。
 */
export function validateBrowserNavigationUrl(
  rawUrl: string,
  options?: {
    allowedLocalRoot?: string | null;
    homeDirectory?: string;
    elloHome?: string;
    platform?: NodeJS.Platform;
  },
): string {
  const trimmed = rawUrl.trim();
  if (!trimmed) {
    throw new Error('Navigation URL must not be empty');
  }
  let parsed: URL;
  try {
    parsed = new URL(trimmed);
  } catch {
    throw new Error(`Invalid URL: "${rawUrl}"`);
  }
  if (parsed.protocol === 'http:' || parsed.protocol === 'https:') {
    return parsed.toString();
  }
  if (parsed.protocol === 'file:') {
    const rawRoot = options?.allowedLocalRoot?.trim();
    if (!rawRoot) {
      throw new Error(
        'Unsupported URL scheme "file:" without an authorized workspace root.',
      );
    }
    const homeDir = options?.homeDirectory ?? homedir();
    const guardOpts: LocalPathGuardOptions = {
      elloHome: options?.elloHome,
      platform: options?.platform,
    };
    const normalizedRoot = normalizeAllowedLocalRoot(
      rawRoot,
      homeDir,
      guardOpts,
    );
    if (
      !isLocalFileUrlAllowed(
        parsed.toString(),
        normalizedRoot,
        homeDir,
        guardOpts,
      )
    ) {
      throw new Error(
        `Refused to open local file outside authorized workspace root: "${rawUrl}"`,
      );
    }
    return parsed.toString();
  }
  throw new Error(
    `Unsupported URL scheme "${parsed.protocol}". Only http, https, and workspace-scoped file URLs are allowed.`,
  );
}

/** 清理默认 User-Agent 中的 `Electron/...` 标记，避免公网站点降级或拦截。 */
export function sanitizeBrowserUserAgent(userAgent: string): string {
  return userAgent
    .replace(/\s*Electron\/[^\s]+/gi, '')
    .replace(/\s{2,}/g, ' ')
    .trim();
}

/** 判断 `loadURL` 抛错是否属于正常重定向引发的 `ERR_ABORTED`（`-3`）。 */
export function isErrAborted(error: unknown): boolean {
  if (!error || typeof error !== 'object') return false;
  const record = error as {
    code?: unknown;
    errno?: unknown;
    message?: unknown;
  };
  if (record.code === 'ERR_ABORTED' || record.errno === -3) {
    return true;
  }
  if (typeof record.message === 'string') {
    return (
      record.message.includes('ERR_ABORTED') || record.message.includes('(-3)')
    );
  }
  return false;
}

/** 从 Electron `loadURL` 异常中提取结构化错误码（如 `ERR_CONNECTION_REFUSED`）。 */
export function extractBrowserLoadErrorCode(error: unknown): string {
  if (error && typeof error === 'object') {
    const record = error as { code?: unknown; message?: unknown };
    if (typeof record.code === 'string' && record.code.trim()) {
      return record.code.trim();
    }
    if (typeof record.message === 'string') {
      const match = /\b(ERR_[A-Z0-9_]+)\b/.exec(record.message);
      if (match?.[1]) {
        return match[1];
      }
    }
  }
  return 'ERR_NAVIGATION_FAILED';
}

/** 将前端传入的浮点矩形裁剪为非负整数布局边界。 */
export function sanitizeBounds(input: {
  x: number;
  y: number;
  width: number;
  height: number;
}): ElectronRectangle {
  const toNonNegInt = (value: number): number =>
    Number.isFinite(value) ? Math.max(0, Math.round(value)) : 0;
  return {
    x: toNonNegInt(input.x),
    y: toNonNegInt(input.y),
    width: toNonNegInt(input.width),
    height: toNonNegInt(input.height),
  };
}

/**
 * 将渲染进程缩放后的 CSS 坐标矩形换算为主窗口原生 DIP 坐标矩形：
 * - 校验 `zoomFactor` 为有限正数并钳制在 `[MIN_ZOOM_FACTOR, MAX_ZOOM_FACTOR]`（异常回退 `1`）；
 * - 采用四边对齐取整（先对 `left/top/right/bottom` 分别乘 `zoom` 后取整，再做差求宽高），
 *   彻底消除 `width * zoom` 独立四舍五入在分屏 `1px` 分隔线旁产生的舍入漏缝。
 */
export function scaleCssBoundsToDip(
  cssBounds: {
    x: number;
    y: number;
    width: number;
    height: number;
  },
  zoomFactor: number,
): ElectronRectangle {
  const zoom = clampZoomFactor(zoomFactor);
  const rawX = Number.isFinite(cssBounds.x) ? Math.max(0, cssBounds.x) : 0;
  const rawY = Number.isFinite(cssBounds.y) ? Math.max(0, cssBounds.y) : 0;
  const rawWidth = Number.isFinite(cssBounds.width)
    ? Math.max(0, cssBounds.width)
    : 0;
  const rawHeight = Number.isFinite(cssBounds.height)
    ? Math.max(0, cssBounds.height)
    : 0;
  if (rawWidth <= 0 || rawHeight <= 0) {
    return { x: 0, y: 0, width: 0, height: 0 };
  }
  const scaledX = Math.round(rawX * zoom);
  const scaledY = Math.round(rawY * zoom);
  const scaledRight = Math.round((rawX + rawWidth) * zoom);
  const scaledBottom = Math.round((rawY + rawHeight) * zoom);
  if (
    !Number.isFinite(scaledX) ||
    !Number.isFinite(scaledY) ||
    !Number.isFinite(scaledRight) ||
    !Number.isFinite(scaledBottom)
  ) {
    return { x: 0, y: 0, width: 0, height: 0 };
  }
  const x = Math.max(0, scaledX);
  const y = Math.max(0, scaledY);
  const right = Math.max(x, scaledRight);
  const bottom = Math.max(y, scaledBottom);
  const width = Math.max(0, right - x);
  const height = Math.max(0, bottom - y);
  if (width <= 0 || height <= 0) {
    return { x: 0, y: 0, width: 0, height: 0 };
  }
  return { x, y, width, height };
}

const ZOOM_INPUT_KEYS = new Set(['=', '+', '-', '_', '0']);
const ZOOM_INPUT_CODES = new Set([
  'Equal',
  'Minus',
  'Digit0',
  'NumpadAdd',
  'NumpadSubtract',
  'Numpad0',
]);

function isMainWindowZoomInput(rawInput: unknown): boolean {
  if (!rawInput || typeof rawInput !== 'object') return false;
  const input = rawInput as {
    type?: unknown;
    key?: unknown;
    code?: unknown;
    meta?: unknown;
    control?: unknown;
    alt?: unknown;
  };
  if (input.type !== 'keyDown') return false;
  if (input.alt === true) return false;
  if (input.meta !== true && input.control !== true) return false;
  const key = typeof input.key === 'string' ? input.key : '';
  const code = typeof input.code === 'string' ? input.code : '';
  return ZOOM_INPUT_KEYS.has(key) || ZOOM_INPUT_CODES.has(code);
}

/** 生成统一 `btab_` 前缀的标签页唯一标识（遵循 A2 裁决）。 */
export function generateBrowserTabId(): string {
  return `btab_${randomBytes(8).toString('hex')}`;
}

/** Agent 触发 `will-download` 拦截确认事件的双语原因标签。 */
export function downloadHandoffReasonLabel(locale: DesktopLocale): string {
  return locale === 'en' ? 'File download triggered' : '触发文件下载';
}

export interface TabDownloadNotification {
  browserTabId: string;
  filename: string;
  url: string;
  mimeType?: string;
  sizeBytes?: number;
  initiatedByBotId?: string;
  initiatedByBotName?: string;
}

export interface TabWindowOpenNotification {
  browserTabId: string;
  url: string;
}

/**
 * 管理 Ello 主 `BrowserWindow` 与基于 Electron 30+ `WebContentsView` 的隔离内嵌浏览器池。
 */
export class WindowManager implements CdpTargetResolver {
  private readonly runtime: ElectronRuntime;
  private readonly platform: NodeJS.Platform;
  private readonly homeDirectory: string;
  private readonly elloHome?: string;
  private readonly maxHiddenKeepAliveTabs: number;
  private readonly webContentsPool: WebContentsViewPool;
  private inspectScriptModule: InspectScriptModule | null = null;
  private inspectScriptModulePromise: Promise<InspectScriptModule> | null =
    null;
  private mainWindow: ElectronBrowserWindow | null = null;
  private locale: DesktopLocale;
  private rendererZoomFactor = 1;
  private hasExplicitRendererZoom = false;
  private quitting = false;
  private disposeEpoch = 0;
  private accessSeq = 0;
  private readonly tabs = new Map<string, ManagedBrowserTab>();
  private readonly tabOpQueues = new Map<string, Promise<unknown>>();
  private readonly guardedPartitions = new Set<string>();
  private readonly downloadGuardedPartitions = new Set<string>();
  private readonly pendingDownloads = new Map<
    string,
    {
      downloadId: string;
      browserTabId: string;
      item: ElectronDownloadItem;
      url: string;
      paused: boolean;
      createdAt: number;
      timer: ReturnType<typeof setTimeout>;
    }
  >();
  private readonly oneTimeDownloadBypass = new Map<
    string,
    { url: string; expiresAt: number }
  >();
  private readonly onTabClosedCallbacks = new Set<
    (browserTabId: string) => void
  >();
  private readonly tabDownloadObservers = new Map<
    string,
    Set<(info: TabDownloadNotification) => void>
  >();
  private readonly tabWindowOpenObservers = new Map<
    string,
    Set<(info: TabWindowOpenNotification) => void>
  >();

  constructor(
    runtime: ElectronRuntime,
    options?: {
      platform?: NodeJS.Platform;
      homeDirectory?: string;
      elloHome?: string;
      locale?: DesktopLocale;
      maxHiddenKeepAliveTabs?: number;
      maxIdlePooledViews?: number;
      webContentsPool?: WebContentsViewPool;
    },
  ) {
    this.runtime = runtime;
    this.platform = options?.platform ?? process.platform;
    this.homeDirectory = options?.homeDirectory ?? homedir();
    this.elloHome = options?.elloHome?.trim() || undefined;
    this.locale =
      options?.locale ?? resolveDesktopLocale(runtime.app.getLocale?.());
    this.maxHiddenKeepAliveTabs = Math.max(
      1,
      Math.floor(options?.maxHiddenKeepAliveTabs ?? MAX_HIDDEN_KEEP_ALIVE_TABS),
    );
    this.webContentsPool =
      options?.webContentsPool ??
      new WebContentsViewPool(runtime, {
        maxIdle: options?.maxIdlePooledViews ?? DEFAULT_MAX_IDLE_VIEWS,
      });
  }

  /** 读取当前桌面主进程语言。 */
  getLocale(): DesktopLocale {
    return this.locale;
  }

  /** 更新当前桌面主进程语言（供后续下载拦截与原生文案同步输出中英文）。 */
  setLocale(nextLocale: DesktopLocale): DesktopLocale {
    this.locale = resolveDesktopLocale(nextLocale);
    return this.locale;
  }

  /** 按需懒加载元素拾取与批注脚本模块（36.8 KB），避免 Electron 主进程冷启动同步解析开销。 */
  private loadInspectScriptModule(): Promise<InspectScriptModule> {
    if (this.inspectScriptModule) {
      return Promise.resolve(this.inspectScriptModule);
    }
    if (!this.inspectScriptModulePromise) {
      this.inspectScriptModulePromise = import('./inspect-script.js').then(
        (mod) => {
          this.inspectScriptModule = mod;
          return mod;
        },
      );
    }
    return this.inspectScriptModulePromise;
  }

  /** 预热指定 Profile 分区的隐藏 `WebContentsView`（默认 `default` Profile），加速首次打开内嵌浏览器。 */
  async prewarmPool(profileId: string = DEFAULT_PROFILE_ID): Promise<boolean> {
    if (this.quitting) return false;
    const { partitionKey } = buildProfilePartitionKey(profileId);
    const session = this.runtime.session.fromPartition(partitionKey);
    this.ensurePartitionFileGuard(partitionKey, session);
    return await this.webContentsPool.prewarm(partitionKey, session);
  }

  /** 返回底层 `WebContentsView` 预热复用池统计快照。 */
  getWebContentsPoolStats(): WebContentsViewPoolStats {
    return this.webContentsPool.getStats();
  }

  private pathGuardOptions(): LocalPathGuardOptions {
    return {
      elloHome: this.elloHome,
      platform: this.platform,
    };
  }

  /** 按当前实例隔离 `homeDirectory`/`elloHome` 策略校验并解析 `upload` 本地文件路径。 */
  validateUploadFilePath(rawPath: string): string {
    return validateLocalUploadFilePath(
      rawPath,
      this.homeDirectory,
      this.pathGuardOptions(),
    );
  }

  /** 订阅指定标签页的 `will-download` 下载副作用事件（用于 HostBridge `effects.downloads` 实时采集）。 */
  onTabDownload(
    browserTabId: string,
    listener: (info: TabDownloadNotification) => void,
  ): () => void {
    let set = this.tabDownloadObservers.get(browserTabId);
    if (!set) {
      set = new Set();
      this.tabDownloadObservers.set(browserTabId, set);
    }
    set.add(listener);
    return () => {
      const current = this.tabDownloadObservers.get(browserTabId);
      if (!current) return;
      current.delete(listener);
      if (current.size === 0) {
        this.tabDownloadObservers.delete(browserTabId);
      }
    };
  }

  /** 订阅指定标签页拦截到的新窗口/弹窗打开事件（用于 HostBridge `effects.new_tab_ids` 采集）。 */
  onTabWindowOpen(
    browserTabId: string,
    listener: (info: TabWindowOpenNotification) => void,
  ): () => void {
    let set = this.tabWindowOpenObservers.get(browserTabId);
    if (!set) {
      set = new Set();
      this.tabWindowOpenObservers.set(browserTabId, set);
    }
    set.add(listener);
    return () => {
      const current = this.tabWindowOpenObservers.get(browserTabId);
      if (!current) return;
      current.delete(listener);
      if (current.size === 0) {
        this.tabWindowOpenObservers.delete(browserTabId);
      }
    };
  }

  /** 记录某浏览器标签最近一次 Agent 驱动动作及发起 Bot 归属，供 `will-download` 拦截时填充来源提示。 */
  recordTabAgentAction(
    browserTabId: string,
    attribution: {
      action: string;
      selector?: string;
      botId?: string;
      botName?: string;
    },
  ): void {
    const tab = this.tabs.get(browserTabId);
    if (!tab) return;
    tab.lastAgentAction = {
      action: attribution.action,
      ...(attribution.selector ? { selector: attribution.selector } : {}),
      ...(attribution.botId ? { botId: attribution.botId } : {}),
      ...(attribution.botName
        ? { botName: attribution.botName.replace(/^@+/, '') }
        : {}),
      recordedAt: Date.now(),
    };
  }

  /**
   * 清理单条挂起的 Agent 下载上下文；`cancelItem=true` 时同步中止底层 `DownloadItem`。
   */
  private clearPendingDownload(downloadId: string, cancelItem: boolean): void {
    const entry = this.pendingDownloads.get(downloadId);
    if (!entry) return;
    this.pendingDownloads.delete(downloadId);
    clearTimeout(entry.timer);
    if (cancelItem) {
      entry.item.cancel?.();
    }
  }

  /** 关闭指定浏览器标签时，自动中止并清理其全部未确认的 Agent 下载上下文。 */
  private cancelPendingDownloadsForTab(browserTabId: string): void {
    this.oneTimeDownloadBypass.delete(browserTabId);
    for (const [downloadId, entry] of [...this.pendingDownloads.entries()]) {
      if (entry.browserTabId === browserTabId) {
        this.clearPendingDownload(downloadId, true);
      }
    }
  }

  /** 关窗/退出时中止并清理全部未确认的 Agent 下载上下文与 TTL 定时器。 */
  private cancelAllPendingDownloads(): void {
    this.oneTimeDownloadBypass.clear();
    for (const downloadId of [...this.pendingDownloads.keys()]) {
      this.clearPendingDownload(downloadId, true);
    }
  }

  /**
   * 处理渲染进程来自 `BrowserDownloadBanner` 的人工确认决策：
   * - 校验 `downloadId` 归属 `browserTabId` 且尚未过期（一次性消费，杜绝跨标签伪造或重复触发）；
   * - `allow`：优先对挂起的 `DownloadItem` 调用 `resume()` 原地续传（保留 POST/鉴权上下文），
   *   在无 `pause/resume` 的环境下则以一次性放行令牌经 `webContents.downloadURL` 触发下载；
   * - `cancel`：立即调用 `item.cancel()` 中止并清理临时状态。
   */
  resolveBrowserDownload(
    browserTabId: string,
    downloadId: string,
    decision: DesktopBrowserDownloadDecision,
  ): DesktopResolveBrowserDownloadResult {
    const cleanTabId = browserTabId.trim();
    const cleanDownloadId = downloadId.trim();
    const pending = this.pendingDownloads.get(cleanDownloadId);
    if (!pending || pending.browserTabId !== cleanTabId) {
      return {
        ok: false,
        download_id: cleanDownloadId,
        decision,
        reason: 'not_found',
      };
    }

    this.pendingDownloads.delete(cleanDownloadId);
    clearTimeout(pending.timer);

    if (decision === 'cancel') {
      pending.item.cancel?.();
      return {
        ok: true,
        download_id: cleanDownloadId,
        decision: 'cancel',
        reason: 'resolved',
      };
    }

    if (pending.paused) {
      pending.item.resume?.();
    } else if (pending.url) {
      const tab = this.tabs.get(cleanTabId);
      const wc = tab ? getWebContentsSafe(tab.view) : undefined;
      if (wc && !isWebContentsDestroyed(wc) && wc.downloadURL) {
        this.oneTimeDownloadBypass.set(cleanTabId, {
          url: pending.url,
          expiresAt: Date.now() + AGENT_DOWNLOAD_ATTRIBUTION_WINDOW_MS,
        });
        wc.downloadURL(pending.url);
      }
    }
    return {
      ok: true,
      download_id: cleanDownloadId,
      decision: 'allow',
      reason: 'resolved',
    };
  }

  /**
   * 在隔离分区注册 `will-download` 拦截钩子：
   * 当最近 15s 内存在 Agent 驱动的点击/跳转动作触发下载时，先暂停下载并保留带 `download_id`
   * 与 TTL 定时器的待确认上下文（无 `pause` 能力时降级为取消 + URL 一次性放行令牌），
   * 再通过 `eventHandoffRequired` 向渲染进程广播结构化归属与文件元数据，交由用户显式允许或拦截。
   */
  private ensurePartitionDownloadGuard(
    partitionKey: string,
    session: ElectronSession,
  ): void {
    if (this.downloadGuardedPartitions.has(partitionKey)) return;
    if (typeof session.on !== 'function') return;
    this.downloadGuardedPartitions.add(partitionKey);

    const PENDING_DOWNLOAD_TTL_MS = 5 * 60 * 1000;

    session.on('will-download', (_event, item, webContents) => {
      let ownerTab: ManagedBrowserTab | undefined;
      for (const candidate of this.tabs.values()) {
        const candidateWc = getWebContentsSafe(candidate.view);
        if (
          candidate.partitionKey === partitionKey &&
          candidateWc &&
          !isWebContentsDestroyed(candidateWc) &&
          candidateWc.id === webContents.id
        ) {
          ownerTab = candidate;
          break;
        }
      }
      if (!ownerTab) return;

      const rawUrl = item.getURL?.() || ownerTab.lastUrl || '';

      // 消费用户点击「允许下载」后由降级路径颁发的一次性放行令牌，直接放行该次下载。
      const bypass = this.oneTimeDownloadBypass.get(ownerTab.browserTabId);
      if (bypass) {
        this.oneTimeDownloadBypass.delete(ownerTab.browserTabId);
        if (Date.now() <= bypass.expiresAt && bypass.url === rawUrl) {
          return;
        }
      }

      if (!ownerTab.lastAgentAction) return;
      if (
        Date.now() - ownerTab.lastAgentAction.recordedAt >
        AGENT_DOWNLOAD_ATTRIBUTION_WINDOW_MS
      ) {
        return;
      }

      const downloadId = `dl_${randomBytes(6).toString('hex')}`;
      const canPauseAndResume =
        typeof item.pause === 'function' && typeof item.resume === 'function';
      if (canPauseAndResume) {
        item.pause?.();
      } else {
        item.cancel?.();
      }

      const timer = setTimeout(() => {
        this.clearPendingDownload(downloadId, true);
      }, PENDING_DOWNLOAD_TTL_MS);
      if (typeof timer.unref === 'function') {
        timer.unref();
      }

      this.pendingDownloads.set(downloadId, {
        downloadId,
        browserTabId: ownerTab.browserTabId,
        item,
        url: rawUrl,
        paused: canPauseAndResume,
        createdAt: Date.now(),
        timer,
      });
      item.once?.('done', () => {
        this.clearPendingDownload(downloadId, false);
      });

      let domain = '';
      let origin = rawUrl || ownerTab.lastUrl || 'unknown';
      try {
        const parsed = new URL(rawUrl || ownerTab.lastUrl);
        domain = parsed.host;
        origin = parsed.origin;
      } catch {
        // 保留回退 origin
      }
      const filename = item.getFilename?.().trim() || 'download';
      const totalBytes = item.getTotalBytes?.();
      const sizeBytes =
        typeof totalBytes === 'number' &&
        Number.isFinite(totalBytes) &&
        totalBytes > 0
          ? totalBytes
          : undefined;

      const downloadObservers = this.tabDownloadObservers.get(
        ownerTab.browserTabId,
      );
      if (downloadObservers && downloadObservers.size > 0) {
        const notice: TabDownloadNotification = {
          browserTabId: ownerTab.browserTabId,
          filename,
          url: rawUrl,
          ...(sizeBytes !== undefined ? { sizeBytes } : {}),
          ...(ownerTab.lastAgentAction.botId
            ? { initiatedByBotId: ownerTab.lastAgentAction.botId }
            : {}),
          ...(ownerTab.lastAgentAction.botName
            ? { initiatedByBotName: ownerTab.lastAgentAction.botName }
            : {}),
        };
        for (const observer of [...downloadObservers]) {
          try {
            observer(notice);
          } catch {
            // 忽略单个观察者异常，确保后续下载确认横幅推送必达。
          }
        }
      }

      this.sendToRenderer(DESKTOP_IPC_CHANNELS.eventHandoffRequired, {
        browser_tab_id: ownerTab.browserTabId,
        download_id: downloadId,
        reason: 'permission',
        category: 'download',
        reason_label: downloadHandoffReasonLabel(this.locale),
        trigger_action: 'download',
        ...(ownerTab.lastAgentAction.selector
          ? { trigger_selector: ownerTab.lastAgentAction.selector }
          : {}),
        ...(ownerTab.lastAgentAction.botId
          ? { initiated_by_bot_id: ownerTab.lastAgentAction.botId }
          : {}),
        ...(ownerTab.lastAgentAction.botName
          ? { initiated_by_bot_name: ownerTab.lastAgentAction.botName }
          : {}),
        origin,
        ...(domain ? { domain } : {}),
        filename,
        ...(sizeBytes !== undefined ? { size_bytes: sizeBytes } : {}),
        inbox_item_id: null,
        message: null,
      });
    });
  }

  /**
   * 在隔离分区的 `session.webRequest.onBeforeRequest` 挂载不可绕过的本地 `file://` 硬门禁：
   * 1. 硬拦截 `file://` 且 `resourceType === 'xhr'`（阻止本地 HTML 脚本通过 fetch/XHR 读取任意本地文件）；
   * 2. 对所有 `file://` 主文档与子资源（CSS/JS/图片/iframe 等）按所属 Tab 的 `allowedLocalRoot` 做 `realpathSync` 校验，越界或敏感目录一律 `cancel: true`。
   */
  private ensurePartitionFileGuard(
    partitionKey: string,
    session: ElectronSession,
  ): void {
    this.ensurePartitionDownloadGuard(partitionKey, session);
    if (this.guardedPartitions.has(partitionKey)) return;
    if (!session.webRequest?.onBeforeRequest) return;
    this.guardedPartitions.add(partitionKey);

    session.webRequest.onBeforeRequest(
      { urls: ['<all_urls>'] },
      (details, callback) => {
        if (!/^file:\/\//i.test(details.url.trim())) {
          callback({ cancel: false });
          return;
        }
        if (details.resourceType === 'xhr') {
          callback({ cancel: true });
          return;
        }

        let ownerTab: ManagedBrowserTab | undefined;
        if (typeof details.webContentsId === 'number') {
          for (const candidate of this.tabs.values()) {
            const candidateWc = getWebContentsSafe(candidate.view);
            if (
              candidate.partitionKey === partitionKey &&
              candidateWc &&
              !isWebContentsDestroyed(candidateWc) &&
              candidateWc.id === details.webContentsId
            ) {
              ownerTab = candidate;
              break;
            }
          }
        }
        if (!ownerTab || !ownerTab.allowedLocalRoot) {
          callback({ cancel: true });
          return;
        }
        const allowed = isLocalFileUrlAllowed(
          details.url,
          ownerTab.allowedLocalRoot,
          this.homeDirectory,
          this.pathGuardOptions(),
        );
        callback({ cancel: !allowed });
      },
    );
  }

  private touchTab(tab: ManagedBrowserTab): void {
    this.accessSeq += 1;
    tab.lastAccessedSeq = this.accessSeq;
  }

  /**
   * 隐藏保活池 LRU 回收：跨多个 Bot 累计隐藏视图超过上限（默认 6 个）时，
   * 仅回收最久未访问的隐藏 `WebContentsView`（绝不回收当前可见视图）。
   */
  private evictExcessHiddenTabs(protectedTabId?: string): string[] {
    const hidden = [...this.tabs.values()].filter((tab) => !tab.visible);
    if (hidden.length <= this.maxHiddenKeepAliveTabs) {
      return [];
    }
    hidden.sort((a, b) => a.lastAccessedSeq - b.lastAccessedSeq);
    const evicted: string[] = [];
    let excess = hidden.length - this.maxHiddenKeepAliveTabs;
    for (const candidate of hidden) {
      if (excess <= 0) break;
      if (candidate.browserTabId === protectedTabId) continue;
      if (this.destroyTab(candidate.browserTabId)) {
        evicted.push(candidate.browserTabId);
        excess -= 1;
      }
    }
    return evicted;
  }

  /** 标记进程正在退出，macOS 下关闭主窗口不再拦截隐藏。 */
  setQuitting(quitting: boolean): void {
    this.quitting = quitting;
  }

  /** 注册标签页销毁回调（用于联动清理 `CdpWsProxy` 连接）。 */
  onTabClosed(callback: (browserTabId: string) => void): () => void {
    this.onTabClosedCallbacks.add(callback);
    return () => {
      this.onTabClosedCallbacks.delete(callback);
    };
  }

  /** 创建并加载承载 `@ello/app` 的主窗口（支持开发 `appUrl` 与生产 `distHtmlPath`，首帧预设匹配主题的 `backgroundColor` 防闪白）。 */
  async createMainWindow(options: {
    appUrl?: string;
    distHtmlPath?: string;
    preloadPath?: string;
    backgroundColor?: string;
    width?: number;
    height?: number;
    minWidth?: number;
    minHeight?: number;
  }): Promise<ElectronBrowserWindow> {
    if (this.mainWindow && !this.mainWindow.isDestroyed()) {
      this.showAndFocusMainWindow();
      return this.mainWindow;
    }
    const backgroundColor =
      options.backgroundColor ??
      resolveStartupBackgroundColor(undefined, this.runtime.nativeTheme);
    const win = this.runtime.createBrowserWindow({
      width: options.width ?? 1200,
      height: options.height ?? 800,
      minWidth: options.minWidth ?? 720,
      minHeight: options.minHeight ?? 480,
      backgroundColor,
      preloadPath: options.preloadPath,
      platform: this.platform,
    });
    win.setBackgroundColor?.(backgroundColor);
    this.mainWindow = win;
    // 立即缓存 webContents 引用：Electron 40 中 BrowserWindow 触发 closed 事件时原生对象已销毁，
    // 在 closed 回调内再访问 win.webContents getter 会抛 TypeError("Object has been destroyed")。
    const mainWebContents = win.webContents;
    const detachVisualFrameGuard = attachElloVisualFrameGuard(mainWebContents);

    // 同步主窗口初始缩放倍率并禁用触控板捏合视觉缩放，确保主壳缩放唯一受控于 setZoomFactor。
    if (this.hasExplicitRendererZoom) {
      mainWebContents.setZoomFactor?.(this.rendererZoomFactor);
    } else {
      const liveZoom = mainWebContents.getZoomFactor?.();
      if (
        typeof liveZoom === 'number' &&
        Number.isFinite(liveZoom) &&
        liveZoom > 0
      ) {
        this.rendererZoomFactor = clampZoomFactor(liveZoom);
      }
    }
    if (mainWebContents.setVisualZoomLevelLimits) {
      void mainWebContents
        .setVisualZoomLevelLimits(1, 1)
        .catch(() => undefined);
    }

    const reconcileMainWindowZoom = () => {
      if (win.isDestroyed() || isWebContentsDestroyed(mainWebContents)) {
        return;
      }
      const liveZoom = mainWebContents.getZoomFactor?.();
      if (this.hasExplicitRendererZoom) {
        if (
          typeof liveZoom === 'number' &&
          Number.isFinite(liveZoom) &&
          Math.abs(liveZoom - this.rendererZoomFactor) > 1e-4
        ) {
          mainWebContents.setZoomFactor?.(this.rendererZoomFactor);
        }
      } else if (
        typeof liveZoom === 'number' &&
        Number.isFinite(liveZoom) &&
        liveZoom > 0
      ) {
        this.rendererZoomFactor = clampZoomFactor(liveZoom);
      }
      this.resyncAllVisibleTabBounds();
    };
    const onMainWindowZoomChanged = () => {
      reconcileMainWindowZoom();
    };
    const onMainWindowBeforeInputEvent = (
      _event: unknown,
      rawInput: unknown,
    ) => {
      if (!isMainWindowZoomInput(rawInput)) return;
      // 放行快捷键到达渲染器 use-global-shortcuts（不调用 preventDefault），仅做缩放一致性兜底重算。
      reconcileMainWindowZoom();
    };
    mainWebContents.on('zoom-changed', onMainWindowZoomChanged);
    mainWebContents.on('before-input-event', onMainWindowBeforeInputEvent);

    // macOS 上关闭窗口只是隐藏，点 Dock / 托盘可重新显示；退出时才真正销毁。
    win.on('close', (rawEvent: unknown) => {
      if (this.platform === 'darwin' && !this.quitting) {
        const closeEvent = rawEvent as ElectronWindowCloseEvent | undefined;
        closeEvent?.preventDefault();
        win.hide?.();
      }
    });

    win.on('closed', () => {
      try {
        detachVisualFrameGuard();
      } catch {
        // 忽略主窗口 WebContents 已销毁导致的解绑异常，确保后续标签与窗口引用清理必达。
      }
      try {
        if (!isWebContentsDestroyed(mainWebContents)) {
          mainWebContents.removeListener(
            'zoom-changed',
            onMainWindowZoomChanged,
          );
          mainWebContents.removeListener(
            'before-input-event',
            onMainWindowBeforeInputEvent,
          );
        }
      } catch {
        // 忽略主窗口 WebContents 已销毁导致的解绑异常。
      }
      this.disposeAllTabs();
      if (this.mainWindow === win) {
        this.mainWindow = null;
      }
    });

    if (options.distHtmlPath && win.loadFile) {
      await win.loadFile(options.distHtmlPath);
    } else if (options.appUrl) {
      await win.loadURL(options.appUrl);
    } else {
      throw new Error('createMainWindow requires appUrl or distHtmlPath');
    }
    // Electron/Chromium 在 loadURL/loadFile 提交新源后会重置该源默认缩放，提交后复写显式缩放确保首帧与重开一致。
    if (
      this.hasExplicitRendererZoom &&
      !win.isDestroyed() &&
      !isWebContentsDestroyed(mainWebContents)
    ) {
      mainWebContents.setZoomFactor?.(this.rendererZoomFactor);
    }
    this.resyncAllVisibleTabBounds();
    return win;
  }

  /**
   * 解析当前主窗口渲染进程生效的缩放倍率：
   * - 一旦收到 `setRendererZoomFactor` 显式同步，优先使用缓存倍率（消除 Chromium Mojo 异步同步竞态）；
   * - 尚未显式同步前，优先读取 `mainWindow.webContents.getZoomFactor()`，异常或缺失时回退缓存值（默认 `1`）。
   */
  resolveRendererZoomFactor(): number {
    if (this.hasExplicitRendererZoom) {
      return this.rendererZoomFactor;
    }
    const win = this.getMainWindow();
    if (win && !isWebContentsDestroyed(win.webContents)) {
      const liveZoom = win.webContents.getZoomFactor?.();
      if (
        typeof liveZoom === 'number' &&
        Number.isFinite(liveZoom) &&
        liveZoom > 0
      ) {
        const clamped = clampZoomFactor(liveZoom);
        this.rendererZoomFactor = clamped;
        return clamped;
      }
    }
    return this.rendererZoomFactor;
  }

  /**
   * 更新主进程缓存的渲染进程缩放倍率、同步主窗口 `webContents.setZoomFactor`，
   * 并立即重算所有当前可见 `WebContentsView` 的原生 DIP 边界。
   */
  setRendererZoomFactor(factor: number): number {
    const clamped = clampZoomFactor(factor);
    this.rendererZoomFactor = clamped;
    this.hasExplicitRendererZoom = true;
    const win = this.getMainWindow();
    if (win && !isWebContentsDestroyed(win.webContents)) {
      win.webContents.setZoomFactor?.(clamped);
    }
    this.resyncAllVisibleTabBounds();
    return clamped;
  }

  /** 基于最新缩放倍率立即重算并下发所有 `visible === true` 的 `WebContentsView` 原生 DIP 边界。 */
  resyncAllVisibleTabBounds(): number {
    const zoom = this.resolveRendererZoomFactor();
    let updatedCount = 0;
    for (const tab of this.tabs.values()) {
      if (!tab.visible) continue;
      const dipBounds = scaleCssBoundsToDip(tab.cssBounds, zoom);
      if (dipBounds.width <= 0 || dipBounds.height <= 0) continue;
      tab.bounds = dipBounds;
      tab.view.setBounds(dipBounds);
      updatedCount += 1;
    }
    return updatedCount;
  }

  /** 显示、取消最小化并置顶聚焦主窗口；主窗口存在且未销毁时返回 `true`。 */
  showAndFocusMainWindow(): boolean {
    const win = this.getMainWindow();
    if (!win) return false;
    if (this.platform === 'darwin') {
      void this.runtime.app.dock?.show?.();
    }
    this.runtime.app.focus?.({ steal: true });
    if (win.isMinimized?.()) {
      win.restore?.();
    }
    win.show?.();
    win.focus?.();
    return true;
  }

  /** 动态同步主窗口背景色，防止运行期亮暗切换后缩放窗口闪白。 */
  setMainWindowBackgroundColor(backgroundColor: string): void {
    this.getMainWindow()?.setBackgroundColor?.(backgroundColor);
  }

  /** 更新主窗口原生标题栏/任务栏标题文本。 */
  setMainWindowTitle(title: string): void {
    this.getMainWindow()?.setTitle?.(title);
  }

  /** 返回当前主窗口实例（未创建或已销毁时返回 null）。 */
  getMainWindow(): ElectronBrowserWindow | null {
    if (!this.mainWindow || this.mainWindow.isDestroyed()) {
      return null;
    }
    return this.mainWindow;
  }

  private isQuittingOrDisposed(startEpoch: number): boolean {
    return this.quitting || this.disposeEpoch !== startEpoch;
  }

  private isQuittingNow(): boolean {
    return this.quitting;
  }

  /** 串行化同一 `browserTabId` 的异步池获取/建页/切分区操作，杜绝并发竞态导致的视图覆盖与泄漏。 */
  private serializeTabOp<T>(
    browserTabId: string,
    fn: () => Promise<T>,
  ): Promise<T> {
    const prev = this.tabOpQueues.get(browserTabId) ?? Promise.resolve();
    const next = prev.catch(() => undefined).then(fn);
    const settled = next.then(
      () => undefined,
      () => undefined,
    );
    this.tabOpQueues.set(browserTabId, settled);
    void settled.finally(() => {
      if (this.tabOpQueues.get(browserTabId) === settled) {
        this.tabOpQueues.delete(browserTabId);
      }
    });
    return next;
  }

  /** 创建或复用一个按 Profile 分区隔离的 `WebContentsView` 标签页。 */
  async createTab(options?: {
    browserTabId?: string;
    profileId?: string;
    url?: string;
    bounds?: BrowserTabBoundsInput;
    allowedLocalRoot?: string;
  }): Promise<BrowserTabSnapshot> {
    const browserTabId =
      options?.browserTabId?.trim() || generateBrowserTabId();
    if (!browserTabId.startsWith('btab_')) {
      throw new Error(
        `browser_tab_id must start with "btab_", got "${browserTabId}"`,
      );
    }

    const normalizedLocalRoot = options?.allowedLocalRoot?.trim()
      ? normalizeAllowedLocalRoot(
          options.allowedLocalRoot,
          this.homeDirectory,
          this.pathGuardOptions(),
        )
      : null;

    if (this.quitting) {
      throw new Error('WindowManager is quitting');
    }
    const startEpoch = this.disposeEpoch;

    return await this.serializeTabOp(browserTabId, async () => {
      if (this.isQuittingOrDisposed(startEpoch)) {
        throw new Error(
          this.quitting
            ? 'WindowManager is quitting'
            : 'WindowManager was disposed while creating tab',
        );
      }

      const existing = this.tabs.get(browserTabId);
      if (existing) {
        this.touchTab(existing);
        if (normalizedLocalRoot) {
          existing.allowedLocalRoot = normalizedLocalRoot;
        }
        if (options?.bounds) {
          this.setTabBounds(browserTabId, options.bounds);
        }
        if (options?.url) {
          const effectiveRoot =
            normalizedLocalRoot ?? existing.allowedLocalRoot;
          const nextUrl = validateBrowserNavigationUrl(options.url, {
            allowedLocalRoot: effectiveRoot,
            homeDirectory: this.homeDirectory,
            ...this.pathGuardOptions(),
          });
          const currentUrl =
            normalizeTabUrl(getWebContentsSafe(existing.view)?.getURL()) ||
            normalizeTabUrl(existing.lastUrl);
          if (nextUrl !== currentUrl) {
            await this.navigate(
              browserTabId,
              nextUrl,
              effectiveRoot ?? undefined,
            );
          }
        }
        return this.snapshotTab(existing);
      }

      const { profileId, partitionKey } = buildProfilePartitionKey(
        options?.profileId ?? DEFAULT_PROFILE_ID,
      );
      const rawInitialUrl = options?.url?.trim() ?? '';
      const targetUrl = rawInitialUrl
        ? validateBrowserNavigationUrl(rawInitialUrl, {
            allowedLocalRoot: normalizedLocalRoot,
            homeDirectory: this.homeDirectory,
            ...this.pathGuardOptions(),
          })
        : '';
      const session = this.runtime.session.fromPartition(partitionKey);
      this.ensurePartitionFileGuard(partitionKey, session);
      const { view, needsHistoryTrim } = await this.webContentsPool.acquire(
        partitionKey,
        session,
      );

      // await 期间若进入退出/清场或同 ID 已被创建，立即安全销毁多余视图绝不泄漏
      if (this.isQuittingOrDisposed(startEpoch)) {
        disposeWebContentsView(view);
        throw new Error('WindowManager was disposed while creating tab');
      }
      const racedExisting = this.tabs.get(browserTabId);
      if (racedExisting) {
        disposeWebContentsView(view);
        return this.snapshotTab(racedExisting);
      }

      const acquiredWc = getWebContentsSafe(view);
      if (!acquiredWc || isWebContentsDestroyed(acquiredWc)) {
        disposeWebContentsView(view);
        throw new Error('Acquired WebContentsView is already destroyed');
      }
      const lease = new ElectronDebuggerLease(acquiredWc);
      const initialLiveUrl = acquiredWc.getURL();
      const shouldTrimBlankHistory = Boolean(
        needsHistoryTrim ||
        (initialLiveUrl && isInternalBlankUrl(initialLiveUrl)),
      );

      const managed: ManagedBrowserTab = {
        browserTabId,
        profileId,
        partitionKey,
        view,
        lease,
        attachedToWindow: false,
        visible: false,
        cssBounds: { x: 0, y: 0, width: 0, height: 0 },
        bounds: { x: 0, y: 0, width: 0, height: 0 },
        lastUrl: targetUrl,
        faviconUrl: '',
        isLoading: false,
        loadError: null,
        inspectMode: false,
        inspectNonce: null,
        pinNonce: null,
        syncedComments: [],
        commentLabels: undefined,
        pendingFocusCommentId: null,
        allowedLocalRoot: normalizedLocalRoot,
        lastAccessedSeq: ++this.accessSeq,
        clearHistoryOnFirstNav: shouldTrimBlankHistory,
        activeLoadPromise: null,
        needsFirstPaintSync: Boolean(targetUrl),
        pendingWaitCleanups: new Set(),
        lastAgentAction: null,
        detachWebContentsListeners: () => undefined,
      };
      this.tabs.set(browserTabId, managed);
      this.configureWebContents(managed);

      if (options?.bounds) {
        this.setTabBounds(browserTabId, options.bounds);
      } else {
        this.evictExcessHiddenTabs(browserTabId);
      }

      if (targetUrl) {
        await this.loadUrlSafe(managed, targetUrl);
      }
      return this.snapshotTab(managed);
    });
  }

  /**
   * 同步渲染器上报的 `WebContentsView` CSS 布局位置与可见态，并按当前主窗口 `zoomFactor` 边对齐换算为主窗口原生 DIP 坐标：
   * - 分别保存原始 `cssBounds` 与换算后的 DIP `bounds`，以便运行期字号缩放变更时直接无损重排；
   * - 不可见或宽/高 `<= 0` 时立即将两份坐标与原生视图归零并从窗口摘除，杜绝旧坐标滞留覆盖对话区；
   * - 可见态在挂载前后显式应用最新 DIP 矩形，避免 macOS 重新挂载时闪现旧坐标帧。
   */
  setTabBounds(
    browserTabId: string,
    boundsInput: BrowserTabBoundsInput,
  ): BrowserTabSnapshot {
    const tab = this.requireTab(browserTabId);
    const cssBounds: ElectronRectangle = {
      x: Number.isFinite(boundsInput.x) ? Math.max(0, boundsInput.x) : 0,
      y: Number.isFinite(boundsInput.y) ? Math.max(0, boundsInput.y) : 0,
      width: Number.isFinite(boundsInput.width)
        ? Math.max(0, boundsInput.width)
        : 0,
      height: Number.isFinite(boundsInput.height)
        ? Math.max(0, boundsInput.height)
        : 0,
    };
    const zoom = this.resolveRendererZoomFactor();
    const dipBounds = scaleCssBoundsToDip(cssBounds, zoom);
    const rawVisible: unknown = boundsInput.visible;
    const shouldShow =
      Boolean(rawVisible) &&
      cssBounds.width > 0 &&
      cssBounds.height > 0 &&
      dipBounds.width > 0 &&
      dipBounds.height > 0;
    const zeroBounds: ElectronRectangle = { x: 0, y: 0, width: 0, height: 0 };
    const effectiveBounds: ElectronRectangle = shouldShow
      ? dipBounds
      : zeroBounds;
    tab.cssBounds = shouldShow ? cssBounds : zeroBounds;
    tab.bounds = effectiveBounds;
    tab.visible = shouldShow;
    if (shouldShow) {
      this.touchTab(tab);
    }

    const mainWindow = this.getMainWindow();
    if (shouldShow) {
      tab.view.setBounds(effectiveBounds);
      tab.view.setVisible?.(true);
      if (mainWindow && !tab.attachedToWindow) {
        mainWindow.contentView.addChildView(tab.view);
        tab.attachedToWindow = true;
      }
      // 挂载后再次同步 bounds，消除 macOS NSView 首次挂载时的旧 frame 偏移
      tab.view.setBounds(effectiveBounds);
    } else {
      tab.view.setVisible?.(false);
      tab.view.setBounds(effectiveBounds);
      if (mainWindow && tab.attachedToWindow) {
        mainWindow.contentView.removeChildView(tab.view);
        tab.attachedToWindow = false;
      }
      this.evictExcessHiddenTabs(browserTabId);
    }
    return this.snapshotTab(tab);
  }

  /** 导航指定标签页至目标 `http(s)` 或受控工作区 `file://` URL（自动忽略重定向引发的 `ERR_ABORTED`）。 */
  async navigate(
    browserTabId: string,
    rawUrl: string,
    allowedLocalRoot?: string,
  ): Promise<BrowserTabSnapshot> {
    const tab = this.requireTab(browserTabId);
    this.touchTab(tab);
    const normalizedRoot = allowedLocalRoot?.trim()
      ? normalizeAllowedLocalRoot(
          allowedLocalRoot,
          this.homeDirectory,
          this.pathGuardOptions(),
        )
      : tab.allowedLocalRoot;
    const validUrl = validateBrowserNavigationUrl(rawUrl, {
      allowedLocalRoot: normalizedRoot,
      homeDirectory: this.homeDirectory,
      ...this.pathGuardOptions(),
    });
    if (normalizedRoot) {
      tab.allowedLocalRoot = normalizedRoot;
    }
    tab.lastUrl = validUrl;
    tab.loadError = null;
    await this.loadUrlSafe(tab, validUrl);
    return this.snapshotTab(tab);
  }

  /** 执行前进或后退导航。 */
  navigateHistory(
    browserTabId: string,
    direction: 'back' | 'forward',
  ): BrowserTabSnapshot {
    const tab = this.requireTab(browserTabId);
    const wc = tab.view.webContents;
    tab.loadError = null;
    if (direction === 'back') {
      if (wc.navigationHistory?.canGoBack()) {
        wc.navigationHistory.goBack();
      } else if (wc.canGoBack?.()) {
        wc.goBack?.();
      }
    } else {
      if (wc.navigationHistory?.canGoForward()) {
        wc.navigationHistory.goForward();
      } else if (wc.canGoForward?.()) {
        wc.goForward?.();
      }
    }
    const snap = this.snapshotTab(tab);
    this.emitTabUpdated(tab);
    return snap;
  }

  /** 刷新指定标签页。 */
  reload(browserTabId: string): BrowserTabSnapshot {
    const tab = this.requireTab(browserTabId);
    tab.loadError = null;
    tab.view.webContents.reload();
    return this.snapshotTab(tab);
  }

  /** 停止正在加载的指定标签页。 */
  stopLoading(browserTabId: string): BrowserTabSnapshot {
    const tab = this.requireTab(browserTabId);
    tab.view.webContents.stop();
    tab.isLoading = false;
    this.emitTabUpdated(tab);
    return this.snapshotTab(tab);
  }

  /** 切换指定标签页的 Chrome DevTools 开关。 */
  toggleDevTools(
    browserTabId: string,
    forceOpen?: boolean,
  ): BrowserTabSnapshot {
    const tab = this.requireTab(browserTabId);
    const wc = tab.view.webContents;
    const nextOpen =
      forceOpen !== undefined ? forceOpen : !wc.isDevToolsOpened();
    if (nextOpen) {
      wc.openDevTools({ mode: 'detach' });
    } else {
      wc.closeDevTools();
    }
    this.emitTabUpdated(tab);
    return this.snapshotTab(tab);
  }

  /**
   * 切换标签页的隔离 Profile：先在目标 `persist:ello-profile-<profileId>` 分区获取新 `WebContentsView`，
   * 校验标签页未被销毁且未进入退出态后再原子替换并仅释放一次旧视图，彻底消除并发竞态与视图泄漏。
   */
  async switchProfile(
    browserTabId: string,
    nextProfileId: string,
  ): Promise<BrowserTabSnapshot> {
    if (this.quitting) {
      throw new Error('WindowManager is quitting');
    }
    const startEpoch = this.disposeEpoch;

    return await this.serializeTabOp(browserTabId, async () => {
      if (this.isQuittingOrDisposed(startEpoch)) {
        throw new Error(
          this.quitting
            ? 'WindowManager is quitting'
            : 'WindowManager was disposed while switching profile',
        );
      }

      const existing = this.requireTab(browserTabId);
      const { profileId, partitionKey } =
        buildProfilePartitionKey(nextProfileId);
      if (existing.profileId === profileId) {
        return this.snapshotTab(existing);
      }

      const initialUrl =
        normalizeTabUrl(getWebContentsSafe(existing.view)?.getURL()) ||
        normalizeTabUrl(existing.lastUrl);
      if (initialUrl.trim()) {
        validateBrowserNavigationUrl(initialUrl, {
          allowedLocalRoot: existing.allowedLocalRoot,
          homeDirectory: this.homeDirectory,
          ...this.pathGuardOptions(),
        });
      }

      const session = this.runtime.session.fromPartition(partitionKey);
      this.ensurePartitionFileGuard(partitionKey, session);
      const { view: nextView, needsHistoryTrim } =
        await this.webContentsPool.acquire(partitionKey, session);

      // await 期间若标签被 destroyTab 或进入退出/清场，立即销毁新视图绝不泄漏或误操作旧视图
      if (
        this.isQuittingOrDisposed(startEpoch) ||
        this.tabs.get(browserTabId) !== existing
      ) {
        disposeWebContentsView(nextView);
        if (this.isQuittingOrDisposed(startEpoch)) {
          throw new Error(
            this.quitting
              ? 'WindowManager is quitting'
              : 'WindowManager was disposed while switching profile',
          );
        }
        throw new Error(`Unknown browser_tab_id: "${browserTabId}"`);
      }

      const nextWc = getWebContentsSafe(nextView);
      if (!nextWc || isWebContentsDestroyed(nextWc)) {
        disposeWebContentsView(nextView);
        throw new Error('Acquired WebContentsView is already destroyed');
      }

      const preservedUrl =
        normalizeTabUrl(getWebContentsSafe(existing.view)?.getURL()) ||
        normalizeTabUrl(existing.lastUrl);
      const preservedBounds: BrowserTabBoundsInput = {
        ...existing.cssBounds,
        visible: existing.visible,
      };
      const oldPartitionKey = existing.partitionKey;
      const oldView = existing.view;
      const oldLease = existing.lease;
      const oldAttached = existing.attachedToWindow;
      const oldDetach = existing.detachWebContentsListeners;
      existing.detachWebContentsListeners = () => undefined;
      this.cancelTabPendingWaits(existing);

      const nextLease = new ElectronDebuggerLease(nextWc);
      const nextLiveUrl = nextWc.getURL();
      const shouldTrimBlankHistory = Boolean(
        needsHistoryTrim || (nextLiveUrl && isInternalBlankUrl(nextLiveUrl)),
      );

      // 先原子切换 tab 引用，再仅释放一次旧视图
      existing.profileId = profileId;
      existing.partitionKey = partitionKey;
      existing.view = nextView;
      existing.lease = nextLease;
      existing.attachedToWindow = false;
      existing.isLoading = false;
      existing.loadError = null;
      existing.inspectMode = false;
      existing.inspectNonce = null;
      existing.pinNonce = null;
      existing.faviconUrl = '';
      existing.clearHistoryOnFirstNav = shouldTrimBlankHistory;
      existing.activeLoadPromise = null;
      existing.needsFirstPaintSync = Boolean(preservedUrl.trim());

      try {
        oldDetach();
      } catch {
        // 忽略旧监听解绑异常
      }
      oldLease.forceDetach();
      const mainWindow = this.getMainWindow();
      if (mainWindow && oldAttached) {
        mainWindow.contentView.removeChildView(oldView);
      }
      if (!this.isQuittingNow()) {
        void this.webContentsPool.release(oldPartitionKey, oldView);
      } else {
        disposeWebContentsView(oldView);
      }

      this.configureWebContents(existing);
      this.setTabBounds(browserTabId, preservedBounds);
      if (preservedUrl.trim()) {
        const validUrl = validateBrowserNavigationUrl(preservedUrl, {
          allowedLocalRoot: existing.allowedLocalRoot,
          homeDirectory: this.homeDirectory,
          ...this.pathGuardOptions(),
        });
        existing.lastUrl = validUrl;
        await this.loadUrlSafe(existing, validUrl);
      } else {
        existing.lastUrl = '';
      }
      if (this.tabs.get(browserTabId) === existing) {
        this.emitTabUpdated(existing);
      }
      return this.snapshotTab(existing);
    });
  }

  private cancelTabPendingWaits(tab: ManagedBrowserTab): void {
    const cleanups = [...tab.pendingWaitCleanups];
    tab.pendingWaitCleanups.clear();
    for (const cleanup of cleanups) {
      try {
        cleanup();
      } catch {
        // 忽略单个等待取消钩子异常，确保其余监听器与定时器均被释放
      }
    }
  }

  /**
   * 等待受管标签页的在途初始主文档导航（`activeLoadPromise` 及 `isLoadingMainFrame`/`isLoading`）
   * 全部落地，受 `timeoutMs` 上限保护；返回是否经历了刚完成的加载/首帧待同步窗口。
   */
  private async waitForTabLoadSettled(
    tab: ManagedBrowserTab,
    timeoutMs: number,
  ): Promise<boolean> {
    const deadline = Date.now() + Math.max(0, timeoutMs);
    let shouldVerifyFirstPaint = tab.needsFirstPaintSync;

    const inFlightLoad = tab.activeLoadPromise;
    if (inFlightLoad) {
      shouldVerifyFirstPaint = true;
      const remaining = Math.max(0, deadline - Date.now());
      if (remaining > 0) {
        await new Promise<void>((resolve) => {
          let settled = false;
          let timer: ReturnType<typeof setTimeout> | null = null;
          const finish = () => {
            if (settled) return;
            settled = true;
            if (timer !== null) {
              clearTimeout(timer);
              timer = null;
            }
            tab.pendingWaitCleanups.delete(finish);
            resolve();
          };
          tab.pendingWaitCleanups.add(finish);
          timer = setTimeout(finish, remaining);
          void inFlightLoad.then(finish, finish);
        });
      }
    }

    const wc = getWebContentsSafe(tab.view);
    if (!wc || isWebContentsDestroyed(wc)) {
      return shouldVerifyFirstPaint;
    }

    const remainingAfterActive = Math.max(0, deadline - Date.now());
    if (
      (tab.isLoading || isWebContentsLoading(wc)) &&
      remainingAfterActive > 0
    ) {
      shouldVerifyFirstPaint = true;
      await waitForWebContentsLoadSettle(wc, {
        timeoutMs: remainingAfterActive,
        isStillLoading: () => tab.isLoading || isWebContentsLoading(wc),
        pendingWaitCleanups: tab.pendingWaitCleanups,
      });
    }

    return shouldVerifyFirstPaint;
  }

  private async captureTabPngWithFallback(
    tab: ManagedBrowserTab,
    clipped: ElectronRectangle | undefined,
    timeoutMs: number = DEFAULT_CAPTURE_LOAD_WAIT_TIMEOUT_MS,
  ): Promise<{ png: Buffer; width: number; height: number }> {
    const effectiveTimeoutMs =
      Number.isFinite(timeoutMs) && timeoutMs > 0
        ? Math.floor(timeoutMs)
        : DEFAULT_CAPTURE_LOAD_WAIT_TIMEOUT_MS;
    const deadline = Date.now() + effectiveTimeoutMs;

    const shouldVerifyFirstPaint = await this.waitForTabLoadSettled(
      tab,
      Math.max(0, deadline - Date.now()),
    );

    const assertTabStillActive = (): ElectronWebContents => {
      if (this.tabs.get(tab.browserTabId) !== tab) {
        throw new Error(
          `Browser tab "${tab.browserTabId}" was closed during capture`,
        );
      }
      const currentWc = getWebContentsSafe(tab.view);
      if (!currentWc || isWebContentsDestroyed(currentWc)) {
        throw new Error('Target WebContents has been destroyed');
      }
      return currentWc;
    };

    const wc = assertTabStillActive();

    const fallbackWidth = clipped?.width ?? tab.bounds.width;
    const fallbackHeight = clipped?.height ?? tab.bounds.height;
    const isVisibleAttached =
      tab.attachedToWindow &&
      tab.visible &&
      tab.bounds.width > 0 &&
      tab.bounds.height > 0;

    // 对已挂载可见视图执行超时保护的双 requestAnimationFrame，确保渲染进程完成首帧光栅化合成后再截图。
    // 未挂载或隐藏视图上 Chromium 会节流挂起 rAF，跳过 rAF 直接交由下方 CDP 视口截图驱动 BeginMainFrame。
    if (isVisibleAttached) {
      await waitForWebContentsFirstPaint(wc, {
        timeoutMs: Math.min(
          FIRST_PAINT_RAF_TIMEOUT_MS,
          Math.max(0, deadline - Date.now()),
        ),
        pendingWaitCleanups: tab.pendingWaitCleanups,
      });
      assertTabStillActive();
    }

    if (wc.capturePage) {
      const captureNativeOnce = async (): Promise<{
        png: Buffer;
        width: number;
        height: number;
      }> => {
        const currentWc = assertTabStillActive();
        if (!currentWc.capturePage) {
          throw new Error('capturePage is unavailable on this WebContents');
        }
        const image = clipped
          ? await currentWc.capturePage(clipped)
          : await currentWc.capturePage();
        const png = image.toPNG();
        const size = image.getSize?.();
        const parsedDims = parsePngDimensions(png);
        const width = size?.width ?? parsedDims?.width ?? fallbackWidth;
        const height = size?.height ?? parsedDims?.height ?? fallbackHeight;
        // 隐藏或尚未挂载到窗口的 WebContentsView 可能返回 0x0 空图像，触发 CDP 兜底截图。
        if (
          png.length > 0 &&
          (size === undefined || (width > 0 && height > 0))
        ) {
          return { png, width, height };
        }
        throw new Error('capturePage returned empty image');
      };

      try {
        let captured = await captureNativeOnce();
        // 刚完成初始加载时若首次捕获仍命中极小纯色未就绪合成帧（如 ~4KB 纯暗缓冲帧），短间隔重采一次兜底。
        if (shouldVerifyFirstPaint && isLikelyUnpaintedSolidPng(captured.png)) {
          const retryDelay = Math.min(
            UNPAINTED_FRAME_RETRY_DELAY_MS,
            Math.max(0, deadline - Date.now()),
          );
          if (retryDelay > 0) {
            await sleepCancellable(retryDelay, tab.pendingWaitCleanups);
          }
          if (isVisibleAttached && !isWebContentsDestroyed(wc)) {
            await waitForWebContentsFirstPaint(wc, {
              timeoutMs: Math.min(400, Math.max(0, deadline - Date.now())),
              pendingWaitCleanups: tab.pendingWaitCleanups,
            });
          }
          try {
            captured = await captureNativeOnce();
          } catch {
            // 重采异常时保留首次有效截图结果，不降级报错
          }
        }
        tab.needsFirstPaintSync = false;
        return captured;
      } catch (captureErr) {
        // 若标签页在等待或截图期间已被关闭/销毁，直接向外抛错，绝不复用已归还预热池的视图执行 CDP 截图。
        if (
          this.tabs.get(tab.browserTabId) !== tab ||
          isWebContentsDestroyed(getWebContentsSafe(tab.view))
        ) {
          throw captureErr;
        }
        // macOS 锁屏/后台 Space 或未挂载视图下 `capturePage` 不可用时，临时租用 CDP 降级到 Page.captureScreenshot 保障零中断。
        // 未挂载且无有效布局尺寸的 WebContentsView 必须先临时设置设备视口度量，否则 Chromium 不会触发 BeginMainFrame 导致截图挂起。
        const needsOffscreenMetrics = !isVisibleAttached;
        const captureViewportWidth =
          clipped && clipped.width > 0
            ? clipped.width
            : tab.bounds.width > 0
              ? tab.bounds.width
              : DEFAULT_OFFSCREEN_CAPTURE_WIDTH;
        const captureViewportHeight =
          clipped && clipped.height > 0
            ? clipped.height
            : tab.bounds.height > 0
              ? tab.bounds.height
              : DEFAULT_OFFSCREEN_CAPTURE_HEIGHT;

        const consumerId = `screenshot-${randomBytes(4).toString('hex')}`;
        let acquired = false;
        let appliedMetricsOverride = false;
        try {
          tab.lease.acquire(consumerId);
          acquired = true;
          if (needsOffscreenMetrics) {
            await tab.lease.sendCommand('Emulation.setDeviceMetricsOverride', {
              width: captureViewportWidth,
              height: captureViewportHeight,
              deviceScaleFactor: 1,
              mobile: false,
            });
            appliedMetricsOverride = true;
          }
          const cdpParams: Record<string, unknown> = {
            format: 'png',
            ...(clipped
              ? {
                  clip: {
                    x: clipped.x,
                    y: clipped.y,
                    width: clipped.width,
                    height: clipped.height,
                    scale: 1,
                  },
                }
              : {}),
          };
          const res = (await tab.lease.sendCommand(
            'Page.captureScreenshot',
            cdpParams,
          )) as { data?: unknown } | null;

          if (res && typeof res.data === 'string' && res.data.length > 0) {
            let png = Buffer.from(res.data, 'base64');
            if (shouldVerifyFirstPaint && isLikelyUnpaintedSolidPng(png)) {
              const retryDelay = Math.min(
                UNPAINTED_FRAME_RETRY_DELAY_MS,
                Math.max(0, deadline - Date.now()),
              );
              if (retryDelay > 0) {
                await sleepCancellable(retryDelay, tab.pendingWaitCleanups);
              }
              const retryRes = (await tab.lease
                .sendCommand('Page.captureScreenshot', cdpParams)
                .catch(() => null)) as { data?: unknown } | null;
              if (
                retryRes &&
                typeof retryRes.data === 'string' &&
                retryRes.data.length > 0
              ) {
                png = Buffer.from(retryRes.data, 'base64');
              }
            }
            const parsedDims = parsePngDimensions(png);
            tab.needsFirstPaintSync = false;
            return {
              png,
              width:
                parsedDims?.width ??
                (fallbackWidth > 0 ? fallbackWidth : captureViewportWidth),
              height:
                parsedDims?.height ??
                (fallbackHeight > 0 ? fallbackHeight : captureViewportHeight),
            };
          }
        } catch {
          // CDP 兜底失败时落回原始 captureErr，确保调用方拿到明确错误原因
        } finally {
          if (appliedMetricsOverride && !isWebContentsDestroyed(wc)) {
            await tab.lease
              .sendCommand('Emulation.clearDeviceMetricsOverride')
              .catch(() => undefined);
          }
          if (acquired) {
            tab.lease.release(consumerId);
          }
        }
        throw captureErr;
      }
    }
    throw new Error('capturePage is unavailable on this WebContents');
  }

  /** 截取指定标签页原生 `WebContentsView` 的 PNG 原始字节（可选安全裁剪矩形与超时上限）。 */
  async captureTabScreenshot(
    browserTabId: string,
    rect?: ElectronRectangle,
    options?: { timeoutMs?: number },
  ): Promise<Buffer> {
    const tab = this.requireTab(browserTabId);
    const clipped = rect
      ? (await this.loadInspectScriptModule()).clampCaptureRect(
          rect,
          tab.bounds,
          0,
        )
      : undefined;
    const { png } = await this.captureTabPngWithFallback(
      tab,
      clipped,
      options?.timeoutMs,
    );
    return png;
  }

  /** 截取指定标签页原生 `WebContentsView` 并返回结构化 `dataUrl`、尺寸与页面元数据。 */
  async captureTabScreenshotResult(
    browserTabId: string,
    rect?: ElectronRectangle,
    options?: { timeoutMs?: number },
  ): Promise<BrowserScreenshotResult> {
    const tab = this.requireTab(browserTabId);
    const clipped = rect
      ? (await this.loadInspectScriptModule()).clampCaptureRect(
          rect,
          tab.bounds,
          0,
        )
      : undefined;
    const { png, width, height } = await this.captureTabPngWithFallback(
      tab,
      clipped,
      options?.timeoutMs,
    );
    const wc = getWebContentsSafe(tab.view);
    return {
      dataUrl: `data:image/png;base64,${png.toString('base64')}`,
      width,
      height,
      url: normalizeTabUrl(wc?.getURL()) || normalizeTabUrl(tab.lastUrl),
      title: wc?.getTitle() ?? '',
    };
  }

  /**
   * 轻量瞬时捕获指定标签页当前已合成帧作为静态冻结帧（供侧栏推开等过渡动画期间覆盖 `<img>` 槽并临时隐藏原生视图）：
   * - 严禁等待 `did-finish-load`、`did-stop-loading`、双 `rAF` 或触发 CDP 兜底；
   * - 附加短超时兜底（默认 200ms）与 `isDestroyed` / 标签关闭守卫；
   * - 任何缺失、已销毁、空帧、超时或异常情况均安全降级返回 `null`，绝不抛错打断过渡动画。
   */
  async captureTabFreezeFrame(
    browserTabId: string,
    options?: { timeoutMs?: number },
  ): Promise<BrowserCaptureFreezeFrameResult | null> {
    if (typeof browserTabId !== 'string') {
      return null;
    }
    const cleanTabId = browserTabId.trim();
    if (!cleanTabId) {
      return null;
    }
    const tab = this.tabs.get(cleanTabId);
    if (!tab) {
      return null;
    }
    const wc = getWebContentsSafe(tab.view);
    if (
      !wc ||
      isWebContentsDestroyed(wc) ||
      wc.isCrashed?.() ||
      typeof wc.capturePage !== 'function'
    ) {
      return null;
    }

    const rawTimeout = options?.timeoutMs;
    const timeoutMs =
      typeof rawTimeout === 'number' &&
      Number.isFinite(rawTimeout) &&
      rawTimeout > 0
        ? Math.floor(rawTimeout)
        : DEFAULT_FREEZE_FRAME_CAPTURE_TIMEOUT_MS;

    try {
      const image = await new Promise<Awaited<
        ReturnType<NonNullable<ElectronWebContents['capturePage']>>
      > | null>((resolve) => {
        let settled = false;
        let timer: ReturnType<typeof setTimeout> | null = null;

        const finish = (
          value: Awaited<
            ReturnType<NonNullable<ElectronWebContents['capturePage']>>
          > | null,
        ) => {
          if (settled) return;
          settled = true;
          if (timer !== null) {
            clearTimeout(timer);
            timer = null;
          }
          tab.pendingWaitCleanups.delete(cancel);
          resolve(value);
        };

        const cancel = () => {
          finish(null);
        };

        tab.pendingWaitCleanups.add(cancel);
        timer = setTimeout(cancel, timeoutMs);

        try {
          void Promise.resolve(wc.capturePage?.()).then(
            (captured) => {
              finish(captured ?? null);
            },
            () => {
              finish(null);
            },
          );
        } catch {
          finish(null);
        }
      });

      if (
        !image ||
        this.tabs.get(cleanTabId) !== tab ||
        isWebContentsDestroyed(wc) ||
        image.isEmpty?.()
      ) {
        return null;
      }

      const size = image.getSize?.();
      if (size !== undefined && (size.width <= 0 || size.height <= 0)) {
        return null;
      }

      let dataUrl: string | null = null;
      let parsedDims: { width: number; height: number } | null = null;
      if (typeof image.toJPEG === 'function') {
        const jpeg = image.toJPEG(FREEZE_FRAME_JPEG_QUALITY);
        if (jpeg.length > 0) {
          dataUrl = `data:image/jpeg;base64,${jpeg.toString('base64')}`;
        }
      }
      if (!dataUrl) {
        const png = image.toPNG();
        if (png.length === 0) {
          return null;
        }
        parsedDims = parsePngDimensions(png);
        dataUrl = `data:image/png;base64,${png.toString('base64')}`;
      }

      const width = size?.width ?? parsedDims?.width ?? tab.bounds.width;
      const height = size?.height ?? parsedDims?.height ?? tab.bounds.height;
      if (
        !Number.isFinite(width) ||
        !Number.isFinite(height) ||
        width <= 0 ||
        height <= 0
      ) {
        return null;
      }

      return { dataUrl, width, height };
    } catch {
      return null;
    }
  }

  /**
   * 开关指定标签页的元素拾取模式（Closed Shadow DOM + 一次性随机 Nonce + 原地锚定批注浮窗，零页面污染）。
   */
  async setInspectMode(
    browserTabId: string,
    enabled: boolean,
    labels?: InspectUiLabels,
  ): Promise<BrowserTabSnapshot> {
    const tab = this.requireTab(browserTabId);
    const wc = tab.view.webContents;
    const inspectMod = await this.loadInspectScriptModule();
    if (enabled) {
      const nonce = inspectMod.generateInspectNonce();
      tab.inspectMode = true;
      tab.inspectNonce = nonce;
      if (wc.executeJavaScript && !wc.isDestroyed()) {
        await wc.executeJavaScript(
          inspectMod.buildEnableInspectScript(nonce, labels),
          true,
        );
      }
    } else {
      const prevNonce = tab.inspectNonce;
      tab.inspectMode = false;
      tab.inspectNonce = null;
      if (wc.executeJavaScript && !wc.isDestroyed()) {
        await wc
          .executeJavaScript(
            inspectMod.buildDisableInspectScript(prevNonce),
            true,
          )
          .catch(() => undefined);
      }
    }
    this.emitTabUpdated(tab);
    return this.snapshotTab(tab);
  }

  /**
   * 同步当前会话的全部网页元素批注至目标标签页：仅在当前页面 URL 匹配时注入右侧边缘 Pin 图标，
   * 并在后续导航/刷新后自动重同步，避免残留幽灵图标。
   */
  async syncCommentPins(
    browserTabId: string,
    comments: readonly BrowserSyncedCommentPin[],
    labels?: InspectUiLabels,
  ): Promise<{ syncedCount: number }> {
    const tab = this.requireTab(browserTabId);
    tab.syncedComments = comments.map((item) => ({
      id: item.id,
      url: item.url,
      cssSelector: item.cssSelector,
      comment: item.comment,
      rect: item.rect ? { ...item.rect } : undefined,
    }));
    if (labels) {
      tab.commentLabels = labels;
    }
    if (
      tab.pendingFocusCommentId &&
      !tab.syncedComments.some((c) => c.id === tab.pendingFocusCommentId)
    ) {
      tab.pendingFocusCommentId = null;
    }
    const { syncedCount } = await this.refreshCommentPins(tab);
    return { syncedCount };
  }

  /**
   * 聚焦并展开指定批注在页面右侧边缘的蓝色发光 Pin 及原地编辑浮窗（`Delete / Cancel / Save Comment`）。
   * 若页面正在跳转中，自动排队至 `did-finish-load` 后立即弹出。
   */
  async focusCommentPin(
    browserTabId: string,
    commentId: string,
    labels?: InspectUiLabels,
  ): Promise<{ focused: boolean }> {
    const tab = this.requireTab(browserTabId);
    if (labels) {
      tab.commentLabels = labels;
    }
    tab.pendingFocusCommentId = commentId;
    const { focused } = await this.refreshCommentPins(tab);
    return { focused };
  }

  private async refreshCommentPins(
    tab: ManagedBrowserTab,
  ): Promise<{ syncedCount: number; focused: boolean }> {
    const wc = getWebContentsSafe(tab.view);
    if (!wc || !wc.executeJavaScript || isWebContentsDestroyed(wc)) {
      return { syncedCount: 0, focused: false };
    }
    // 常规页面导航若无任何批注且无活跃 pinNonce，直接早退避免触发懒加载 inspect-script
    if (tab.syncedComments.length === 0 && !tab.pinNonce) {
      return { syncedCount: 0, focused: false };
    }

    const inspectMod = await this.loadInspectScriptModule();
    const currentUrl =
      normalizeTabUrl(wc.getURL()) || normalizeTabUrl(tab.lastUrl);
    const currentKey = inspectMod.normalizeCommentPageKey(currentUrl);
    const matching = tab.syncedComments.filter(
      (item) => inspectMod.normalizeCommentPageKey(item.url) === currentKey,
    );

    if (matching.length === 0) {
      if (tab.pinNonce) {
        const prevPinNonce = tab.pinNonce;
        tab.pinNonce = null;
        await wc
          .executeJavaScript(
            inspectMod.buildClearPinsScript(prevPinNonce),
            false,
          )
          .catch(() => undefined);
      }
      return { syncedCount: 0, focused: false };
    }

    if (!tab.pinNonce) {
      tab.pinNonce = inspectMod.generateInspectNonce();
    }
    const focusMatch =
      tab.pendingFocusCommentId &&
      matching.some((item) => item.id === tab.pendingFocusCommentId) &&
      !tab.isLoading
        ? tab.pendingFocusCommentId
        : null;

    await wc
      .executeJavaScript(
        inspectMod.buildSyncPinsScript(
          tab.pinNonce,
          matching,
          focusMatch,
          tab.commentLabels,
        ),
        Boolean(focusMatch),
      )
      .catch(() => undefined);

    if (focusMatch) {
      tab.pendingFocusCommentId = null;
    }
    return { syncedCount: matching.length, focused: Boolean(focusMatch) };
  }

  /** 关闭单个标签页：正常运行时将视图重置并归还预热池（超出上限则销毁），退出时彻底销毁。 */
  destroyTab(browserTabId: string): boolean {
    const tab = this.tabs.get(browserTabId);
    if (!tab) return false;
    this.cancelPendingDownloadsForTab(browserTabId);
    this.tabDownloadObservers.delete(browserTabId);
    this.tabWindowOpenObservers.delete(browserTabId);
    this.tabs.delete(browserTabId);
    this.releaseOrDestroyTabViewOnly(tab, !this.quitting);
    for (const cb of this.onTabClosedCallbacks) {
      cb(browserTabId);
    }
    return true;
  }

  /** 清理全部托管的 `WebContentsView` 标签页、租约与预热隐藏池（退出/关窗时调用）。 */
  disposeAllTabs(): void {
    this.disposeEpoch += 1;
    const prevQuitting = this.quitting;
    this.quitting = true;
    try {
      this.cancelAllPendingDownloads();
      for (const browserTabId of [...this.tabs.keys()]) {
        this.destroyTab(browserTabId);
      }
      this.webContentsPool.dispose();
    } finally {
      this.quitting = prevQuitting;
    }
  }

  /** 列出全部活跃标签页快照。 */
  listTabs(): BrowserTabSnapshot[] {
    return [...this.tabs.values()].map((tab) => this.snapshotTab(tab));
  }

  /** 判断指定 `browserTabId` 是否已存在活跃 `WebContentsView`。 */
  hasTab(browserTabId: string): boolean {
    const tab = this.tabs.get(browserTabId);
    const wc = tab ? getWebContentsSafe(tab.view) : undefined;
    return Boolean(tab && wc && !isWebContentsDestroyed(wc));
  }

  /** 获取单个活跃标签页快照（不存在或已销毁时返回 `null`）。 */
  getTabSnapshot(browserTabId: string): BrowserTabSnapshot | null {
    const tab = this.tabs.get(browserTabId);
    const wc = tab ? getWebContentsSafe(tab.view) : undefined;
    if (!tab || !wc || isWebContentsDestroyed(wc)) {
      return null;
    }
    return this.snapshotTab(tab);
  }

  /** 获取单个活跃标签页的底层 `WebContents`（仅供主进程 `HostBridge` 内部调用）。 */
  getTabWebContents(browserTabId: string) {
    const tab = this.tabs.get(browserTabId);
    const wc = tab ? getWebContentsSafe(tab.view) : undefined;
    if (!tab || !wc || isWebContentsDestroyed(wc)) {
      return null;
    }
    return wc;
  }

  /** 实现 `CdpTargetResolver.listTabIds`。 */
  listTabIds(): string[] {
    return [...this.tabs.keys()];
  }

  /** 实现 `CdpTargetResolver.getLease`。 */
  getLease(browserTabId: string): ElectronDebuggerLease | null {
    const tab = this.tabs.get(browserTabId);
    const wc = tab ? getWebContentsSafe(tab.view) : undefined;
    if (!tab || !wc || isWebContentsDestroyed(wc)) {
      return null;
    }
    return tab.lease;
  }

  /** 判断当前是否有可见且附着在主窗口的原生浏览器 `WebContentsView` 持有键盘焦点。 */
  hasFocusedBrowserTab(): boolean {
    for (const tab of this.tabs.values()) {
      if (!tab.visible || !tab.attachedToWindow) continue;
      const wc = getWebContentsSafe(tab.view);
      if (wc && !isWebContentsDestroyed(wc) && wc.isFocused?.()) {
        return true;
      }
    }
    return false;
  }

  /** 向主窗口渲染器推送桌面端事件（如 `browser.agent_cursor`、`browser.handoff_required`、`tab-updated`）。 */
  sendToRenderer(channel: string, payload: unknown): void {
    const win = this.getMainWindow();
    if (!win) return;
    win.webContents.send(channel, payload);
  }

  private configureWebContents(tab: ManagedBrowserTab): void {
    const wc = getWebContentsSafe(tab.view);
    if (!wc || isWebContentsDestroyed(wc)) return;

    // 清理 Electron/... UA 标记，避免公网站点返回降级页或拦截。
    const currentUa = wc.getUserAgent?.();
    if (currentUa) {
      const cleanedUa = sanitizeBrowserUserAgent(currentUa);
      if (cleanedUa && cleanedUa !== currentUa) {
        wc.setUserAgent?.(cleanedUa);
      }
    }

    // 站内新窗口（如 _blank 链接）在当前 WebContentsView 打开；严禁 http(s) 页面经 _blank 跳至 file://。
    wc.setWindowOpenHandler?.(({ url }) => {
      try {
        const currentUrl =
          normalizeTabUrl(wc.getURL()) || normalizeTabUrl(tab.lastUrl);
        if (/^file:\/\//i.test(url.trim()) && /^https?:/i.test(currentUrl)) {
          return { action: 'deny' };
        }
        const validUrl = validateBrowserNavigationUrl(url, {
          allowedLocalRoot: tab.allowedLocalRoot,
          homeDirectory: this.homeDirectory,
          ...this.pathGuardOptions(),
        });
        const popupObservers = this.tabWindowOpenObservers.get(
          tab.browserTabId,
        );
        if (popupObservers && popupObservers.size > 0) {
          for (const observer of [...popupObservers]) {
            try {
              observer({ browserTabId: tab.browserTabId, url: validUrl });
            } catch {
              // 忽略单个弹窗观察者异常。
            }
          }
        }
        void this.navigate(
          tab.browserTabId,
          validUrl,
          tab.allowedLocalRoot ?? undefined,
        ).catch(() => undefined);
      } catch {
        // 非法协议或越界本地路径直接拦截。
      }
      return { action: 'deny' };
    });

    // 硬拦截 http(s):// -> file:// 跳转及越出 allowedLocalRoot 的 file:// 导航（兼容 Electron 40 事件签名）。
    const onWillNavigate = (...args: unknown[]) => {
      const first = args[0] as
        { preventDefault?: () => void; url?: unknown } | undefined;
      const targetUrl =
        typeof args[1] === 'string'
          ? args[1]
          : typeof first?.url === 'string'
            ? first.url
            : '';
      if (!targetUrl || !/^file:\/\//i.test(targetUrl.trim())) return;
      const currentUrl =
        normalizeTabUrl(wc.getURL()) || normalizeTabUrl(tab.lastUrl);
      if (
        /^https?:/i.test(currentUrl) ||
        !isLocalFileUrlAllowed(
          targetUrl,
          tab.allowedLocalRoot,
          this.homeDirectory,
          this.pathGuardOptions(),
        )
      ) {
        first?.preventDefault?.();
      }
    };

    const onStartLoading = () => {
      tab.isLoading = true;
      tab.needsFirstPaintSync = true;
      tab.loadError = null;
      this.emitTabUpdated(tab);
    };

    const onStopLoading = () => {
      tab.isLoading = false;
      const current = normalizeTabUrl(wc.getURL());
      if (current) {
        tab.lastUrl = current;
      }
      this.emitTabUpdated(tab);
      void this.refreshCommentPins(tab);
    };

    const onNavigate = (_event: unknown, nextUrl: unknown) => {
      if (
        typeof nextUrl === 'string' &&
        nextUrl &&
        !isInternalBlankUrl(nextUrl)
      ) {
        try {
          const prevOrigin = new URL(tab.lastUrl).origin;
          const nextOrigin = new URL(nextUrl).origin;
          if (prevOrigin !== nextOrigin) {
            tab.faviconUrl = '';
          }
        } catch {
          tab.faviconUrl = '';
        }
        tab.lastUrl = nextUrl;
        // 复用池回收视图首次提交真实目标页时裁剪内部空白页历史，确保 can_go_back === false
        if (tab.clearHistoryOnFirstNav) {
          tab.clearHistoryOnFirstNav = false;
          try {
            wc.navigationHistory?.clear?.();
          } catch {
            // 忽略历史清理异常
          }
        }
      }
      tab.loadError = null;
      tab.needsFirstPaintSync = true;
      if (tab.inspectMode || tab.inspectNonce) {
        tab.inspectMode = false;
        tab.inspectNonce = null;
      }
      this.emitTabUpdated(tab);
      void this.refreshCommentPins(tab);
    };

    const onTitleUpdated = () => {
      this.emitTabUpdated(tab);
    };

    const onFaviconUpdated = (_event: unknown, favicons: unknown) => {
      if (
        Array.isArray(favicons) &&
        typeof favicons[0] === 'string' &&
        favicons[0].trim()
      ) {
        tab.faviconUrl = favicons[0].trim().slice(0, 512);
      }
    };

    const onConsoleMessage = (...args: unknown[]) => {
      if (!tab.inspectNonce && !tab.pinNonce) return;
      // Electron 40 传入单一事件对象 `{ message }`，旧签名则为 `(event, level, message)`，双兼容读取。
      const first = args[0];
      let rawMessage: string | null = null;
      if (
        first &&
        typeof first === 'object' &&
        'message' in first &&
        typeof (first as { message?: unknown }).message === 'string'
      ) {
        rawMessage = (first as { message: string }).message;
      } else if (typeof args[2] === 'string') {
        rawMessage = args[2];
      }
      if (!rawMessage) return;

      // 优先检查右侧边缘 Pin 浮窗的编辑/删除回传（常量时间 Nonce 校验）
      const inspectMod = this.inspectScriptModule;
      if (!inspectMod) return;
      const parsedPin = inspectMod.parsePinConsoleMessage(
        rawMessage,
        tab.pinNonce,
      );
      if (parsedPin) {
        if (parsedPin.kind === 'focus-closed') {
          tab.pendingFocusCommentId = null;
          return;
        }
        if (parsedPin.kind === 'update') {
          tab.syncedComments = tab.syncedComments.map((item) =>
            item.id === parsedPin.id
              ? { ...item, comment: parsedPin.comment }
              : item,
          );
          const payload: BrowserElementCommentUpdatedPayload = {
            browser_tab_id: tab.browserTabId,
            id: parsedPin.id,
            comment: parsedPin.comment,
          };
          this.sendToRenderer(
            DESKTOP_IPC_CHANNELS.eventElementCommentUpdated,
            payload,
          );
          return;
        }
        tab.syncedComments = tab.syncedComments.filter(
          (item) => item.id !== parsedPin.id,
        );
        const payload: BrowserElementCommentDeletedPayload = {
          browser_tab_id: tab.browserTabId,
          id: parsedPin.id,
        };
        this.sendToRenderer(
          DESKTOP_IPC_CHANNELS.eventElementCommentDeleted,
          payload,
        );
        return;
      }

      const parsed = inspectMod.parseInspectConsoleMessage(
        rawMessage,
        tab.inspectNonce,
      );
      if (!parsed) return;

      if (parsed.kind === 'cancelled') {
        tab.inspectMode = false;
        tab.inspectNonce = null;
        this.emitTabUpdated(tab);
        return;
      }

      if (parsed.kind === 'picked') {
        // 用户点击元素弹出原地批注浮窗后，顶栏拾取按钮立即恢复未激活态，保留 nonce 等待后续提交或取消。
        tab.inspectMode = false;
        this.emitTabUpdated(tab);
        return;
      }

      // 用户在原地浮窗提交批注：先重置状态，等待下一帧重绘确保浮窗与蓝框已彻底移除，再裁剪局部截图推送渲染器。
      tab.inspectMode = false;
      tab.inspectNonce = null;
      this.emitTabUpdated(tab);

      const captureRect = inspectMod.clampCaptureRect(
        parsed.rect,
        tab.bounds,
        12,
      );
      void (async () => {
        if (wc.executeJavaScript && !wc.isDestroyed()) {
          await wc
            .executeJavaScript(
              'new Promise(function(r){requestAnimationFrame(function(){requestAnimationFrame(r);});})',
              false,
            )
            .catch(() => undefined);
        }
        let screenshotDataUrl = '';
        try {
          const captured = await this.captureTabScreenshotResult(
            tab.browserTabId,
            captureRect,
          );
          screenshotDataUrl = captured.dataUrl;
        } catch {
          // 截图不可用时仍推送批注元数据，确保批注链路不中断。
        }
        const resolvedUrl = parsed.url || wc.getURL() || tab.lastUrl;
        const payload: BrowserElementCommentPayload = {
          id: `bcmt_${randomBytes(6).toString('hex')}`,
          browser_tab_id: tab.browserTabId,
          url: resolvedUrl,
          pageTitle: parsed.pageTitle || wc.getTitle(),
          faviconUrl: tab.faviconUrl || parsed.faviconUrl || '',
          tagName: parsed.tagName,
          idAttr: parsed.idAttr,
          className: parsed.className,
          cssSelector: parsed.cssSelector,
          textSnippet: parsed.textSnippet,
          rect: parsed.rect,
          comment: parsed.comment,
          screenshotDataUrl,
          createdAt: new Date().toISOString(),
        };
        this.sendToRenderer(
          DESKTOP_IPC_CHANNELS.eventElementCommentAdded,
          payload,
        );
      })();
    };

    const onFailLoad = (
      _event: unknown,
      errorCode: unknown,
      errorDescription: unknown,
      validatedURL: unknown,
      isMainFrame: unknown,
    ) => {
      // 忽略子 frame 失败与正常重定向中断（ERR_ABORTED = -3）。
      if (isMainFrame === false) return;
      if (errorCode === -3 || errorDescription === 'ERR_ABORTED') return;
      tab.isLoading = false;
      tab.loadError = {
        code:
          typeof errorDescription === 'string' && errorDescription
            ? errorDescription
            : `ERR_LOAD_${String(errorCode)}`,
        message:
          typeof errorDescription === 'string' && errorDescription
            ? errorDescription
            : 'Navigation failed',
        url:
          typeof validatedURL === 'string' && validatedURL
            ? validatedURL
            : tab.lastUrl,
      };
      this.emitTabUpdated(tab);
    };

    // 非 macOS 下嵌套浏览器聚焦时通过 before-input-event 转发 Alt+←/→ 与 Ctrl+[/] 至主渲染进程历史导航
    // （macOS 由原生 History 菜单 Command+[/] 统一拦截转发，此处跳过以避免重复触发）。
    const onBeforeInputEvent = (event: unknown, input: unknown) => {
      if (this.platform === 'darwin') return;
      if (!input || typeof input !== 'object') return;
      const keyInput = input as {
        type?: string;
        key?: string;
        code?: string;
        alt?: boolean;
        control?: boolean;
        meta?: boolean;
        shift?: boolean;
        isAutoRepeat?: boolean;
        isComposing?: boolean;
      };
      if (
        keyInput.type !== 'keyDown' ||
        keyInput.isAutoRepeat ||
        keyInput.isComposing
      ) {
        return;
      }

      let direction: 'back' | 'forward' | null = null;
      if (
        keyInput.alt &&
        !keyInput.control &&
        !keyInput.meta &&
        !keyInput.shift
      ) {
        if (keyInput.key === 'ArrowLeft') direction = 'back';
        else if (keyInput.key === 'ArrowRight') direction = 'forward';
      } else if (
        keyInput.control &&
        !keyInput.alt &&
        !keyInput.meta &&
        !keyInput.shift
      ) {
        if (keyInput.key === '[' || keyInput.code === 'BracketLeft') {
          direction = 'back';
        } else if (keyInput.key === ']' || keyInput.code === 'BracketRight') {
          direction = 'forward';
        }
      }
      if (!direction) return;

      if (
        event &&
        typeof event === 'object' &&
        'preventDefault' in event &&
        typeof (event as { preventDefault?: unknown }).preventDefault ===
          'function'
      ) {
        (event as { preventDefault(): void }).preventDefault();
      }
      this.sendToRenderer(DESKTOP_IPC_CHANNELS.eventNavHistory, {
        direction,
        fromBrowserView: true,
      });
    };

    wc.on('did-start-loading', onStartLoading);
    wc.on('did-stop-loading', onStopLoading);
    wc.on('will-navigate', onWillNavigate);
    wc.on('did-navigate', onNavigate);
    wc.on('did-navigate-in-page', onNavigate);
    wc.on('page-title-updated', onTitleUpdated);
    wc.on('page-favicon-updated', onFaviconUpdated);
    wc.on('did-fail-load', onFailLoad);
    wc.on('console-message', onConsoleMessage);
    wc.on('before-input-event', onBeforeInputEvent);

    tab.detachWebContentsListeners = () => {
      if (isWebContentsDestroyed(wc)) return;
      try {
        wc.removeListener('did-start-loading', onStartLoading);
        wc.removeListener('did-stop-loading', onStopLoading);
        wc.removeListener('will-navigate', onWillNavigate);
        wc.removeListener('did-navigate', onNavigate);
        wc.removeListener('did-navigate-in-page', onNavigate);
        wc.removeListener('page-title-updated', onTitleUpdated);
        wc.removeListener('page-favicon-updated', onFaviconUpdated);
        wc.removeListener('did-fail-load', onFailLoad);
        wc.removeListener('console-message', onConsoleMessage);
        wc.removeListener('before-input-event', onBeforeInputEvent);
      } catch {
        // 忽略销毁期间监听移除异常
      }
    };
  }

  private async loadUrlSafe(
    tab: ManagedBrowserTab,
    targetUrl: string,
  ): Promise<void> {
    const wc = getWebContentsSafe(tab.view);
    if (!wc || isWebContentsDestroyed(wc)) return;

    tab.needsFirstPaintSync = true;
    const loadPromise = this.runTrackedLoadUrl(tab, wc, targetUrl);
    tab.activeLoadPromise = loadPromise;
    try {
      await loadPromise;
    } finally {
      if (tab.activeLoadPromise === loadPromise) {
        tab.activeLoadPromise = null;
      }
    }
  }

  private async runTrackedLoadUrl(
    tab: ManagedBrowserTab,
    wc: ElectronWebContents,
    targetUrl: string,
  ): Promise<void> {
    const loadState = {
      finishedLoad: false,
      stoppedLoading: false,
      failedMainFrame: false,
    };

    const onFinish = () => {
      loadState.finishedLoad = true;
    };
    const onStop = () => {
      loadState.stoppedLoading = true;
    };
    const onFail = (...args: unknown[]) => {
      if (isMainFrameFatalLoadFailure(args)) {
        loadState.failedMainFrame = true;
      }
    };

    const detachTracking = () => {
      tab.pendingWaitCleanups.delete(detachTracking);
      if (isWebContentsDestroyed(wc)) return;
      try {
        wc.removeListener('did-finish-load', onFinish);
        wc.removeListener('did-stop-loading', onStop);
        wc.removeListener('did-fail-load', onFail);
      } catch {
        // 忽略销毁阶段解绑异常
      }
    };

    tab.pendingWaitCleanups.add(detachTracking);
    wc.on('did-finish-load', onFinish);
    wc.on('did-stop-loading', onStop);
    wc.on('did-fail-load', onFail);

    try {
      try {
        await wc.loadURL(targetUrl);
      } catch (err) {
        if (isErrAborted(err)) {
          // HTTP 重定向触发的 ERR_ABORTED 不视为错误；若后续重定向导航仍在途，继续等待其落地。
          if (
            !loadState.stoppedLoading &&
            !loadState.failedMainFrame &&
            !isWebContentsDestroyed(wc) &&
            isWebContentsLoading(wc)
          ) {
            await waitForWebContentsLoadSettle(wc, {
              timeoutMs: DEFAULT_LOAD_SETTLE_AFTER_COMMIT_MS,
              alreadyFinishedLoad: loadState.finishedLoad,
              pendingWaitCleanups: tab.pendingWaitCleanups,
            });
          }
          return;
        }
        // 网络拒绝（如 ERR_CONNECTION_REFUSED）、超时或 DNS 失败转为结构化 loadError，不向主进程抛未捕获异常。
        tab.isLoading = false;
        tab.loadError = {
          code: extractBrowserLoadErrorCode(err),
          message: err instanceof Error ? err.message : String(err),
          url: targetUrl,
        };
        this.emitTabUpdated(tab);
        return;
      }

      // Electron 40 下 loadURL() 在 did-finish-load 阶段即可 resolve，此时 isLoadingMainFrame() 与 did-stop-loading 可能尚未归零；
      // 等待加载落地后同步 is_loading=false，保证 createTab/navigate 返回及紧随其后的 screenshot 状态完全静止。
      if (
        !loadState.stoppedLoading &&
        !loadState.failedMainFrame &&
        !isWebContentsDestroyed(wc) &&
        isWebContentsLoading(wc)
      ) {
        await waitForWebContentsLoadSettle(wc, {
          timeoutMs: DEFAULT_LOAD_SETTLE_AFTER_COMMIT_MS,
          alreadyFinishedLoad: loadState.finishedLoad,
          pendingWaitCleanups: tab.pendingWaitCleanups,
        });
      }
      if (!isWebContentsDestroyed(wc) && !isWebContentsLoading(wc)) {
        tab.isLoading = false;
      }
      if (
        tab.clearHistoryOnFirstNav &&
        !isWebContentsDestroyed(wc) &&
        !isInternalBlankUrl(wc.getURL())
      ) {
        tab.clearHistoryOnFirstNav = false;
        try {
          wc.navigationHistory?.clear?.();
        } catch {
          // 忽略历史清理异常
        }
      }
    } finally {
      detachTracking();
    }
  }

  private emitTabUpdated(tab: ManagedBrowserTab): void {
    if (!this.tabs.has(tab.browserTabId)) return;
    const wc = getWebContentsSafe(tab.view);
    if (!wc || isWebContentsDestroyed(wc)) return;
    this.sendToRenderer(
      DESKTOP_IPC_CHANNELS.eventTabUpdated,
      this.snapshotTab(tab),
    );
  }

  private requireTab(browserTabId: string): ManagedBrowserTab {
    const tab = this.tabs.get(browserTabId);
    if (!tab) {
      throw new Error(`Unknown browser_tab_id: "${browserTabId}"`);
    }
    return tab;
  }

  private releaseOrDestroyTabViewOnly(
    tab: ManagedBrowserTab,
    allowRecycle: boolean,
  ): void {
    this.cancelTabPendingWaits(tab);
    tab.activeLoadPromise = null;
    const detachListeners = tab.detachWebContentsListeners;
    tab.detachWebContentsListeners = () => undefined;
    detachListeners();
    tab.lease.forceDetach();
    const mainWindow = this.getMainWindow();
    if (mainWindow && tab.attachedToWindow) {
      mainWindow.contentView.removeChildView(tab.view);
      tab.attachedToWindow = false;
    }
    if (allowRecycle) {
      void this.webContentsPool.release(tab.partitionKey, tab.view);
    } else {
      disposeWebContentsView(tab.view);
    }
  }

  private snapshotTab(tab: ManagedBrowserTab): BrowserTabSnapshot {
    const wc = getWebContentsSafe(tab.view);
    const destroyed = isWebContentsDestroyed(wc);
    const canGoBack =
      !destroyed && wc
        ? (wc.navigationHistory?.canGoBack() ?? wc.canGoBack?.() ?? false)
        : false;
    const canGoForward =
      !destroyed && wc
        ? (wc.navigationHistory?.canGoForward() ?? wc.canGoForward?.() ?? false)
        : false;
    const liveUrl = !destroyed && wc ? normalizeTabUrl(wc.getURL()) : '';
    const resolvedUrl = liveUrl || normalizeTabUrl(tab.lastUrl);
    const rawTitle = !destroyed && wc ? wc.getTitle() : '';
    const resolvedTitle =
      !resolvedUrl && isInternalBlankUrl(rawTitle) ? '' : rawTitle;
    return {
      browser_tab_id: tab.browserTabId,
      profile_id: tab.profileId,
      partition_key: tab.partitionKey,
      url: resolvedUrl,
      title: resolvedTitle,
      can_go_back: canGoBack,
      can_go_forward: canGoForward,
      devtools_open: !destroyed && wc ? wc.isDevToolsOpened() : false,
      inspect_mode: tab.inspectMode,
      is_loading:
        !destroyed && wc ? tab.isLoading || isWebContentsLoading(wc) : false,
      load_error: tab.loadError ? { ...tab.loadError } : null,
      visible: tab.visible,
      bounds: { ...tab.bounds },
    };
  }
}
