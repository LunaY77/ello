import type { Msg } from '../base/data';

export type ChatState = 'asking' | 'running' | 'unread' | 'quiet';
export interface Line extends Msg {
  /** 这一句带出来的东西：一页工具、一个任务、交给别人的会话。 */
  page?: string;
  item?: string;
  chat?: string;
  /** 旁问留下的记号；带回主对话后附上结论。 */
  side?: string;
  brought?: string;
  /** 这句话说的是哪个任务；mark 供任务的经过定位到原话。 */
  re?: string;
  mark?: string;
}
export interface Chat {
  id: string;
  bot: string;
  title: string;
  kind: 'home' | 'from' | 'own' | 'side';
  /** 旁问是从哪个会话问出来的。 */
  of?: string;
  from: string | null;
  state: ChatState;
  /** 几天前；0 是今天。 */
  day: number;
  ago: string;
  last: string;
  lines: Line[];
}
export interface Item {
  id: string;
  chat: string;
  title: string;
  state: 'asking' | 'running' | 'done';
  goal: string;
  kids: string[];
  log: { who: string; at: string; text: string; to?: 'asking' | 'running' | 'done'; page?: string; mark?: string }[];
}
const me = (text: string, x: Partial<Line> = {}): Line => ({ who: 'me', text, ...x });
const it = (text: string, x: Partial<Line> = {}): Line => ({ who: 'bot', text, ...x });
const did = (text: string, x: Partial<Line> = {}): Line => ({ who: 'did', text, ...x });

export const CHATS: Chat[] = [];
const chat = (bot: string, key: string, title: string, kind: Chat['kind'], from: string | null, state: ChatState, ago: string, last: string, lines: Line[], day = 0) => {
  CHATS.push({ id: `c:${bot}/${key}`, bot, title, kind, from, state, day, ago, last, lines });
};

chat('lead', 'home', '主对话', 'home', null, 'running', '刚刚', '前端那边可以先验收了。', [
  me('把连接器拆分这一期推进到可以合并，需要我定的事直接问我。'),
  did('读了 3 份文档'),
  it('分成四块，已经交下去了。我盯着合并条件，你不用逐个看。', { item: 'i:split' }),
  did('交给后端：OneBot 连接器拆分', { chat: 'c:backend/onebot' }),
  did('交给前端：连接器设置页', { chat: 'c:frontend/page' }),
  did('交给测试：桌面端回归', { chat: 'c:tester/desktop' }),
  did('交给文档：迁移说明', { chat: 'c:docs/migrate' }),
  me('周五下午不发版，记一下。'),
  it('记住了。'),
  me('前端那边怎么样？'),
  it('授权列表、搜索、批量开关都做好了，可以先验收这一部分。', { page: 'frontend:web' }),
]);
chat('lead', 'scope', '12 月发布范围', 'own', null, 'quiet', '1 天', '同意，只放两件。', [me('12 月这版放哪些？'), it('建议只放连接器拆分和发布流程。设置页改版会动到同一批文件，挪到 1 月。'), me('同意，只放两件。')], 1);

chat('backend', 'home', '主对话', 'home', null, 'quiet', '3 小时', '就差一个默认值。', [
  me('这周后端重点是什么？'),
  it('连接器拆分排第一，写事务拆小排第二。前者主控已经派过来了，后者我自己排。'),
  me('OneBot 那边卡在哪？'),
  it('模块和测试都好了，就差一个默认连接方式要你定。'),
  me('数据库升级脚本别忘了回滚。'),
  it('会带上。每个升级都配一份回滚，发布前两边都跑一遍。'),
]);
chat('backend', 'onebot', 'OneBot 连接器拆分', 'from', 'lead', 'asking', '4 分钟', 'OneBot 默认用哪种连接？', [
  it('**主控** 交给我：把 OneBot 连接器拆成独立模块，跑通测试。', { item: 'i:onebot' }),
  did('新建 onebot.go', { page: 'backend:file' }),
  did('跑了 24 项测试，全部通过', { page: 'backend:term' }),
  it('模块拆出来了。还差一个默认值。\n\n**正向连接**由 Ello 主动连过去，用户少配一个端口；**反向连接**是现有用户在用的方式。这个值会写进配置模板，之后再改会影响已经部署的人。'),
]);
chat('backend', 'retry', '断线重连测试', 'from', 'lead', 'running', '6 分钟', '正在跑心跳超时。', [it('**主控** 交给我：断线重连的边界要测到。'), did('服务端重启、网络切换已覆盖'), it('正在跑心跳超时，还剩两组。', { page: 'backend:term' })]);
chat('backend', 'api', '授权接口按 Bot 取数', 'from', 'frontend', 'unread', '40 分钟', '接口加好了，字段在说明里。', [it('**前端** 问：授权列表能不能按 Bot 取？'), it('加好了，传 Bot 的编号就只返回它能用的连接器。')]);

chat('frontend', 'home', '主对话', 'home', null, 'running', '1 小时', '窄屏今天能写完。', [me('手上几件事？'), it('两件：连接器设置页，还有窄屏布局。设置页已经能点了。', { page: 'frontend:web' }), me('窄屏什么时候好？'), it('今天能写完。')]);
chat('frontend', 'page', '连接器设置页', 'from', 'lead', 'running', '2 分钟', '等空状态定版。', [it('**主控** 交给我：连接器页改成按 Bot 授权。', { item: 'i:page' }), did('改了 4 个文件，新增 1 个测试', { page: 'frontend:file' }), it('列表、搜索和批量开关都好了，页面是实时的，可以直接点。', { page: 'frontend:web' }), it('接下来接空状态，等设计那边定版。')]);
chat('frontend', 'narrow', '窄屏布局', 'from', 'lead', 'running', '20 分钟', '正在收详情。', [it('**主控** 交给我：窄屏一起做掉。'), it('开关保留在行内，说明文字收进详情。正在写。')]);
chat('designer', 'home', '主对话', 'home', null, 'quiet', '2 小时', '两版都能看了。', [me('这周先把连接器空状态定下来。'), it('两版都能看了，选一版我就交付。')]);
chat('designer', 'empty', '连接器空状态', 'from', 'frontend', 'asking', '26 分钟', '连接器空状态选哪一版？', [it('**前端** 交给我：连接器空状态给两个方向。', { item: 'i:empty' }), did('做了 2 版页面', { page: 'designer:web' }), it('**甲版**只有一个添加按钮，页面安静，但用户要多点一步才知道能连什么。\n\n**乙版**直接列出能连的服务，少一步，以后每加一个服务都要改这里。')]);
chat('tester', 'home', '主对话', 'home', null, 'quiet', '1 天', '失败会先重跑一次。', [me('失败先重跑再报。'), it('好，连续两次失败才算。')]);
chat('tester', 'desktop', '桌面端回归', 'from', 'lead', 'running', '6 分钟', '已过 38 项。', [it('**主控** 交给我：后端推送后跑一遍桌面端。', { item: 'i:test' }), did('启动 52 项', { page: 'tester:term' }), it('已过 38 项，没有失败，大约还要 4 分钟。', { page: 'tester:web' })]);
/* 敏感命令直接在对话里审批，不建任务 */
chat('release', 'home', '主对话', 'home', null, 'asking', '9 分钟', '推送 0.9.2 发布标签', [me('0.9.2 准备好就推。'), did('打包 3 个平台，签名通过', { page: 'release:term' }), it('安装包签好了，版本说明也写完了。\n\n推送标签会立刻触发公开发布。', { page: 'release:doc' })]);
chat('docs', 'home', '主对话', 'home', null, 'quiet', '5 小时', '先写怎么做。', [me('文档先写怎么做，再写为什么。'), it('好。')]);
chat('docs', 'migrate', '迁移说明', 'from', 'lead', 'running', '12 分钟', '初稿写完，等默认值。', [it('**主控** 交给我：写一版迁移说明。', { page: 'docs:doc' }), it('初稿写完了，等默认连接方式定下来，我再补最后一节。')]);
chat('researcher', 'home', '主对话', 'home', null, 'quiet', '1 小时', '结论都带出处。', [me('看一下同类产品怎么清理工作树。'), it('四家里有三家只提示、不自动删。结论和出处写在文档里了。', { page: 'researcher:doc' })]);
chat('reviewer', 'home', '主对话', 'home', null, 'quiet', '18 分钟', '这一处可以合并。', [me('权限过滤这一处重点看。'), it('可以合并，行为变化只影响只读模式。', { page: 'reviewer:file' })]);
chat('support', 'home', '主对话', 'home', null, 'quiet', '33 分钟', '今天回了 14 条。', [me('今天的 Issue 过一遍。'), it('回了 14 条，其中 3 条是同一个问题，已经合并。')]);
chat('news', 'home', '主对话', 'home', null, 'quiet', '8 小时', '早报已发出。', [it('今天的早报已经发出，一共 9 条。', { page: 'news:doc' })]);
chat('deps', 'home', '主对话', 'home', null, 'quiet', '1 天', '没有高危漏洞。', [it('已停用。上次巡检没有高危漏洞。')]);

/* 按真实量级补足：一个 Bot 几十个会话，大多数已经安静 */
const OLD: Record<string, [string[], string[]]> = {
  backend: [['权限按模式过滤', '写事务拆小', '事件补发', '配对链接过期', '节点重连退避', '数据库升级脚本', '附件上传上限', '会话搜索变慢', '队列顺序错乱', '日志脱敏', '工作树租约冲突', '用量统计口径', '备份失败重试', '终端输出截断', '健康检查超时', '删除 Bot 后残留', '定时任务漏跑', '回滚后重复投递', '接口文档生成', '端口占用提示', '压缩后丢引用', '跨机器移交', '令牌轮换', '图片格式兼容', '并发上限调整', '错误码整理', '启动变慢', '邮件合并投递', '评审回执丢失', '依赖升级'], ['lead', 'frontend', 'tester', 'reviewer', 'release']],
  frontend: [['终端搜索历史输出', '切换 Bot 后分屏丢失', '侧栏分组拖拽', 'Windows 终端字体', '审批卡片按钮', '设置页搜索', '图片粘贴占位', '深色对比度', '启动白屏', '头像裁切', '快捷键冲突', '长标题截断', '滚动位置丢失', '文件树展开慢', '差异对比换行', '输入法误发送', '标签溢出', '空状态文案', '通知点击跳转', '浏览器遮挡弹层', '拖拽文件上传', '代码高亮缺失', '多窗口同步', '缩放后模糊'], ['lead', 'designer', 'tester', 'reviewer']],
  designer: [['设置页改版', '头像重绘', '审批卡片', '新建 Bot 流程', '任务页密度', '图标统一', '通知分级', '移动端首页', '空状态一套', '动效曲线', '深色配色', '总览草图'], ['lead', 'frontend', 'reviewer']],
  lead: [['0.9.1 复盘', '终端搜索排期', '字体问题分派', '评审流程调整', '节点机器扩容', '文档缺口', '回归范围', '新 Bot 分工'], ['support', 'release', 'reviewer']],
  tester: [['审批流程回归', '分屏回归', '安装包冒烟', '升级路径', '弱网表现', '大文件差异', '多主机切换', '通知权限'], ['lead', 'frontend', 'backend', 'release']],
  reviewer: [['权限过滤', '写事务拆小', '附件上传', '分组拖拽', '终端搜索', '令牌轮换', '日志脱敏', '队列顺序', '启动优化', '错误码'], ['lead', 'backend', 'frontend']],
};
for (const [bot, [titles, who]] of Object.entries(OLD)) {
  titles.forEach((title, i) => {
    const day = 1 + Math.floor(i / 3);
    const from = who[(i * 7) % who.length]!;
    chat(bot, `old${i}`, title, 'from', from, 'quiet', `${day} 天`, '做完了，改动已经合并。', [it(`交给我：${title}。`), it('做完了，改动已经合并。')], day);
  });
}

export const ITEMS: Item[] = [
  { id: 'i:split', chat: 'c:lead/home', title: '连接器拆分并可合并', state: 'running', goal: '两端回归通过，老配置不改也能用', kids: ['i:onebot', 'i:page', 'i:empty', 'i:test'],
    log: [{ who: 'lead', at: '10:05', text: '分成四块交下去，计划写好了。', to: 'running', page: 'lead:plan' }, { who: 'backend', at: '10:48', text: '模块拆出来了，24 项测试通过。', page: 'backend:file' }, { who: 'frontend', at: '11:20', text: '授权列表、搜索、批量开关完成。', page: 'frontend:web' }] },
  { id: 'i:onebot', chat: 'c:backend/onebot', title: 'OneBot 连接器拆分', state: 'asking', goal: '模块独立，测试通过，配置模板已更新', kids: [],
    log: [{ who: 'lead', at: '10:06', text: '把 OneBot 拆成独立模块。', to: 'running' }, { who: 'backend', at: '10:48', text: '24 项测试通过。', page: 'backend:term' }, { who: 'backend', at: '11:18', text: 'OneBot 默认用哪种连接？', to: 'asking' }] },
  { id: 'i:page', chat: 'c:frontend/page', title: '连接器设置页按 Bot 授权', state: 'running', goal: '能按 Bot 单独开关，窄屏可用', kids: [],
    log: [{ who: 'lead', at: '10:06', text: '连接器页改成按 Bot 授权。', to: 'running' }, { who: 'frontend', at: '11:20', text: '搜索和批量开关完成。', page: 'frontend:web' }] },
  { id: 'i:empty', chat: 'c:designer/empty', title: '连接器空状态', state: 'asking', goal: '选定一版并交付标注', kids: [],
    log: [{ who: 'frontend', at: '10:20', text: '需要一个空状态。', to: 'running' }, { who: 'designer', at: '10:56', text: '两版都能看了。', page: 'designer:web' }, { who: 'designer', at: '10:57', text: '选哪一版？', to: 'asking' }] },
  { id: 'i:test', chat: 'c:tester/desktop', title: '桌面端主流程回归', state: 'running', goal: '52 项全部通过', kids: [],
    log: [{ who: 'lead', at: '11:10', text: '后端推送后跑一遍。', to: 'running' }, { who: 'tester', at: '11:16', text: '已过 38 项。', page: 'tester:web' }] },
  { id: 'i:tx', chat: 'c:backend/old1', title: '写事务拆小', state: 'done', goal: '单次写入不超过 100 毫秒', kids: [], log: [{ who: 'backend', at: '1 天前', text: '最长一次 38 毫秒。', to: 'done' }] },
  { id: 'i:perm', chat: 'c:backend/old0', title: '权限按模式过滤', state: 'done', goal: '只读模式拿不到写工具', kids: [], log: [{ who: 'reviewer', at: '1 天前', text: '可以合并。', to: 'done', page: 'reviewer:file' }] },
];
