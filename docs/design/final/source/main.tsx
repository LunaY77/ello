import './theme.css';
import './base/base.css';
import './canvas/canvas.css';
import './chat/chat.css';
import './item/item.css';
import './item/data';

import { StrictMode, useEffect, useLayoutEffect } from 'react';
import { createRoot } from 'react-dom/client';

import { Zoom } from './chat/Shells';
import { Side } from './chat/Side';
import { useNav } from './chat/store';
import { GlobalPage, Palette, tint, useCurrent } from './base/parts';
import { app, useApp } from './base/store';
import { useDesk } from './canvas/store';

import './item/Chat';
import { Deck } from './item/Deck';
import { useIt } from './item/store';

/* 定稿：变焦 + 一叠 */
app().set({ bot: 'lead' });
useNav.setState({ zoom: 3 });

function Root() {
  const bot = useCurrent();
  const dark = useApp((s) => s.dark);
  const view = useApp((s) => s.view);
  useLayoutEffect(() => { document.documentElement.classList.toggle('dark', dark); }, [dark]);
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.metaKey && e.key === 'k') { e.preventDefault(); app().set({ palette: !app().palette }); }
      else if (e.metaKey && e.key === 'b') { e.preventDefault(); useDesk.setState((s) => ({ wide: !s.wide })); }
      else if (e.key === 'Escape') { useDesk.setState({ max: null }); useIt.setState({ deck: null }); }
    };
    addEventListener('keydown', onKey);
    return () => { removeEventListener('keydown', onKey); };
  }, []);
  return <div id="stage" className="solo"><div className="shell v2 v4 v5 v6 zoom" style={tint(bot)}><Side /><main>{view === 'room' ? <Zoom /> : <div className="sheet"><GlobalPage /></div>}<Deck /></main></div><Palette /></div>;
}
createRoot(document.getElementById('root')!).render(<StrictMode><Root /></StrictMode>);
