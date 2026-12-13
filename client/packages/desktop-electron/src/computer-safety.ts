/**
 * Ello Computer Use 桌面侧纵深安全护栏（与 Python 侧 `services/computer/policy.py` 双端独立拦截）。
 *
 * 铁律：
 * 1. L3 绝对禁区（密码管理器、钥匙串、Apple Passwords、系统隐私设置、OS TCC/Touch ID 安全弹窗）
 *    在任何权限档位下均不可绕过，Electron 侧直接硬拒绝，绝不转发给 `cua-driver`；
 * 2. 破坏性系统快捷键（macOS `Cmd+Q` / `Cmd+Ctrl+Q` / `Cmd+Shift+Q` / `Cmd+Alt+Esc` /
 *    `Cmd+Shift+Backspace` 与 Windows `Alt+F4` / `Win+L` / `Ctrl+Shift+Esc`）双端硬拦截。
 */

export const L3_BLOCKED_BUNDLE_PREFIXES: readonly string[] = [
  'com.1password.',
  'com.agilebits.onepassword',
  '2bua8c4s2c.com.1password',
  'com.bitwarden.',
  'com.apple.keychainaccess',
  'com.apple.passwords',
  'com.apple.systempreferences',
  'com.apple.systemsettings',
  'com.apple.securityagent',
  'com.apple.coreservicesuiagent',
  'com.apple.usernotificationcenter',
  'com.apple.authorizationhost',
  'com.apple.localauthentication',
  'org.keepassxc.',
  'org.keepassx.',
  'com.dashlane.',
  'com.lastpass.',
  'in.sinew.enpass',
  'com.nordpass.',
  'me.proton.pass',
  'ch.protonmail.pass',
  'com.siber.roboform',
];

export const L3_BLOCKED_APP_NAMES: ReadonlySet<string> = new Set([
  '1password',
  '1password 7',
  '1password 8',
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
  'os_security_prompt',
]);

const L3_BLOCKED_NAME_KEYWORDS: readonly string[] = [
  '1password',
  'bitwarden',
  'keepass',
  'keychain',
  'dashlane',
  'lastpass',
  'nordpass',
  'proton pass',
  'securityagent',
  'coreservicesuiagent',
  'usernotificationcenter',
  'os_security_prompt',
];

export interface L3BlockVerdict {
  blocked: boolean;
  reasonCode: string | null;
  reason: string | null;
}

/**
 * 校验目标应用名称、Bundle ID 或窗口标题是否命中 L3 绝对禁区。
 */
export function checkL3BlockedApp(target: {
  appName?: string | null;
  bundleId?: string | null;
  windowTitle?: string | null;
}): L3BlockVerdict {
  const bundle = (target.bundleId ?? '').trim().toLowerCase();
  if (
    bundle &&
    L3_BLOCKED_BUNDLE_PREFIXES.some(
      (prefix) => bundle === prefix || bundle.startsWith(prefix),
    )
  ) {
    return {
      blocked: true,
      reasonCode: 'l3_protected_app_bundle',
      reason: `Hard-blocked L3 target app bundle "${target.bundleId}" (password manager / keychain / OS security prompt).`,
    };
  }

  const appName = (target.appName ?? '').trim().toLowerCase();
  if (
    appName &&
    (L3_BLOCKED_APP_NAMES.has(appName) ||
      L3_BLOCKED_NAME_KEYWORDS.some((kw) => appName.includes(kw)))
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
      winTitle.includes('privacy & security'))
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
  command: 'cmd',
  cmd: 'cmd',
  meta: 'cmd',
  super: 'cmd',
  win: 'cmd',
  windows: 'cmd',
  control: 'ctrl',
  ctrl: 'ctrl',
  option: 'alt',
  opt: 'alt',
  alt: 'alt',
  shift: 'shift',
  escape: 'esc',
  esc: 'esc',
  backspace: 'backspace',
  delete: 'backspace',
  del: 'backspace',
  forwarddelete: 'backspace',
};

const MODIFIER_ORDER: Readonly<Record<string, number>> = {
  cmd: 0,
  ctrl: 1,
  alt: 2,
  shift: 3,
};

/**
 * 将快捷键列表规范化为可比对的按键集合（如 `['Command', 'Q']` -> `'cmd+q'`）。
 */
export function normalizeKeyCombo(keys: readonly string[]): string {
  const normalized: string[] = [];
  for (const raw of keys) {
    for (const part of raw.split('+')) {
      const token = part.trim().toLowerCase();
      if (!token) continue;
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
 * 校验组合键是否命中跨平台破坏性快捷键硬拦截表。
 */
export function checkBlockedHotkeyCombo(
  keys: readonly string[],
  platform: NodeJS.Platform = process.platform,
): HotkeyBlockVerdict {
  const normalized = normalizeKeyCombo(keys);
  if (!normalized) {
    return { blocked: false, normalizedCombo: '', reason: null };
  }

  // Cmd+L on macOS is Focus Address Bar (benign); Win+L is Windows Lock Screen.
  // Block `cmd+l` if raw input explicitly used `win`/`super` OR on Windows platform.
  if (normalized === 'cmd+l') {
    const explicitlyWin = keys.some((raw) =>
      raw
        .split('+')
        .some((p) =>
          ['win', 'windows', 'super'].includes(p.trim().toLowerCase()),
        ),
    );
    if (platform !== 'win32' && !explicitlyWin) {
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
