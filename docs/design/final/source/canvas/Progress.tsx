import { ArrowUp, Check, ChevronRight, MessageSquare } from 'lucide-react';
import { useState } from 'react';

import { cx, Face, KIND_ICON } from '../base/parts';
import { useApp } from '../base/store';

import type { Desk, State } from './data';
import { go, log, openPage, useDesk } from './store';

export const STATE: Record<State, string> = { asking: '等你处理', running: '进行中', todo: '计划中', done: '已完成' };
export const doneOf = (d: Desk) => d.steps.filter((x) => x[1]).length;

/** 主对话不是任务，没有进度可言，用对话图标。 */
export const Mark = ({ d }: { d: Desk }) => (d.id.endsWith('/home') ? <MessageSquare size={13} className="mark-home" /> : <i className={`mark ${d.state}`} />);

export function Pips({ d }: { d: Desk }) {
  if (!d.steps.length) return null;
  const now = d.steps.findIndex((x) => !x[1]);
  return <span className="pips" role="img" aria-label={`${doneOf(d)}/${d.steps.length} 步`}>{d.steps.map((x, i) => <i key={x[0]} className={cx(x[1] && 'did', i === now && d.state)} />)}</span>;
}

function Who({ id, size = 20 }: { id: string; size?: number }) {
  const bot = useApp((s) => s.bots.find((x) => x.id === id));
  return bot ? <Face bot={bot} size={size} dot={false} /> : <span className="you" style={{ width: size, height: size }}>我</span>;
}
const nameOf = (id: string, bots: { id: string; name: string }[]) => bots.find((x) => x.id === id)?.name ?? '我';

/** 一件事的进展：走到第几步、分给了谁、每次推进留下了什么。 */
export function Progress({ id }: { id: string }) {
  const d = useDesk((s) => s.desks.find((x) => x.id === id))!;
  const desks = useDesk((s) => s.desks);
  const bots = useApp((s) => s.bots);
  const surfaces = useApp((s) => s.surfaces);
  const [text, setText] = useState('');
  const now = d.steps.findIndex((x) => !x[1]);
  const add = () => { if (text.trim()) { log(d.id, { who: 'me', at: '刚刚', text: text.trim() }); setText(''); } };
  return (
    <div className="prog">
      <div className="prog-in">
        <ol className="steps">{d.steps.map(([x, ok], i) => <li key={x} className={cx(ok && 'did', i === now && `now ${d.state}`)}><i>{ok ? <Check size={11} strokeWidth={3} /> : null}</i>{x}</li>)}</ol>
        {d.kids.length ? (
          <section><h3>分给了</h3>{d.kids.map((k) => { const kid = desks.find((x) => x.id === k)!; return (
            <button key={k} className="kid" onClick={() => { go(k); }}><Who id={kid.bot} size={24} /><b>{kid.title}</b><Pips d={kid} /><small className={kid.state}>{STATE[kid.state]}</small><ChevronRight size={14} /></button>); })}</section>
        ) : null}
        <section className="log"><h3>经过</h3>
          {d.log.map((x, i) => { const page = surfaces.find((y) => y.id === x.page); const I = page ? KIND_ICON[page.kind] : null; return (
            <div key={i} className="ev"><Who id={x.who} /><div><header><b>{nameOf(x.who, bots)}</b>{x.to ? <em className={x.to}>{STATE[x.to]}</em> : null}<time>{x.at}</time></header><p>{x.text}</p>
              {page && I ? <button className="proof" onClick={() => { openPage(d.id, page.id); }}><I size={14} />{page.title}</button> : null}</div></div>); })}
        </section>
      </div>
      <div className="note-in"><input aria-label="补充说明" placeholder="补充说明" value={text} onChange={(e) => { setText(e.target.value); }} onKeyDown={(e) => { if (e.key === 'Enter' && !e.nativeEvent.isComposing) add(); }} /><button className="send" aria-label="发送" disabled={!text.trim()} onClick={add}><ArrowUp size={16} /></button></div>
    </div>
  );
}
