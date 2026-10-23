import { mkdirSync, readFileSync, renameSync, writeFileSync } from 'node:fs';
import { dirname, join } from 'node:path';

import { THEME_NAMES, type ThemeName } from '@/lib/theme/tokens';

export interface Settings {
  theme: ThemeName;
  reduced_motion: boolean;
}

export const DEFAULT_SETTINGS: Settings = {
  theme: 'dark',
  reduced_motion: false,
};

export class SettingsError extends Error {}

export function settingsPath(home: string): string {
  return join(home, 'tui', 'settings.json');
}

/** 不存在时为缺省值；JSON 损坏、未知字段或非法取值时抛 SettingsError（`<path>: <field>: <reason>`）。 */
export function loadSettings(path: string): Settings {
  let text: string;
  try {
    text = readFileSync(path, 'utf8');
  } catch (error) {
    if ((error as NodeJS.ErrnoException).code === 'ENOENT')
      return { ...DEFAULT_SETTINGS };
    throw new SettingsError(`${path}: ${(error as Error).message}`);
  }
  let value: unknown;
  try {
    value = JSON.parse(text);
  } catch (error) {
    throw new SettingsError(
      `${path}: invalid JSON: ${(error as Error).message}`,
    );
  }
  if (typeof value !== 'object' || value === null || Array.isArray(value))
    throw new SettingsError(`${path}: expected an object`);
  const settings = { ...DEFAULT_SETTINGS };
  for (const [field, raw] of Object.entries(value)) {
    if (field === 'theme') {
      if (!THEME_NAMES.includes(raw as ThemeName))
        throw new SettingsError(
          `${path}: theme: must be ${THEME_NAMES.join(' or ')}`,
        );
      settings.theme = raw as ThemeName;
    } else if (field === 'reduced_motion') {
      if (typeof raw !== 'boolean')
        throw new SettingsError(
          `${path}: reduced_motion: must be true or false`,
        );
      settings.reduced_motion = raw;
    } else {
      throw new SettingsError(`${path}: ${field}: unknown field`);
    }
  }
  return settings;
}

/** 同目录临时文件加 rename；保留其他字段的现值。 */
export function saveSettings(path: string, settings: Settings): void {
  mkdirSync(dirname(path), { recursive: true });
  const temporary = `${path}.${process.pid}.tmp`;
  writeFileSync(temporary, JSON.stringify(settings, null, 2) + '\n');
  renameSync(temporary, path);
}
