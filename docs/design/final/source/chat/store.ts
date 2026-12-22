import { create } from 'zustand';

import { SURFACES } from '../base/data';
import { app, group, groups, useApp } from '../base/store';
import { SURFACES as MORE } from '../canvas/data';
import { closePage, openPage, st, useDesk } from '../canvas/store';

import { CHATS, ITEMS, type Chat, type Item, type Line } from './data';

export type Variant = 'zoom' | 'inbox' | 'trunk';
export type Tab = 'chats' | 'items' | 'about';
interface S {
  variant: Variant;
  chats: Chat[];
  items: Item[];
  at: Record<string, string>;
  /** 1 一个会话，2 一个 Bot 的全部会话，3 所有 Bot。 */
  zoom: 1 | 2 | 3;
  tab: Tab;
  item: string | null;
}
export const homeOf = (bot: string) => `c:${bot}/home`;
export const useNav = create<S>(() => ({ variant: 'zoom', chats: CHATS, items: ITEMS, at: Object.fromEntries(app().bots.map((b) => [b.id, homeOf(b.id)])), zoom: 3, tab: 'chats', item: null }));
export const nav = useNav.getState;
const set = useNav.setState;

export const useChat = (id: string) => useNav((s) => s.chats.find((c) => c.id === id))!;
export const patch = (id: string, p: Partial<Chat>) => { set((s) => ({ chats: s.chats.map((c) => (c.id === id ? { ...c, ...p } : c)) })); };

export function goChat(id: string, item: string | null = null) {
  const bot = nav().chats.find((c) => c.id === id)!.bot;
  app().set({ bot, view: 'room', palette: false });
  set((s) => ({ at: { ...s.at, [bot]: id }, zoom: 1, item, chats: s.chats.map((c) => (c.id === id && c.state === 'unread' ? { ...c, state: 'quiet' as const } : c)) }));
  useDesk.setState({ max: null });
  if (item && nav().variant === 'inbox') openPage(id, item);
}
export const goBot = (bot: string, tab: Tab = 'chats') => { app().set({ bot, view: 'room', palette: false }); set({ zoom: 2, tab }); };

/** 任务从它所在的会话里打开：再点一次就收起。 */
/** 其他方案可以接管「打开任务」。 */
export const via: { item?: (id: string) => void } = {};
export function toggleItem(id: string) {
  if (via.item) { via.item(id); return; }
  const it = nav().items.find((x) => x.id === id)!;
  const here = nav().at[app().bot] === it.chat && nav().zoom === 1;
  if (!here) { goChat(it.chat, id); return; }
  if (nav().variant !== 'inbox') { set((s) => ({ item: s.item === id ? null : id })); return; }
  const open = groups(st().desks.find((d) => d.id === it.chat)!.tree).some((g) => g.active === id);
  if (open) closePage(it.chat, id); else openPage(it.chat, id);
}
export const note = (id: string, entry: Item['log'][number]) => { set((s) => ({ items: s.items.map((x) => (x.id === id ? { ...x, log: [...x.log, entry], state: entry.to ?? x.state } : x)) })); };

const desk = (c: Chat) => ({ id: c.id, bot: c.bot, title: c.title, state: 'running' as const, from: c.from, ago: c.ago, steps: [], log: [], kids: [], tree: group([c.id]), place: 'open' as const, used: 0 });
let n = 0;
const put = (id: string, line: Line) => { useApp.setState((s) => ({ msgs: { ...s.msgs, [id]: [...(s.msgs[id] ?? []), line] } })); };
const REPLY: [RegExp, string][] = [
  [/端口|防火墙|网络/, '正向连接不用开放端口，是 Ello 主动连出去；反向连接要在用户那边开一个端口。'],
  [/影响|兼容|老用户|升级/, '老用户不受影响。已经写在配置里的值会原样保留，默认值只对新建的连接生效。'],
  [/多久|时间|什么时候/, '大约 20 分钟，其中一半是等测试跑完。'],
];
/** 旁问：另起一份记录，带着当前会话的上下文，不打断正在做的事。 */
export function aside(of: string, question = '') {
  const parent = nav().chats.find((c) => c.id === of)!;
  const id = `s:${parent.bot}/${++n}`;
  set((s) => ({ chats: [...s.chats, { id, bot: parent.bot, title: question || '旁问', kind: 'side', from: null, of, state: 'quiet', day: 0, ago: '刚刚', last: '', lines: [] }] }));
  useApp.setState((s) => ({ msgs: { ...s.msgs, [id]: [] } }));
  openPage(of, id);
  if (question) tell(id, question);
}
export function tell(id: string, text: string) {
  const c = nav().chats.find((x) => x.id === id)!;
  if (!(useApp.getState().msgs[id] ?? []).length) { patch(id, { title: text }); put(c.of!, { who: 'did', text, side: id }); }
  put(id, { who: 'me', text });
  useApp.setState((s) => ({ typing: { ...s.typing, [id]: true } }));
  setTimeout(() => {
    useApp.setState((s) => ({ typing: { ...s.typing, [id]: false } }));
    const answer = REPLY.find(([r]) => r.test(text))?.[1] ?? '不影响正在做的事，按现在的做法继续就行。';
    put(id, { who: 'bot', text: answer });
    patch(id, { last: answer });
  }, 1000);
}
/** 只把结论带回去，过程留在旁问里。 */
export function bring(id: string) {
  const c = nav().chats.find((x) => x.id === id)!;
  useApp.setState((s) => ({ msgs: { ...s.msgs, [c.of!]: (s.msgs[c.of!] as Line[]).map((l) => (l.side === id ? { ...l, brought: c.last } : l)) } }));
  closePage(c.of!, id);
}
/** 聊大了，就转成一个正式会话，进会话列表。 */
export function promote(id: string) {
  const c = nav().chats.find((x) => x.id === id)!;
  closePage(c.of!, id);
  patch(id, { kind: 'own' });
  useDesk.setState((s) => ({ desks: [...s.desks, desk({ ...c, kind: 'own' })] }));
  goChat(id);
}
/** 主动把另一个会话放到旁边对照。 */
export function beside(id: string) {
  const here = nav().at[nav().chats.find((c) => c.id === id)!.bot]!;
  if (here === id) return;
  goChat(here);
  openPage(here, id);
}
useDesk.setState({ desks: CHATS.map(desk), wide: false });
const ASK: Record<string, string> = { designer: 'c:designer/empty', backend: 'c:backend/onebot', release: 'c:release/home' };
useApp.setState((s) => ({
  surfaces: [...SURFACES, ...MORE.filter((x) => !SURFACES.some((y) => y.id === x.id))],
  msgs: { ...s.msgs, ...Object.fromEntries(CHATS.map((c) => [c.id, []])) },
  questions: s.questions.map((q) => ({ ...q, surface: ASK[q.bot]! })),
  enter: (bot, to) => { goChat(to?.startsWith('c:') ? to : homeOf(bot)); },
  open: (kind) => {
    const { bot } = app();
    if (kind === 'chat') {
      const c: Chat = { id: `c:${bot}/new${++n}`, bot, title: '新会话', kind: 'own', from: null, state: 'quiet', day: 0, ago: '刚刚', last: '', lines: [] };
      set((x) => ({ chats: [...x.chats, c] }));
      useDesk.setState((x) => ({ desks: [...x.desks, desk(c)] }));
      useApp.setState((x) => ({ msgs: { ...x.msgs, [c.id]: [] } }));
      goChat(c.id);
      return;
    }
    const id = `${bot}:p${++n}`;
    const title = { terminal: '终端', browser: '新页面', file: '改动', doc: '文档', tasks: '', memory: '', config: '' }[kind];
    useApp.setState((x) => ({ surfaces: [...x.surfaces, { id, bot, kind, title }], terms: kind === 'terminal' ? { ...x.terms, [id]: ['$ '] } : x.terms }));
    openPage(nav().at[bot]!, id);
  },
}));
/* 回答之后，会话继续跑；有任务的话，答案也记进任务 */
useApp.subscribe((s, p) => {
  for (const q of p.questions) {
    if (s.questions.includes(q)) continue;
    const said = s.msgs[q.surface]?.findLast((m) => m.who === 'me')?.text ?? '';
    patch(q.surface, { state: said === '拒绝' ? 'quiet' : 'running', ago: '刚刚', last: said });
    const item = nav().items.find((x) => x.chat === q.surface && x.state === 'asking');
    if (item) note(item.id, { who: 'me', at: '刚刚', text: said, to: 'running' });
  }
});
