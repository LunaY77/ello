import { WebglAddon } from '@xterm/addon-webgl';
import type {
  IDisposable,
  ITerminalAddon,
  Terminal as XTerm,
} from '@xterm/xterm';

/** 终端 WebGL2 渲染器控制器，提供状态查询与幂等上下文释放。 */
export interface XtermWebglController {
  /** 当前是否处于 WebGL2 渲染激活态（初始化失败、上下文丢失或已释放时为 false）。 */
  readonly active: boolean;
  /** 幂等释放 WebGL 插件并解除上下文丢失监听，自动回退至 xterm 默认渲染器。 */
  dispose: () => void;
}

/** 供单测注入的最小 WebglAddon 契约。 */
export interface XtermWebglAddonLike extends ITerminalAddon {
  onContextLoss: (listener: () => void) => IDisposable;
}

/** WebGL 挂载失败或上下文丢失时的回退原因。 */
export type XtermWebglFallbackReason = 'init-error' | 'context-loss';

export interface AttachXtermWebglOptions {
  /** 可选自定义构造工厂（单测注入用，生产默认创建真实 `WebglAddon`）。 */
  createAddon?: () => XtermWebglAddonLike;
  /** 初始化失败或 GPU 上下文丢失并回退至默认渲染器时回调。 */
  onFallback?: (reason: XtermWebglFallbackReason) => void;
}

/**
 * 为已 `open()` 的 xterm 实例挂载 `@xterm/addon-webgl`（带 Canvas/DOM 静默回退）：
 * - 必须在 `term.open(container)` 之后调用，确保 `activate()` 同步落在 `try/catch` 内，
 *   在无头 Chromium / 软件渲染环境或 WebGL2 不可用时静默回退，绝不白屏或抛控制台错误；
 * - 监听 `onContextLoss` 并在 GPU 上下文丢失时自动 `dispose()` 回退至默认渲染器；
 * - 组件卸载、标签切离或终端销毁时调用 `controller.dispose()` 及时归还浏览器 WebGL 上下文槽位。
 */
export function attachXtermWebgl(
  term: Pick<XTerm, 'loadAddon'>,
  options?: AttachXtermWebglOptions,
): XtermWebglController {
  const createAddon = options?.createAddon ?? (() => new WebglAddon());
  let addon: XtermWebglAddonLike | null = null;
  let contextLossSub: IDisposable | null = null;
  let active = false;
  let disposed = false;

  const release = (fallbackReason?: XtermWebglFallbackReason): void => {
    if (disposed) return;
    disposed = true;
    active = false;

    const sub = contextLossSub;
    contextLossSub = null;
    try {
      sub?.dispose();
    } catch {
      // 忽略释放阶段的监听清理异常
    }

    const currentAddon = addon;
    addon = null;
    try {
      currentAddon?.dispose();
    } catch {
      // 终端已先销毁或渲染器已卸载时静默忽略
    }

    if (fallbackReason) {
      options?.onFallback?.(fallbackReason);
    }
  };

  try {
    addon = createAddon();
    term.loadAddon(addon);
    contextLossSub = addon.onContextLoss(() => {
      release('context-loss');
    });
    active = true;
  } catch {
    release('init-error');
  }

  return {
    get active() {
      return active;
    },
    dispose() {
      release();
    },
  };
}
