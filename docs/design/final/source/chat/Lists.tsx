import { Columns2, ListChecks, MessageSquare, Search } from 'lucide-react';
import { useState } from 'react';

import type { Bot } from '../base/data';
import { cx, Memory } from '../base/parts';
import { useApp } from '../base/store';
import { About } from '../canvas/Home';

import { nameOf, Who, WORD } from './Chat';
import type { Chat } from './data';
import { beside, goChat, homeOf, toggleItem, useNav, type Tab } from './store';

export const live = (c: Chat) => c.state !== 'quiet';
export const RANK = { asking: 0, unread: 1, running: 2, quiet: 3 } as const;

export function ChatRow({ c }: { c: Chat }) {
  const on = useNav((s) => s.at[c.bot] === c.id && s.zoom === 1);
  const here = useNav((s) => s.at[c.bot]);
  return (
    <div className="crow-box">
      <button className={cx('crow', c.state, on && 'on')} onClick={() => { goChat(c.id); }}>
        {c.from ? <Who id={c.from} size={22} /> : <span className="own"><MessageSquare size={13} /></span>}
        <span><b>{c.title}</b><small>{c.last}</small></span><time>{live(c) ? <i className={`mark ${c.state}`} /> : null}{c.ago}</time>
      </button>
      {here === c.id ? null : <button className="icon" aria-label={`把「${c.title}」放到旁边`} title="放到当前会话旁边" onClick={() => { beside(c.id); }}><Columns2 size={14} /></button>}
    </div>
  );
}

/** 会话列表：活跃的永远在上面，安静的按日期往下沉，几十个也只占一小段。 */
export function ChatList({ bot, skipLive }: { bot: string; skipLive?: boolean }) {
  const all = useNav((s) => s.chats).filter((c) => c.bot === bot && c.kind !== 'home' && c.kind !== 'side');
  const [q, setQ] = useState('');
  const [from, setFrom] = useState<string | null>(null);
  const [more, setMore] = useState(false);
  const senders = [...new Set(all.map((c) => c.from).filter((x): x is string => Boolean(x)))];
  const hit = all.filter((c) => (c.title + c.last).includes(q) && (!from || c.from === from));
  const busy = hit.filter(live).sort((a, b) => RANK[a.state] - RANK[b.state]);
  const calm = hit.filter((c) => !live(c));
  const shown = more || q || from ? calm : calm.slice(0, 6);
  const days = [...new Set(shown.map((c) => c.day))].sort((a, b) => a - b);
  return (
    <div className="clist">
      <div className="find"><Search size={14} /><input aria-label="搜索会话" placeholder={`搜索 ${all.length + 1} 个会话`} value={q} onChange={(e) => { setQ(e.target.value); }} />
        {senders.length > 1 ? <div className="senders" role="group" aria-label="谁交代的">{senders.map((s) => <button key={s} title={`${nameOf(s)}交代的`} aria-label={`${nameOf(s)}交代的`} aria-pressed={from === s} className={cx(from === s && 'on')} onClick={() => { setFrom(from === s ? null : s); }}><Who id={s} size={20} /></button>)}</div> : null}</div>
      {skipLive && !q && !from ? null : busy.length ? <section>{busy.map((c) => <ChatRow key={c.id} c={c} />)}</section> : null}
      {days.map((d) => <section key={d}><h3>{d === 0 ? '今天' : d === 1 ? '昨天' : `${d} 天前`}</h3>{shown.filter((c) => c.day === d).map((c) => <ChatRow key={c.id} c={c} />)}</section>)}
      {calm.length > shown.length ? <button className="more" onClick={() => { setMore(true); }}>更早的 {calm.length - shown.length} 个</button> : null}
      {hit.length ? null : <p className="none">{q ? '没有找到' : '还没有别的会话'}</p>}
    </div>
  );
}

export function ItemList({ bot }: { bot: string }) {
  const chats = useNav((s) => s.chats);
  const items = useNav((s) => s.items).filter((x) => x.chat.startsWith(`c:${bot}/`));
  return (
    <div className="clist">
      {(['asking', 'running', 'done'] as const).map((s) => { const rows = items.filter((x) => x.state === s); return rows.length ? <section key={s}><h3 className={cx(s === 'asking' && 'hot')}>{WORD[s]}</h3>{rows.map((x) => (
        <button key={x.id} className="crow" onClick={() => { goChat(x.chat); toggleItem(x.id); }}><span className="own"><ListChecks size={13} /></span><span><b>{x.title}</b><small>{chats.find((c) => c.id === x.chat)?.title}</small></span><time>{x.log.at(-1)?.at}</time></button>))}</section> : null; })}
      {items.length ? null : <p className="none">没有任务</p>}
    </div>
  );
}

export function Tabs({ bot }: { bot: string }) {
  const tab = useNav((s) => s.tab);
  const chats = useNav((s) => s.chats).filter((c) => c.bot === bot && c.kind !== 'side').length;
  const items = useNav((s) => s.items).filter((x) => x.chat.startsWith(`c:${bot}/`) && x.state !== 'done').length;
  const all: [Tab, string, number][] = [['chats', '会话', chats], ['items', '任务', items], ['about', '资料', 0]];
  return <div className="tabs3" role="tablist">{all.map(([k, l, n]) => <button key={k} role="tab" aria-selected={tab === k} className={cx(tab === k && 'on')} onClick={() => { useNav.setState({ tab: k }); }}>{l}{n ? <small>{n}</small> : null}</button>)}</div>;
}
export function AboutBot({ bot }: { bot: Bot }) { return <div className="about home"><aside><About bot={bot} /></aside></div>; }
export const useHome = (bot: string) => useNav((s) => s.chats.find((c) => c.id === homeOf(bot)))!;
export { Memory, useApp };
