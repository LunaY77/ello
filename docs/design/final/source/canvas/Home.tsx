import { Bell, BookOpen, ChevronRight, FolderGit2, Laptop, Plug, Search, Shield, Smile, Sparkles, Users, Wrench, Cpu, CalendarClock } from 'lucide-react';
import { useState } from 'react';

import { AUTOMATIONS, CONNECTORS, type Bot } from '../base/data';
import { cx, Face, Memory } from '../base/parts';
import { useApp } from '../base/store';

import type { Desk } from './data';
import { Pips } from './Progress';
import { go, useDesk } from './store';

function Row({ d }: { d: Desk }) {
  const from = useApp((s) => s.bots.find((b) => b.id === d.from));
  const now = d.steps.find((x) => !x[1])?.[0];
  return (
    <button className={cx('task', d.state)} onClick={() => { go(d.id); }}>
      <i className={`mark ${d.state}`} /><b>{d.title}</b>{d.state === 'done' || !now ? null : <small>{now}</small>}<span className="gap" />
      {d.state === 'done' ? null : <Pips d={d} />}{from ? <Face bot={from} size={20} dot={false} /> : <span className="you" style={{ width: 20, height: 20 }}>我</span>}<time>{d.ago}</time>
    </button>
  );
}

/** TA 的模型、权限、能力、记忆与通知。 */
export function About({ bot }: { bot: Bot }) {
  const [on, setOn] = useState<Record<string, boolean>>({ 启用: bot.status !== 'paused', 每天整理记忆: true, 需要我处理时: true, 完成时: true, 没能完成时: true });
  const cons = CONNECTORS.filter((x) => x.bots.includes(bot.id)).map((x) => x.name).join('、') || '无';
  const kv = (rows: [typeof Cpu, string, string][]) => <div className="kvs">{rows.map(([I, k, v]) => <button key={k}><I size={15} /><span>{k}</span><small>{v}</small><ChevronRight size={13} /></button>)}</div>;
  const sw = (rows: string[]) => <div className="kvs">{rows.map((k) => <div key={k}><span>{k}</span><button role="switch" aria-checked={Boolean(on[k])} aria-label={k} className="switch" onClick={() => { setOn({ ...on, [k]: !on[k] }); }}><i /></button></div>)}</div>;
  return (
    <>
          <h3>运行</h3>{kv([[Cpu, '模型', bot.model], [Shield, '权限', '改文件，命令先问'], [Laptop, '电脑', '本机'], [FolderGit2, '项目', 'ello']])}
          <h3>能用的</h3>{kv([[Plug, '连接器', cons], [Sparkles, '技能', '4'], [Wrench, '工具', '12'], [Users, '谁能找 TA', '我和其他 Bot']])}
          <h3>性格与记忆</h3>{kv([[Smile, '性格', ''], [BookOpen, '记忆文件', '24']])}<Memory bot={bot} />
          <h3><Bell size={12} />通知</h3>{sw(['需要我处理时', '完成时', '没能完成时'])}
          <h3>其他</h3>{sw(['启用', '每天整理记忆'])}
    </>
  );
}

/** 长卷的第一页：这个 Bot 手上的所有事，以及 TA 是谁。整页展开，不挤在窄栏里。 */
export function Home({ bot, width }: { bot: Bot; width: number }) {
  const all = useDesk((s) => s.desks).filter((d) => d.bot === bot.id && !d.id.endsWith('/home'));
  const chat = useDesk((s) => s.desks.find((d) => d.id === `${bot.id}/home`));
  const [q, setQ] = useState('');
  const [who, setWho] = useState('all');
  const [more, setMore] = useState(false);
  const hit = all.filter((d) => d.title.includes(q) && (who === 'all' || (who === 'me' ? !d.from : Boolean(d.from))));
  const by = (s: Desk['state']) => hit.filter((d) => d.state === s);
  const done = by('done');
  const autos = AUTOMATIONS.filter((x) => x.bot === bot.id);
  return (
    <section data-desk="home" className="home" style={{ width }}>
      <header><Face bot={bot} size={72} dot={false} /><div><h1>{bot.name}</h1><p>{bot.role}</p></div>{chat ? <button className="btn solid" onClick={() => { go(chat.id); }}>主对话</button> : null}</header>
      <div className="home-cols">
        <div>
          <div className="find"><Search size={14} /><input aria-label="搜索任务" placeholder="搜索任务" value={q} onChange={(e) => { setQ(e.target.value); }} />
            <div className="seg" role="group" aria-label="来自">{[['all', '全部'], ['me', '我交代的'], ['bot', 'Bot 委派的']].map(([k, l]) => <button key={k} aria-pressed={who === k} className={cx(who === k && 'on')} onClick={() => { setWho(k!); }}>{l}</button>)}</div></div>
          {by('asking').length ? <><h3 className="hot">等你处理</h3>{by('asking').map((d) => <Row key={d.id} d={d} />)}</> : null}
          {by('running').length ? <><h3>进行中</h3>{by('running').map((d) => <Row key={d.id} d={d} />)}</> : null}
          {done.length ? <><h3>已完成<em>{done.length}</em></h3>{(more || q ? done : done.slice(0, 5)).map((d) => <Row key={d.id} d={d} />)}{!more && !q && done.length > 5 ? <button className="more" onClick={() => { setMore(true); }}>再看 {done.length - 5} 件</button> : null}</> : null}
          {hit.length ? null : <p className="none">{q ? '没有找到' : '手上没有任务'}</p>}
          {autos.length ? <><h3>自动化</h3>{autos.map((x) => <div key={x.title} className="task"><CalendarClock size={14} /><b>{x.title}</b><span className="gap" /><time>{x.when}</time></div>)}</> : null}
        </div>
        <aside>
          <About bot={bot} />
        </aside>
      </div>
    </section>
  );
}
