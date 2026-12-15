import {
  getOrCreateWorkerPoolSingleton,
  terminateWorkerPoolSingleton,
  type WorkerPoolManager,
  type WorkerStats,
} from '@pierre/diffs/worker';
import { useEffect, useState } from 'react';

import { MAX_DIFF_WORD_LENGTH } from './diff-model';

/** 全部 Diff 视图卸载后的空闲保活时间（ms），避免切文件/切标签反复冷启 Worker。 */
const IDLE_TERMINATE_DELAY_MS = 5000;

export const ELLO_DIFF_SHIKI_THEMES = {
  light: 'github-light-high-contrast',
  dark: 'github-dark-high-contrast',
} as const;

let activeRefCount = 0;
let workerPoolDegraded = false;
let idleTerminateTimer: ReturnType<typeof setTimeout> | null = null;
let cachedManager: WorkerPoolManager | null = null;
let pendingPrewarmedWorker: Worker | null = null;

/**
 * 检测当前环境是否具备 `@pierre/diffs` Web Component + Shadow DOM + AdoptedStyleSheets 渲染能力。
 * 在 Vitest `jsdom` 或无 Shadow DOM 环境下返回 `false`，触发零报错的语义表格优雅降级。
 */
export function isPierreDiffsRuntimeSupported(): boolean {
  if (typeof window === 'undefined' || typeof document === 'undefined') {
    return false;
  }
  if (typeof navigator !== 'undefined' && /jsdom/i.test(navigator.userAgent)) {
    return false;
  }
  if (
    typeof customElements === 'undefined' ||
    typeof ShadowRoot === 'undefined' ||
    typeof CSSStyleSheet !== 'function' ||
    typeof requestAnimationFrame !== 'function'
  ) {
    return false;
  }
  return typeof CSSStyleSheet.prototype.replaceSync === 'function';
}

/** 检测当前环境是否允许创建 Shiki 高亮 Web Worker（遇 CSP 限制或历史失败自动降级）。 */
export function canUseDiffWorkerPool(): boolean {
  if (workerPoolDegraded) return false;
  if (!isPierreDiffsRuntimeSupported()) return false;
  return typeof Worker === 'function';
}

function resolveWorkerPoolSize(): number {
  const cores =
    typeof navigator !== 'undefined' &&
    typeof navigator.hardwareConcurrency === 'number'
      ? navigator.hardwareConcurrency
      : 2;
  return Math.min(2, Math.max(1, cores - 1));
}

function createDiffHighlightWorker(): Worker {
  return new Worker(new URL('./diff-worker.ts', import.meta.url), {
    type: 'module',
  });
}

function cancelScheduledTermination(): void {
  if (idleTerminateTimer !== null) {
    clearTimeout(idleTerminateTimer);
    idleTerminateTimer = null;
  }
}

function terminatePendingPrewarmedWorker(): void {
  if (pendingPrewarmedWorker === null) return;
  const worker = pendingPrewarmedWorker;
  pendingPrewarmedWorker = null;
  try {
    worker.terminate();
  } catch {
    // 静默忽略已关闭或非标准 Worker 的终止异常
  }
}

function cleanupWorkerPool(): void {
  idleTerminateTimer = null;
  if (activeRefCount > 0) return;
  cachedManager = null;
  terminatePendingPrewarmedWorker();
  try {
    terminateWorkerPoolSingleton();
  } catch {
    // 环境已卸载或无 rAF 时静默忽略清理错误
  }
}

function scheduleIdleTermination(): void {
  cancelScheduledTermination();
  idleTerminateTimer = setTimeout(cleanupWorkerPool, IDLE_TERMINATE_DELAY_MS);
}

/**
 * 内部单点初始化共享 `WorkerPoolManager`：
 * - 先同步探活并预构造首枚 Worker，若受 CSP / 环境策略拦截同步抛错，立即置位 `workerPoolDegraded`
 *   并静默返回 `undefined` 降级主线程，防止底层池在异步重试后打印 `console.error`；
 * - 探活成功的 Worker 直接由首槽复用，零额外 Worker 开销。
 */
function ensureWorkerPoolManager(
  workerFactory: () => Worker,
): WorkerPoolManager | undefined {
  if (!canUseDiffWorkerPool()) {
    return undefined;
  }

  if (cachedManager && !cachedManager.isWorkingPool()) {
    cachedManager = null;
    terminatePendingPrewarmedWorker();
    try {
      terminateWorkerPoolSingleton();
    } catch {
      // 忽略异常池清理错误
    }
  }

  if (!cachedManager) {
    let firstWorker: Worker;
    try {
      firstWorker = workerFactory();
    } catch {
      workerPoolDegraded = true;
      cachedManager = null;
      return undefined;
    }

    terminatePendingPrewarmedWorker();
    pendingPrewarmedWorker = firstWorker;

    const wrappedWorkerFactory = (): Worker => {
      if (pendingPrewarmedWorker !== null) {
        const worker = pendingPrewarmedWorker;
        pendingPrewarmedWorker = null;
        return worker;
      }
      return workerFactory();
    };

    try {
      cachedManager = getOrCreateWorkerPoolSingleton({
        poolOptions: {
          workerFactory: wrappedWorkerFactory,
          poolSize: resolveWorkerPoolSize(),
          totalASTLRUCacheSize: 120,
          // 小型 Diff 直接主线程瞬时高亮，避免首帧闪烁；中大型 Diff 卸载至 Shiki Worker Pool
          mainThreadMaxCharacters: 4000,
          onWorkerError: (event) => {
            if (typeof event.preventDefault === 'function') {
              event.preventDefault();
            }
            workerPoolDegraded = true;
          },
        },
        highlighterOptions: {
          theme: ELLO_DIFF_SHIKI_THEMES,
          lineDiffType: 'word-alt',
          maxLineDiffLength: MAX_DIFF_WORD_LENGTH,
          tokenizeMaxLineLength: MAX_DIFF_WORD_LENGTH,
          preferredHighlighter: 'shiki-js',
        },
      });
    } catch {
      terminatePendingPrewarmedWorker();
      workerPoolDegraded = true;
      cachedManager = null;
      return undefined;
    }
  }

  return cachedManager;
}

/**
 * 供 React 首帧渲染期同步读取或预热共享 Shiki Worker Pool 单例（不直接递增引用计数）：
 * - 确保 `@pierre/diffs` 的 `<FileDiff>` 在首帧 `ref` 挂载时即可绑定有效 `workerManager`；
 * - 若当前尚无已提交组件持有引用（`activeRefCount === 0`），自动挂接空闲回收兜底定时器，
 *   避免并发渲染被中断未执行 `useEffect` 时泄漏 Worker。
 */
export function peekOrCreateDiffWorkerPool(
  workerFactory: () => Worker = createDiffHighlightWorker,
): WorkerPoolManager | undefined {
  const manager = ensureWorkerPoolManager(workerFactory);
  if (manager && activeRefCount === 0) {
    scheduleIdleTermination();
  }
  return manager;
}

/**
 * 获取或复用共享 Shiki Worker Pool 单例并递增引用计数。
 * 若环境不支持 Worker 或受 CSP 限制，则返回 `undefined`，由 `@pierre/diffs` 静默降级至主线程高亮。
 */
export function acquireDiffWorkerPool(
  workerFactory: () => Worker = createDiffHighlightWorker,
): WorkerPoolManager | undefined {
  cancelScheduledTermination();
  activeRefCount += 1;
  return ensureWorkerPoolManager(workerFactory);
}

/**
 * 释放一次 Worker Pool 引用计数；归零后在短暂空闲期后自动销毁底层 Worker，
 * 确保反复切换文件/标签不泄漏 Worker，同时避免瞬切抖动重启。
 */
export function releaseDiffWorkerPool(options?: { immediate?: boolean }): void {
  activeRefCount = Math.max(0, activeRefCount - 1);
  if (activeRefCount > 0) return;

  cancelScheduledTermination();

  if (options?.immediate) {
    cleanupWorkerPool();
    return;
  }

  scheduleIdleTermination();
}

/** 立即销毁共享 Worker Pool 并重置退化状态（供测试清理或极端错误恢复使用）。 */
export function resetDiffWorkerPool(): void {
  cancelScheduledTermination();
  activeRefCount = 0;
  workerPoolDegraded = false;
  cachedManager = null;
  terminatePendingPrewarmedWorker();
  try {
    terminateWorkerPoolSingleton();
  } catch {
    // 静默忽略非浏览器清理异常
  }
}

/** 返回当前 Worker Pool 引用计数与运行态快照（供诊断与单测断言）。 */
export function getDiffWorkerPoolSnapshot(): {
  refCount: number;
  degraded: boolean;
  hasManager: boolean;
  stats: WorkerStats | null;
} {
  return {
    refCount: activeRefCount,
    degraded: workerPoolDegraded,
    hasManager: cachedManager !== null,
    stats: cachedManager ? cachedManager.getStats() : null,
  };
}

/**
 * React Hook：首帧同步获取共享 Shiki Worker Pool 单例供 `<FileDiff>` 首次 `ref` 绑定，
 * 并在组件提交后的 `useEffect` 中对称维护引用计数与空闲回收。
 */
export function useDiffWorkerPool(
  enabled: boolean,
): WorkerPoolManager | undefined {
  const [pool, setPool] = useState<WorkerPoolManager | undefined>(() =>
    enabled ? peekOrCreateDiffWorkerPool() : undefined,
  );

  useEffect(() => {
    if (!enabled) {
      setPool(undefined);
      return undefined;
    }
    const acquired = acquireDiffWorkerPool();
    setPool(acquired);
    return () => {
      releaseDiffWorkerPool();
    };
  }, [enabled]);

  return enabled ? pool : undefined;
}
