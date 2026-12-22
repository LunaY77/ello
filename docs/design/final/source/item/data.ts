import { CHATS, ITEMS, type Item, type Line } from '../chat/data';
/* 先让会话数据就位，再叠加任务数据 */
import '../chat/store';
import { useApp } from '../base/store';

const me = (re: string | undefined, text: string, x: Partial<Line> = {}): Line => ({ who: 'me', text, re, ...x });
const it = (re: string | undefined, text: string, x: Partial<Line> = {}): Line => ({ who: 'bot', text, re, ...x });
const did = (re: string | undefined, text: string, x: Partial<Line> = {}): Line => ({ who: 'did', text, re, ...x });

/* 真实的主对话：几件事交错着聊，原话很快就被盖过去 */
const S = 'i:split', J = 'i:scope', F = 'i:font', W = 'i:worktree', R = 'i:notes';
const home = CHATS.find((c) => c.id === 'c:lead/home')!;
home.lines = [
  me(F, '有人说 Windows 上终端字体太小，看一下。', { mark: 'f1' }),
  it(F, '能复现。缩放比例是 125% 时，终端没有跟着放大。我交给前端改。'),
  me(S, '把连接器拆分这一期推进到可以合并，需要我定的事直接问我。', { mark: 's1' }),
  did(S, '读了 3 份文档', { page: 'lead:plan' }),
  it(S, '分成四块，已经交下去了。我盯着合并条件，你不用逐个看。', { mark: 's2' }),
  did(S, '交给后端：OneBot 连接器拆分', { chat: 'c:backend/onebot' }),
  did(S, '交给前端：连接器设置页', { chat: 'c:frontend/page' }),
  did(S, '交给测试：桌面端回归', { chat: 'c:tester/desktop' }),
  me(undefined, '周五下午不发版，记一下。'),
  it(undefined, '记住了。'),
  it(F, '字体改好了，三档缩放都看过，已经合并。', { mark: 'f2' }),
  me(W, '工作树越堆越多，磁盘快满了。', { mark: 'w1' }),
  it(W, '现在有 23 个，占 41 GB。其中 15 个已经合并，可以清。我先让调研看看别家怎么做。'),
  me(J, '12 月这版放哪些？', { mark: 'j1' }),
  it(J, '候选有三件：连接器拆分、发布流程、设置页改版。我先看它们会不会撞到一起。'),
  it(W, '调研回来了：四家里有三家只提示、不自动删。', { page: 'researcher:doc', mark: 'w2' }),
  me(W, '那就只提示，别自动删。'),
  it(W, '好，合并后提示一次，附上占用空间。有没提交的改动，永远不提示删除。', { mark: 'w3' }),
  me(R, '发布说明以后都用中文写，附英文。', { mark: 'r1' }),
  it(R, '收到，从 0.9.2 开始。发布那边已经照这个写了。', { page: 'release:doc', mark: 'r2' }),
  it(S, '后端拆完了，24 项测试通过，差一个默认连接方式，在后端那边等你定。', { page: 'backend:file', mark: 's3' }),
  it(J, '查过了：设置页改版和连接器拆分会改到同一批文件，一起放要多花两天合并。\n\n我建议 12 月只放连接器拆分和发布流程。', { mark: 'j2' }),
  me(S, '前端那边怎么样？'),
  it(S, '授权列表、搜索、批量开关都做好了，可以先验收这一部分。', { page: 'frontend:web', mark: 's4' }),
  me(undefined, '下午我不在，有事晚上回。'),
  it(undefined, '好，不急的我攒到晚上一起说。'),
];
const drop = ITEMS.findIndex((x) => x.id === S);
const kids = ITEMS[drop]!.kids;
ITEMS.splice(drop, 1);
const lead = (id: string, title: string, state: Item['state'], goal: string, log: Item['log'], k: string[] = []): Item => ({ id, chat: 'c:lead/home', title, state, goal, kids: k, log });
ITEMS.unshift(
  lead(J, '12 月发布范围', 'asking', '定下这一版放哪几件', [{ who: 'me', at: '11:02', text: '12 月这版放哪些？', to: 'running', mark: 'j1' }, { who: 'lead', at: '11:40', text: '设置页改版会撞上连接器拆分，建议挪走。', to: 'asking', mark: 'j2' }]),
  lead(S, '连接器拆分并可合并', 'running', '两端回归通过，老配置不改也能用', [{ who: 'me', at: '10:02', text: '推进到可以合并。', to: 'running', mark: 's1' }, { who: 'lead', at: '10:05', text: '分成四块交下去。', page: 'lead:plan', mark: 's2' }, { who: 'backend', at: '11:36', text: '拆完了，24 项测试通过。', page: 'backend:file', mark: 's3' }, { who: 'frontend', at: '11:52', text: '授权列表可以验收了。', page: 'frontend:web', mark: 's4' }], kids),
  lead(W, '工作树清理规则', 'done', '磁盘不再被旧工作树占满', [{ who: 'me', at: '10:51', text: '工作树越堆越多。', to: 'running', mark: 'w1' }, { who: 'researcher', at: '11:10', text: '三家只提示，不自动删。', page: 'researcher:doc', mark: 'w2' }, { who: 'lead', at: '11:14', text: '合并后提示一次，不自动删。', to: 'done', mark: 'w3' }]),
  lead(R, '发布说明用中文写', 'done', '以后每版都是中文，附英文', [{ who: 'me', at: '11:20', text: '以后都用中文写。', to: 'running', mark: 'r1' }, { who: 'lead', at: '11:21', text: '从 0.9.2 开始。', to: 'done', page: 'release:doc', mark: 'r2' }]),
  lead(F, 'Windows 终端字体偏小', 'done', '三档缩放下都清楚', [{ who: 'me', at: '9:40', text: '终端字体太小。', to: 'running', mark: 'f1' }, { who: 'frontend', at: '10:33', text: '改好了，已经合并。', to: 'done', mark: 'f2' }]),
);
export const ASK_ITEM: Record<string, string> = { q4: J, q1: 'i:empty', q3: 'i:onebot' };
useApp.setState((s) => ({
  bots: s.bots.map((b) => (b.id === 'lead' ? { ...b, status: 'asking' as const, now: '设置页改版放哪个月？' } : b)),
  questions: [{ id: 'q4', bot: 'lead', surface: 'c:lead/home', title: '设置页改版放 12 月还是 1 月？', why: '', wait: '40 分钟', options: [{ label: '挪到 1 月', best: true }, { label: '仍放 12 月' }], then: '好，定了。范围和排期我都改过来，也告诉前端了。', nextNow: '重排 12 月范围' }, ...s.questions],
}));
