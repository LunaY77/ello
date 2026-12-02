import { desktopLog } from './desktop';
import { isDesktop } from './platform';

export type LogLevel = 'debug' | 'info' | 'warn' | 'error';

export type LogContext = Record<string, unknown>;

function forwardDesktopLog(
  level: LogLevel,
  message: string,
  context?: LogContext,
): void {
  if (!isDesktop()) return;
  try {
    void desktopLog(level, message, context);
  } catch {
    // 桌面日志桥接失败时静默回退到控制台。
  }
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

/** 分级诊断日志；桌面端在可用时桥接 Electron 主进程日志。 */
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
