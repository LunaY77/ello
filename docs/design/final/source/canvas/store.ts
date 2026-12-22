import { create } from 'zustand';

import type { Kind } from '../base/data';
import { app, drop, group, groups, mapNode, place, split, useApp, type Edge, type Node } from '../base/store';

import { DESKS, MESSAGES, progress, SURFACES, type Desk, type Entry } from './data';

const MAX_OPEN = 3;
export const HOME = 'home';
let n = 0;

interface S {
  desks: Desk[];
  /** 每个 Bot 停在哪件事上；'home' 表示首页。 */
  at: Record<string, string>;
  focus: Record<string, string>;
  max: string | null;
  over: boolean;
  wide: boolean;
  tick: number;
  drag: { page: string; desk: string } | null;
}
export const useDesk = create<S>(() => ({
  desks: DESKS,
  at: Object.fromEntries(app().bots.map((b) => [b.id, DESKS.find((d) => d.bot === b.id && d.place === 'open' && d.tree.t === 's')?.id ?? DESKS.find((d) => d.bot === b.id && d.place === 'open')?.id ?? HOME])),
  focus: {}, max: null, over: false, wide: innerWidth >= 1500, tick: 0, drag: null,
}));
export const st = useDesk.getState;
const set = useDesk.setState;

export const edit = (id: string, f: (d: Desk) => Desk) => { set((s) => ({ desks: s.desks.map((d) => (d.id === id ? f(d) : d)) })); };
export const log = (id: string, entry: Entry) => { edit(id, (d) => ({ ...d, log: [...d.log, entry], state: entry.to ?? d.state })); };
export const deskOf = (page: string) => {
  const all = st().desks.filter((d) => groups(d.tree).some((g) => g.tabs.includes(page)));
  return all.find((d) => d.bot === page.split(':')[0]) ?? all[0];
};

/** 去某件事。最多展开 3 件，最久没看的自动收成书脊，页面和进程都还在。 */
export function go(id: string) {
  const bot = id.split('/')[0]!;
  app().set({ bot, view: 'room', palette: false });
  set((s) => {
    let desks = s.desks.map((d) => (d.id === id ? { ...d, place: 'open' as const, used: ++n + 1000 } : d));
    const open = desks.filter((d) => d.bot === bot && d.place === 'open').sort((a, b) => a.used - b.used);
    const extra = new Set(open.slice(0, Math.max(0, open.length - MAX_OPEN)).map((d) => d.id));
    desks = desks.map((d) => (extra.has(d.id) ? { ...d, place: 'fold' as const } : d));
    return { desks, at: { ...s.at, [bot]: id }, over: false, max: null, tick: s.tick + 1 };
  });
}
export function goHome(bot = app().bot) {
  app().set({ bot, view: 'room', palette: false });
  set((s) => ({ at: { ...s.at, [bot]: HOME }, over: false, max: null, tick: s.tick + 1 }));
}
export const tuck = (id: string, to: 'fold' | 'off') => {
  edit(id, (d) => ({ ...d, place: to }));
  const { desks, at } = st();
  const bot = id.split('/')[0]!;
  if (at[bot] !== id) return;
  const next = desks.filter((d) => d.bot === bot && d.place === 'open').sort((a, b) => b.used - a.used)[0];
  if (next) go(next.id); else goHome(bot);
};

export const select = (id: string, page: string) => {
  edit(id, (d) => ({ ...d, tree: mapNode(d.tree, (y) => (y.t === 'g' && y.tabs.includes(page) ? { ...y, active: page } : y)) }));
  const g = groups(st().desks.find((d) => d.id === id)!.tree).find((x) => x.tabs.includes(page));
  if (g) set((s) => ({ focus: { ...s.focus, [id]: g.id } }));
};
/** 在这件事里打开一页：已经开着就切过去；只有对话时放到旁边，不盖住对话。 */
export const openPage = (id: string, page: string) => {
  const d = st().desks.find((x) => x.id === id)!;
  const all = groups(d.tree);
  if (!all.some((g) => g.tabs.includes(page))) {
    const side = all.find((g) => !g.tabs.some((t) => t === id || app().surfaces.find((x) => x.id === t)?.kind === 'chat'));
    edit(id, (x) => ({ ...x, tree: side ? place(x.tree, side.id, page, 'center', false) : split('row', 0.45, x.tree, group([page])) }));
  }
  select(id, page);
};
export const closePage = (id: string, page: string) => { edit(id, (d) => ({ ...d, tree: drop(d.tree, page) ?? d.tree })); set({ max: null }); };
export const resize = (id: string, node: string, r: number) => {
  const snap = [1 / 3, 0.5, 2 / 3].find((x) => Math.abs(x - r) < 0.018) ?? r;
  edit(id, (d) => ({ ...d, tree: mapNode(d.tree, (y) => (y.t === 's' && y.id === node ? { ...y, r: Math.min(0.8, Math.max(0.2, snap)) } : y)) }));
};

/** 拖放：拼到某一格旁边、合并进某一格、贴到整张桌面的边上，可以跨任务。 */
export function land(id: string, target: string | null, edge: Edge) {
  const { drag, desks } = st();
  set({ drag: null });
  if (!drag) return;
  const { page } = drag;
  const src = desks.find((d) => d.id === drag.desk)!;
  const from = groups(src.tree).find((g) => g.tabs.includes(page))!;
  const alone = from.tabs.length === 1;
  if (drag.desk === id && alone && (from.id === target || groups(src.tree).length === 1)) return;
  if (drag.desk === id && from.id === target && edge === 'center') return;
  const rest = drop(src.tree, page);
  if (!rest && drag.desk !== id) return;
  const base = drag.desk === id ? rest! : desks.find((d) => d.id === id)!.tree;
  if (drag.desk !== id) edit(drag.desk, (d) => ({ ...d, tree: rest! }));
  const clean = drop(base, page) ?? base;
  let next: Node;
  if (target) next = place(clean, target, page, edge, false);
  else {
    const g = group([page]);
    next = split(edge === 'left' || edge === 'right' ? 'row' : 'col', edge === 'left' || edge === 'top' ? 0.34 : 0.66, edge === 'left' || edge === 'top' ? g : clean, edge === 'left' || edge === 'top' ? clean : g);
  }
  edit(id, (d) => ({ ...d, tree: next }));
  select(id, page);
}
/** 拖到两件事之间：单独成为一件。 */
export function tear(after: string | null) {
  const { drag, desks } = st();
  set({ drag: null });
  if (!drag) return;
  const src = desks.find((d) => d.id === drag.desk)!;
  const rest = drop(src.tree, drag.page);
  if (!rest) return;
  const title = app().surfaces.find((x) => x.id === drag.page)?.title ?? src.title;
  const id = `${src.bot}/new${++n}`;
  edit(src.id, (d) => ({ ...d, tree: rest }));
  const made: Desk = { id, bot: src.bot, title: title === '对话' || title === '进展' ? src.title : title, state: 'running', from: null, ago: '刚刚', steps: [], log: [], kids: [], tree: group([drag.page]), place: 'open', used: 0 };
  set((s) => { const list = [...s.desks]; list.splice(after ? list.findIndex((d) => d.id === after) + 1 : list.findIndex((d) => d.bot === src.bot), 0, made); return { desks: list }; });
  go(id);
}

/* 复用上一版的内容组件，把它们的入口接到任务上 */
useApp.setState((s) => ({
  surfaces: SURFACES, msgs: { ...s.msgs, ...MESSAGES }, dragging: null,
  questions: s.questions.map((q) => ({ ...q, surface: { designer: 'designer:empty', backend: 'backend:onebot' }[q.bot] ?? q.surface })),
  enter: (bot, surface) => {
    const d = surface ? deskOf(surface) : undefined;
    if (d) { go(d.id); select(d.id, surface!); return; }
    const at = st().at[bot]!;
    if (at === HOME) goHome(bot); else go(at);
  },
  open: (kind: Kind) => {
    const { bot } = app();
    const page = `${bot}:n${++n}`;
    const title = { chat: '对话', terminal: '终端', browser: '新页面', file: '改动', doc: '文档', tasks: '', memory: '', config: '' }[kind];
    useApp.setState((x) => ({ surfaces: [...x.surfaces, { id: page, bot, kind, title }], msgs: { ...x.msgs, [page]: [] }, terms: kind === 'terminal' ? { ...x.terms, [page]: ['$ '] } : x.terms }));
    const at = st().at[bot]!;
    if (kind !== 'chat' && at !== HOME) { openPage(at, page); return; }
    const id = `${bot}/n${++n}`;
    set((x) => ({ desks: [...x.desks, { id, bot, title: kind === 'chat' ? '新任务' : title, state: 'running', from: null, ago: '刚刚', steps: [], log: [], kids: [], tree: group([page]), place: 'open', used: 0 }] }));
    go(id);
  },
}));
/* 你回答之后，任务自己往前走一步 */
useApp.subscribe((s, p) => {
  for (const q of p.questions) {
    if (s.questions.includes(q)) continue;
    const d = deskOf(q.surface);
    const said = s.msgs[q.surface]?.findLast((m) => m.who === 'me')?.text ?? '';
    if (!d) continue;
    const step = d.steps.findIndex((x) => !x[1]);
    edit(d.id, (x) => ({ ...x, ago: '刚刚', steps: said === '拒绝' ? x.steps : x.steps.map((y, i) => (i === step ? [y[0], true] : y)) }));
    log(d.id, { who: 'me', at: '刚刚', text: said, to: 'running' });
  }
});
export { progress };
