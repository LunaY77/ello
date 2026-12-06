/**
 * 一次性冷启动恢复守卫：仅在应用首次冷启动落到 `/` 且非显式新建意图时执行一次恢复重定向。
 * 点击 TabBar `+` 进入 `/new` 或带 `{ explicitNew: true }` state 时永不触发。
 */
let didBootRestore = false;

export function consumeBootRestoreGuard(): boolean {
  if (didBootRestore) return false;
  didBootRestore = true;
  return true;
}

/** 仅用于单测重置冷启动守卫。 */
export function resetBootRestoreGuard(): void {
  didBootRestore = false;
}
