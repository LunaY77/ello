import { describe, expect, it, vi } from 'vitest';

import {
  HIDDEN_BROWSER_BOUNDS,
  areBoundsEqual,
  computeNormalizedBounds,
  createBrowserBoundsSyncScheduler,
  isLayoutTransitionProperty,
  type BoundsRectLike,
  type BrowserBoundsTuple,
} from './browser-bounds-sync';

/** 可控虚拟帧驱动器，零真实 `setTimeout` / `sleep`。 */
function createManualFrameDriver() {
  let nextId = 1;
  const queue = new Map<number, () => void>();

  return {
    requestFrame: (cb: () => void) => {
      const id = nextId++;
      queue.set(id, cb);
      return id;
    },
    cancelFrame: (id: number) => {
      queue.delete(id);
    },
    pendingCount: () => queue.size,
    flushOneFrame: () => {
      const first = queue.entries().next();
      if (first.done) return false;
      const [id, cb] = first.value;
      queue.delete(id);
      cb();
      return true;
    },
    flushAll: (limit = 200) => {
      let count = 0;
      while (queue.size > 0 && count < limit) {
        const first = queue.entries().next();
        if (first.done) break;
        const [id, cb] = first.value;
        queue.delete(id);
        cb();
        count += 1;
      }
      return count;
    },
  };
}

describe('BrowserTabBoundsSync (pure logic)', () => {
  it('normalizes floating coordinates, clips negative left/top, and zeroes invalid or zero-area rects', () => {
    expect(
      computeNormalizedBounds(
        { left: 319.6, top: 83.4, width: 640.4, height: 719.6 },
        true,
      ),
    ).toEqual({ x: 320, y: 83, width: 640, height: 720, visible: true });

    // 四边对齐取整：left=528.51 + width=466.51 -> right=995.02 取整 995，width=466（避免独立四舍五入叠加成 996 造成 18px 缩放 2px 漂移）
    expect(
      computeNormalizedBounds(
        { left: 528.51, top: 59.51, width: 466.51, height: 544.51 },
        true,
      ),
    ).toEqual({ x: 529, y: 60, width: 466, height: 544, visible: true });

    // 局部越过左边界时，收缩可见宽度而非右移覆盖右侧内容
    expect(
      computeNormalizedBounds(
        { left: -40, top: 80, width: 500, height: 600 },
        true,
      ),
    ).toEqual({ x: 0, y: 80, width: 460, height: 600, visible: true });

    // 宽或高 <= 0 或不可见一律立即归零隐藏
    expect(
      computeNormalizedBounds(
        { left: 320, top: 84, width: 0, height: 720 },
        true,
      ),
    ).toEqual(HIDDEN_BROWSER_BOUNDS);
    expect(
      computeNormalizedBounds(
        { left: 320, top: 84, width: 640, height: -5 },
        true,
      ),
    ).toEqual(HIDDEN_BROWSER_BOUNDS);
    expect(
      computeNormalizedBounds(
        { left: 320, top: 84, width: 640, height: 720 },
        false,
      ),
    ).toEqual(HIDDEN_BROWSER_BOUNDS);
    expect(
      computeNormalizedBounds(
        { left: Number.NaN, top: 84, width: 640, height: 720 },
        true,
      ),
    ).toEqual(HIDDEN_BROWSER_BOUNDS);
    expect(computeNormalizedBounds(null, true)).toEqual(HIDDEN_BROWSER_BOUNDS);
  });

  it('filters layout transition properties and ignores color/opacity hover transitions', () => {
    expect(isLayoutTransitionProperty('width')).toBe(true);
    expect(isLayoutTransitionProperty('flex-basis')).toBe(true);
    expect(isLayoutTransitionProperty('transform')).toBe(true);
    expect(isLayoutTransitionProperty('background-color')).toBe(false);
    expect(isLayoutTransitionProperty('opacity')).toBe(false);
    expect(isLayoutTransitionProperty('color')).toBe(false);
  });

  it('emits updated bounds immediately when left shifts while width and height stay constant, and deduplicates identical frames', () => {
    const frames = createManualFrameDriver();
    let rect: BoundsRectLike = { left: 320, top: 84, width: 600, height: 700 };
    const emitted: BrowserBoundsTuple[] = [];

    const scheduler = createBrowserBoundsSyncScheduler({
      measure: () => rect,
      isVisible: () => true,
      onBoundsChange: (b) => {
        emitted.push(b);
      },
      defaultStableFrames: 3,
      defaultMinFrames: 3,
      requestFrame: frames.requestFrame,
      cancelFrame: frames.cancelFrame,
    });

    // 初始同步
    scheduler.syncNow();
    expect(emitted).toEqual([
      { x: 320, y: 84, width: 600, height: 700, visible: true },
    ]);

    // 再次同步相同矩形：零重复 IPC
    scheduler.syncNow();
    expect(emitted).toHaveLength(1);

    // 模拟侧栏折叠 500ms CSS width 过渡：hostEl 宽高不变，仅 left 逐帧平移
    scheduler.notifyTransitionStart();
    rect = { left: 240.2, top: 84, width: 600, height: 700 };
    frames.flushOneFrame();
    rect = { left: 160.4, top: 84, width: 600, height: 700 };
    frames.flushOneFrame();
    // 连续两帧四舍五入后同为 160 -> 不应重复发 IPC
    rect = { left: 159.8, top: 84, width: 600, height: 700 };
    frames.flushOneFrame();
    rect = { left: 68, top: 84, width: 600, height: 700 };
    frames.flushOneFrame();

    // 过渡结束，等待稳定帧后自动休眠
    scheduler.notifyTransitionEnd();
    const settledFrames = frames.flushAll();
    expect(settledFrames).toBeLessThan(10);
    expect(frames.pendingCount()).toBe(0);

    expect(emitted).toEqual([
      { x: 320, y: 84, width: 600, height: 700, visible: true },
      { x: 240, y: 84, width: 600, height: 700, visible: true },
      { x: 160, y: 84, width: 600, height: 700, visible: true },
      { x: 68, y: 84, width: 600, height: 700, visible: true },
    ]);

    scheduler.dispose();
  });

  it('zeroes and hides immediately on hideNow or zero-dimension rect and halts active rAF loop', () => {
    const frames = createManualFrameDriver();
    let visible = true;
    const rect: BoundsRectLike = {
      left: 320,
      top: 84,
      width: 600,
      height: 700,
    };
    const onBoundsChange = vi.fn<(bounds: BrowserBoundsTuple) => void>();

    const scheduler = createBrowserBoundsSyncScheduler({
      measure: () => rect,
      isVisible: () => visible,
      onBoundsChange,
      requestFrame: frames.requestFrame,
      cancelFrame: frames.cancelFrame,
    });

    scheduler.scheduleSettle();
    expect(frames.pendingCount()).toBe(1);
    expect(onBoundsChange).toHaveBeenLastCalledWith({
      x: 320,
      y: 84,
      width: 600,
      height: 700,
      visible: true,
    });

    // 失活隐藏：立刻归零并取消挂起帧
    visible = false;
    scheduler.hideNow();
    expect(frames.pendingCount()).toBe(0);
    expect(onBoundsChange).toHaveBeenLastCalledWith(HIDDEN_BROWSER_BOUNDS);

    // 再次调用 hideNow 不重复发 IPC
    scheduler.hideNow();
    expect(onBoundsChange).toHaveBeenCalledTimes(2);

    // 重置缓存后强制同步仍会下发一次
    visible = true;
    scheduler.resetLastSent();
    scheduler.syncNow();
    expect(onBoundsChange).toHaveBeenLastCalledWith({
      x: 320,
      y: 84,
      width: 600,
      height: 700,
      visible: true,
    });
    expect(areBoundsEqual(HIDDEN_BROWSER_BOUNDS, HIDDEN_BROWSER_BOUNDS)).toBe(
      true,
    );

    scheduler.dispose();
  });

  it('enforces maxFrames safety ceiling if a transition never emits transitionend', () => {
    const frames = createManualFrameDriver();
    const scheduler = createBrowserBoundsSyncScheduler({
      measure: () => ({ left: 100, top: 40, width: 500, height: 600 }),
      isVisible: () => true,
      onBoundsChange: () => undefined,
      maxFrames: 12,
      requestFrame: frames.requestFrame,
      cancelFrame: frames.cancelFrame,
    });

    scheduler.notifyTransitionStart();
    const executed = frames.flushAll(100);
    expect(executed).toBe(12);
    expect(frames.pendingCount()).toBe(0);
    scheduler.dispose();
  });
});
