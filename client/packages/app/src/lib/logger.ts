import { isDesktop } from './platform';

export type LogLevel = 'debug' | 'info' | 'warn' | 'error';

export type LogContext = Record<string, unknown>;

type DesktopLogFn = (
  level: LogLevel,
  message: string,
  context?: LogContext,
) => void | Promise<void>;

let cachedDesktopLog: DesktopLogFn | null | undefined;

function forwardDesktopLog(
  level: LogLevel,
  message: string,
  context?: LogContext,
): void {
  if (!isDesktop()) return;
  if (cachedDesktopLog === null) return;
  if (cachedDesktopLog) {
    try {
      void cachedDesktopLog(level, message, context);
    } catch {
      // 桌面日志桥接失败时静默回退到控制台。
    }
    return;
  }
  void import('./tauri')
    .then((mod) => {
      const record = mod as Record<string, unknown>;
      const candidate = record.tauriLog ?? record.desktopLog;
      cachedDesktopLog =
        typeof candidate === 'function' ? (candidate as DesktopLogFn) : null;
      if (cachedDesktopLog) {
        void cachedDesktopLog(level, message, context);
      }
    })
    .catch(() => {
      cachedDesktopLog = null;
    });
}

function write(level: LogLevel, message: string, context?: LogContext): void {
  forwardDesktopLog(level, message, context);
  if (typeof console === 'undefined') return;
  const fn =
    level === 'debug'
      ? console.debug
      : level === 'info'
        ? console.info
        : level === 'warn'
          ? console.warn
          : console.error;
  if (context && Object.keys(context).length > 0) {
    fn(`[ello:${level}] ${message}`, context);
  } else {
    fn(`[ello:${level}] ${message}`);
  }
}

/** 分级诊断日志；桌面端在可用时桥接 tauri-plugin-log。 */
export const logger = {
  debug(message: string, context?: LogContext): void {
    write('debug', message, context);
  },
  info(message: string, context?: LogContext): void {
    write('info', message, context);
  },
  warn(message: string, context?: LogContext): void {
    write('warn', message, context);
  },
  error(message: string, context?: LogContext): void {
    write('error', message, context);
  },
};
