import { ArrowDown, ArrowUp, CornerUpLeft, MessageCircleQuestion, X } from 'lucide-react';
import { useEffect, useLayoutEffect, useRef, useState } from 'react';

import { custom, Proof, Row, WORD } from '../chat/Chat';
import type { Item, Line } from '../chat/data';
import { aside, goChat, patch, useChat, useNav } from '../chat/store';
import { Ask, cx, Face, NextUp } from '../base/parts';
import { app, useApp, useBot } from '../base/store';

import { ASK_ITEM } from './data';
import { lastMark, linesOf, openItem, order, tag, useIt } from './store';

type Told = ReturnType<typeof linesOf>[number];
const useItems = (chat: string) => order(useNav((s) => s.items).filter((x) => x.chat === chat));
const useTold = (chat: string) => { const c = useChat(chat); const more = useApp((s) => s.msgs[chat]) as Line[] | undefined; return linesOf(chat, c.lines, more ?? [], useNav((s) => s.items).filter((x) => x.chat === chat)); };

/** 这个会话里有哪些事：开着的直接列出，办完的收在后面。 */
function Things({ chat }: { chat: string }) {
  const items = useItems(chat);
  const open = useIt((s) => s.open);
  const [all, setAll] = useState(false);
  if (!items.length) return null;
  const done = items.filter((x) => x.state === 'done');
  const shown = all ? items : items.filter((x) => x.state !== 'done' || x.id === open);
  return (
    <div className="things" role="group" aria-label="这个会话里的任务">
      {shown.map((x) => <button key={x.id} aria-pressed={open === x.id} className={cx('thing', open === x.id && 'on')} onClick={() => { if (open === x.id) useIt.setState({ open: null, hit: null }); else openItem(x.id); }}><i className={`mark ${x.state}`} />{x.title}</button>)}
      {done.length ? <button className="thing quiet" aria-expanded={all} onClick={() => { setAll(!all); }}>{all ? '收起' : `已完成 ${done.length}`}</button> : null}
    </div>
  );
}

function Said({ chat, t, extra }: { chat: string; t: Told; extra?: string }) {
  return <div data-mark={t.line.mark} data-re={t.re} className={cx('said', extra)}><Row chat={chat} line={t.line} /></div>;
}

export function ItemChat({ id }: { id: string }) {
  const chat = useChat(id);
  const bot = useBot(chat.bot);
  const { open, hit } = useIt();
  const items = useItems(id);
  const told = useTold(id);
  const typing = useApp((s) => s.typing[id]);
  const q = useApp((s) => s.questions.find((x) => x.surface === id));
  const [text, setText] = useState('');
  const [answered, setAnswered] = useState(false);
  const had = useRef(Boolean(q));
  const flow = useRef<HTMLDivElement>(null);
  const item = items.find((x) => x.id === open);
  const ask = q;
  useEffect(() => { if (had.current && !q) setAnswered(true); had.current = Boolean(q); }, [q]);
  useEffect(() => {
    const el = flow.current;
    if (!el) return;
    const to = hit ? el.querySelector<HTMLElement>(`[data-mark="${hit.mark}"]`) : null;
    if (!to) { el.scrollTop = el.scrollHeight; return; }
    const lead = to.getBoundingClientRect().top - el.getBoundingClientRect().top + el.scrollTop;
    el.scrollTo({ top: lead - 110 });
    to.classList.remove('hit');
    requestAnimationFrame(() => { to.classList.add('hit'); });
  }, [id, hit, told.length, typing]);
  const send = () => {
    const v = text.trim();
    if (!v) return;
    setText('');
    const by = /^\/btw\s*(.*)/s.exec(v);
    if (by) { aside(id, by[1]); return; }
    if (ask && !ask.command) { app().answer(ask, v); return; }
    app().send(id, v);
    patch(id, { last: v, ago: '刚刚' });
    if (item) tag(id, item.id);
  };
  return (
    <div className={'chat'}>
      <Things chat={id} />
      <div className="chat-flow" ref={flow}>
        <div className="chat-col">
          {told.length ? null : <div className="chat-new"><Face bot={bot} size={56} dot={false} /><b>{bot.name}</b></div>}
          {told.map((t) => <Said key={t.i} chat={id} t={t} />)}
          {typing ? <div className="typing" aria-label="正在回复"><i /><i /><i /></div> : null}
        </div>
      </div>
      <div className="dock">
        {answered && !q ? <NextUp after={chat.bot} /> : null}
        <div className={cx('composer', ask && 'asking')}>
          {ask ? <Ask q={ask} /> : null}
          <div className="composer-row"><textarea rows={1} aria-label="输入" value={text} placeholder={ask && !ask.command ? '或者直接说你的想法' : item && items.length > 1 ? `接着说「${item.title}」` : `告诉${bot.name}要做什么`} onChange={(e) => { setText(e.target.value); }} onKeyDown={(e) => { if (e.key === 'Enter' && !e.shiftKey && !e.nativeEvent.isComposing) { e.preventDefault(); send(); } }} />
            {ask ? null : <span className="model">{bot.model}</span>}<button className="icon by" aria-label="旁问" title="旁问，不打断当前会话  /btw" onClick={() => { aside(id, text.trim()); setText(''); }}><MessageCircleQuestion size={16} /></button><button className="send" aria-label="发送" disabled={!text.trim()} onClick={send}><ArrowUp size={16} /></button></div>
        </div>
      </div>
    </div>
  );
}
custom.view = ItemChat;
export { CornerUpLeft, goChat, Proof, Said, useItems, useTold };
