export type Theme = 'system' | 'light' | 'dark';

export const FONT_SIZE = { min: 12, max: 18, default: 14 } as const;

/** 外观：主题与根字号。 */
export interface PrefsAppearanceState {
  theme: Theme;
  /** 根字号 px，12..18；Web 版不暴露设置，恒为 14。 */
  fontSize: number;
}

export const initialAppearanceState: PrefsAppearanceState = {
  theme: 'system',
  fontSize: FONT_SIZE.default,
};
