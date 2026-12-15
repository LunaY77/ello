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

/** 供 `attachXtermWebgl` 使用的最小 xterm 终端契约（兼容单测轻量 mock）。 */
export type XtermWebglTerminalLike = Pick<XTerm, 'loadAddon'> & {
  readonly element?: HTMLElement | undefined;
};

/**
 * 为已 `open()` 的 xterm 实例挂载 `@xterm/addon-webgl`（带 Canvas/DOM 静默回退）：
 * - 必须在 `term.open(container)` 之后调用，确保 `activate()` 同步落在 `try/catch` 内，
 *   在无头 Chromium / 软件渲染环境或 WebGL2 不可用时静默回退，绝不白屏或抛控制台错误；
 * - 监听 `onContextLoss` 并在 GPU 上下文丢失时自动 `dispose()` 回退至默认渲染器；
 * - 组件卸载、标签切离或终端销毁时调用 `controller.dispose()`：先摘除监听并销毁插件，
 *   再对本次挂载捕获到的 WebGL2 `<canvas>` 显式调用 `WEBGL_lose_context.loseContext()` 并归零画布尺寸，
 *   立即向 Chromium 归还 WebGL 上下文槽位，避免反复切标签触发 16 上下文上限驱逐兄弟分屏终端。
 */
export function attachXtermWebgl(
  term: XtermWebglTerminalLike,
  options?: AttachXtermWebglOptions,
): XtermWebglController {
  const createAddon = options?.createAddon ?? (() => new WebglAddon());
  let addon: XtermWebglAddonLike | null = null;
  let contextLossSub: IDisposable | null = null;
  let webglCanvases: HTMLCanvasElement[] = [];
  let active = false;
  let disposed = false;

  const listTerminalCanvases = (): HTMLCanvasElement[] => {
    if (!term.element) return [];
    try {
      return Array.from(term.element.querySelectorAll('canvas'));
    } catch {
      return [];
    }
  };

  const existingCanvases = new Set<HTMLCanvasElement>(listTerminalCanvases());

  /** 仅捕获本次 `loadAddon` 在当前 `term.element` 下新增的可见 WebGL2 `<canvas>`，绝不触碰兄弟终端或 2D 链接层。 */
  const captureAddedWebglCanvases = (): HTMLCanvasElement[] => {
    const added: HTMLCanvasElement[] = [];
    for (const canvas of listTerminalCanvases()) {
      if (existingCanvases.has(canvas)) continue;
      if (canvas.classList.contains('xterm-link-layer')) continue;
      if (canvas.style.display === 'none') continue;
      added.push(canvas);
    }
    return added;
  };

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

    // 必须在 sub.dispose() 与 addon.dispose() 之后再显式释放 WebGL2 上下文槽位，
    // 确保不会触发 WebglRenderer 的 webglcontextlost 监听器或反向回调 onContextLoss。
    const canvases = webglCanvases;
    webglCanvases = [];
    for (const canvas of canvases) {
      try {
        const gl =
          typeof canvas.getContext === 'function'
            ? canvas.getContext('webgl2')
            : null;
        if (gl && typeof gl.getExtension === 'function') {
          const alreadyLost =
            typeof gl.isContextLost === 'function' ? gl.isContextLost() : false;
          if (!alreadyLost) {
            gl.getExtension('WEBGL_lose_context')?.loseContext();
          }
        }
      } catch {
        // 无头/mock 环境不支持 WebGL2 或 WEBGL_lose_context 时静默忽略
      }
      try {
        canvas.width = 0;
        canvas.height = 0;
      } catch {
        // 忽略只读或 mock canvas 属性异常
      }
    }

    if (fallbackReason) {
      options?.onFallback?.(fallbackReason);
    }
  };

  try {
    addon = createAddon();
    term.loadAddon(addon);
    webglCanvases = captureAddedWebglCanvases();
    contextLossSub = addon.onContextLoss(() => {
      release('context-loss');
    });
    active = true;
  } catch {
    if (webglCanvases.length === 0) {
      webglCanvases = captureAddedWebglCanvases();
    }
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
