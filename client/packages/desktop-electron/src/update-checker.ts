import type {
  DesktopLogLevel,
  DesktopUpdateStatus,
} from '@ello/desktop-contract';

const DEFAULT_GITHUB_REPO = 'LunaY77/ello';
const DEFAULT_GITHUB_API_BASE = 'https://api.github.com';
export const DEFAULT_UPDATE_CHECK_DELAY_MS = 5_000;
export const MAX_UPDATE_RESPONSE_BYTES = 4 * 1024 * 1024;
const UPDATE_CHECK_REQUEST_TIMEOUT_MS = 10_000;
const GITHUB_REPO_RE = /^[A-Za-z0-9._-]+\/[A-Za-z0-9._-]+$/;

interface GitHubReleasePayload {
  tag_name?: unknown;
  html_url?: unknown;
  draft?: unknown;
  prerelease?: unknown;
  assets?: unknown;
}

interface ParsedSemver {
  major: number;
  minor: number;
  patch: number;
  prerelease: string;
}

const BINARY_ARCHIVE_VER_RE =
  /^ello-binaries_(.+)_(?:darwin|linux|windows)_(?:amd64|arm64)\.(?:tar\.gz|zip)$/;

/** 判断环境变量是否禁用了桌面启动后的后台 GitHub Release 更新检测。 */
export function isUpdateCheckDisabledByEnv(
  env: NodeJS.ProcessEnv = process.env,
): boolean {
  return (
    env.ELLO_DISABLE_UPDATE_CHECK === '1' ||
    env.ELLO_DISABLE_UPDATE_CHECK === 'true' ||
    env.NODE_ENV === 'test' ||
    Boolean(env.VITEST)
  );
}

export function normalizeSemverString(raw: string): string {
  return raw.trim().replace(/^[vV]/, '');
}

function parseSemver(raw: string): ParsedSemver | null {
  const clean = normalizeSemverString(raw).split('+', 1)[0] ?? '';
  if (!clean) return null;
  const dashIdx = clean.indexOf('-');
  const core = dashIdx >= 0 ? clean.slice(0, dashIdx) : clean;
  const prerelease = dashIdx >= 0 ? clean.slice(dashIdx + 1) : '';
  if (dashIdx >= 0 && !prerelease) return null;

  const parts = core.split('.');
  if (parts.length !== 3) return null;
  const major = Number(parts[0]);
  const minor = Number(parts[1]);
  const patch = Number(parts[2]);
  if (
    !Number.isInteger(major) ||
    !Number.isInteger(minor) ||
    !Number.isInteger(patch) ||
    major < 0 ||
    minor < 0 ||
    patch < 0
  ) {
    return null;
  }
  return { major, minor, patch, prerelease };
}

/**
 * 按 SemVer 2.0.0 规则比较两个版本字符串：`a < b` 返回 `-1`，相等返回 `0`，`a > b` 返回 `1`。
 * 正式版优先级高于同 `major.minor.patch` 的预发布版（如 `0.2.0 > 0.2.0-nightly.20261227`）。
 */
export function compareSemverVersions(a: string, b: string): -1 | 0 | 1 {
  const pa = parseSemver(a);
  const pb = parseSemver(b);
  if (!pa && !pb) return 0;
  if (!pa) return -1;
  if (!pb) return 1;

  if (pa.major !== pb.major) return pa.major < pb.major ? -1 : 1;
  if (pa.minor !== pb.minor) return pa.minor < pb.minor ? -1 : 1;
  if (pa.patch !== pb.patch) return pa.patch < pb.patch ? -1 : 1;

  if (pa.prerelease === pb.prerelease) return 0;
  if (!pa.prerelease) return 1;
  if (!pb.prerelease) return -1;

  const aIds = pa.prerelease.split('.');
  const bIds = pb.prerelease.split('.');
  const len = Math.min(aIds.length, bIds.length);
  for (let i = 0; i < len; i += 1) {
    const ai = aIds[i] ?? '';
    const bi = bIds[i] ?? '';
    if (ai === bi) continue;
    const aNum = /^\d+$/.test(ai);
    const bNum = /^\d+$/.test(bi);
    if (aNum && bNum) {
      return Number(ai) < Number(bi) ? -1 : 1;
    }
    if (aNum && !bNum) return -1;
    if (!aNum && bNum) return 1;
    return ai < bi ? -1 : 1;
  }
  if (aIds.length === bIds.length) return 0;
  return aIds.length < bIds.length ? -1 : 1;
}

function extractReleaseVersion(payload: GitHubReleasePayload): string | null {
  const tag =
    typeof payload.tag_name === 'string' ? payload.tag_name.trim() : '';
  const tagNormalized = normalizeSemverString(tag);
  if (tagNormalized && parseSemver(tagNormalized)) {
    return tagNormalized;
  }
  if (Array.isArray(payload.assets)) {
    for (const rawAsset of payload.assets) {
      if (!rawAsset || typeof rawAsset !== 'object') continue;
      const name = (rawAsset as { name?: unknown }).name;
      if (typeof name !== 'string') continue;
      const match = BINARY_ARCHIVE_VER_RE.exec(name.trim());
      if (match?.[1] && parseSemver(match[1])) {
        return normalizeSemverString(match[1]);
      }
    }
  }
  return null;
}

function isLoopbackHost(hostname: string): boolean {
  const lower = hostname.trim().toLowerCase();
  return (
    lower === 'localhost' ||
    lower === '127.0.0.1' ||
    lower === '::1' ||
    lower === '[::1]'
  );
}

/**
 * 校验并规范化 GitHub 仓库标识（`owner/repo`），非法输入回退至默认仓库 `LunaY77/ello`。
 */
export function normalizeGitHubRepo(rawRepo: string | undefined): string {
  const candidate = rawRepo?.trim() ?? '';
  if (
    candidate &&
    GITHUB_REPO_RE.test(candidate) &&
    !candidate.includes('..')
  ) {
    return candidate;
  }
  return DEFAULT_GITHUB_REPO;
}

/**
 * 校验更新检测所用的 API 基地址：强制 `https:` 协议并禁止携带 userinfo / query / fragment；
 * 仅允许显式本地回环地址（`http://127.0.0.1` / `http://localhost` / `http://[::1]`）供本地测试注入。
 */
export function validateUpdateApiBaseUrl(rawUrl: string): string | null {
  const trimmed = rawUrl.trim().replace(/\/+$/, '');
  if (!trimmed || /[\r\n\t\0]/.test(trimmed)) {
    return null;
  }
  let parsed: URL;
  try {
    parsed = new URL(trimmed);
  } catch {
    return null;
  }
  if (
    parsed.username ||
    parsed.password ||
    parsed.search ||
    parsed.hash ||
    !parsed.hostname
  ) {
    return null;
  }
  if (parsed.protocol === 'https:') {
    return parsed.toString().replace(/\/+$/, '');
  }
  if (parsed.protocol === 'http:' && isLoopbackHost(parsed.hostname)) {
    return parsed.toString().replace(/\/+$/, '');
  }
  return null;
}

/**
 * 校验 GitHub Release 跳转链接：强制 `https://github.com/<repo>/...` 且禁止 userinfo、非默认端口与路径穿越；
 * 任一校验不通过时回退到受控的当前仓库 Release 兜底链接，防止外部响应诱导打开第三方仓库。
 */
export function sanitizeGitHubReleaseUrl(
  rawUrl: unknown,
  repo: string,
  tagName: string,
): string {
  const safeRepo = normalizeGitHubRepo(repo);
  const fallback = `https://github.com/${safeRepo}/releases/tag/${encodeURIComponent(tagName || 'latest')}`;
  if (typeof rawUrl !== 'string' || !rawUrl.trim()) {
    return fallback;
  }
  try {
    const parsed = new URL(rawUrl.trim());
    if (
      parsed.protocol !== 'https:' ||
      parsed.hostname.toLowerCase() !== 'github.com' ||
      parsed.port !== '' ||
      parsed.username !== '' ||
      parsed.password !== ''
    ) {
      return fallback;
    }
    const segments = parsed.pathname.split('/');
    if (segments.some((seg) => seg === '..')) {
      return fallback;
    }
    const expectedPrefix = `/${safeRepo.toLowerCase()}/releases/`;
    if (!parsed.pathname.toLowerCase().startsWith(expectedPrefix)) {
      return fallback;
    }
    return parsed.toString();
  } catch {
    // ignore malformed URL
  }
  return fallback;
}

async function readResponseTextWithLimit(
  response: Response,
  maxBytes: number,
): Promise<string> {
  const rawContentLength = response.headers.get('content-length');
  if (rawContentLength !== null) {
    const declaredBytes = Number(rawContentLength.trim());
    if (Number.isFinite(declaredBytes) && declaredBytes > maxBytes) {
      try {
        await response.body?.cancel();
      } catch {
        // ignore cancel failure
      }
      throw new Error(
        `Update API response exceeds maximum allowed size (${String(maxBytes)} bytes)`,
      );
    }
  }

  if (response.body) {
    const reader = response.body.getReader();
    const chunks: Uint8Array[] = [];
    let totalBytes = 0;
    try {
      for (;;) {
        const readResult = await reader.read();
        if (readResult.done) {
          break;
        }
        const rawChunk: unknown = readResult.value;
        const chunk =
          rawChunk instanceof Uint8Array
            ? rawChunk
            : new TextEncoder().encode(String(rawChunk));
        totalBytes += chunk.byteLength;
        if (totalBytes > maxBytes) {
          await reader.cancel();
          throw new Error(
            `Update API response exceeds maximum allowed size (${String(maxBytes)} bytes)`,
          );
        }
        chunks.push(chunk);
      }
    } finally {
      reader.releaseLock();
    }
    const merged = new Uint8Array(totalBytes);
    let offset = 0;
    for (const chunk of chunks) {
      merged.set(chunk, offset);
      offset += chunk.byteLength;
    }
    return new TextDecoder('utf-8').decode(merged);
  }

  const text = await response.text();
  if (Buffer.byteLength(text, 'utf8') > maxBytes) {
    throw new Error(
      `Update API response exceeds maximum allowed size (${String(maxBytes)} bytes)`,
    );
  }
  return text;
}

export interface DesktopUpdateCheckerOptions {
  currentVersion: string;
  enabled?: boolean;
  repo?: string;
  apiBaseUrl?: string;
  delayMs?: number;
  includePrerelease?: boolean;
  fetchImpl?: typeof fetch;
  now?: () => Date;
  /** 每次状态快照更新完成后主动回调（供主进程通过 IPC 推送给渲染层设置页）。 */
  onStatusChanged?: (status: DesktopUpdateStatus) => void;
  onLog?: (
    level: DesktopLogLevel,
    message: string,
    context?: Record<string, string>,
  ) => void;
}

/**
 * 无证书友好的轻量桌面更新检测器（不依赖 `Squirrel.Mac`，为未来配置签名证书后切换 `electron-updater` 预留平滑槽位）：
 * - 启动后延迟非阻塞查询一次 GitHub Releases API；
 * - 任何网络超时或限流均静默吸收，绝不弹窗或阻塞主进程；
 * - 检测结果缓存在内存中并通过只读 IPC `getUpdateStatus` 暴露给设置页。
 */
export class DesktopUpdateChecker {
  private readonly currentVersion: string;
  private readonly enabled: boolean;
  private readonly repo: string;
  private readonly apiBaseUrl: string | null;
  private readonly delayMs: number;
  private readonly includePrerelease: boolean;
  private readonly fetchImpl: typeof fetch;
  private readonly now: () => Date;
  private readonly onStatusChanged?: (status: DesktopUpdateStatus) => void;
  private readonly onLog?: DesktopUpdateCheckerOptions['onLog'];

  private status: DesktopUpdateStatus;
  private timer: ReturnType<typeof setTimeout> | null = null;
  private abortController: AbortController | null = null;
  private inFlightPromise: Promise<DesktopUpdateStatus> | null = null;
  private disposed = false;

  constructor(options: DesktopUpdateCheckerOptions) {
    const cleanVer = normalizeSemverString(options.currentVersion) || '0.1.0';
    this.currentVersion = cleanVer;
    this.enabled = options.enabled ?? true;
    this.repo = normalizeGitHubRepo(options.repo);
    this.apiBaseUrl = validateUpdateApiBaseUrl(
      options.apiBaseUrl?.trim() || DEFAULT_GITHUB_API_BASE,
    );
    this.delayMs = Math.max(
      0,
      options.delayMs ?? DEFAULT_UPDATE_CHECK_DELAY_MS,
    );
    this.includePrerelease =
      options.includePrerelease ?? cleanVer.includes('-');
    this.fetchImpl = options.fetchImpl ?? globalThis.fetch;
    this.now = options.now ?? (() => new Date());
    this.onStatusChanged = options.onStatusChanged;
    this.onLog = options.onLog;

    this.status = Object.freeze({
      currentVersion: this.currentVersion,
      latestVersion: null,
      updateAvailable: false,
      releaseUrl: null,
      checkedAt: null,
    });
  }

  /** 返回当前缓存的只读版本检测状态快照（零网络等待）。 */
  getStatus(): DesktopUpdateStatus {
    return this.status;
  }

  /** 启动后调度一次非阻塞延迟后台检查；若已禁用或已调度则幂等跳过。 */
  scheduleStartupCheck(): void {
    if (!this.enabled || this.disposed || this.timer || this.inFlightPromise) {
      return;
    }
    this.timer = setTimeout(() => {
      this.timer = null;
      void this.checkOnce();
    }, this.delayMs);
    if (typeof this.timer.unref === 'function') {
      this.timer.unref();
    }
  }

  /** 执行单次 GitHub Releases 查询并刷新内存缓存快照（受 `enabled` 控制，供后台启动调度）。 */
  checkOnce(): Promise<DesktopUpdateStatus> {
    if (!this.enabled || this.disposed) {
      return Promise.resolve(this.status);
    }
    if (this.inFlightPromise) {
      return this.inFlightPromise;
    }
    this.inFlightPromise = this.performCheck().finally(() => {
      this.inFlightPromise = null;
    });
    return this.inFlightPromise;
  }

  /**
   * 显式手动触发一次更新检查（自带并发防重入折叠，并取消尚未触发的延迟启动定时器）；
   * 即使启动后台检查处于关闭态仍响应用户主动点击，仅在实例已销毁后跳过。
   */
  checkNow(): Promise<DesktopUpdateStatus> {
    if (this.disposed) {
      return Promise.resolve(this.status);
    }
    if (this.timer) {
      clearTimeout(this.timer);
      this.timer = null;
    }
    if (this.inFlightPromise) {
      return this.inFlightPromise;
    }
    this.inFlightPromise = this.performCheck().finally(() => {
      this.inFlightPromise = null;
    });
    return this.inFlightPromise;
  }

  dispose(): void {
    this.disposed = true;
    if (this.timer) {
      clearTimeout(this.timer);
      this.timer = null;
    }
    this.abortController?.abort();
    this.abortController = null;
  }

  private async fetchReleaseJson(
    endpoint: string,
    signal: AbortSignal,
  ): Promise<unknown> {
    const response = await this.fetchImpl(endpoint, {
      method: 'GET',
      headers: {
        Accept: 'application/vnd.github+json',
        'User-Agent': `ello-desktop/${this.currentVersion}`,
        'X-GitHub-Api-Version': '2022-11-28',
      },
      signal,
    });
    if (!response.ok) {
      return null;
    }
    if (this.apiBaseUrl?.startsWith('https://') && response.url) {
      let finalUrl: URL;
      try {
        finalUrl = new URL(response.url);
      } catch {
        await response.body?.cancel().catch(() => undefined);
        return null;
      }
      if (
        finalUrl.protocol !== 'https:' ||
        finalUrl.username !== '' ||
        finalUrl.password !== ''
      ) {
        await response.body?.cancel().catch(() => undefined);
        this.onLog?.('debug', 'Background update check skipped', {
          reason: 'Blocked HTTPS downgrade on update response redirect',
        });
        return null;
      }
    }

    const rawText = await readResponseTextWithLimit(
      response,
      MAX_UPDATE_RESPONSE_BYTES,
    );
    return JSON.parse(rawText) as unknown;
  }

  private commitStatus(next: DesktopUpdateStatus): DesktopUpdateStatus {
    if (this.disposed) {
      return this.status;
    }
    this.status = Object.freeze(next);
    this.onStatusChanged?.(this.status);
    return this.status;
  }

  private async performCheck(): Promise<DesktopUpdateStatus> {
    if (!this.apiBaseUrl) {
      this.onLog?.('debug', 'Background update check skipped', {
        reason: 'Unsafe or non-HTTPS apiBaseUrl',
      });
      return this.status;
    }

    const controller = new AbortController();
    this.abortController = controller;
    const timeoutTimer = setTimeout(() => {
      controller.abort();
    }, UPDATE_CHECK_REQUEST_TIMEOUT_MS);
    if (typeof timeoutTimer.unref === 'function') {
      timeoutTimer.unref();
    }

    try {
      const endpoint = this.includePrerelease
        ? `${this.apiBaseUrl}/repos/${this.repo}/releases?per_page=20`
        : `${this.apiBaseUrl}/repos/${this.repo}/releases/latest`;
      const rawJson = await this.fetchReleaseJson(endpoint, controller.signal);
      if (rawJson === null) {
        return this.status;
      }

      const candidates: unknown[] = [];
      if (Array.isArray(rawJson)) {
        for (const entry of rawJson) {
          candidates.push(entry);
        }
      } else {
        candidates.push(rawJson);
      }

      // 预发布通道显式补查 /releases/tags/nightly，确保与 CLI / 安装脚本四端候选一致。
      if (this.includePrerelease) {
        const hasNightly = candidates.some((item) => {
          if (!item || typeof item !== 'object') return false;
          const tagName = (item as GitHubReleasePayload).tag_name;
          return (
            typeof tagName === 'string' &&
            tagName.trim().toLowerCase() === 'nightly'
          );
        });
        if (!hasNightly) {
          try {
            const nightlyJson = await this.fetchReleaseJson(
              `${this.apiBaseUrl}/repos/${this.repo}/releases/tags/nightly`,
              controller.signal,
            );
            if (nightlyJson && typeof nightlyJson === 'object') {
              candidates.push(nightlyJson);
            }
          } catch {
            // 忽略 nightly 兜底补查异常，保留主列表结果。
          }
        }
      }

      const candidate = this.pickBestRelease(candidates);
      const checkedAt = this.now().toISOString();

      if (!candidate) {
        return this.commitStatus({
          currentVersion: this.currentVersion,
          latestVersion: null,
          updateAvailable: false,
          releaseUrl: null,
          checkedAt,
        });
      }

      const updateAvailable =
        compareSemverVersions(this.currentVersion, candidate.version) < 0;
      return this.commitStatus({
        currentVersion: this.currentVersion,
        latestVersion: candidate.version,
        updateAvailable,
        releaseUrl: candidate.releaseUrl,
        checkedAt,
      });
    } catch (error) {
      this.onLog?.('debug', 'Background update check skipped', {
        reason: error instanceof Error ? error.message : String(error),
      });
      return this.status;
    } finally {
      clearTimeout(timeoutTimer);
      if (this.abortController === controller) {
        this.abortController = null;
      }
    }
  }

  private pickBestRelease(
    rawJson: unknown,
  ): { version: string; releaseUrl: string } | null {
    const list: GitHubReleasePayload[] = Array.isArray(rawJson)
      ? rawJson.filter(
          (item): item is GitHubReleasePayload =>
            Boolean(item) && typeof item === 'object',
        )
      : rawJson && typeof rawJson === 'object'
        ? [rawJson]
        : [];

    let best: { version: string; releaseUrl: string } | null = null;
    for (const item of list) {
      if (item.draft === true) continue;
      if (!this.includePrerelease && item.prerelease === true) continue;
      const version = extractReleaseVersion(item);
      if (!version) continue;
      const tagName =
        typeof item.tag_name === 'string' ? item.tag_name.trim() : version;
      const releaseUrl = sanitizeGitHubReleaseUrl(
        item.html_url,
        this.repo,
        tagName,
      );
      if (!best || compareSemverVersions(best.version, version) < 0) {
        best = { version, releaseUrl };
      }
    }
    return best;
  }
}
