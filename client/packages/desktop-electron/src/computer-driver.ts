import type * as CuaDriverModule from '@trycua/cua-driver';

import {
  checkBlockedHotkeyFields,
  checkL3BlockedApp,
} from './computer-safety.js';

type CuaSdkModule = typeof CuaDriverModule;
type CuaDriverLike = CuaDriverModule.CuaDriverLike;

export const MACOS_ACCESSIBILITY_SETTINGS_URL =
  'x-apple.systempreferences:com.apple.preference.security?Privacy_Accessibility';
export const MACOS_SCREEN_RECORDING_SETTINGS_URL =
  'x-apple.systempreferences:com.apple.preference.security?Privacy_ScreenCapture';

export interface ComputerDriverPermissions {
  accessibility: boolean;
  screen_recording: boolean;
  granted: boolean;
  guidance: {
    accessibility_settings_url: string;
    screen_recording_settings_url: string;
    message: string | null;
  };
}

export interface ComputerDriverStatusResult {
  driver: 'cua-driver';
  driver_version: string;
  license: 'MIT';
  embedded: boolean;
  platform: NodeJS.Platform;
  available: boolean;
  permissions: ComputerDriverPermissions;
  error?: string;
}

export interface ComputerDriverRpcError extends Error {
  readonly code: string;
  readonly details?: Record<string, unknown>;
}

/** 结构化桌面驱动领域异常，供 `HostBridgeClient` 透传给 Python 控制面归一化。 */
export class ComputerSafetyError
  extends Error
  implements ComputerDriverRpcError
{
  readonly code: string;
  readonly details?: Record<string, unknown>;

  constructor(
    code: string,
    message: string,
    details?: Record<string, unknown>,
  ) {
    super(message);
    this.name = 'ComputerSafetyError';
    this.code = code;
    this.details = details;
  }
}

export interface ComputerDriverAdapter {
  getStatus(): Promise<ComputerDriverStatusResult>;
  listApps(params: Record<string, unknown>): Promise<Record<string, unknown>>;
  captureSnapshot(
    params: Record<string, unknown>,
  ): Promise<Record<string, unknown>>;
  captureScreenshot(
    params: Record<string, unknown>,
  ): Promise<Record<string, unknown>>;
  executeAction(
    params: Record<string, unknown>,
  ): Promise<Record<string, unknown>>;
  dispose(): Promise<void>;
}

interface ResolvedTargetWindow {
  pid: number;
  windowId: bigint;
  appName: string;
  bundleId: string | null;
  windowTitle: string;
}

function asNonEmptyString(value: unknown): string | undefined {
  return typeof value === 'string' && value.trim() ? value.trim() : undefined;
}

function asFiniteNumber(value: unknown): number | undefined {
  return typeof value === 'number' && Number.isFinite(value)
    ? value
    : undefined;
}

function parseWindowIdBigInt(raw: unknown): bigint | undefined {
  if (typeof raw === 'bigint') return raw;
  if (typeof raw === 'number' && Number.isSafeInteger(raw) && raw >= 0) {
    return BigInt(raw);
  }
  if (typeof raw === 'string' && /^\d+$/.test(raw.trim())) {
    return BigInt(raw.trim());
  }
  return undefined;
}

function formatActionEffect(
  sdk: CuaSdkModule,
  effect: CuaDriverModule.ActionEffect,
): string {
  switch (effect) {
    case sdk.ActionEffect.Confirmed:
      return 'confirmed';
    case sdk.ActionEffect.Partial:
      return 'partial';
    case sdk.ActionEffect.Unverifiable:
      return 'unverifiable';
    case sdk.ActionEffect.SuspectedNoop:
      return 'suspected_noop';
    case sdk.ActionEffect.Refused:
      return 'refused';
    default:
      return 'unverifiable';
  }
}

function formatActionRoute(
  sdk: CuaSdkModule,
  route: CuaDriverModule.ActionRoute,
): string {
  switch (route) {
    case sdk.ActionRoute.Accessibility:
      return 'accessibility';
    case sdk.ActionRoute.SyntheticEvents:
      return 'synthetic_events';
    case sdk.ActionRoute.GlobalInput:
      return 'global_input';
    case sdk.ActionRoute.SystemApi:
      return 'system_api';
    case sdk.ActionRoute.Dom:
      return 'dom';
    case sdk.ActionRoute.TrustedInput:
      return 'trusted_input';
    default:
      return 'unknown';
  }
}

function formatActionDeliveryMode(
  sdk: CuaSdkModule,
  mode: CuaDriverModule.ActionDeliveryMode | undefined,
): string {
  switch (mode) {
    case sdk.ActionDeliveryMode.Background:
      return 'background';
    case sdk.ActionDeliveryMode.Foreground:
      return 'foreground';
    case sdk.ActionDeliveryMode.NotApplicable:
      return 'not_applicable';
    default:
      return 'unknown';
  }
}

function formatActionCommit(
  sdk: CuaSdkModule,
  commit: CuaDriverModule.ActionCommit | undefined,
): string | null {
  if (commit === undefined) return null;
  switch (commit) {
    case sdk.ActionCommit.Committed:
      return 'committed';
    case sdk.ActionCommit.NotCommitted:
      return 'not_committed';
    case sdk.ActionCommit.Unproven:
      return 'unproven';
    default:
      return null;
  }
}

function formatActionEvidenceKind(
  sdk: CuaSdkModule,
  kind: CuaDriverModule.ActionEvidenceKind,
): string {
  switch (kind) {
    case sdk.ActionEvidenceKind.ValueReadback:
      return 'value_readback';
    case sdk.ActionEvidenceKind.WindowChange:
      return 'window_change';
    default:
      return 'unknown';
  }
}

function parseJsonObjectSafe(raw: string | undefined): Record<string, unknown> {
  if (!raw || !raw.trim()) return {};
  try {
    const parsed: unknown = JSON.parse(raw);
    if (parsed && typeof parsed === 'object' && !Array.isArray(parsed)) {
      return parsed as Record<string, unknown>;
    }
  } catch {
    // non-JSON fallback
  }
  return {};
}

function buildMissingPermissionsMessage(
  accessibility: boolean,
  screenRecording: boolean,
): string | null {
  if (accessibility && screenRecording) return null;
  const missing: string[] = [];
  if (!accessibility) missing.push('Accessibility');
  if (!screenRecording) missing.push('Screen Recording');
  return `macOS permissions required (${missing.join(' & ')}). Grant access to Ello in System Settings -> Privacy & Security.`;
}

function assertNotL3Blocked(target: {
  appName?: string | null;
  bundleId?: string | null;
  windowTitle?: string | null;
}): void {
  const verdict = checkL3BlockedApp(target);
  if (verdict.blocked) {
    throw new ComputerSafetyError(
      'HARD_BLOCKED_L3',
      verdict.reason ?? 'Target application is hard-blocked by L3 guardrail.',
      {
        reason_code: verdict.reasonCode,
        app_name: target.appName ?? null,
        bundle_id: target.bundleId ?? null,
      },
    );
  }
}

/**
 * 一步到位内嵌 MIT `@trycua/cua-driver`（`0.73.7`）的 Electron 40 真后台桌面驱动适配器。
 *
 * 设计红线：
 * - 严格使用 `CuaDriver.create({ embedded: true })` 进程内运行，继承 Electron 宿主 TCC 权限，
 *   绝不使用 `open -a`、绝不暴露共享网络端口、绝不传递绕过 OS 安全弹窗的危险参数；
 * - 默认严格使用真后台无抢焦投递（`InputDeliveryMode.Background`，走 SkyLight `SLEventPostToPid`
 *   / `AXManualAccessibility` / `ScreenCaptureKit`），不移动用户物理鼠标；
 * - 完整保留 `cua-driver` 内置 `os_security_prompt` 防线，并在 Electron 侧叠加 L3 禁区硬拦截
 *   与破坏性快捷键硬拦截。
 */
export class CuaComputerDriver implements ComputerDriverAdapter {
  private readonly platform: NodeJS.Platform;
  private readonly sdkLoader: () => Promise<CuaSdkModule>;
  private sdkPromise: Promise<CuaSdkModule> | null = null;
  private driver: CuaDriverLike | null = null;
  private disposed = false;

  constructor(options?: {
    platform?: NodeJS.Platform;
    sdkLoader?: () => Promise<CuaSdkModule>;
  }) {
    this.platform = options?.platform ?? process.platform;
    this.sdkLoader =
      options?.sdkLoader ?? (async () => await import('@trycua/cua-driver'));
  }

  private async loadSdk(): Promise<CuaSdkModule> {
    if (!this.sdkPromise) {
      this.sdkPromise = this.sdkLoader();
    }
    return await this.sdkPromise;
  }

  private async ensureDriver(): Promise<{
    sdk: CuaSdkModule;
    driver: CuaDriverLike;
  }> {
    if (this.disposed) {
      throw new Error('CuaComputerDriver has been disposed');
    }
    const sdk = await this.loadSdk();
    if (!this.driver) {
      // 严禁传递任何绕过 OS 安全弹窗的危险参数，强制 embedded 进程内继承宿主 TCC。
      this.driver = sdk.CuaDriver.create({
        embedded: true,
        claudeCodeCompatibility: false,
      });
    }
    return { sdk, driver: this.driver };
  }

  private readPermissions(sdk: CuaSdkModule): ComputerDriverPermissions {
    if (this.platform !== 'darwin') {
      return {
        accessibility: true,
        screen_recording: true,
        granted: true,
        guidance: {
          accessibility_settings_url: MACOS_ACCESSIBILITY_SETTINGS_URL,
          screen_recording_settings_url: MACOS_SCREEN_RECORDING_SETTINGS_URL,
          message: null,
        },
      };
    }
    const status = sdk.currentMacOsPermissionStatus();
    const accessibility = status.accessibility;
    const screenRecording = status.screenRecording;
    return {
      accessibility,
      screen_recording: screenRecording,
      granted: accessibility && screenRecording,
      guidance: {
        accessibility_settings_url: MACOS_ACCESSIBILITY_SETTINGS_URL,
        screen_recording_settings_url: MACOS_SCREEN_RECORDING_SETTINGS_URL,
        message: buildMissingPermissionsMessage(accessibility, screenRecording),
      },
    };
  }

  /** 返回 `cua-driver` 版本、MIT 许可证标识与真实 macOS TCC 权限状态。 */
  async getStatus(): Promise<ComputerDriverStatusResult> {
    try {
      const { sdk, driver } = await this.ensureDriver();
      const permissions = this.readPermissions(sdk);
      const md = await driver.metadata();
      return {
        driver: 'cua-driver',
        driver_version: md.driverVersion || '0.73.7',
        license: 'MIT',
        embedded: md.embedded,
        platform: this.platform,
        available: driver.isAvailable() && permissions.granted,
        permissions,
      };
    } catch (err) {
      return {
        driver: 'cua-driver',
        driver_version: '0.73.7',
        license: 'MIT',
        embedded: true,
        platform: this.platform,
        available: false,
        permissions: {
          accessibility: false,
          screen_recording: false,
          granted: false,
          guidance: {
            accessibility_settings_url: MACOS_ACCESSIBILITY_SETTINGS_URL,
            screen_recording_settings_url: MACOS_SCREEN_RECORDING_SETTINGS_URL,
            message:
              err instanceof Error ? err.message : 'cua-driver failed to load',
          },
        },
        error: err instanceof Error ? err.message : String(err),
      };
    }
  }

  /** 列举本机运行中的桌面应用与窗口，自动剔除所有 L3 禁区应用。 */
  async listApps(
    params: Record<string, unknown>,
  ): Promise<Record<string, unknown>> {
    const { sdk, driver } = await this.ensureDriver();
    const permissions = this.readPermissions(sdk);
    if (this.platform === 'darwin' && !permissions.accessibility) {
      return {
        ok: false,
        driver: 'cua-driver',
        error_code: 'MACOS_PERMISSION_REQUIRED',
        error_message:
          permissions.guidance.message ??
          'macOS Accessibility permission is required.',
        permissions,
        apps: [],
      };
    }

    const runningOnly = params.running_only !== false;
    const includeWindows = params.include_windows !== false;
    const appsOut = await driver.listApps(sdk.ListAppsInput.new({}));
    const windowsOut = includeWindows
      ? await driver.listWindows(
          sdk.ListWindowsInput.new({ onScreenOnly: false }),
        )
      : { windows: [] };

    const windowsByPid = new Map<number, Array<Record<string, unknown>>>();
    for (const win of windowsOut.windows) {
      if (
        checkL3BlockedApp({
          appName: win.appName,
          windowTitle: win.title,
        }).blocked
      ) {
        continue;
      }
      if (win.pid === undefined) continue;
      const list = windowsByPid.get(win.pid) ?? [];
      list.push({
        window_id: win.windowId.toString(),
        pid: win.pid,
        app_name: win.appName,
        title: win.title,
        is_on_screen: win.isOnScreen,
        minimized: Boolean(win.minimized),
        bounds: {
          x: win.bounds.x,
          y: win.bounds.y,
          width: win.bounds.width,
          height: win.bounds.height,
        },
      });
      windowsByPid.set(win.pid, list);
    }

    const safeApps: Array<Record<string, unknown>> = [];
    for (const app of appsOut.apps) {
      if (runningOnly && !app.running) continue;
      if (
        checkL3BlockedApp({
          appName: app.name,
          bundleId: app.bundleId,
        }).blocked
      ) {
        continue;
      }
      safeApps.push({
        pid: app.pid,
        name: app.name,
        bundle_id: app.bundleId ?? null,
        running: app.running,
        active: app.active,
        windows: windowsByPid.get(app.pid) ?? [],
      });
    }

    return {
      ok: true,
      driver: 'cua-driver',
      permissions,
      apps: safeApps,
    };
  }

  private async resolveTargetWindow(
    sdk: CuaSdkModule,
    driver: CuaDriverLike,
    params: Record<string, unknown>,
  ): Promise<ResolvedTargetWindow> {
    const requestedApp = asNonEmptyString(params.app ?? params.app_name);
    const requestedBundle = asNonEmptyString(params.bundle_id);
    const requestedPid = asFiniteNumber(params.pid);
    const requestedWindowId = parseWindowIdBigInt(params.window_id);

    // 预检调用方声明的应用名与 Bundle ID
    assertNotL3Blocked({
      appName: requestedApp,
      bundleId: requestedBundle,
    });

    const appsOut = await driver.listApps(sdk.ListAppsInput.new({}));
    const runningApps = appsOut.apps.filter((item) => item.running);

    let matchedApp =
      requestedPid !== undefined
        ? runningApps.find((item) => item.pid === requestedPid)
        : undefined;

    if (!matchedApp && requestedBundle) {
      const lowerBundle = requestedBundle.toLowerCase();
      matchedApp = runningApps.find(
        (item) => (item.bundleId ?? '').toLowerCase() === lowerBundle,
      );
    }

    if (!matchedApp && requestedApp) {
      const lowerApp = requestedApp.toLowerCase();
      matchedApp =
        runningApps.find((item) => item.name.toLowerCase() === lowerApp) ??
        runningApps.find(
          (item) => (item.bundleId ?? '').toLowerCase() === lowerApp,
        ) ??
        runningApps.find((item) => item.name.toLowerCase().includes(lowerApp));
    }

    if (!matchedApp && requestedWindowId !== undefined) {
      const allWindows = await driver.listWindows(
        sdk.ListWindowsInput.new({ onScreenOnly: false }),
      );
      const exactWin = allWindows.windows.find(
        (w) => w.windowId === requestedWindowId,
      );
      if (exactWin && exactWin.pid !== undefined) {
        matchedApp = runningApps.find((a) => a.pid === exactWin.pid);
        assertNotL3Blocked({
          appName: matchedApp?.name ?? exactWin.appName,
          bundleId: matchedApp?.bundleId,
          windowTitle: exactWin.title,
        });
        return {
          pid: exactWin.pid,
          windowId: exactWin.windowId,
          appName: matchedApp?.name ?? exactWin.appName,
          bundleId: matchedApp?.bundleId ?? null,
          windowTitle: exactWin.title,
        };
      }
    }

    if (!matchedApp) {
      throw new ComputerSafetyError(
        'TARGET_APP_NOT_FOUND',
        `Target desktop application not running: ${requestedApp ?? requestedBundle ?? String(requestedPid ?? 'unknown')}.`,
      );
    }

    // 二次 L3 校验（防御通过 PID 或别名间接命中密码管理器）
    assertNotL3Blocked({
      appName: matchedApp.name,
      bundleId: matchedApp.bundleId,
    });

    const windowsOut = await driver.listWindows(
      sdk.ListWindowsInput.new({ pid: matchedApp.pid, onScreenOnly: false }),
    );
    const chosenWindow =
      requestedWindowId !== undefined
        ? windowsOut.windows.find((w) => w.windowId === requestedWindowId)
        : (windowsOut.windows.find(
            (w) => w.isOnScreen && !w.minimized && w.bounds.width > 0,
          ) ?? windowsOut.windows[0]);

    if (!chosenWindow) {
      throw new ComputerSafetyError(
        'TARGET_WINDOW_NOT_FOUND',
        `No accessible window found for "${matchedApp.name}" (pid=${matchedApp.pid}).`,
      );
    }

    assertNotL3Blocked({
      appName: matchedApp.name,
      bundleId: matchedApp.bundleId,
      windowTitle: chosenWindow.title,
    });

    return {
      pid: matchedApp.pid,
      windowId: chosenWindow.windowId,
      appName: matchedApp.name,
      bundleId: matchedApp.bundleId ?? null,
      windowTitle: chosenWindow.title,
    };
  }

  /** 后台采集目标窗口的无障碍语义树快照（绝不抢焦点，自动屏蔽密码框明文）。 */
  async captureSnapshot(
    params: Record<string, unknown>,
  ): Promise<Record<string, unknown>> {
    const { sdk, driver } = await this.ensureDriver();
    const permissions = this.readPermissions(sdk);
    if (this.platform === 'darwin' && !permissions.accessibility) {
      return {
        ok: false,
        driver: 'cua-driver',
        error_code: 'MACOS_PERMISSION_REQUIRED',
        error_message:
          permissions.guidance.message ??
          'macOS Accessibility permission is required.',
        permissions,
      };
    }

    const target = await this.resolveTargetWindow(sdk, driver, params);
    const maxElements = asFiniteNumber(params.max_elements) ?? 200;
    const maxDepth = asFiniteNumber(params.max_depth);
    const query = asNonEmptyString(params.query);

    const state = await driver.getWindowState(
      sdk.GetWindowStateInput.new({
        pid: target.pid,
        windowId: target.windowId,
        includeAccessibilityTree: true,
        includeScreenshot: false,
        maxElements: Math.max(1, Math.min(1000, Math.floor(maxElements))),
        ...(maxDepth !== undefined ? { maxDepth: Math.floor(maxDepth) } : {}),
        ...(query ? { query } : {}),
      }),
    );

    const safeElements = (state.elements ?? []).map((el) => ({
      element_index: Number(el.elementIndex),
      element_token: el.elementToken ?? null,
      role: el.role,
      depth: el.depth,
      label: el.label ?? null,
      // 严禁回读密码框明文
      value: el.isPassword ? '••••••••' : (el.value ?? null),
      enabled: el.enabled ?? null,
      selected: el.selected ?? null,
      is_password: Boolean(el.isPassword),
      actions: el.actions ?? [],
    }));

    return {
      ok: true,
      driver: 'cua-driver',
      snapshot_id: state.snapshotId ?? null,
      pid: target.pid,
      window_id: target.windowId.toString(),
      app_name: state.appName ?? target.appName,
      bundle_id: target.bundleId,
      window_title: state.windowTitle ?? target.windowTitle,
      tree_markdown: state.treeMarkdown ?? '',
      elements: safeElements,
      element_count:
        state.returnedElementCount !== undefined
          ? Number(state.returnedElementCount)
          : safeElements.length,
      total_element_count:
        state.totalElementCount !== undefined
          ? Number(state.totalElementCount)
          : safeElements.length,
      degraded: Boolean(state.degraded),
      degraded_reason: state.degradedReason ?? null,
      truncated: Boolean(state.truncated),
      truncation_hint: state.truncationHint ?? null,
    };
  }

  /** 使用原生 `ScreenCaptureKit` 后台单窗截图（绝不把窗口拉到前台）。 */
  async captureScreenshot(
    params: Record<string, unknown>,
  ): Promise<Record<string, unknown>> {
    const { sdk, driver } = await this.ensureDriver();
    const permissions = this.readPermissions(sdk);
    if (this.platform === 'darwin' && !permissions.screen_recording) {
      return {
        ok: false,
        driver: 'cua-driver',
        error_code: 'MACOS_PERMISSION_REQUIRED',
        error_message:
          permissions.guidance.message ??
          'macOS Screen Recording permission is required.',
        permissions,
      };
    }

    const scope = asNonEmptyString(params.scope) ?? 'window';
    const maxImageDimension = asFiniteNumber(params.max_image_dimension);

    if (scope === 'desktop') {
      const desktopOut = await driver.getDesktopState(
        sdk.GetDesktopStateInput.new({
          ...(maxImageDimension !== undefined
            ? { maxImageDimension: Math.floor(maxImageDimension) }
            : {}),
        }),
      );
      const image = desktopOut.images[0];
      return {
        ok: Boolean(image) && !desktopOut.isError,
        driver: 'cua-driver',
        scope: 'desktop',
        mime_type: image?.mimeType ?? 'image/png',
        data_base64: image?.dataBase64 ?? '',
        width: null,
        height: null,
        error_code: desktopOut.isError
          ? (desktopOut.errorCode ?? 'SCREENSHOT_FAILED')
          : null,
        error_message: desktopOut.isError ? desktopOut.text : null,
      };
    }

    const target = await this.resolveTargetWindow(sdk, driver, params);
    const state = await driver.getWindowState(
      sdk.GetWindowStateInput.new({
        pid: target.pid,
        windowId: target.windowId,
        includeAccessibilityTree: false,
        includeScreenshot: true,
        ...(maxImageDimension !== undefined
          ? { maxImageDimension: Math.floor(maxImageDimension) }
          : {}),
      }),
    );
    const image = state.images[0];
    return {
      ok: Boolean(image),
      driver: 'cua-driver',
      scope: 'window',
      pid: target.pid,
      window_id: target.windowId.toString(),
      app_name: state.appName ?? target.appName,
      bundle_id: target.bundleId,
      window_title: state.windowTitle ?? target.windowTitle,
      mime_type: image?.mimeType ?? state.screenshotMimeType ?? 'image/png',
      data_base64: image?.dataBase64 ?? '',
      width: state.screenshotWidth ?? null,
      height: state.screenshotHeight ?? null,
      frame_valid: state.screenshotFrameValid ?? true,
    };
  }

  /**
   * 执行桌面操控动作：
   * - 双端独立执行 L3 禁区硬拦截与破坏性快捷键硬拦截；
   * - 默认使用 `InputDeliveryMode.Background`（SkyLight `SLEventPostToPid` / AX），绝不抢前台；
   * - 返回原始执行回执（`effect` / `route` / `delivery_mode` / `evidence` / `committed`），
   *   交由 Python `verification.py` 做诚实三态归一化。
   */
  async executeAction(
    params: Record<string, unknown>,
  ): Promise<Record<string, unknown>> {
    const { sdk, driver } = await this.ensureDriver();
    const action = asNonEmptyString(params.action);
    if (!action) {
      throw new ComputerSafetyError(
        'INVALID_PARAMS',
        'Parameter "action" is required.',
      );
    }

    // 预检 L3 应用黑名单
    assertNotL3Blocked({
      appName: asNonEmptyString(params.app ?? params.app_name),
      bundleId: asNonEmptyString(params.bundle_id),
    });

    // 预检破坏性快捷键（对 keys、key+modifiers 及联合表示全部强校验，杜绝双字段绕过）
    const rawKeys = Array.isArray(params.keys)
      ? params.keys.filter((k): k is string => typeof k === 'string')
      : [];
    const singleKey = asNonEmptyString(params.key);
    const rawMods = Array.isArray(params.modifiers)
      ? params.modifiers.filter((m): m is string => typeof m === 'string')
      : [];
    if (
      action === 'hotkey' ||
      action === 'press' ||
      rawKeys.length > 0 ||
      singleKey !== undefined ||
      rawMods.length > 0
    ) {
      const hotkeyCheck = checkBlockedHotkeyFields(
        {
          keys: rawKeys,
          key: singleKey,
          modifiers: rawMods,
        },
        this.platform,
      );
      if (hotkeyCheck.blocked) {
        throw new ComputerSafetyError(
          'COMPUTER_DANGEROUS_HOTKEY_BLOCKED',
          hotkeyCheck.reason ??
            `Blocked destructive shortcut: ${hotkeyCheck.normalizedCombo}`,
          { normalized_combo: hotkeyCheck.normalizedCombo },
        );
      }
    }

    const permissions = this.readPermissions(sdk);
    if (this.platform === 'darwin' && !permissions.accessibility) {
      return {
        ok: false,
        driver: 'cua-driver',
        action,
        effect: 'refused',
        route: 'system_api',
        delivery_mode: 'not_applicable',
        error_code: 'MACOS_PERMISSION_REQUIRED',
        error_message:
          permissions.guidance.message ??
          'macOS Accessibility permission is required.',
        permissions,
      };
    }

    const scope = asNonEmptyString(params.scope) ?? 'window';
    const deliveryModeRaw =
      asNonEmptyString(params.delivery_mode) ?? 'background';
    const deliveryMode =
      deliveryModeRaw === 'foreground'
        ? sdk.InputDeliveryMode.Foreground
        : sdk.InputDeliveryMode.Background;

    let resolvedTarget: ResolvedTargetWindow | null = null;
    let actionTarget: CuaDriverModule.ActionTarget;
    if (scope === 'desktop') {
      actionTarget = sdk.ActionTarget.Desktop.new({ displayId: 'primary' });
    } else {
      resolvedTarget = await this.resolveTargetWindow(sdk, driver, params);
      actionTarget = sdk.ActionTarget.Window.new({
        pid: resolvedTarget.pid,
        windowId: resolvedTarget.windowId,
      });
    }

    try {
      if (
        action === 'click' ||
        action === 'double_click' ||
        action === 'right_click'
      ) {
        const elementToken = asNonEmptyString(
          params.ref ?? params.element_token,
        );
        const x = asFiniteNumber(params.x);
        const y = asFiniteNumber(params.y);
        let position: CuaDriverModule.ClickPosition;
        if (elementToken) {
          position = sdk.ClickPosition.Element.new({ elementToken });
        } else if (x !== undefined && y !== undefined) {
          position = sdk.ClickPosition.Coordinates.new({ x, y });
        } else {
          throw new ComputerSafetyError(
            'INVALID_PARAMS',
            'click action requires either element_token/ref or x/y coordinates.',
          );
        }

        const button =
          action === 'right_click'
            ? sdk.ClickButton.Right
            : sdk.ClickButton.Left;
        const count = action === 'double_click' ? 2 : 1;

        const res = await driver.click(
          sdk.ClickInput.new({
            target: actionTarget,
            position,
            deliveryMode,
            button,
            count,
          }),
        );
        return this.serializeActionResult(sdk, action, res, resolvedTarget);
      }

      if (action === 'set_value') {
        const elementToken = asNonEmptyString(
          params.ref ?? params.element_token,
        );
        const value =
          typeof params.value === 'string'
            ? params.value
            : typeof params.text === 'string'
              ? params.text
              : '';
        if (!elementToken) {
          throw new ComputerSafetyError(
            'INVALID_PARAMS',
            'set_value requires element_token / ref from snapshot.',
          );
        }
        const toolRes = await driver.callTool(
          'set_value',
          JSON.stringify({
            element_token: elementToken,
            value,
          }),
        );
        return this.serializeToolResult(action, toolRes, resolvedTarget);
      }

      if (action === 'type') {
        const text =
          typeof params.text === 'string'
            ? params.text
            : typeof params.value === 'string'
              ? params.value
              : '';
        const toolRes = await driver.typeText(
          sdk.TypeTextInput.new({
            text,
            target: actionTarget,
          }),
        );
        return this.serializeToolResult(action, toolRes, resolvedTarget);
      }

      if (action === 'press') {
        const key = asNonEmptyString(params.key);
        if (!key) {
          throw new ComputerSafetyError(
            'INVALID_PARAMS',
            'press action requires non-empty "key".',
          );
        }
        const modifiers = Array.isArray(params.modifiers)
          ? params.modifiers.filter((m): m is string => typeof m === 'string')
          : undefined;
        const toolRes = await driver.pressKey(
          sdk.PressKeyInput.new({
            key,
            target: actionTarget,
            ...(modifiers && modifiers.length > 0 ? { modifiers } : {}),
          }),
        );
        return this.serializeToolResult(action, toolRes, resolvedTarget);
      }

      if (action === 'hotkey') {
        const keys = Array.isArray(params.keys)
          ? params.keys.filter((k): k is string => typeof k === 'string')
          : [];
        if (keys.length === 0) {
          throw new ComputerSafetyError(
            'INVALID_PARAMS',
            'hotkey action requires non-empty "keys" array.',
          );
        }
        const toolRes = await driver.hotkey(
          sdk.HotkeyInput.new({
            keys,
            target: actionTarget,
          }),
        );
        return this.serializeToolResult(action, toolRes, resolvedTarget);
      }

      if (action === 'scroll') {
        const x = asFiniteNumber(params.x) ?? 0;
        const y = asFiniteNumber(params.y) ?? 0;
        const dirRaw = (
          asNonEmptyString(params.direction) ?? 'down'
        ).toLowerCase();
        const direction =
          dirRaw === 'up'
            ? sdk.ScrollDirection.Up
            : dirRaw === 'left'
              ? sdk.ScrollDirection.Left
              : dirRaw === 'right'
                ? sdk.ScrollDirection.Right
                : sdk.ScrollDirection.Down;
        const amount = asFiniteNumber(params.amount) ?? 3;
        const toolRes = await driver.scroll(
          sdk.ScrollInput.new({
            x,
            y,
            direction,
            target: actionTarget,
            amount: BigInt(Math.max(1, Math.floor(amount))),
            deliveryMode,
          }),
        );
        return this.serializeToolResult(action, toolRes, resolvedTarget);
      }

      if (action === 'drag') {
        const fromX = asFiniteNumber(params.from_x ?? params.x);
        const fromY = asFiniteNumber(params.from_y ?? params.y);
        const toX = asFiniteNumber(params.to_x);
        const toY = asFiniteNumber(params.to_y);
        if (
          fromX === undefined ||
          fromY === undefined ||
          toX === undefined ||
          toY === undefined
        ) {
          throw new ComputerSafetyError(
            'INVALID_PARAMS',
            'drag action requires from_x, from_y, to_x, and to_y.',
          );
        }
        const toolRes = await driver.drag(
          sdk.DragInput.new({
            fromX,
            fromY,
            toX,
            toY,
            target: actionTarget,
          }),
        );
        return this.serializeToolResult(action, toolRes, resolvedTarget);
      }

      throw new ComputerSafetyError(
        'UNSUPPORTED_ACTION',
        `Unsupported computer action: "${action}".`,
      );
    } catch (err) {
      if (err instanceof ComputerSafetyError) {
        throw err;
      }
      const message = err instanceof Error ? err.message : String(err);
      const isSecurityPrompt = message
        .toLowerCase()
        .includes('os_security_prompt');
      if (isSecurityPrompt) {
        throw new ComputerSafetyError(
          'HARD_BLOCKED_L3',
          `Blocked by cua-driver os_security_prompt guardrail: ${message}`,
          { reason_code: 'l3_os_security_prompt' },
        );
      }
      return {
        ok: false,
        driver: 'cua-driver',
        action,
        effect: 'refused',
        route: 'unknown',
        delivery_mode: deliveryModeRaw,
        app_name: resolvedTarget?.appName ?? null,
        bundle_id: resolvedTarget?.bundleId ?? null,
        window_id: resolvedTarget ? resolvedTarget.windowId.toString() : null,
        error_code: 'COMPUTER_DRIVER_ERROR',
        error_message: message,
      };
    }
  }

  private serializeActionResult(
    sdk: CuaSdkModule,
    action: string,
    res: CuaDriverModule.ActionResult,
    target: ResolvedTargetWindow | null,
  ): Record<string, unknown> {
    const effect = formatActionEffect(sdk, res.effect);
    const route = formatActionRoute(sdk, res.route);
    const deliveryMode = formatActionDeliveryMode(sdk, res.delivery?.mode);
    const committed = formatActionCommit(sdk, res.committed);
    const evidence = (res.evidence ?? []).map((ev) => ({
      kind: formatActionEvidenceKind(sdk, ev.kind),
      detail: ev.detail ?? null,
    }));
    const errorCode = res.error?.code ?? null;
    if (errorCode?.toLowerCase() === 'os_security_prompt') {
      throw new ComputerSafetyError(
        'HARD_BLOCKED_L3',
        res.error?.hint ??
          'Target window is an OS security / TCC / Touch ID prompt (os_security_prompt).',
        { reason_code: 'l3_os_security_prompt' },
      );
    }

    return {
      ok: effect !== 'refused',
      driver: 'cua-driver',
      action,
      effect,
      route,
      delivery_mode: deliveryMode,
      committed,
      evidence,
      summary: res.summary ?? '',
      app_name: target?.appName ?? null,
      bundle_id: target?.bundleId ?? null,
      window_id: target ? target.windowId.toString() : null,
      error_code: errorCode,
      error_message: res.error?.hint ?? null,
    };
  }

  private serializeToolResult(
    action: string,
    res: CuaDriverModule.ToolResult,
    target: ResolvedTargetWindow | null,
  ): Record<string, unknown> {
    const structured = parseJsonObjectSafe(res.structuredJson ?? res.rawJson);
    const rawErrorCode =
      res.errorCode ??
      (typeof structured.code === 'string' ? structured.code : null) ??
      (structured.error &&
      typeof structured.error === 'object' &&
      typeof (structured.error as Record<string, unknown>).code === 'string'
        ? ((structured.error as Record<string, unknown>).code as string)
        : null);

    if (
      rawErrorCode?.toLowerCase() === 'os_security_prompt' ||
      res.text.toLowerCase().includes('os_security_prompt')
    ) {
      throw new ComputerSafetyError(
        'HARD_BLOCKED_L3',
        res.text ||
          'Target window is an OS security / TCC / Touch ID prompt (os_security_prompt).',
        { reason_code: 'l3_os_security_prompt' },
      );
    }

    const deliveryObj =
      structured.delivery && typeof structured.delivery === 'object'
        ? (structured.delivery as Record<string, unknown>)
        : null;

    return {
      ok: !res.isError,
      driver: 'cua-driver',
      action,
      effect:
        typeof structured.effect === 'string'
          ? structured.effect
          : res.isError
            ? 'refused'
            : 'unverifiable',
      route:
        typeof structured.route === 'string'
          ? structured.route
          : 'synthetic_events',
      delivery_mode:
        deliveryObj && typeof deliveryObj.mode === 'string'
          ? deliveryObj.mode
          : 'background',
      committed:
        typeof structured.committed === 'string' ? structured.committed : null,
      evidence: Array.isArray(structured.evidence) ? structured.evidence : [],
      observed_value:
        typeof structured.observed_value === 'string'
          ? structured.observed_value
          : typeof structured.cell_value === 'string'
            ? structured.cell_value
            : null,
      summary:
        typeof structured.summary === 'string' ? structured.summary : res.text,
      app_name: target?.appName ?? null,
      bundle_id: target?.bundleId ?? null,
      window_id: target ? target.windowId.toString() : null,
      error_code: rawErrorCode,
      error_message: res.isError ? res.text : null,
    };
  }

  /** 优雅停机释放嵌入式 `cua-driver` 原生句柄。 */
  async dispose(): Promise<void> {
    if (this.disposed) return;
    this.disposed = true;
    const active = this.driver;
    this.driver = null;
    if (!active) return;
    try {
      await active.shutdown();
    } catch {
      // ignore shutdown errors on teardown
    }
    const destroyable = active as unknown as { uniffiDestroy?: () => void };
    if (typeof destroyable.uniffiDestroy === 'function') {
      try {
        destroyable.uniffiDestroy();
      } catch {
        // ignore native destroy errors
      }
    }
  }
}
