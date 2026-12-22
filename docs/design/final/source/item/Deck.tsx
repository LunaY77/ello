import { ArrowUp, CornerUpLeft, X } from 'lucide-react';
import { useEffect, useRef, useState } from 'react';

import { Proof, Who, WORD } from '../chat/Chat';
import { patch, useChat, useNav } from '../chat/store';
import { Ask, cx, Face } from '../base/parts';
import { app, useApp, useBot } from '../base/store';

import { Said, useTold } from './Chat';
import { ASK_ITEM } from './data';
import { itemOf, openItem, order, tag, toSource, useIt } from './store';

/** 原话窗口：从会话里开一扇窗，停在最后说到这件事的地方，往上滑就是来龙去脉。 */
function Window({ id, look }: { id: string; look: { mark: string; n: number } | null }) {
  const item = useNav((s) => s.items.find((x) => x.id === id))!;
  const chat = useChat(item.chat);
  const told = useTold(item.chat);
  const typing = useApp((s) => s.typing[item.chat]);
  const box = useRef<HTMLDivElement>(null);
  /* 只标出任务记录指向的那几句，以及刚刚的回答；其余原样，不猜哪句属于哪件事 */
  const marks = new Set(item.log.map((x) => x.mark).filter(Boolean));
  const isOf = (t: (typeof told)[number]) => (t.line.mark ? marks.has(t.line.mark) : t.i >= chat.lines.length && t.re === id);
  const last = (told.findLast(isOf) ?? told.at(-1))?.i;
  useEffect(() => {
    const el = box.current;
    const to = el?.querySelector<HTMLElement>(`[data-i="${last}"]`);
    if (el && to) el.scrollTop = to.offsetTop + to.offsetHeight - el.clientHeight + 24;
  }, [last, typing, id]);
  useEffect(() => {
    const el = box.current;
    const to = look ? el?.querySelector<HTMLElement>(`[data-mark="${look.mark}"]`) : null;
    if (!el || !to) return;
    el.scrollTo({ top: to.offsetTop - 90, behavior: 'smooth' });
    to.classList.remove('hit');
    requestAnimationFrame(() => { to.classList.add('hit'); });
  }, [look]);
  return (
    <div className="window">
      <header><b>{chat.title}</b><button className="btn" onClick={() => { toSource(id, told.findLast((t) => t.re === id && t.line.mark)?.line.mark); }}><CornerUpLeft size={14} />回到原话</button></header>
      <div className="window-in" ref={box}>{told.map((t) => <div key={t.i} data-i={t.i} className={cx(isOf(t) && 'anchor')}><Said chat={item.chat} t={t} /></div>)}{typing ? <div className="typing" aria-label="正在回复"><i /><i /><i /></div> : null}</div>
    </div>
  );
}

/** 一叠：要你定的事一件件摆上来，问题、依据和原话都在同一张卡上。 */
export function Deck() {
  const id = useIt((s) => s.deck);
  const items = useNav((s) => s.items);
  const wait = order(items).filter((x) => x.state === 'asking');
  if (!id) return null;
  return <Card key={id} id={id} left={wait.filter((x) => x.id !== id).map((x) => x.id)} />;
}
function Card({ id, left }: { id: string; left: string[] }) {
  const item = useNav((s) => s.items.find((x) => x.id === id))!;
  const bot = useBot(item.chat.slice(2).split('/')[0]!);
  const q = useApp((s) => s.questions.find((x) => ASK_ITEM[x.id] === id));
  const [text, setText] = useState('');
  const had = useRef(Boolean(q));
  const [settled, setSettled] = useState(false);
  const [look, setLook] = useState<{ mark: string; n: number } | null>(null);
  useEffect(() => { if (had.current && !q) setSettled(true); had.current = Boolean(q); }, [q]);
  const close = () => { useIt.setState({ deck: null }); };
  const proofs = [...new Set(item.log.map((x) => x.page).filter((x): x is string => Boolean(x)))];
  const say = () => {
    const v = text.trim();
    if (!v) return;
    setText('');
    if (q) { app().answer(q, v); return; }
    app().send(item.chat, v); tag(item.chat, id); patch(item.chat, { last: v, ago: '刚刚' });
  };
  const next = left[0] ? itemOf(left[0]) : null;
  return (
    <div className="deck" onMouseDown={(e) => { if (e.target === e.currentTarget) close(); }}>
      <div className={cx('deck-card', left.length > 1 && 'two', left.length > 0 && 'one')} role="dialog" aria-label={item.title}>
        <div className="deck-left">
          <header><Face bot={bot} size={26} dot={false} /><span>{bot.name}</span><small className={item.state}>{WORD[item.state]}</small></header>
          <h1>{item.title}</h1><p>{item.goal}</p>
          <div className="trail">{item.log.map((x, i) => <button key={i} disabled={!x.mark} title={x.mark ? '看原话' : undefined} onClick={() => { setLook({ mark: x.mark!, n: Date.now() }); }}><Who id={x.who} size={20} /><span>{x.text}</span><time>{x.at}</time></button>)}</div>
          {proofs.length ? <div className="proofs">{proofs.map((x) => <span key={x} onClickCapture={() => { toSource(id); }}><Proof chat={item.chat} page={x} /></span>)}</div> : null}
          <span className="gap" />
          <div className={cx('composer', q && 'asking')}>{q ? <Ask q={q} /> : null}<div className="composer-row"><textarea rows={1} aria-label="回复" value={text} placeholder={q ? '或者直接说你的想法' : `接着说「${item.title}」`} onChange={(e) => { setText(e.target.value); }} onKeyDown={(e) => { if (e.key === 'Enter' && !e.shiftKey && !e.nativeEvent.isComposing) { e.preventDefault(); say(); } }} /><button className="send" aria-label="发送" disabled={!text.trim()} onClick={say}><ArrowUp size={16} /></button></div></div>
          {settled || (!q && next) ? <button className="btn solid deck-next" autoFocus onClick={() => { if (next) openItem(next.id); else close(); }}>{next ? `下一件：${next.title}` : '都处理完了'}</button> : left.length ? <button className="deck-skip" onClick={() => { openItem(left[0]!); }}>先看下一件，还有 {left.length} 件</button> : null}
        </div>
        <Window id={id} look={look} />
        <button className="icon deck-x" aria-label="关闭" onClick={close}><X size={16} /></button>
      </div>
    </div>
  );
}
