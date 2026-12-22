import { ArrowUpLeft, ListChecks, Maximize2, Minimize2, Minus, Plus, X } from 'lucide-react';
import { useRef, useState } from 'react';

import { AddMenu, cx, Face, KIND_ICON, SurfaceView } from '../base/parts';
import { app, groups, useApp, type Edge, type Group, type Node } from '../base/store';

import type { Desk } from './data';
import { doneOf, Mark, Pips, Progress } from './Progress';
import { closePage, deskOf, edit, go, land, log, openPage, progress, resize, select, st, tuck, useDesk } from './store';

/** 其他方案可以注册自己的页面类型。 */
export const extra: { of?: (id: string) => { title: string; icon: typeof X; view: React.ReactNode } | undefined } = {};

const isLog = (page: string) => page.endsWith('/progress');
export function Page({ id, mini }: { id: string; mini?: boolean }) {
  const surface = useApp((s) => s.surfaces.find((x) => x.id === id));
  const own = extra.of?.(id);
  if (own) return own.view;
  if (isLog(id)) return <Progress id={id.replace(/\/progress$/, '')} />;
  return surface ? <SurfaceView surface={surface} mini={mini} /> : null;
}
const titleOf = (page: string) => extra.of?.(page)?.title ?? (isLog(page) ? '进展' : (app().surfaces.find((x) => x.id === page)?.title ?? ''));
const iconOf = (page: string) => extra.of?.(page)?.icon ?? (isLog(page) ? ListChecks : KIND_ICON[app().surfaces.find((x) => x.id === page)?.kind ?? 'doc']);

const dragPage = (page: string, desk: string) => ({
  draggable: true,
  onDragStart: (e: React.DragEvent) => { e.dataTransfer.setData('page', page); e.dataTransfer.effectAllowed = 'move'; setTimeout(() => { useDesk.setState({ drag: { page, desk } }); }); },
  onDragEnd: () => { useDesk.setState({ drag: null }); },
});
const edgeAt = (e: React.DragEvent): Edge => {
  const r = e.currentTarget.getBoundingClientRect();
  const x = (e.clientX - r.left) / r.width;
  const y = (e.clientY - r.top) / r.height;
  const near = ([['left', x], ['right', 1 - x], ['top', y], ['bottom', 1 - y]] as [Edge, number][]).sort((a, b) => a[1] - b[1])[0]!;
  return near[1] < 0.3 ? near[0] : 'center';
};

function Pane({ d, g }: { d: Desk; g: Group }) {
  useApp((s) => s.surfaces);
  const drag = useDesk((s) => s.drag);
  const on = useDesk((s) => s.focus[d.id] === g.id);
  const max = useDesk((s) => s.max === g.id);
  const [edge, setEdge] = useState<Edge | null>(null);
  const many = groups(d.tree).length > 1;
  const grow = () => { if (many) useDesk.setState({ max: max ? null : g.id }); };
  return (
    <section className={cx('pn', on && many && 'on', max && 'max', drag && edge && `give-${edge}`)} onPointerDownCapture={() => { useDesk.setState((s) => ({ focus: { ...s.focus, [d.id]: g.id } })); }}>
      <div className="pn-paper">
        <header onDoubleClick={(e) => { if (e.target === e.currentTarget) grow(); }}>
          <div role="tablist">{g.tabs.map((p) => { const I = iconOf(p); const on1 = g.active === p; return (
            <span key={p} className={cx('tb', on1 && 'on')} {...dragPage(p, d.id)} onDoubleClick={grow}>
              <button role="tab" aria-selected={on1} onClick={() => { select(d.id, p); }}><I size={13} /><b>{titleOf(p)}</b></button>
              {many || g.tabs.length > 1 ? <button className="x" aria-label={`关闭 ${titleOf(p)}`} onClick={() => { closePage(d.id, p); }}><X size={11} /></button> : null}
            </span>); })}</div>
          {many ? <button className="icon" aria-label={max ? '还原' : '放大'} title={max ? '还原' : '放大'} onClick={grow}>{max ? <Minimize2 size={13} /> : <Maximize2 size={13} />}</button> : null}
        </header>
        <div className="pane-body"><Page key={g.active} id={g.active} /></div>
      </div>
      {drag && edge && edge !== 'center' ? <div className={`slot ${edge}`}>{titleOf(drag.page)}</div> : null}
      {drag ? <div className="target" onDragOver={(e) => { e.preventDefault(); setEdge(edgeAt(e)); }} onDragLeave={() => { setEdge(null); }} onDrop={(e) => { e.preventDefault(); const to = edgeAt(e); setEdge(null); land(d.id, g.id, to); }} /> : null}
    </section>
  );
}

export function Canvas({ d, node }: { d: Desk; node: Node }) {
  const box = useRef<HTMLDivElement>(null);
  if (node.t === 'g') return <Pane d={d} g={node} />;
  const pull = (e: React.PointerEvent) => {
    e.preventDefault();
    const el = e.currentTarget as HTMLElement;
    el.setPointerCapture(e.pointerId);
    const move = (ev: PointerEvent) => { const r = box.current!.getBoundingClientRect(); resize(d.id, node.id, node.dir === 'row' ? (ev.clientX - r.left) / r.width : (ev.clientY - r.top) / r.height); };
    el.addEventListener('pointermove', move);
    el.addEventListener('pointerup', () => { el.removeEventListener('pointermove', move); }, { once: true });
  };
  return (
    <div ref={box} className={`split ${node.dir}`}>
      <div style={{ flex: `${node.r} 1 0` }}><Canvas d={d} node={node.a} /></div>
      <div className="grip" role="separator" aria-label="调整大小" onPointerDown={pull} onDoubleClick={() => { resize(d.id, node.id, 0.5); }} />
      <div style={{ flex: `${1 - node.r} 1 0` }}><Canvas d={d} node={node.b} /></div>
    </div>
  );
}

/** 需要你动手的那一步，直接变成一个按钮。 */
function Step({ d }: { d: Desk }) {
  const now = d.steps.find((x) => !x[1]);
  const [seen, setSeen] = useState(false);
  if (!now || now[0] !== '你来验收') return now ? <span className="now-step">{now[0]}</span> : null;
  const pass = (ok: boolean) => {
    if (ok) edit(d.id, (x) => ({ ...x, steps: x.steps.map((y) => (y[0] === now[0] ? [y[0], true] : y)) }));
    log(d.id, { who: 'me', at: '刚刚', text: ok ? '验收通过。' : '还要改，具体意见写在对话里。' });
    if (!ok) setSeen(false);
  };
  return seen ? <span className="verdict"><button className="btn" onClick={() => { pass(false); }}>还要改</button><button className="btn solid" onClick={() => { pass(true); }}>通过</button></span>
    : <button className="btn solid" onClick={() => { setSeen(true); openPage(d.id, 'frontend:web'); }}>开始验收</button>;
}

export function DeskCard({ d, width }: { d: Desk; width: number }) {
  const from = useApp((s) => s.bots.find((b) => b.id === d.from));
  const drag = useDesk((s) => s.drag);
  const [side, setSide] = useState<Edge | null>(null);
  const [name, setName] = useState(false);
  const parent = useDesk((s) => s.desks.find((x) => x.kids.includes(d.id)));
  const outer = groups(d.tree).length > 1;
  const hasLog = d.steps.length > 0;
  return (
    <section data-desk={d.id} className={cx('desk', side && `give-${side}`)} style={{ width }} onPointerDownCapture={() => { if (st().at[d.bot] !== d.id) useDesk.setState((s) => ({ at: { ...s.at, [d.bot]: d.id } })); }}>
      <header className="desk-top">
        {name ? <input className="field" autoFocus aria-label="任务名称" defaultValue={d.title} onFocus={(e) => { e.target.select(); }} onBlur={(e) => { const v = e.target.value.trim(); setName(false); if (v) edit(d.id, (x) => ({ ...x, title: v })); }} onKeyDown={(e) => { if (e.key === 'Enter') e.currentTarget.blur(); }} />
          : <h2 title="双击改名" onDoubleClick={() => { setName(true); }}>{d.title}</h2>}
        {from ? <button className="from" title={parent ? `回到「${parent.title}」` : from.name} onClick={() => { if (parent) go(parent.id); else app().enter(from.id); }}><ArrowUpLeft size={13} /><Face bot={from} size={18} dot={false} />{from.name}</button> : null}
        <span className="gap" />
        {hasLog ? <button className="prog-btn" title="进展" onClick={() => { openPage(d.id, progress(d.id)); }}><Pips d={d} /><small>{doneOf(d)}/{d.steps.length}</small></button> : null}
        <Step d={d} />
        <AddMenu><button className="icon" aria-label="在这件事里新建"><Plus size={15} /></button></AddMenu>
        <button className="icon" aria-label="收起" title="收起" onClick={() => { tuck(d.id, 'fold'); }}><Minus size={15} /></button>
      </header>
      <div className="desk-body">
        <div className="desk-in"><Canvas d={d} node={d.tree} /></div>
        {side ? <div className={`slot ${side}`}>{drag ? titleOf(drag.page) : ''}</div> : null}
        {drag && outer ? (['left', 'right', 'top', 'bottom'] as const).map((x) => <div key={x} className={`rim ${x}`} onDragOver={(e) => { e.preventDefault(); setSide(x); }} onDragLeave={() => { setSide(null); }} onDrop={(e) => { e.preventDefault(); setSide(null); land(d.id, null, x); }} />) : null}
      </div>
    </section>
  );
}

/** 收起的事变成一条书脊：名字和状态都还看得见。 */
export function Spine({ d }: { d: Desk }) {
  const drag = useDesk((s) => s.drag);
  return (
    <button data-desk={d.id} className="book" title={d.title} onClick={() => { go(d.id); }} onAuxClick={() => { tuck(d.id, 'off'); }} onDragOver={(e) => { if (drag) { e.preventDefault(); go(d.id); } }}>
      <Mark d={d} /><span>{d.title}</span>{d.from ? <Face bot={app().bots.find((b) => b.id === d.from)!} size={20} dot={false} /> : null}
    </button>
  );
}
export { deskOf };
