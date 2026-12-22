import { create } from 'zustand';

import type { Item, Line } from '../chat/data';
import { goChat, nav, useNav, via } from '../chat/store';
import { app, useApp } from '../base/store';

import { ASK_ITEM } from './data';

/** open 是会话里正看着的任务；deck 是逐件处理时摆在面前的那件；hit 让原话亮一下。 */
export const useIt = create<{ open: string | null; deck: string | null; hit: { mark: string; n: number } | null }>(() => ({ open: null, deck: null, hit: null }));
const set = useIt.setState;
let n = 0;

useNav.subscribe((s, p) => { if (s.at !== p.at || s.zoom !== p.zoom) set({ open: null, deck: null }); });
useApp.subscribe((s, p) => { if (s.view !== p.view) set({ deck: null }); });

export const itemOf = (id: string) => nav().items.find((x) => x.id === id)!;
export const lastMark = (item: Item) => item.log.findLast((x) => x.mark)?.mark;
/** 回到会话里说这件事的地方。 */
export function toSource(id: string, mark = lastMark(itemOf(id))) {
  const item = itemOf(id);
  if (nav().at[app().bot] !== item.chat || nav().zoom !== 1 || app().view !== 'room' || useIt.getState().deck) goChat(item.chat);
  set({ deck: null, open: null, hit: mark ? { mark, n: ++n } : null });
}
export function openItem(id: string) {
  const item = itemOf(id);
  app().set({ bot: item.chat.slice(2).split('/')[0]!, view: 'room', palette: false });
  set({ deck: id });
}
export const order = (items: Item[]) => {
  const wait = app().questions.map((q) => ASK_ITEM[q.id]);
  const rank = (x: Item) => (x.state === 'asking' ? wait.indexOf(x.id) : x.state === 'running' ? 100 : 200);
  return [...items].sort((a, b) => rank(a) - rank(b));
};
via.item = openItem;
useApp.setState({
  enter: (bot, to) => {
    const q = app().questions.find((x) => x.surface === to);
    const item = q && ASK_ITEM[q.id];
    if (item) openItem(item); else goChat(to?.startsWith('c:') ? to : `c:${bot}/home`);
  },
});
/** 说完的话记到对应的任务名下，之后还能从任务找回来。 */
export const tag = (chat: string, re: string) => {
  useApp.setState((s) => { const list = [...(s.msgs[chat] ?? [])] as Line[]; const i = list.findLastIndex((l) => l.who === 'me'); if (i >= 0) list[i] = { ...list[i]!, re }; return { msgs: { ...s.msgs, [chat]: list } }; });
};
useApp.subscribe((s, p) => { for (const q of p.questions) if (!s.questions.includes(q) && ASK_ITEM[q.id]) { const re = ASK_ITEM[q.id]!; queueMicrotask(() => { tag(q.surface, re); }); } });

/** 每句话属于哪件事。只有一件事的会话，整个会话都算它的。 */
export function linesOf(chat: string, base: Line[], more: Line[], items: Item[]) {
  const only = items.length === 1 ? items[0]!.id : undefined;
  let cur: string | undefined;
  return [...base, ...more].map((l, i) => {
    if (i >= base.length) { if (l.re) cur = l.re; else if (l.who === 'me') cur = undefined; }
    return { line: { ...l, item: undefined }, i, re: l.re ?? cur ?? only };
  });
}
