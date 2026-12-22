import { ArrowUp, ArrowUpLeft, ArrowUpRight, Check, ChevronDown, ChevronRight, CornerDownRight, ListChecks, MessageCircleQuestion, MessageSquare } from 'lucide-react';
import { useEffect, useRef, useState } from 'react';

import { Ask, cx, Face, KIND_ICON, NextUp, Rich } from '../base/parts';
import { app, useApp, useBot } from '../base/store';
import { extra } from '../canvas/Desk';
import { openPage } from '../canvas/store';

import type { Item, Line } from './data';
import { aside as askAside, bring, goChat, nav, note, patch, promote, tell, toggleItem, useChat, useNav } from './store';

const WORD = { asking: '等你处理', running: '进行中', done: '已完成' } as const;
const nameOf = (id: string) => app().bots.find((b) => b.id === id)?.name ?? '我';
function Who({ id, size = 20 }: { id: string; size?: number }) {
  const bot = useApp((s) => s.bots.find((x) => x.id === id));
  return bot ? <Face bot={bot} size={size} dot={false} /> : <span className="you" style={{ width: size, height: size }}>我</span>;
}
export function Proof({ chat, page }: { chat: string; page: string }) {
  const s = useApp((x) => x.surfaces.find((y) => y.id === page));
  if (!s) return null;
  const I = KIND_ICON[s.kind];
  return <button className="proof" onClick={() => { openPage(chat, page); }}><I size={14} />{s.title}</button>;
}

/** 任务详情：要做到什么、分给了谁、推进到哪。 */
export function ItemView({ id }: { id: string }) {
  const item = useNav((s) => s.items.find((x) => x.id === id))!;
  const items = useNav((s) => s.items);
  const [text, setText] = useState('');
  const add = () => { if (text.trim()) { note(id, { who: 'me', at: '刚刚', text: text.trim() }); setText(''); } };
  return (
    <div className="item-view">
      <dl><dt>做到</dt><dd>{item.goal}</dd></dl>
      {item.kids.length ? <section>{item.kids.map((k) => { const kid = items.find((x) => x.id === k)!; return <button key={k} className="kid" onClick={() => { goChat(kid.chat, k); }}><Who id={kid.chat.slice(2).split('/')[0]!} size={22} /><b>{kid.title}</b><small className={kid.state}>{WORD[kid.state]}</small><ChevronRight size={14} /></button>; })}</section> : null}
      <section className="log">{item.log.map((x, i) => (
        <div key={i} className="ev"><Who id={x.who} /><div><header><b>{nameOf(x.who)}</b>{x.to ? <em className={x.to}>{WORD[x.to]}</em> : null}<time>{x.at}</time></header><p>{x.text}</p>{x.page ? <Proof chat={item.chat} page={x.page} /> : null}</div></div>))}</section>
      <div className="note-in"><input aria-label="评论" placeholder="评论" value={text} onChange={(e) => { setText(e.target.value); }} onKeyDown={(e) => { if (e.key === 'Enter' && !e.nativeEvent.isComposing) add(); }} /><button className="send" aria-label="发送评论" disabled={!text.trim()} onClick={add}><ArrowUp size={16} /></button></div>
    </div>
  );
}
/** 会话里的任务行。没有任务的会话，就没有这一行。 */
export function ItemLine({ item }: { item: Item }) {
  const open = useNav((s) => s.item === item.id && s.variant !== 'inbox');
  const side = useNav((s) => s.variant === 'inbox');
  return (
    <div className={cx('item-line', open && 'open')}>
      <button aria-expanded={open} onClick={() => { toggleItem(item.id); }}><ListChecks size={15} /><b>{item.title}</b><small className={item.state}>{WORD[item.state]}</small>{side ? <ArrowUpRight size={14} /> : <ChevronDown size={14} />}</button>
      {open ? <ItemView id={item.id} /> : null}
    </div>
  );
}

/** 旁问在原来的会话里只留一行；带回之后，结论接在这里。 */
function SideMark({ chat, line }: { chat: string; line: Line }) {
  return <button className={cx('side-mark', line.brought && 'got')} onClick={() => { openPage(chat, line.side!); }}><MessageCircleQuestion size={14} /><span><b>{line.text}</b>{line.brought ? <small>{line.brought}</small> : null}</span></button>;
}
export function Row({ chat, line }: { chat: string; line: Line }) {
  const item = useNav((s) => s.items.find((x) => x.id === line.item));
  const to = useNav((s) => s.chats.find((c) => c.id === line.chat));
  if (to) return <button className="sent" onClick={() => { goChat(to.id); }}><CornerDownRight size={14} /><Who id={to.bot} size={18} /><span>{line.text}</span><small className={to.state}>{to.last}</small></button>;
  if (line.side) return <SideMark chat={chat} line={line} />;
  if (line.who === 'did') return <div className="did"><Check size={13} />{line.text}{line.page ? <Proof chat={chat} page={line.page} /> : null}</div>;
  return <><div className={cx('msg', line.who === 'me' ? 'me' : 'them')}><Rich text={line.text} />{line.page ? <Proof chat={chat} page={line.page} /> : null}</div>{item ? <ItemLine item={item} /> : null}</>;
}

/** 其他方案可以替换正式会话的画法；缩略图与旁问不受影响。 */
export const custom: { view?: React.ComponentType<{ id: string }> } = {};
type ChatProps = { id: string; mini?: boolean; aside?: (line: Line, i: number) => React.ReactNode };
export function ChatView(props: ChatProps) {
  const Own = custom.view;
  return Own && !props.mini && !props.aside && props.id.startsWith('c:') ? <Own id={props.id} /> : <BaseChat {...props} />;
}
function BaseChat({ id, mini, aside }: ChatProps) {
  const chat = useChat(id);
  const bot = useBot(chat.bot);
  const more = useApp((s) => s.msgs[id]) ?? [];
  const typing = useApp((s) => s.typing[id]);
  const q = useApp((s) => s.questions.find((x) => x.surface === id));
  const opened = useNav((s) => s.item);
  const [text, setText] = useState('');
  const [answered, setAnswered] = useState(false);
  const had = useRef(Boolean(q));
  const flow = useRef<HTMLDivElement>(null);
  useEffect(() => { if (had.current && !q) setAnswered(true); had.current = Boolean(q); }, [q]);
  useEffect(() => { if (!mini && flow.current && !opened) flow.current.scrollTop = flow.current.scrollHeight; }, [id, more.length, typing, mini, opened]);
  const send = () => {
    const v = text.trim();
    if (!v) return;
    setText('');
    const by = /^\/btw\s*(.*)/s.exec(v);
    if (chat.kind === 'side') tell(id, v);
    else if (by) askAside(id, by[1]);
    else if (q && !q.command) app().answer(q, v); else { app().send(id, v); patch(id, { last: v, ago: '刚刚' }); }
  };
  return (
    <div className="chat">
      <div className="chat-flow" ref={flow}><div className="chat-col">
        {chat.lines.length + more.length ? null : <div className="chat-new"><Face bot={bot} size={56} dot={false} /><b>{bot.name}</b></div>}
        {[...chat.lines, ...more].map((l, i) => aside ? <div key={i} className={cx('tr-row', l.chat && 'fork')}><div><Row chat={id} line={l} /></div><aside>{aside(l, i)}</aside></div> : <Row key={i} chat={id} line={l} />)}
        {typing ? <div className="typing" aria-label="正在回复"><i /><i /><i /></div> : null}
      </div></div>
      <div className="dock">
        {answered && !q ? <NextUp after={chat.bot} /> : null}
        <div className={cx('composer', q && 'asking')}>{q ? <Ask q={q} /> : null}
          <div className="composer-row"><textarea rows={1} value={text} aria-label="输入" tabIndex={mini ? -1 : 0} placeholder={chat.kind === 'side' ? '顺便问一句' : q && !q.command ? '或者直接说你的想法' : `告诉${bot.name}要做什么`} onChange={(e) => { setText(e.target.value); }} onKeyDown={(e) => { if (e.key === 'Enter' && !e.shiftKey && !e.nativeEvent.isComposing) { e.preventDefault(); send(); } }} />
            {q || chat.kind === 'side' ? null : <span className="model">{bot.model}</span>}{chat.kind === 'side' ? null : <button className="icon by" aria-label="旁问" title="旁问，不打断当前会话  /btw" onClick={() => { askAside(id, text.trim()); setText(''); }}><MessageCircleQuestion size={16} /></button>}<button className="send" aria-label="发送" disabled={!text.trim()} onClick={send}><ArrowUp size={16} /></button></div></div>
      </div>
    </div>
  );
}

function SideChat({ id }: { id: string }) {
  const chat = useChat(id);
  return (
    <div className="side-chat">
      <ChatView id={id} />
      {chat.last ? <div className="side-act"><button className="btn" onClick={() => { promote(id); }}>转成会话</button><button className="btn solid" onClick={() => { bring(id); }}>带回结论</button></div> : null}
    </div>
  );
}

/** 会话名旁边写清楚是谁交代的，点一下回到对方的主对话。 */
export function From({ id }: { id: string }) {
  const chat = useChat(id);
  if (!chat.from) return null;
  return <button className="from" title={`去${nameOf(chat.from)}的主对话`} onClick={() => { goChat(`c:${chat.from!}/home`); }}><ArrowUpLeft size={13} /><Who id={chat.from} size={18} />{nameOf(chat.from)}</button>;
}

extra.of = (id) => {
  if (id.startsWith('c:')) return { title: nav().chats.find((c) => c.id === id)?.title ?? '', icon: MessageSquare as never, view: <ChatView key={id} id={id} /> };
  if (id.startsWith('s:')) { const c = nav().chats.find((x) => x.id === id); return { title: c?.title ?? '旁问', icon: MessageCircleQuestion as never, view: c?.kind === 'side' ? <SideChat key={id} id={id} /> : <ChatView key={id} id={id} /> }; }
  if (id.startsWith('i:')) return { title: nav().items.find((x) => x.id === id)?.title ?? '', icon: ListChecks as never, view: <div className="item-pane"><ItemView key={id} id={id} /></div> };
  return undefined;
};
export { nameOf, Who, WORD };
