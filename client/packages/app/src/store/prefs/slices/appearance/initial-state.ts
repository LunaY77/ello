import type { Locale } from '@/lib/i18n';

export type Theme = 'system' | 'light' | 'dark';

export const FONT_SIZE = { min: 12, max: 18, default: 14 } as const;

/** 外观与语言：主题、语言与根字号。 */
export interface PrefsAppearanceState {
  theme: Theme;
  locale: Locale;
  /** 根字号 px，12..18；Web 版不暴露设置，恒为 14。 */
  fontSize: number;
}

export const initialAppearanceState: PrefsAppearanceState = {
  theme: 'dark',
  locale: 'zh-CN',
  fontSize: FONT_SIZE.default,
};
