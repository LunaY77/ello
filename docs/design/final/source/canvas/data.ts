import type { Kind, Msg, Surface } from '../base/data';
import { group, split, type Node } from '../base/store';

export type State = 'asking' | 'running' | 'todo' | 'done';
export interface Entry {
  who: string;
  at: string;
  text: string;
  /** 状态变化只占一行，说明与产物才展开。 */
  to?: State;
  page?: string;
}
export interface Desk {
  id: string;
  bot: string;
  title: string;
  state: State;
  from: string | null;
  ago: string;
  steps: [string, boolean][];
  log: Entry[];
  kids: string[];
  tree: Node;
  /** open 展开在长卷上，fold 收成书脊，off 只留在首页清单里。 */
  place: 'open' | 'fold' | 'off';
  used: number;
}

export const SURFACES: Surface[] = [];
export const MESSAGES: Record<string, Msg[]> = {};
export const DESKS: Desk[] = [];

const me = (text: string): Msg => ({ who: 'me', text });
const it = (text: string): Msg => ({ who: 'bot', text });
const did = (text: string): Msg => ({ who: 'did', text });
const page = (bot: string, key: string, kind: Kind, title: string, msgs?: Msg[]) => {
  const id = `${bot}:${key}`;
  if (!SURFACES.some((x) => x.id === id)) SURFACES.push({ id, bot, kind, title });
  if (msgs) MESSAGES[id] = msgs;
  return id;
};
let used = 0;
const desk = (id: string, title: string, state: State, from: string | null, ago: string, tree: Node, place: Desk['place'], more: Partial<Desk> = {}) => {
  DESKS.push({ id, bot: id.split('/')[0]!, title, state, from, ago, tree, place, steps: [], log: [], kids: [], used: ++used, ...more });
};
export const progress = (id: string) => `${id}/progress`;
const e = (who: string, at: string, text: string, more: Partial<Entry> = {}): Entry => ({ who, at, text, ...more });

/* ---------- 主控 ---------- */
page('lead', 'home', 'chat', '主对话', [
  me('把连接器拆分这一期推进到可以合并，需要我定的事直接问我。'),
  it('好，单独开了一件「连接器拆分」。分给谁、做到哪、要你定什么，都在那件事里。这里你随时可以说别的。'),
  me('顺便记一下，周五下午不发版。'),
  it('记住了。'),
]);
page('lead', 'connector', 'chat', '对话', [
  did('读了 3 份文档，分派 4 项任务'),
  it('已经分派下去了：\n1. **后端** 拆出 `onebot.go`，正在补重连测试\n2. **前端** 把连接器页改成按 Bot 授权\n3. **测试** 等后端推送后跑两端回归\n4. **文档** 写迁移说明，初稿已完成'),
  me('前端那边怎么样？'),
  it('授权列表和批量开关都做好了，可以先验收这一部分。'),
]);
page('lead', 'plan', 'doc', '连接器拆分计划.md');
page('lead', 'scope', 'chat', '对话');
desk('lead/home', '主对话', 'running', null, '刚刚', group(['lead:home']), 'open');
desk('lead/connector', '连接器拆分并可合并', 'running', null, '刚刚', split('row', 0.56, group(['lead:connector']), group([progress('lead/connector'), 'lead:plan'])), 'open', {
  steps: [['拆出模块', true], ['按 Bot 授权', true], ['你来验收', false], ['两端回归', false], ['合并', false]],
  kids: ['backend/onebot', 'frontend/page', 'designer/empty', 'tester/desktop', 'docs/migrate'],
  log: [
    e('me', '10:02', '推进到可以合并，需要我定的事直接问我。', { to: 'running' }),
    e('lead', '10:05', '拆成 4 项，写了计划。', { page: 'lead:plan' }),
    e('backend', '10:48', '模块拆出来了，24 项测试通过，剩默认连接方式要定。', { page: 'backend:file' }),
    e('frontend', '11:20', '授权列表、搜索、批量开关完成，可以先看。', { page: 'frontend:web' }),
  ],
});
desk('lead/scope', '12 月发布范围', 'done', null, '1 天', group(['lead:scope']), 'off', { steps: [['列候选', true], ['你确认', true]], log: [e('me', '昨天', '同意，只放两件。', { to: 'done' })] });

/* ---------- 前端 ---------- */
page('frontend', 'home', 'chat', '主对话', [me('最近手上几件事？'), it('两件在做：连接器设置页和窄屏布局。设置页可以看了。')]);
page('frontend', 'page', 'chat', '对话', [
  it('**主控** 交给我的：连接器页改成按 Bot 授权，空状态和窄屏也要做。'),
  did('改了 4 个文件，新增 1 个测试'),
  it('授权列表、搜索和批量开关都好了，右边的页面是实时的，你可以直接点。\n\n接下来接空状态，等设计那边定版。'),
]);
page('frontend', 'web', 'browser', '连接器 · Ello');
page('frontend', 'term', 'terminal', 'pnpm dev');
page('frontend', 'file', 'file', 'ConnectorList.tsx');
page('frontend', 'narrow', 'chat', '对话', [it('768px 以下：开关保留在行内，说明文字收进详情。正在写。')]);
desk('frontend/home', '主对话', 'running', null, '1 小时', group(['frontend:home']), 'fold');
desk('frontend/page', '连接器设置页按 Bot 授权', 'running', 'lead', '2 分钟', split('row', 0.44, group(['frontend:page', progress('frontend/page')]), split('col', 0.66, group(['frontend:web', 'frontend:file']), group(['frontend:term']))), 'open', {
  steps: [['授权列表', true], ['搜索', true], ['批量开关', true], ['空状态', false], ['回归', false]],
  log: [
    e('lead', '10:06', '连接器页改成按 Bot 授权。', { to: 'running' }),
    e('frontend', '10:40', '授权列表能用了，接口按 Bot 取数。', { page: 'frontend:file' }),
    e('frontend', '11:20', '搜索和批量开关完成。', { page: 'frontend:web' }),
  ],
});
desk('frontend/narrow', '768px 以下布局', 'running', 'lead', '20 分钟', group(['frontend:narrow']), 'fold', { steps: [['行内开关', true], ['详情收纳', false]], log: [e('lead', '11:02', '窄屏一起做掉。', { to: 'running' })] });

/* ---------- 后端 ---------- */
page('backend', 'home', 'chat', '主对话', [me('OneBot 那边卡在哪？'), it('就差一个默认值，写在「OneBot 连接器拆分」里等你定。')]);
page('backend', 'onebot', 'chat', '对话', [
  it('**主控** 交给我的：把 OneBot 连接器拆成独立模块，跑通测试。'),
  did('新建 onebot.go，跑了 24 项测试'),
  it('模块拆出来了，24 项测试全部通过。\n\n还差一个默认值。**正向连接**由 Ello 主动连过去，用户少配一个端口；**反向连接**是现有用户在用的方式。这个值会写进配置模板，之后再改会影响已经部署的人。'),
]);
page('backend', 'file', 'file', 'onebot.go');
page('backend', 'term', 'terminal', 'go test');
page('backend', 'retry', 'chat', '对话');
desk('backend/home', '主对话', 'running', null, '3 小时', group(['backend:home']), 'fold');
desk('backend/onebot', 'OneBot 连接器拆分', 'asking', 'lead', '4 分钟', split('row', 0.52, group(['backend:onebot', progress('backend/onebot')]), split('col', 0.56, group(['backend:file']), group(['backend:term']))), 'open', {
  steps: [['拆出模块', true], ['跑通测试', true], ['默认连接方式', false], ['交给测试', false]],
  log: [
    e('lead', '10:06', '把 OneBot 拆成独立模块。', { to: 'running' }),
    e('backend', '10:31', '接口保持不变，改动集中在一个文件。', { page: 'backend:file' }),
    e('backend', '10:48', '24 项测试通过。', { page: 'backend:term' }),
    e('backend', '11:18', '默认用哪种连接要你定。', { to: 'asking' }),
  ],
});
desk('backend/retry', '断线重连测试', 'running', 'lead', '6 分钟', group(['backend:retry']), 'fold', { steps: [['服务端重启', true], ['网络切换', true], ['心跳超时', false]], log: [e('lead', '10:50', '断线重连的边界要测到。', { to: 'running' })] });

/* ---------- 设计、测试、发布、文档 ---------- */
page('designer', 'home', 'chat', '主对话', [me('这周先把连接器空状态定下来。'), it('两版已经在「连接器空状态」里，选一版就能交付。')]);
page('designer', 'empty', 'chat', '对话', [
  it('**前端** 交给我的：连接器空状态给两个方向。'),
  did('做了 2 版页面'),
  it('**甲版**只有一个添加按钮，页面安静，但用户要多点一步才知道能连什么。\n\n**乙版**直接列出能连的服务，少一步，以后每加一个服务都要改这里。'),
]);
page('designer', 'web', 'browser', '空状态 · 两版对比');
desk('designer/home', '主对话', 'running', null, '2 小时', group(['designer:home']), 'fold');
desk('designer/empty', '连接器空状态', 'asking', 'frontend', '26 分钟', split('row', 0.46, group(['designer:empty', progress('designer/empty')]), group(['designer:web'])), 'open', {
  steps: [['两个方向', true], ['你选一版', false], ['交付标注', false]],
  log: [e('frontend', '10:20', '需要一个空状态。', { to: 'running' }), e('designer', '10:56', '两版都放在预览里。', { page: 'designer:web' }), e('designer', '10:57', '选哪一版要你定。', { to: 'asking' })],
});
page('tester', 'home', 'chat', '主对话');
page('tester', 'term', 'terminal', 'playwright');
page('tester', 'web', 'browser', '回归报告');
desk('tester/desktop', '桌面端主流程回归', 'running', 'lead', '6 分钟', split('row', 0.42, group(['tester:home', progress('tester/desktop')]), split('col', 0.5, group(['tester:web']), group(['tester:term']))), 'open', { steps: [['跑 52 项', false], ['出报告', false]], log: [e('lead', '11:10', '后端推送后跑一遍。', { to: 'running' }), e('tester', '11:16', '已过 38 项，没有失败。', { page: 'tester:web' })] });
page('release', 'home', 'chat', '对话');
page('release', 'doc', 'doc', '0.9.2 版本说明.md');
page('release', 'term', 'terminal', 'make release');
desk('release/092', '0.9.2 发布', 'asking', null, '9 分钟', split('row', 0.5, group(['release:home', progress('release/092')]), split('col', 0.6, group(['release:doc']), group(['release:term']))), 'open', { steps: [['打包签名', true], ['版本说明', true], ['推送标签', false]], log: [e('me', '10:30', '准备好就推。', { to: 'running' }), e('release', '11:12', '三个平台都签好了。', { page: 'release:term' }), e('release', '11:13', '推送前要你确认。', { to: 'asking' })] });
page('docs', 'home', 'chat', '对话');
page('docs', 'doc', 'doc', '连接器迁移说明.md');
desk('docs/migrate', '连接器迁移说明', 'running', 'lead', '12 分钟', split('row', 0.45, group(['docs:home', progress('docs/migrate')]), group(['docs:doc'])), 'open', { steps: [['初稿', true], ['默认连接方式', false]], log: [e('lead', '10:06', '写一版迁移说明。', { to: 'running' }), e('docs', '11:08', '初稿完成，等默认值。', { page: 'docs:doc' })] });

/* ---------- 其余 Bot ---------- */
page('researcher', 'home', 'chat', '对话'); page('researcher', 'doc', 'doc', '工作树清理.md');
desk('researcher/wt', '工作树清理方案对比', 'done', 'lead', '1 小时', split('row', 0.5, group(['researcher:home']), group(['researcher:doc'])), 'open', { steps: [['对比 4 家', true], ['出结论', true]], log: [e('researcher', '10:20', '结论和出处都在文档里。', { to: 'done', page: 'researcher:doc' })] });
page('reviewer', 'home', 'chat', '对话'); page('reviewer', 'file', 'file', 'permission.go');
desk('reviewer/perm', '权限过滤审查', 'done', 'lead', '18 分钟', split('row', 0.45, group(['reviewer:home']), group(['reviewer:file'])), 'open', { steps: [['看行为变化', true], ['放行', true]], log: [e('reviewer', '11:04', '可以合并，只影响只读模式。', { to: 'done', page: 'reviewer:file' })] });
page('support', 'home', 'chat', '主对话'); desk('support/home', '主对话', 'running', null, '33 分钟', group(['support:home']), 'open');
page('news', 'home', 'chat', '主对话'); page('news', 'doc', 'doc', '12 月 22 日早报.md'); desk('news/home', '主对话', 'running', null, '8 小时', split('row', 0.45, group(['news:home']), group(['news:doc'])), 'open');
page('deps', 'home', 'chat', '主对话'); desk('deps/home', '主对话', 'running', null, '1 天', group(['deps:home']), 'open');

/* ---------- 历史任务：验证数量多时是否还清楚 ---------- */
const PAST: Record<string, [string, string | null, string][]> = {
  lead: [['0.9.1 复盘', null, '3 天'], ['终端搜索排期', null, '4 天'], ['Windows 字体问题分派', 'support', '5 天']],
  frontend: [['终端搜索历史输出', 'lead', '1 天'], ['切换 Bot 后分屏丢失', 'tester', '2 天'], ['侧栏分组拖拽', 'lead', '3 天'], ['Windows 终端字体', 'lead', '3 天'], ['审批卡片按钮', 'designer', '4 天'], ['设置页搜索', null, '5 天'], ['图片粘贴占位', 'lead', '6 天'], ['深色主题对比度', 'designer', '8 天'], ['启动白屏', 'tester', '9 天']],
  backend: [['权限按模式过滤', 'lead', '1 天'], ['写事务拆分', null, '2 天'], ['事件补发', 'frontend', '4 天'], ['配对链接过期', 'lead', '5 天'], ['节点重连退避', 'lead', '7 天'], ['数据库升级脚本', 'release', '9 天']],
  designer: [['设置页改版', 'lead', '2 天'], ['头像重绘', null, '6 天'], ['审批卡片', 'frontend', '7 天']],
};
for (const [bot, list] of Object.entries(PAST)) {
  list.forEach(([title, from, ago], i) => {
    const p = page(bot, `past${i}`, 'chat', '对话', [it(from ? '按要求做完了，改动已经合并。' : '做完了，结果都记在进展里。')]);
    desk(`${bot}/past${i}`, title, 'done', from, ago, group([p]), 'off', { steps: [['完成', true]], log: [e(bot, ago, '已完成并合并。', { to: 'done' })] });
  });
}
