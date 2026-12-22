import { Pin, PinOff } from 'lucide-react';
import { useEffect, useRef, useState } from 'react';

import { BotList, cx, Foot, GlobalNav, NeedsYou, SettingsNav } from '../base/parts';
import { useApp } from '../base/store';
import { useDesk } from '../canvas/store';

/**
 * 收起时只露出头像那一条；移上去展开并把右边推开，移开再收回。
 * 收起和展开是同一份内容，头像始终停在原位，眼睛不用重新找。
 */
export function Side() {
  const pinned = useDesk((s) => s.wide);
  const view = useApp((s) => s.view);
  const [near, setNear] = useState(false);
  const wait = useRef(0);
  const box = useRef<HTMLElement>(null);
  const soon = (v: boolean, ms: number) => { clearTimeout(wait.current); wait.current = window.setTimeout(() => { if (!v && box.current?.querySelector('input:focus')) return; setNear(v); }, ms); };
  useEffect(() => () => { clearTimeout(wait.current); }, []);
  const open = pinned || near || view === 'settings';
  return (
    <aside ref={box} className={cx('dock-side', open && 'open')} onMouseEnter={() => { soon(true, 110); }} onMouseLeave={() => { soon(false, 220); }}
      onFocus={(e) => { if (e.target.matches(':focus-visible')) soon(true, 0); }} onBlur={(e) => { if (!e.currentTarget.contains(e.relatedTarget)) soon(false, 220); }}>
      <div className="dock-in">
        {view === 'settings' ? <SettingsNav /> : <>
          <button className="icon pin" aria-pressed={pinned} aria-label={pinned ? '取消固定侧栏' : '固定侧栏'} title={pinned ? '取消固定  ⌘B' : '固定  ⌘B'} onClick={() => { clearTimeout(wait.current); useDesk.setState({ wide: !pinned }); if (pinned) setNear(false); }}>{pinned ? <PinOff size={15} /> : <Pin size={15} />}</button>
          <div className="scroll"><GlobalNav /><NeedsYou /><BotList /></div><Foot /></>}
      </div>
    </aside>
  );
}
