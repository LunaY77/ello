import { ChevronRight, LayoutGrid, Plus } from 'lucide-react';
import { useEffect, useState } from 'react';
import { flushSync } from 'react-dom';

import type { Bot } from '../base/data';
import { AddMenu, cx, Face, useCurrent } from '../base/parts';
import { groups, useApp } from '../base/store';
import { Canvas } from '../canvas/Desk';
import { useDesk } from '../canvas/store';

import { ChatView, From, Who } from './Chat';
import type { Chat, Line } from './data';
import { AboutBot, ChatList, ChatRow, ItemList, live, RANK, Tabs, useHome } from './Lists';
import { goBot, goChat, homeOf, nav, useChat, useNav } from './store';

const calm = () => matchMedia('(prefers-reduced-motion: reduce)').matches || !('startViewTransition' in document);
export const morph = (fn: () => void) => { if (calm()) fn(); else document.startViewTransition(() => { flushSync(fn); }); };

/** 一个会话。只有你打开网页、终端、文件时，旁边才会多出东西。 */
function Stage({ id, aside }: { id: string; aside?: (l: Line, i: number) => React.ReactNode }) {
  const d = useDesk((s) => s.desks.find((x) => x.id === id))!;
  const only = d.tree.t === 'g' && groups(d.tree)[0]!.tabs.length === 1;
  return <div className={cx('stage', only && 'only')} style={{ viewTransitionName: 'sheet' }}>{only ? <ChatView key={id} id={id} aside={aside} /> : <Canvas key={id} d={d} node={d.tree} />}</div>;
}
const Add = () => <AddMenu><button className="icon" aria-label="新建"><Plus size={16} /></button></AddMenu>;

/* ---------- 变焦：会话 → 这个 Bot 的全部会话 → 所有 Bot ---------- */

function Thumb({ c, w = 260 }: { c: Chat; w?: number }) {
  const here = useNav((s) => s.at[c.bot] === c.id);
  const cur = useApp((s) => s.bot === c.bot);
  const go = () => { morph(() => { goChat(c.id); }); };
  return (
    <div className={cx('thumb', c.state)} role="button" tabIndex={0} aria-label={`打开 ${c.title}`} style={{ width: w }} onClick={go} onKeyDown={(e) => { if (e.key === 'Enter') go(); }}>
      <div className="thumb-shot" style={{ height: w * 0.66, viewTransitionName: here && cur ? 'sheet' : undefined }}><span inert aria-hidden style={{ width: 620, height: 409, transform: `scale(${w / 620})` }}><ChatView id={c.id} mini /></span></div>
      <footer>{c.from ? <Who id={c.from} size={18} /> : null}<b>{c.title}</b>{live(c) ? <i className={`mark ${c.state}`} /> : null}</footer>
    </div>
  );
}

function BotPage({ bot }: { bot: Bot }) {
  const tab = useNav((s) => s.tab);
  const chats = useNav((s) => s.chats).filter((c) => c.bot === bot.id && c.kind !== 'home' && c.kind !== 'side' && live(c)).sort((a, b) => RANK[a.state] - RANK[b.state]);
  const home = useHome(bot.id);
  return (
    <div className="page2"><div>
      <header className="who2"><Face bot={bot} size={60} dot={false} /><div><h1>{bot.name}</h1><p>{bot.role}</p></div><Tabs bot={bot.id} /></header>
      {tab === 'items' ? <ItemList bot={bot.id} /> : tab === 'about' ? <AboutBot bot={bot} /> : <><div className="thumbs"><Thumb c={home} w={290} />{chats.map((c) => <Thumb key={c.id} c={c} w={210} />)}</div><ChatList bot={bot.id} skipLive /></>}
    </div></div>
  );
}

function AllBots() {
  const { bots, folders, questions } = useApp();
  const chats = useNav((s) => s.chats);
  const asking = questions.map((q) => bots.find((b) => b.id === q.bot)!);
  const sets: [string, Bot[]][] = [['等你处理', asking], ['未分组', bots.filter((b) => !b.folder && !asking.includes(b))], ...folders.map((f): [string, Bot[]] => [f, bots.filter((b) => b.folder === f && !asking.includes(b))])];
  return (
    <div className="over">{sets.map(([t, list]) => list.length ? <section key={t}><h2 className={cx(t === '等你处理' && 'hot')}>{t}</h2><div className="lanes">{list.map((b) => {
      const mine = chats.filter((c) => c.bot === b.id && c.kind !== 'side');
      const busy = mine.filter((c) => live(c) && c.kind !== 'home').sort((x, y) => RANK[x.state] - RANK[y.state]);
      const home = mine.find((c) => c.kind === 'home')!;
      const show = (home.state === 'asking' ? [home, ...busy] : [...busy, home]).slice(0, 3);
      const rest = mine.length - show.length;
      return <div key={b.id} className={cx('lane', b.status === 'paused' && 'off')}><button className="lane-who" onClick={() => { morph(() => { goBot(b.id); }); }}><Face bot={b} size={30} /><b>{b.name}</b><small>{b.now}</small><time>{b.ago}</time></button>
        <div className="lane-row">{show.map((c) => <Thumb key={c.id} c={c} w={168} />)}{rest ? <button className="rest" onClick={() => { morph(() => { goBot(b.id); }); }}>另外 {rest} 个</button> : null}</div></div>; })}</div></section> : null)}</div>
  );
}

export function Zoom() {
  const bot = useCurrent();
  const { zoom, at, chats } = useNav();
  const count = chats.filter((c) => c.bot === bot.id && c.kind !== 'side').length;
  const chat = useChat(at[bot.id]!);
  const to = (z: 1 | 2 | 3) => { morph(() => { useNav.setState({ zoom: z }); }); };
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (!e.metaKey || (e.key !== 'ArrowUp' && e.key !== 'ArrowDown') || /^(TEXTAREA|INPUT)$/.test((e.target as HTMLElement).tagName)) return;
      e.preventDefault();
      const z = nav().zoom + (e.key === 'ArrowUp' ? 1 : -1);
      if (z >= 1 && z <= 3) to(z as 1 | 2 | 3);
    };
    addEventListener('keydown', onKey);
    return () => { removeEventListener('keydown', onKey); };
  });
  return (
    <>
      <div className="bar ways">
        <button className={cx('way', zoom === 3 && 'on')} title="⌘↑" onClick={() => { to(3); }}><LayoutGrid size={15} />所有 Bot</button>
        {zoom < 3 ? <button className={cx('way', zoom === 2 && 'on')} title={zoom === 1 ? '⌘↑' : undefined} onClick={() => { to(2); }}><Face bot={bot} size={20} dot={false} />{bot.name}的会话<small>{count}</small></button> : null}
        {zoom === 1 ? <><h2>{chat.title}</h2><From id={chat.id} /></> : null}
        <span className="gap" />{zoom < 3 ? <Add /> : null}</div>
      {zoom === 1 ? <Stage id={chat.id} /> : zoom === 2 ? <BotPage key={bot.id} bot={bot} /> : <AllBots />}
    </>
  );
}

export { homeOf };
