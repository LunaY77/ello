/**
 * Ello Computer Use 桌面侧纵深安全护栏（与 Python 侧 `services/computer/policy.py` 双端独立拦截）。
 *
 * 铁律：
 * 1. L3 绝对禁区（密码管理器、钥匙串、Apple Passwords、系统隐私设置、OS TCC/Touch ID 安全弹窗，
 *    含路径剥离、`.app`/`.exe` 后缀剥离、大小写/空白归一化、英文与中文应用名及无尾点 Bundle ID 匹配）
 *    在任何权限档位下均不可绕过，Electron 侧直接硬拒绝，绝不转发给 `cua-driver`；
 * 2. 破坏性系统快捷键（macOS `Cmd+Q` / `Cmd+Ctrl+Q` / `Cmd+Shift+Q` / `Cmd+Alt+Esc` /
 *    `Cmd+Shift+Backspace` 与 Windows `Alt+F4` / `Win+L` / `Ctrl+Shift+Esc`）双端对
 *    `keys`、`key+modifiers` 及联合组合全部硬拦截，支持 `-`/空格/`⌘`/`⌥`/`⌃`/`⇧` 与左右修饰键变体。
 */

/** 需要精确或点边界前缀匹配的 L3 Bundle ID（去掉尾点漏洞，如 `com.1password` 精确匹配且匹配 `com.1password.*`）。 */
export const L3_BLOCKED_BUNDLE_IDS: readonly string[] = [
  'com.1password',
  'com.agilebits.onepassword',
  '2bua8c4s2c.com.1password',
  'com.bitwarden',
  'org.keepassxc',
  'org.keepassx',
  'com.dashlane',
  'com.lastpass',
  'com.nordpass',
  'in.sinew.enpass',
  'com.siber.roboform',
  'com.roboform',
  'me.proton.pass',
  'ch.protonmail.pass',
  'com.apple.keychainaccess',
  'com.apple.passwords',
  'com.apple.systempreferences',
  'com.apple.systemsettings',
  'com.apple.securityagent',
  'com.apple.coreservicesuiagent',
  'com.apple.usernotificationcenter',
  'com.apple.authorizationhost',
  'com.apple.localauthentication',
];

/** 保留旧导出别名以兼容已有引用。 */
export const L3_BLOCKED_BUNDLE_PREFIXES: readonly string[] =
  L3_BLOCKED_BUNDLE_IDS;

/** 无需点边界即可按前缀匹配的特殊家族前缀（覆盖 `com.apple.LocalAuthenticationUI`、`in.sinew.Enpass-Desktop` 等）。 */
const L3_BLOCKED_BUNDLE_FAMILY_PREFIXES: readonly string[] = [
  'com.agilebits.onepassword',
  '2bua8c4s2c.com.1password',
  'in.sinew.enpass',
  'com.apple.localauthentication',
  'com.apple.securityagent',
  'com.apple.authorizationhost',
];

export const L3_BLOCKED_APP_NAMES: ReadonlySet<string> = new Set([
  '1password',
  '1password 7',
  '1password 8',
  'onepassword',
  'bitwarden',
  'keychain access',
  'keychain',
  'passwords',
  'keepassxc',
  'keepass',
  'dashlane',
  'lastpass',
  'enpass',
  'nordpass',
  'proton pass',
  'roboform',
  'system settings',
  'system preferences',
  'privacy & security',
  'securityagent',
  'coreservicesuiagent',
  'usernotificationcenter',
  'authorizationhost',
  'localauthentication',
  'localauthenticationui',
  'os_security_prompt',
  // 中文本地化系统/密码应用名称
  '钥匙串访问',
  '钥匙串',
  '密码',
  '系统设置',
  '系统偏好设置',
  '隐私与安全性',
]);

const L3_BLOCKED_NAME_KEYWORDS: readonly string[] = [
  '1password',
  'onepassword',
  'bitwarden',
  'keepass',
  'keychain',
  'dashlane',
  'lastpass',
  'enpass',
  'nordpass',
  'proton pass',
  'protonpass',
  'roboform',
  'system settings',
  'systemsettings',
  'system preferences',
  'systempreferences',
  'securityagent',
  'coreservicesuiagent',
  'usernotificationcenter',
  'authorizationhost',
  'localauthentication',
  'os_security_prompt',
  '钥匙串访问',
  '钥匙串',
  '系统设置',
  '系统偏好设置',
  '隐私与安全性',
];

const L3_BLOCKED_COMPACT_NAMES: ReadonlySet<string> = new Set(
  [...L3_BLOCKED_APP_NAMES].map((name) => name.replace(/[\s_-]+/g, '')),
);

export interface L3BlockVerdict {
  blocked: boolean;
  reasonCode: string | null;
  reason: string | null;
}

/**
 * 归一化应用名称：剥离 POSIX/Windows 路径前缀、剥离 `.app`/`.exe`/`.bin` 后缀、统一小写与单空白。
 */
export function normalizeAppNameForPolicy(raw: string | null | undefined): {
  normalized: string;
  compact: string;
} {
  let text = (raw ?? '').trim();
  if (!text) {
    return { normalized: '', compact: '' };
  }
  // 剥离尾随斜杠与路径目录（兼容 `/` 与 `\`）
  text = text.replace(/[\\/]+$/g, '');
  const parts = text.split(/[\\/]/);
  text = parts[parts.length - 1] ?? text;
  // 循环剥离可执行/包后缀
  text = text.replace(/(?:\.(?:app|exe|bin))+$/i, '');
  const normalized = text.trim().toLowerCase().replace(/\s+/g, ' ');
  const compact = normalized.replace(/[\s_-]+/g, '');
  return { normalized, compact };
}

/** 校验 Bundle ID 是否命中 L3 禁区（同时支持精确匹配、点边界前缀与家族前缀）。 */
function isBlockedBundleId(rawBundle: string | null | undefined): boolean {
  const bundle = (rawBundle ?? '').trim().toLowerCase();
  if (!bundle) return false;
  if (
    L3_BLOCKED_BUNDLE_IDS.some(
      (entry) =>
        bundle === entry ||
        bundle.startsWith(`${entry}.`) ||
        bundle.startsWith(`${entry}-`),
    )
  ) {
    return true;
  }
  return L3_BLOCKED_BUNDLE_FAMILY_PREFIXES.some((prefix) =>
    bundle.startsWith(prefix),
  );
}

/**
 * 校验目标应用名称、Bundle ID 或窗口标题是否命中 L3 绝对禁区。
 */
export function checkL3BlockedApp(target: {
  appName?: string | null;
  bundleId?: string | null;
  windowTitle?: string | null;
}): L3BlockVerdict {
  if (isBlockedBundleId(target.bundleId)) {
    return {
      blocked: true,
      reasonCode: 'l3_protected_app_bundle',
      reason: `Hard-blocked L3 target app bundle "${target.bundleId}" (password manager / keychain / OS security prompt).`,
    };
  }

  const { normalized, compact } = normalizeAppNameForPolicy(target.appName);
  if (
    normalized &&
    (L3_BLOCKED_APP_NAMES.has(normalized) ||
      L3_BLOCKED_COMPACT_NAMES.has(compact) ||
      L3_BLOCKED_NAME_KEYWORDS.some(
        (kw) => normalized.includes(kw) || compact.includes(kw),
      ))
  ) {
    return {
      blocked: true,
      reasonCode: 'l3_protected_app_name',
      reason: `Hard-blocked L3 target application "${target.appName}" (password manager / keychain / OS security prompt).`,
    };
  }

  const winTitle = (target.windowTitle ?? '').trim().toLowerCase();
  if (
    winTitle &&
    (winTitle.includes('os_security_prompt') ||
      winTitle.includes('touch id') ||
      winTitle.includes('wants to use your confidential information') ||
      winTitle.includes('privacy & security') ||
      winTitle.includes('钥匙串') ||
      winTitle.includes('隐私与安全性') ||
      winTitle.includes('触控 id') ||
      winTitle.includes('系统设置') ||
      winTitle.includes('系统偏好设置'))
  ) {
    return {
      blocked: true,
      reasonCode: 'l3_os_security_prompt',
      reason: `Hard-blocked L3 OS security/credential prompt window "${target.windowTitle}".`,
    };
  }

  return { blocked: false, reasonCode: null, reason: null };
}

const KEY_ALIASES: Readonly<Record<string, string>> = {
  // Command / Meta / Super / Win (含左右键变体)
  command: 'cmd',
  cmd: 'cmd',
  meta: 'cmd',
  super: 'cmd',
  win: 'cmd',
  windows: 'cmd',
  leftmeta: 'cmd',
  rightmeta: 'cmd',
  metaleft: 'cmd',
  metaright: 'cmd',
  meta_l: 'cmd',
  meta_r: 'cmd',
  lmeta: 'cmd',
  rmeta: 'cmd',
  commandleft: 'cmd',
  commandright: 'cmd',
  leftcommand: 'cmd',
  rightcommand: 'cmd',
  cmdleft: 'cmd',
  cmdright: 'cmd',
  leftcmd: 'cmd',
  rightcmd: 'cmd',
  super_l: 'cmd',
  super_r: 'cmd',
  leftsuper: 'cmd',
  rightsuper: 'cmd',
  superleft: 'cmd',
  superright: 'cmd',
  win_l: 'cmd',
  win_r: 'cmd',
  lwin: 'cmd',
  rwin: 'cmd',
  winleft: 'cmd',
  winright: 'cmd',
  leftwin: 'cmd',
  rightwin: 'cmd',
  windowsleft: 'cmd',
  windowsright: 'cmd',
  leftwindows: 'cmd',
  rightwindows: 'cmd',
  // Control (含左右键变体)
  control: 'ctrl',
  ctrl: 'ctrl',
  leftctrl: 'ctrl',
  rightctrl: 'ctrl',
  ctrlleft: 'ctrl',
  ctrlright: 'ctrl',
  ctrl_l: 'ctrl',
  ctrl_r: 'ctrl',
  lctrl: 'ctrl',
  rctrl: 'ctrl',
  controlleft: 'ctrl',
  controlright: 'ctrl',
  leftcontrol: 'ctrl',
  rightcontrol: 'ctrl',
  control_l: 'ctrl',
  control_r: 'ctrl',
  // Alt / Option (含左右键变体)
  option: 'alt',
  opt: 'alt',
  alt: 'alt',
  leftalt: 'alt',
  rightalt: 'alt',
  altleft: 'alt',
  altright: 'alt',
  alt_l: 'alt',
  alt_r: 'alt',
  lalt: 'alt',
  ralt: 'alt',
  optionleft: 'alt',
  optionright: 'alt',
  leftoption: 'alt',
  rightoption: 'alt',
  optleft: 'alt',
  optright: 'alt',
  leftopt: 'alt',
  rightopt: 'alt',
  // Shift (含左右键变体)
  shift: 'shift',
  leftshift: 'shift',
  rightshift: 'shift',
  shiftleft: 'shift',
  shiftright: 'shift',
  shift_l: 'shift',
  shift_r: 'shift',
  lshift: 'shift',
  rshift: 'shift',
  // Escape / Backspace / Delete
  escape: 'esc',
  esc: 'esc',
  backspace: 'backspace',
  delete: 'backspace',
  del: 'backspace',
  forwarddelete: 'backspace',
};

const EXPLICIT_WINDOWS_MODIFIERS: ReadonlySet<string> = new Set([
  'win',
  'windows',
  'super',
  'super_l',
  'super_r',
  'leftsuper',
  'rightsuper',
  'superleft',
  'superright',
  'win_l',
  'win_r',
  'lwin',
  'rwin',
  'winleft',
  'winright',
  'leftwin',
  'rightwin',
  'windowsleft',
  'windowsright',
  'leftwindows',
  'rightwindows',
]);

const MODIFIER_ORDER: Readonly<Record<string, number>> = {
  cmd: 0,
  ctrl: 1,
  alt: 2,
  shift: 3,
};

/** 将单条按键输入按 `+` / `-` / 空白 / `,` 与 macOS 符号（`⌘`/`⌥`/`⌃`/`⇧`/`⎋`/`⌫`/`⌦`）拆解为原始 token。 */
function tokenizeKeyInput(raw: string): string[] {
  const expanded = raw
    .replace(/⌘/g, ' cmd ')
    .replace(/⌥/g, ' alt ')
    .replace(/⌃/g, ' ctrl ')
    .replace(/⇧/g, ' shift ')
    .replace(/⎋/g, ' esc ')
    .replace(/[⌫⌦]/g, ' backspace ');
  return expanded
    .split(/[+\-\s,]+/)
    .map((part) => part.trim().toLowerCase())
    .filter(Boolean);
}

/**
 * 将快捷键列表（或单条快捷键字符串）规范化为可比对的有序小写签名（如 `['⌘-Q']` / `'⌘-Q'` -> `'cmd+q'`、`['Super_L', 'L']` -> `'cmd+l'`）。
 */
export function normalizeKeyCombo(keys: readonly string[] | string): string {
  const items = typeof keys === 'string' ? [keys] : keys;
  const normalized: string[] = [];
  for (const raw of items) {
    for (const token of tokenizeKeyInput(raw)) {
      const mapped = KEY_ALIASES[token] ?? token;
      if (!normalized.includes(mapped)) {
        normalized.push(mapped);
      }
    }
  }
  normalized.sort((a, b) => {
    const oa = MODIFIER_ORDER[a] ?? 100;
    const ob = MODIFIER_ORDER[b] ?? 100;
    if (oa !== ob) return oa - ob;
    return a.localeCompare(b);
  });
  return normalized.join('+');
}

const BLOCKED_HOTKEY_COMBOS: Readonly<Record<string, string>> = {
  // macOS destructive shortcuts
  'cmd+q': 'macOS Quit Application (Cmd+Q)',
  'cmd+ctrl+q': 'macOS Lock Screen (Cmd+Ctrl+Q)',
  'cmd+shift+q': 'macOS Log Out (Cmd+Shift+Q)',
  'cmd+alt+esc': 'macOS Force Quit Applications (Cmd+Alt+Esc)',
  'cmd+shift+backspace': 'macOS Empty Trash (Cmd+Shift+Backspace)',
  // Windows destructive shortcuts
  'alt+f4': 'Windows Close Window (Alt+F4)',
  'cmd+l': 'Windows Lock Screen (Win+L)',
  'ctrl+shift+esc': 'Windows Task Manager (Ctrl+Shift+Esc)',
};

export interface HotkeyBlockVerdict {
  blocked: boolean;
  normalizedCombo: string;
  reason: string | null;
}

/**
 * 校验单组按键是否命中跨平台破坏性快捷键硬拦截表。
 * 当 `platform` 为未知/空字符串时采取保守策略：同时拦截 macOS 与 Windows 全部危险热键（含 `cmd+l`）。
 */
export function checkBlockedHotkeyCombo(
  keys: readonly string[],
  platform: string | null | undefined = process.platform,
): HotkeyBlockVerdict {
  const normalized = normalizeKeyCombo(keys);
  if (!normalized) {
    return { blocked: false, normalizedCombo: '', reason: null };
  }

  const normalizedPlatform = (platform ?? '').trim().toLowerCase();
  const isKnownDarwin = normalizedPlatform === 'darwin';

  // Cmd+L on known macOS is Focus Address Bar (benign) unless explicitly expressed as Win/Super+L.
  // On Windows OR unknown platform, block cmd+l conservatively.
  if (normalized === 'cmd+l' && isKnownDarwin) {
    const explicitlyWin = keys.some((raw) =>
      tokenizeKeyInput(raw).some((tok) => EXPLICIT_WINDOWS_MODIFIERS.has(tok)),
    );
    if (!explicitlyWin) {
      return { blocked: false, normalizedCombo: normalized, reason: null };
    }
  }

  const label = BLOCKED_HOTKEY_COMBOS[normalized];
  if (label) {
    return {
      blocked: true,
      normalizedCombo: normalized,
      reason: `Hard-blocked destructive system shortcut: ${label}.`,
    };
  }
  return { blocked: false, normalizedCombo: normalized, reason: null };
}

/**
 * 对动作入参的 `keys`、`key+modifiers` 以及三者联合表示全部执行破坏性热键校验，
 * 彻底杜绝同时传 `keys: ["a"]` 与 `key: "q", modifiers: ["cmd"]` 导致的双字段绕过。
 */
export function checkBlockedHotkeyFields(
  fields: {
    keys?: readonly string[];
    key?: string | null;
    modifiers?: readonly string[];
  },
  platform: string | null | undefined = process.platform,
): HotkeyBlockVerdict {
  const rawKeys = fields.keys ?? [];
  const rawModifiers = fields.modifiers ?? [];
  const singleKey = fields.key?.trim() ? fields.key.trim() : null;

  const candidates: (readonly string[])[] = [];
  if (rawKeys.length > 0) {
    candidates.push(rawKeys);
  }
  if (singleKey || rawModifiers.length > 0) {
    candidates.push([...rawModifiers, ...(singleKey ? [singleKey] : [])]);
  }
  if (rawKeys.length > 0 && (singleKey || rawModifiers.length > 0)) {
    candidates.push([
      ...rawKeys,
      ...rawModifiers,
      ...(singleKey ? [singleKey] : []),
    ]);
  }

  let lastNormalized = '';
  for (const candidate of candidates) {
    const verdict = checkBlockedHotkeyCombo(candidate, platform);
    if (verdict.normalizedCombo) {
      lastNormalized = verdict.normalizedCombo;
    }
    if (verdict.blocked) {
      return verdict;
    }
  }
  return { blocked: false, normalizedCombo: lastNormalized, reason: null };
}
