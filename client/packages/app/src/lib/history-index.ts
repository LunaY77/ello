/**
 * 给地址栏里新输入的哈希补上路由器的位置序号。
 *
 * 路由器给自己发起的每个历史条目写一个递增的序号（`history.state.idx`），拦截后退、前进（`useBlocker`）
 * 要靠它算出该退回几步。在地址栏里直接改哈希（或脚本改 `location.hash`）产生的条目没有序号，
 * 路由器只能放行，有未保存的修改也拦不住。这里在路由器处理这次 `popstate` 之前，把当前序号加一写给它，
 * 让它当作一次普通的前进，之后后退、前进也都有序号。
 *
 * 监听必须先于路由器自己的监听登记，所以 `installHistoryIndex` 要在创建路由器之前调用；
 * 创建之后再用 `followHistoryIndex` 跟着路由器记下当前序号。
 */
let installed = false;
let last = 0;

function indexOf(state: unknown): number | null {
  const idx = (state as { idx?: unknown } | null)?.idx;
  return typeof idx === 'number' ? idx : null;
}

export function installHistoryIndex(): void {
  if (installed) return;
  installed = true;
  last = indexOf(window.history.state) ?? 0;
  window.addEventListener('popstate', () => {
    if (indexOf(window.history.state) !== null) return;
    window.history.replaceState(
      { usr: null, key: 'default', idx: last + 1 },
      '',
    );
  });
}

export function followHistoryIndex(router: {
  subscribe(listener: () => void): () => void;
}): () => void {
  return router.subscribe(() => {
    const idx = indexOf(window.history.state);
    if (idx !== null) last = idx;
  });
}
