import {
  ArrowLeft, ArrowUp, Bell, BookOpen, CalendarClock, Check, ChevronRight, CornerDownLeft, FileDiff, FileText, Folder, FolderOpen, FolderPlus, Globe,
  Keyboard, ListChecks, MessageSquare, Moon, Palette as PaletteIcon, Plug, Plus, RotateCw, Search, Settings, ShieldAlert, SlidersHorizontal, Sun, Terminal as TerminalIcon, Cpu,
} from 'lucide-react';
import { DropdownMenu } from 'radix-ui';
import { Fragment, useEffect, useRef, useState, type CSSProperties, type ReactNode } from 'react';

import { AUTOMATIONS, CONNECTORS, DOCS, FILES, type Bot, type Kind, type Question, type Surface } from './data';
import { app, useApp, useBot, useCurrent } from './store';

import { BotAvatar } from '@/components/bot-avatar';

export const KIND_ICON = {
  chat: MessageSquare, terminal: TerminalIcon, browser: Globe, file: FileDiff, doc: FileText, tasks: ListChecks, memory: BookOpen, config: SlidersHorizontal,
} as const;
export const cx = (...x: (string | false | null | undefined)[]) => x.filter(Boolean).join(' ');
export const tint = (bot: Bot) => ({ '--h': bot.hue, '--c': bot.chroma }) as CSSProperties;

export function Face({ bot, size = 28, dot = true }: { bot: Bot; size?: number; dot?: boolean }) {
  return (
    <span className="face" style={{ width: size, height: size, borderRadius: Math.round(size * 0.26) }}>
      <BotAvatar botId={bot.id} avatar={bot.avatar} name={bot.name} size="md" className="face-img" />
      {dot && (bot.status === 'asking' || bot.status === 'running') ? <i className={`dot ${bot.status}`} /> : null}
    </span>
  );
}

function Inline({ text }: { text: string }) {
  return text.split(/(\*\*[^*]+\*\*|`[^`]+`)/).map((x, i) =>
    x.startsWith('**') ? <strong key={i}>{x.slice(2, -2)}</strong> : x.startsWith('`') ? <code key={i}>{x.slice(1, -1)}</code> : <Fragment key={i}>{x}</Fragment>);
}
export function Rich({ text }: { text: string }) {
  const out: ReactNode[] = [];
  let list: string[] = [];
  const flush = () => { if (list.length) out.push(<ol key={out.length}>{list.map((x) => <li key={x}><Inline text={x} /></li>)}</ol>); list = []; };
  for (const line of text.split('\n')) {
    const item = /^\d+\. (.*)/.exec(line);
    if (item) { list.push(item[1]!); continue; }
    flush();
    if (line.startsWith('# ')) out.push(<h1 key={out.length}>{line.slice(2)}</h1>);
    else if (line.startsWith('## ')) out.push(<h2 key={out.length}>{line.slice(3)}</h2>);
    else if (line) out.push(<p key={out.length}><Inline text={line} /></p>);
  }
  flush();
  return <div className="rich">{out}</div>;
}

/* ---------- 对话：问题直接长在输入框上 ---------- */

export function Ask({ q }: { q: Question }) {
  const answer = (text: string) => { app().answer(q, text); };
  useEffect(() => {
    if (!q.options) return;
    const onKey = (e: KeyboardEvent) => {
      if (e.metaKey || e.ctrlKey || e.altKey || /^(INPUT|TEXTAREA)$/.test((e.target as HTMLElement).tagName)) return;
      const hit = q.options?.[Number(e.key) - 1];
      if (hit && app().bot === q.bot && app().view === 'room') { e.stopImmediatePropagation(); answer(hit.label); }
    };
    window.addEventListener('keydown', onKey, true);
    return () => { window.removeEventListener('keydown', onKey, true); };
  });
  return (
    <div className="ask">
      <div className="ask-head">{q.command ? <ShieldAlert size={15} /> : null}<b>{q.title}</b><span>{q.wait}</span></div>
      {q.command ? (
        <>
          <pre className="ask-cmd">{q.command}</pre>
          <div className="ask-go"><button className="btn" onClick={() => { answer('拒绝'); }}>拒绝</button><button className="btn solid" onClick={() => { answer('允许执行'); }}>允许执行</button></div>
        </>
      ) : (
        <div className="ask-opts">
          {q.options?.map((o, i) => (
            <button key={o.label} onClick={() => { answer(o.label); }}><kbd>{i + 1}</kbd><span>{o.label}</span>{o.best ? <em>推荐</em> : null}</button>
          ))}
        </div>
      )}
    </div>
  );
}

export function NextUp({ after }: { after: string }) {
  const q = useApp((s) => s.questions[0]);
  const bot = useApp((s) => s.bots.find((x) => x.id === q?.bot));
  if (!q || !bot || q.bot === after) return null;
  return (
    <button className="next" onClick={() => { app().enter(q.bot, q.surface); }}>
      <span>下一件</span><Face bot={bot} size={18} dot={false} /><b>{q.title}</b><ChevronRight size={14} />
    </button>
  );
}

export function Chat({ surface, mini }: { surface: Surface; mini?: boolean }) {
  const msgs = useApp((s) => s.msgs[surface.id]) ?? [];
  const typing = useApp((s) => s.typing[surface.id]);
  const q = useApp((s) => s.questions.find((x) => x.surface === surface.id));
  const bot = useBot(surface.bot);
  const [text, setText] = useState('');
  const [answered, setAnswered] = useState(false);
  const had = useRef(Boolean(q));
  const end = useRef<HTMLDivElement>(null);
  useEffect(() => { if (had.current && !q) setAnswered(true); had.current = Boolean(q); }, [q]);
  useEffect(() => { if (!mini && end.current) end.current.scrollTop = end.current.scrollHeight; }, [msgs.length, typing, mini]);
  const submit = () => {
    const value = text.trim();
    if (!value) return;
    setText('');
    if (q && !q.command) app().answer(q, value);
    else app().send(surface.id, value);
  };
  return (
    <div className="chat">
      <div className="chat-flow" ref={end}>
        <div className="chat-col">
          {msgs.length === 0 ? <div className="chat-new"><Face bot={bot} size={56} dot={false} /><b>{bot.name}</b></div> : null}
          {msgs.map((m, i) => m.who === 'did' ? <div key={i} className="did"><Check size={13} />{m.text}</div> : <div key={i} className={cx('msg', m.who === 'me' ? 'me' : 'them')}><Rich text={m.text} /></div>)}
          {typing ? <div className="typing" aria-label="正在回复"><i /><i /><i /></div> : null}
        </div>
      </div>
      <div className="dock">
        {answered && !q ? <NextUp after={surface.bot} /> : null}
        <div className={cx('composer', q && 'asking')}>
          {q ? <Ask q={q} /> : null}
          <div className="composer-row">
            <textarea rows={1} value={text} aria-label="输入" placeholder={q && !q.command ? '或者直接说你的想法' : `告诉${bot.name}要做什么`} tabIndex={mini ? -1 : 0}
              onChange={(e) => { setText(e.target.value); }} onKeyDown={(e) => { if (e.key === 'Enter' && !e.shiftKey && !e.nativeEvent.isComposing) { e.preventDefault(); submit(); } }} />
            {!q ? <span className="model">{bot.model}</span> : null}
            <button className="send" aria-label="发送" disabled={!text.trim()} onClick={submit}><ArrowUp size={16} /></button>
          </div>
        </div>
      </div>
    </div>
  );
}

/* ---------- 工具 ---------- */

function Term({ surface }: { surface: Surface }) {
  const lines = useApp((s) => s.terms[surface.id]) ?? ['$ '];
  const ref = useRef<HTMLDivElement>(null);
  const [cmd, setCmd] = useState('');
  useEffect(() => { if (ref.current) ref.current.scrollTop = ref.current.scrollHeight; }, [lines.length]);
  const run = () => {
    const out = cmd === 'clear' ? null : cmd === 'ls' ? 'README.md  client  docs  server' : cmd === 'git status' ? 'On branch feat/connectors, 4 files changed' : cmd ? `${cmd.split(' ')[0]!}: done` : '';
    useApp.setState((s) => ({ terms: { ...s.terms, [surface.id]: out === null ? [] : [...lines, `$ ${cmd}`, out] } }));
    setCmd('');
  };
  return (
    <div className="term" ref={ref} onClick={(e) => { if (!getSelection()?.toString()) e.currentTarget.querySelector('input')?.focus({ preventScroll: true }); }}>
      {lines.map((l, i) => <div key={i} className={cx(l.startsWith('$') && 'cmd', /✓|^ok|PASS|signed|passed/.test(l) && 'ok')}>{l || ' '}</div>)}
      <label><span>$</span><input aria-label="终端输入" value={cmd} spellCheck={false} onChange={(e) => { setCmd(e.target.value); }} onKeyDown={(e) => { if (e.key === 'Enter') run(); }} /></label>
    </div>
  );
}

function ConnectorPage() {
  const [on, setOn] = useState<Record<string, boolean>>({ 主控: true, 后端: true, 评审: true });
  const [q, setQ] = useState('');
  return (
    <div className="page">
      <h1>GitHub</h1>
      <div className="page-search"><Search size={14} /><input aria-label="搜索 Bot" placeholder="搜索 Bot" value={q} onChange={(e) => { setQ(e.target.value); }} /></div>
      {app().bots.filter((x) => x.folder !== '日常运营' && x.name.includes(q)).map((x) => (
        <div key={x.id} className="page-row"><Face bot={x} size={24} dot={false} /><span>{x.name}</span>
          <button role="switch" aria-checked={Boolean(on[x.name])} aria-label={x.name} className="switch" onClick={() => { setOn({ ...on, [x.name]: !on[x.name] }); }}><i /></button></div>
      ))}
    </div>
  );
}
function EmptyPages() {
  return (
    <div className="page duo">
      <section><h3>甲版</h3><div className="shot"><Plug size={22} /><b>还没有连接器</b><button className="btn solid">添加连接器</button></div></section>
      <section><h3>乙版</h3><div className="shot list">{['GitHub', '飞书', 'QQ', 'Telegram'].map((x) => <div key={x}><Plug size={15} /><span>{x}</span><button className="btn">连接</button></div>)}</div></section>
    </div>
  );
}
function ReportPage() {
  const rows = [['工作区', 14], ['对话', 9], ['终端', 8], ['审批', 7]] as const;
  return <div className="page"><h1>38 项通过，14 项进行中</h1>{rows.map(([x, c]) => <div key={x} className="page-row"><Check size={15} className="good" /><span>{x}</span><small>{c} 项</small></div>)}</div>;
}
function Browser({ surface }: { surface: Surface }) {
  const url = { 'lead:web': '127.0.0.1:5173/connectors/github', 'frontend:web': '127.0.0.1:5173/connectors/github', 'designer:web': '127.0.0.1:5174/empty-state', 'tester:web': '127.0.0.1:9323' }[surface.id];
  const [addr, setAddr] = useState(url ?? '');
  const [spin, setSpin] = useState(0);
  return (
    <div className="web">
      <div className="web-bar"><button aria-label="重新加载" onClick={() => { setSpin(spin + 1); }}><RotateCw size={13} /></button><input aria-label="地址" placeholder="输入网址" value={addr} onChange={(e) => { setAddr(e.target.value); }} /></div>
      <div className="web-view" key={spin}>{surface.id === 'frontend:web' || surface.id === 'lead:web' ? <ConnectorPage /> : surface.id === 'designer:web' ? <EmptyPages /> : surface.id === 'tester:web' ? <ReportPage /> : <div className="web-empty"><Globe size={26} /></div>}</div>
    </div>
  );
}

function File({ surface }: { surface: Surface }) {
  const file = FILES[surface.id] ?? FILES['frontend:file']!;
  let no = 0;
  return (
    <div className="file">
      <div className="file-path">{file.path}<span><b className="add">+{file.lines.filter((x) => x[0] === '+').length}</b> <b className="del">−{file.lines.filter((x) => x[0] === '-').length}</b></span></div>
      <div className="file-body">{file.lines.map(([t, l], i) => <div key={i} className={t === '+' ? 'add' : t === '-' ? 'del' : ''}><i>{t === '-' ? '' : ++no}</i><span>{t}</span><code>{l || ' '}</code></div>)}</div>
    </div>
  );
}

const STATE = { asking: '等你处理', running: '进行中', todo: '计划中', done: '已完成' } as const;
export function Tasks({ bot }: { bot: Bot }) {
  const q = useApp((s) => s.questions.find((x) => x.bot === bot.id));
  return (
    <div className="stack">
      {bot.tasks.map((t) => (
        <button key={t.title} className="line" onClick={() => { app().enter(bot.id, t.state === 'asking' && q ? q.surface : `${bot.id}:home`); }}><i className={`mark ${t.state}`} /><span>{t.title}</span><small>{STATE[t.state]}</small></button>
      ))}
      {AUTOMATIONS.filter((x) => x.bot === bot.id).map((x) => <div key={x.title} className="line still"><CalendarClock size={14} /><span>{x.title}</span><small>{x.when}</small></div>)}
    </div>
  );
}
export function Memory({ bot }: { bot: Bot }) {
  const [items, setItems] = useState(bot.memory);
  const [text, setText] = useState('');
  return (
    <div className="stack">
      {items.map((x) => <div key={x} className="line still note"><span>{x}</span></div>)}
      <input className="field" aria-label="添加记忆" placeholder="让 TA 记住一件事" value={text} onChange={(e) => { setText(e.target.value); }} onKeyDown={(e) => { if (e.key === 'Enter' && text.trim()) { setItems([...items, text.trim()]); setText(''); } }} />
    </div>
  );
}
export function Config({ bot }: { bot: Bot }) {
  const [auto, setAuto] = useState(true);
  const cons = CONNECTORS.filter((x) => x.bots.includes(bot.id)).map((x) => x.name).join('、') || '无';
  return (
    <div className="stack kv">
      <div className="line still"><span>模型</span><small>{bot.model}</small></div>
      <div className="line still"><span>权限</span><small>改文件，命令先问</small></div>
      <div className="line still"><span>连接器</span><small>{cons}</small></div>
      <div className="line still"><span>完成后通知</span><button role="switch" aria-checked={auto} aria-label="完成后通知" className="switch" onClick={() => { setAuto(!auto); }}><i /></button></div>
    </div>
  );
}

export function SurfaceView({ surface, mini }: { surface: Surface; mini?: boolean }) {
  const bot = useBot(surface.bot);
  switch (surface.kind) {
    case 'chat': return <Chat surface={surface} mini={mini} />;
    case 'terminal': return <Term surface={surface} />;
    case 'browser': return <Browser surface={surface} />;
    case 'file': return <File surface={surface} />;
    case 'doc': return <div className="doc"><Rich text={DOCS[surface.id] ?? '# 未命名'} /></div>;
    case 'tasks': return <div className="doc"><Tasks bot={bot} /></div>;
    case 'memory': return <div className="doc"><Memory bot={bot} /></div>;
    case 'config': return <div className="doc"><Config bot={bot} /></div>;
  }
}

/* ---------- 导航零件 ---------- */

export function AddMenu({ children, extra }: { children: ReactNode; extra?: boolean }) {
  const items: [Kind, string][] = [['chat', '新对话'], ['terminal', '终端'], ['browser', '浏览器'], ['file', '改动']];
  return (
    <DropdownMenu.Root>
      <DropdownMenu.Trigger asChild>{children}</DropdownMenu.Trigger>
      <DropdownMenu.Portal>
        <DropdownMenu.Content className="menu" align={extra ? 'start' : 'end'} sideOffset={6} collisionPadding={8}>
          {items.map(([k, l]) => { const I = KIND_ICON[k]; return <DropdownMenu.Item key={k} onSelect={() => { app().open(k); }}><I size={15} />{l}</DropdownMenu.Item>; })}
        </DropdownMenu.Content>
      </DropdownMenu.Portal>
    </DropdownMenu.Root>
  );
}

export function NeedsYou() {
  const qs = useApp((s) => s.questions);
  const bots = useApp((s) => s.bots);
  if (!qs.length) return null;
  return (
    <section className="needs" aria-label="等你处理">
      <h2>等你处理<b>{qs.length}</b></h2>
      {qs.map((q) => {
        const bot = bots.find((x) => x.id === q.bot)!;
        return (
          <button key={q.id} className="need" onClick={() => { app().enter(q.bot, q.surface); }}>
            <Face bot={bot} size={22} dot={false} /><span><b>{q.title}</b><small>{bot.name}<i>{q.wait}</i></small></span>
          </button>
        );
      })}
    </section>
  );
}

function BotLine({ bot }: { bot: Bot }) {
  const on = useApp((s) => s.view === 'room' && s.bot === bot.id);
  return (
    <button className={cx('bot', on && 'on', bot.status === 'paused' && 'off')} draggable onDragStart={(e) => { e.dataTransfer.setData('bot', bot.id); e.dataTransfer.effectAllowed = 'move'; }} onClick={() => { app().enter(bot.id); }}>
      <Face bot={bot} size={30} /><span><b>{bot.name}</b><small>{bot.now}</small></span><time>{bot.ago}</time>
    </button>
  );
}

export function BotList() {
  const { bots, folders, folded, set } = useApp();
  const [over, setOver] = useState<string | null>(null);
  const [edit, setEdit] = useState<string | null>(null);
  const zone = (f: string | null) => ({
    onDragOver: (e: React.DragEvent) => { if (e.dataTransfer.types.includes('bot')) { e.preventDefault(); setOver(f ?? ''); } },
    onDragLeave: () => { setOver(null); },
    onDrop: (e: React.DragEvent) => { const id = e.dataTransfer.getData('bot'); setOver(null); if (id) app().moveBot(id, f); },
  });
  const rename = (from: string, to: string) => {
    setEdit(null);
    const name = to.trim();
    if (!name || name === from || folders.includes(name)) return;
    set({ folders: folders.map((x) => (x === from ? name : x)), folded: folded.map((x) => (x === from ? name : x)), bots: bots.map((x) => (x.folder === from ? { ...x, folder: name } : x)) });
  };
  const addFolder = () => {
    let name = '新分组';
    for (let i = 2; folders.includes(name); i++) name = `新分组 ${i}`;
    set({ folders: [...folders, name] });
    setEdit(name);
  };
  const loose = bots.filter((x) => !x.folder);
  return (
    <section className="bots" aria-label="Bots">
      <h2>Bots<button className="icon" aria-label="新建分组" title="新建分组" onClick={addFolder}><FolderPlus size={14} /></button></h2>
      <div className={cx('drop', over === '' && 'over')} {...zone(null)}>{loose.map((x) => <BotLine key={x.id} bot={x} />)}</div>
      {folders.map((f) => {
        const inside = bots.filter((x) => x.folder === f);
        const shut = folded.includes(f);
        const asking = inside.filter((x) => x.status === 'asking').length;
        return (
          <div key={f} className={cx('drop folder', over === f && 'over')} {...zone(f)}>
            {edit === f ? (
              <input className="field rename" autoFocus defaultValue={f} aria-label="分组名称" onFocus={(e) => { e.target.select(); }} onBlur={(e) => { rename(f, e.target.value); }} onKeyDown={(e) => { if (e.key === 'Enter') e.currentTarget.blur(); if (e.key === 'Escape') setEdit(null); }} />
            ) : (
              <button className="folder-head" aria-expanded={!shut} title="双击改名" onDoubleClick={() => { setEdit(f); }} onClick={() => { set({ folded: shut ? folded.filter((x) => x !== f) : [...folded, f] }); }}>
                {shut ? <Folder size={14} /> : <FolderOpen size={14} />}<span>{f}</span>
                {shut ? <span className="folder-faces">{inside.slice(0, 4).map((x) => <Face key={x.id} bot={x} size={18} dot={false} />)}</span> : null}
                {shut && asking ? <b>{asking}</b> : null}
              </button>
            )}
            {shut ? null : inside.map((x) => <BotLine key={x.id} bot={x} />)}
          </div>
        );
      })}
    </section>
  );
}

const NAV = [['tasks', '任务', ListChecks], ['automations', '自动化', CalendarClock], ['connectors', '连接器', Plug]] as const;
export function GlobalNav() {
  const view = useApp((s) => s.view);
  return (
    <nav className="gnav" aria-label="导航">
      <button onClick={() => { app().set({ palette: true }); }}><Search size={16} /><span>搜索</span><kbd>⌘K</kbd></button>
      {NAV.map(([id, label, I]) => <button key={id} className={cx(view === id && 'on')} onClick={() => { app().set({ view: id }); }}><I size={16} /><span>{label}</span></button>)}
    </nav>
  );
}
export function Foot() {
  const dark = useApp((s) => s.dark);
  const [dnd, setDnd] = useState(false);
  return (
    <div className="foot">
      <button className={cx(dnd && 'on')} aria-pressed={dnd} aria-label="免打扰" title="免打扰" onClick={() => { setDnd(!dnd); }}>{dnd ? <Moon size={16} /> : <Bell size={16} />}</button>
      <button aria-label="切换明暗" title="切换明暗" onClick={() => { app().set({ dark: !dark }); }}><Sun size={16} /></button>
      <button aria-label="设置" title="设置" onClick={() => { app().set({ view: 'settings' }); }}><Settings size={16} /></button>
    </div>
  );
}

/* ---------- 设置：替换侧栏内容，始终只有一条侧栏 ---------- */

const SETTINGS = [['通用', SlidersHorizontal], ['外观', PaletteIcon], ['快捷键', Keyboard], ['通知', Bell], ['终端', TerminalIcon], ['模型', Cpu], ['连接', Plug]] as const;
export function SettingsNav() {
  const tab = useApp((s) => s.settingsTab);
  return (
    <div className="snav">
      <button className="back" onClick={() => { app().set({ view: 'room' }); }}><ArrowLeft size={16} />设置</button>
      {SETTINGS.map(([x, I]) => <button key={x} className={cx('snav-item', tab === x && 'on')} onClick={() => { app().set({ settingsTab: x }); }}><I size={16} />{x}</button>)}
    </div>
  );
}
const ROWS: Record<string, [string, string | boolean][]> = {
  通用: [['按 Enter 发送', true], ['重启后继续未完成的对话', false], ['默认权限', '改文件，命令先问']],
  外观: [['深色', true], ['界面跟随 Bot 的颜色', true], ['语言', '简体中文']],
  快捷键: [['搜索', '⌘K'], ['回答第 1、2、3 个选项', '1 2 3'], ['总览', '⌘↑']],
  通知: [['需要我处理时', true], ['任务完成时', true], ['窗口在前台时静音', true]],
  终端: [['字体大小', '13'], ['关闭前确认正在运行的命令', true]],
  模型: [['Claude', '已登录'], ['Codex', '已登录'], ['Antigravity', '已登录']],
  连接: [['本机', '已连接'], ['linux-build', '已连接']],
};
export function SettingsPage() {
  const tab = useApp((s) => s.settingsTab);
  const dark = useApp((s) => s.dark);
  const [on, setOn] = useState<Record<string, boolean>>({});
  return (
    <div className="gpage"><h1>{tab}</h1><div className="stack">
      {ROWS[tab]!.map(([label, v]) => {
        const val = label === '深色' ? dark : (on[label] ?? v);
        return <div key={label} className="line still big"><span>{label}</span>{typeof v === 'string' ? <small>{v}</small> : <button role="switch" aria-checked={Boolean(val)} aria-label={label} className="switch" onClick={() => { if (label === '深色') app().set({ dark: !dark }); else setOn({ ...on, [label]: !val }); }}><i /></button>}</div>;
      })}
    </div></div>
  );
}

export function GlobalPage() {
  const view = useApp((s) => s.view);
  const bots = useApp((s) => s.bots);
  const qs = useApp((s) => s.questions);
  if (view === 'settings') return <SettingsPage />;
  if (view === 'automations') return <div className="gpage"><h1>自动化</h1><div className="stack">{AUTOMATIONS.map((x) => { const bot = bots.find((y) => y.id === x.bot)!; return <button key={x.title} className="line big" onClick={() => { app().enter(bot.id); }}><Face bot={bot} size={24} dot={false} /><span>{x.title}</span><small>{x.when}</small></button>; })}</div></div>;
  if (view === 'connectors') return <div className="gpage"><h1>连接器</h1><div className="stack">{CONNECTORS.map((x) => <div key={x.name} className="line still big"><Plug size={16} /><span>{x.name}</span><span className="faces">{x.bots.map((id) => <Face key={id} bot={bots.find((y) => y.id === id)!} size={22} dot={false} />)}</span></div>)}</div></div>;
  return (
    <div className="gpage"><h1>任务</h1>
      {(['asking', 'running', 'todo', 'done'] as const).map((state) => {
        const rows = bots.flatMap((bot) => bot.tasks.filter((t) => t.state === state).map((t) => ({ bot, t })));
        return rows.length ? <section key={state} className="stack"><h2>{STATE[state]}</h2>{rows.map(({ bot, t }) => <button key={bot.id + t.title} className="line big" onClick={() => { const q = qs.find((x) => x.bot === bot.id); app().enter(bot.id, state === 'asking' ? q?.surface : undefined); }}><i className={`mark ${state}`} /><span>{t.title}</span><small>{bot.name}</small><Face bot={bot} size={22} dot={false} /></button>)}</section> : null;
      })}
    </div>
  );
}

/* ---------- 搜索 ---------- */

export function Palette() {
  const open = useApp((s) => s.palette);
  const bots = useApp((s) => s.bots);
  const surfaces = useApp((s) => s.surfaces);
  const [q, setQ] = useState('');
  const [i, setI] = useState(0);
  useEffect(() => { if (open) { setQ(''); setI(0); } }, [open]);
  if (!open) return null;
  const hits = [
    ...bots.filter((x) => (x.name + x.role + x.now).includes(q)).map((bot) => ({ key: bot.id, bot, title: bot.name, sub: bot.now, go: () => { app().enter(bot.id); } })),
    ...(q ? surfaces.filter((x) => x.title.toLowerCase().includes(q.toLowerCase())).map((x) => ({ key: x.id, bot: bots.find((y) => y.id === x.bot)!, title: x.title, sub: bots.find((y) => y.id === x.bot)!.name, go: () => { app().enter(x.bot, x.id); } })) : []),
  ].slice(0, 9);
  const close = () => { app().set({ palette: false }); };
  return (
    <div className="veil" onMouseDown={(e) => { if (e.target === e.currentTarget) close(); }}>
      <div className="palette" role="dialog" aria-label="搜索">
        <input autoFocus aria-label="搜索" placeholder="找 Bot、对话、终端、文件" value={q} onChange={(e) => { setQ(e.target.value); setI(0); }}
          onKeyDown={(e) => { if (e.key === 'ArrowDown') { e.preventDefault(); setI(Math.min(hits.length - 1, i + 1)); } else if (e.key === 'ArrowUp') { e.preventDefault(); setI(Math.max(0, i - 1)); } else if (e.key === 'Enter' && !e.nativeEvent.isComposing) hits[i]?.go(); else if (e.key === 'Escape') { e.stopPropagation(); close(); } }} />
        <div>{hits.map((h, j) => <button key={h.key} className={cx(j === i && 'on')} onMouseMove={() => { setI(j); }} onClick={h.go}><Face bot={h.bot} size={24} /><b>{h.title}</b><small>{h.sub}</small>{j === i ? <CornerDownLeft size={13} /> : null}</button>)}{hits.length ? null : <p>没有找到</p>}</div>
      </div>
    </div>
  );
}
export { Plus, useCurrent };
