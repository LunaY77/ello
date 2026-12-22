import { create } from 'zustand';

import { BOTS, FOLDERS, MESSAGES, QUESTIONS, SURFACES, TERMS, type Bot, type Kind, type Msg, type Question, type Surface } from './data';

export interface Group { t: 'g'; id: string; tabs: string[]; active: string }
export interface Split { t: 's'; id: string; dir: 'row' | 'col'; r: number; a: Node; b: Node }
export type Node = Group | Split;
export type Edge = 'left' | 'right' | 'top' | 'bottom' | 'center';
export type View = 'room' | 'tasks' | 'automations' | 'connectors' | 'settings';
export type Mode = 'tabs' | 'solo';

let n = 0;
const uid = (p: string) => `${p}${++n}`;
export const group = (tabs: string[], active = tabs[0]!): Group => ({ t: 'g', id: uid('g'), tabs, active });
export const split = (dir: 'row' | 'col', r: number, a: Node, b: Node): Split => ({ t: 's', id: uid('s'), dir, r, a, b });

export const groups = (x: Node): Group[] => (x.t === 'g' ? [x] : [...groups(x.a), ...groups(x.b)]);
export const mapNode = (x: Node, f: (y: Node) => Node): Node => f(x.t === 's' ? { ...x, a: mapNode(x.a, f), b: mapNode(x.b, f) } : x);
export const drop = (x: Node, tab: string): Node | null => {
  if (x.t === 'g') {
    if (!x.tabs.includes(tab)) return x;
    const at = x.tabs.indexOf(tab);
    const tabs = x.tabs.filter((id) => id !== tab);
    if (!tabs.length) return null;
    return { ...x, tabs, active: x.active === tab ? tabs[Math.max(0, at - 1)]! : x.active };
  }
  const a = drop(x.a, tab);
  const b = drop(x.b, tab);
  return a && b ? { ...x, a, b } : (a ?? b);
};
export const place = (x: Node, target: string, tab: string, edge: Edge, solo: boolean): Node =>
  mapNode(x, (y) => {
    if (y.t !== 'g' || y.id !== target) return y;
    if (edge === 'center') return solo ? { ...y, tabs: [tab], active: tab } : { ...y, tabs: [...y.tabs, tab], active: tab };
    const g = group([tab]);
    const dir = edge === 'left' || edge === 'right' ? 'row' : 'col';
    return edge === 'left' || edge === 'top' ? split(dir, 0.5, g, y) : split(dir, 0.5, y, g);
  });

const ofBot = (list: Surface[], bot: string) => list.filter((x) => x.bot === bot);

function firstTabs(bot: string): Node {
  const id = (k: string) => `${bot}:${k}`;
  if (bot === 'lead') return group([id('home'), id('scope'), id('plan')]);
  if (bot === 'frontend') return split('row', 0.46, group([id('home')]), split('col', 0.66, group([id('web'), id('file')]), group([id('term')])));
  if (bot === 'backend') return split('row', 0.54, group([id('home'), id('retry')]), split('col', 0.56, group([id('file')]), group([id('term')])));
  const all = ofBot(SURFACES, bot).map((x) => x.id);
  return all.length > 1 ? split('row', 0.5, group([all[0]!]), group(all.slice(1))) : group(all);
}
function firstSolo(bot: string): Node {
  const all = ofBot(SURFACES, bot).map((x) => x.id);
  if (bot === 'designer' || bot === 'frontend') return split('row', 0.48, group([all[0]!]), group([all[1]!]));
  return group([all[0]!]);
}

interface S {
  bots: Bot[];
  folders: string[];
  folded: string[];
  surfaces: Surface[];
  msgs: Record<string, Msg[]>;
  typing: Record<string, boolean>;
  questions: Question[];
  terms: Record<string, string[]>;
  bot: string;
  view: View;
  settingsTab: string;
  dark: boolean;
  palette: boolean;
  profile: boolean;
  trees: Record<Mode, Record<string, Node>>;
  focus: Record<string, string>;
  /** 每个 Bot 当前关注的页面；三版共用，用于定位。 */
  at: Record<string, string>;
  tick: number;
  strip: Record<string, string[]>;
  widths: Record<string, number>;
  dragging: string | null;
  enter: (bot: string, surface?: string) => void;
  show: (surface: string) => void;
  open: (kind: Kind) => void;
  close: (surface: string) => void;
  drop: (mode: Mode, target: string, edge: Edge) => void;
  ratio: (mode: Mode, id: string, r: number) => void;
  send: (surface: string, text: string) => void;
  answer: (q: Question, text: string) => void;
  moveBot: (bot: string, folder: string | null) => void;
  set: (p: Partial<S>) => void;
}

const reveal = (x: Node, tab: string, focus: string | undefined, solo: boolean): Node => {
  const has = groups(x).find((g) => g.tabs.includes(tab));
  if (has) return mapNode(x, (y) => (y.t === 'g' && y.id === has.id ? { ...y, active: tab } : y));
  const all = groups(x);
  const target = all.find((g) => g.id === focus) ?? all[0]!;
  return place(x, target.id, tab, 'center', solo);
};

export const useApp = create<S>((set, get) => ({
  bots: BOTS,
  folders: FOLDERS,
  folded: [],
  surfaces: SURFACES,
  msgs: MESSAGES,
  typing: {},
  questions: QUESTIONS,
  terms: Object.fromEntries(Object.entries(TERMS).map(([k, v]) => [k, v.lines])),
  bot: 'lead',
  view: 'room',
  settingsTab: '通用',
  dark: new URLSearchParams(location.search).get('theme') === 'dark' ||
    (!new URLSearchParams(location.search).has('theme') && matchMedia('(prefers-color-scheme: dark)').matches),
  palette: false,
  profile: false,
  trees: {
    tabs: Object.fromEntries(BOTS.map((x) => [x.id, firstTabs(x.id)])),
    solo: Object.fromEntries(BOTS.map((x) => [x.id, firstSolo(x.id)])),
  },
  focus: {},
  at: Object.fromEntries(BOTS.map((x) => [x.id, `${x.id}:home`])),
  tick: 0,
  strip: Object.fromEntries(BOTS.map((x) => [x.id, ofBot(SURFACES, x.id).map((y) => y.id)])),
  widths: {},
  dragging: null,
  set: (p) => { set(p); },
  enter: (bot, surface) => {
    set({ bot, view: 'room', palette: false });
    if (surface) get().show(surface);
    else set((s) => ({ tick: s.tick + 1 }));
  },
  show: (surface) => {
    const bot = surface.split(':')[0]!;
    set((s) => {
      const tabs = reveal(s.trees.tabs[bot]!, surface, s.focus[`tabs:${bot}`], false);
      const solo = reveal(s.trees.solo[bot]!, surface, s.focus[`solo:${bot}`], true);
      const own = (x: Node) => groups(x).find((g) => g.tabs.includes(surface))!.id;
      return {
        trees: { tabs: { ...s.trees.tabs, [bot]: tabs }, solo: { ...s.trees.solo, [bot]: solo } },
        focus: { ...s.focus, [`tabs:${bot}`]: own(tabs), [`solo:${bot}`]: own(solo) },
        at: { ...s.at, [bot]: surface },
        strip: s.strip[bot]!.includes(surface) ? s.strip : { ...s.strip, [bot]: [...s.strip[bot]!, surface] },
        tick: s.tick + 1,
      };
    });
  },
  open: (kind) => {
    const { bot, surfaces } = get();
    if (kind === 'tasks' || kind === 'memory' || kind === 'config') {
      const id = `${bot}:${kind}`;
      if (!surfaces.some((x) => x.id === id)) {
        set({ surfaces: [...surfaces, { id, bot, kind, title: { tasks: '任务', memory: '记忆', config: '设定' }[kind] }] });
      }
      get().show(id);
      return;
    }
    const id = `${bot}:${uid('new')}`;
    const title = { chat: '新对话', terminal: '终端', browser: '新页面', file: '改动', doc: '文档' }[kind];
    set((s) => ({
      surfaces: [...s.surfaces, { id, bot, kind, title }],
      msgs: { ...s.msgs, [id]: [] },
      terms: kind === 'terminal' ? { ...s.terms, [id]: ['$ '] } : s.terms,
    }));
    get().show(id);
  },
  close: (surface) => {
    const bot = surface.split(':')[0]!;
    set((s) => {
      const home = `${bot}:home`;
      const cut = (x: Node) => drop(x, surface) ?? group([home]);
      const strip = s.strip[bot]!.filter((x) => x !== surface);
      return {
        trees: { tabs: { ...s.trees.tabs, [bot]: cut(s.trees.tabs[bot]!) }, solo: { ...s.trees.solo, [bot]: cut(s.trees.solo[bot]!) } },
        strip: { ...s.strip, [bot]: strip },
        surfaces: s.surfaces.filter((x) => x.id !== surface),
        at: s.at[bot] === surface ? { ...s.at, [bot]: strip.at(-1) ?? home } : s.at,
      };
    });
  },
  drop: (mode, target, edge) => {
    const { dragging, bot, trees } = get();
    set({ dragging: null });
    if (!dragging) return;
    const tree = trees[mode][bot]!;
    const from = groups(tree).find((g) => g.tabs.includes(dragging));
    if (from?.id === target && (edge === 'center' || from.tabs.length === 1)) return;
    const rest = from ? drop(tree, dragging)! : tree;
    const next = place(rest, target, dragging, edge, mode === 'solo');
    set((s) => ({
      trees: { ...s.trees, [mode]: { ...s.trees[mode], [bot]: next } },
      focus: { ...s.focus, [`${mode}:${bot}`]: groups(next).find((g) => g.tabs.includes(dragging))!.id },
      at: { ...s.at, [bot]: dragging },
    }));
  },
  ratio: (mode, id, r) => {
    const { bot } = get();
    set((s) => ({ trees: { ...s.trees, [mode]: { ...s.trees[mode], [bot]: mapNode(s.trees[mode][bot]!, (y) => (y.t === 's' && y.id === id ? { ...y, r: Math.min(0.8, Math.max(0.2, r)) } : y)) } } }));
  },
  send: (surface, text) => {
    const push = (m: Msg) => { set((s) => ({ msgs: { ...s.msgs, [surface]: [...(s.msgs[surface] ?? []), m] } })); };
    push({ who: 'me', text });
    set((s) => ({ typing: { ...s.typing, [surface]: true } }));
    setTimeout(() => {
      set((s) => ({ typing: { ...s.typing, [surface]: false } }));
      push({ who: 'bot', text: '收到，我先看一下现在的情况，有结论马上告诉你。' });
    }, 1400);
  },
  answer: (q, text) => {
    const no = text === '拒绝';
    set((s) => ({
      questions: s.questions.filter((x) => x.id !== q.id),
      bots: s.bots.map((x) => (x.id === q.bot ? { ...x, status: no ? 'idle' : 'running', now: no ? '等你进一步说明' : q.nextNow, ago: '刚刚', tasks: x.tasks.map((t) => (t.state === 'asking' ? { ...t, state: 'running' as const } : t)) } : x)),
      msgs: { ...s.msgs, [q.surface]: [...s.msgs[q.surface]!, { who: 'me', text }] },
      typing: { ...s.typing, [q.surface]: true },
    }));
    setTimeout(() => {
      set((s) => ({
        typing: { ...s.typing, [q.surface]: false },
        msgs: { ...s.msgs, [q.surface]: [...s.msgs[q.surface]!, { who: 'bot', text: no ? '好，先不执行。需要改什么直接说。' : q.then }] },
      }));
    }, 1200);
  },
  moveBot: (bot, folder) => { set((s) => ({ bots: s.bots.map((x) => (x.id === bot ? { ...x, folder } : x)), folded: s.folded.filter((x) => x !== folder) })); },
}));

export const useBot = (id: string) => useApp((s) => s.bots.find((x) => x.id === id)!);
export const useCurrent = () => useApp((s) => s.bots.find((x) => x.id === s.bot)!);
export const app = useApp.getState;

/** 运行中的终端持续输出，切走也不会停。 */
const step: Record<string, number> = {};
setInterval(() => {
  const add: Record<string, string[]> = {};
  for (const [id, term] of Object.entries(TERMS)) {
    if (!term.feed) continue;
    step[id] = (step[id] ?? 0) + 1;
    add[id] = [...(app().terms[id] ?? []), term.feed[step[id] % term.feed.length]!].slice(-120);
  }
  useApp.setState((s) => ({ terms: { ...s.terms, ...add } }));
}, 2600);
