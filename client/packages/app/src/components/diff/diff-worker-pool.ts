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

/**
 * 获取或复用共享 Shiki Worker Pool 单例并递增引用计数。
 * 若环境不支持 Worker 或受 CSP 限制，则返回 `undefined`，由 `@pierre/diffs` 静默降级至主线程高亮。
 */
export function acquireDiffWorkerPool(
  workerFactory: () => Worker = createDiffHighlightWorker,
): WorkerPoolManager | undefined {
  cancelScheduledTermination();
  activeRefCount += 1;

  if (!canUseDiffWorkerPool()) {
    return undefined;
  }

  if (cachedManager && !cachedManager.isWorkingPool()) {
    cachedManager = null;
  }

  if (!cachedManager) {
    try {
      cachedManager = getOrCreateWorkerPoolSingleton({
        poolOptions: {
          workerFactory,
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
      workerPoolDegraded = true;
      cachedManager = null;
      return undefined;
    }
  }

  return cachedManager;
}

/**
 * 释放一次 Worker Pool 引用计数；归零后在短暂空闲期后自动销毁底层 Worker，
 * 确保反复切换文件/标签不泄漏 Worker，同时避免瞬切抖动重启。
 */
export function releaseDiffWorkerPool(options?: { immediate?: boolean }): void {
  activeRefCount = Math.max(0, activeRefCount - 1);
  if (activeRefCount > 0) return;

  cancelScheduledTermination();

  const cleanup = () => {
    idleTerminateTimer = null;
    if (activeRefCount > 0) return;
    cachedManager = null;
    try {
      terminateWorkerPoolSingleton();
    } catch {
      // 环境已卸载或无 rAF 时静默忽略清理错误
    }
  };

  if (options?.immediate) {
    cleanup();
    return;
  }

  idleTerminateTimer = setTimeout(cleanup, IDLE_TERMINATE_DELAY_MS);
}

/** 立即销毁共享 Worker Pool 并重置退化状态（供测试清理或极端错误恢复使用）。 */
export function resetDiffWorkerPool(): void {
  cancelScheduledTermination();
  activeRefCount = 0;
  workerPoolDegraded = false;
  cachedManager = null;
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

/** React Hook：在组件挂载期间自动持有共享 Shiki Worker Pool 引用，卸载时安全归还。 */
export function useDiffWorkerPool(
  enabled: boolean,
): WorkerPoolManager | undefined {
  const [pool, setPool] = useState<WorkerPoolManager | undefined>(undefined);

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
