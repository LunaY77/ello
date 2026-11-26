declare const __APP_VERSION__: string | undefined;

/** 构建期环境：App 版本号。 */
export const env = {
  appVersion:
    typeof __APP_VERSION__ !== 'undefined' ? __APP_VERSION__ : '0.1.0',
} as const;
