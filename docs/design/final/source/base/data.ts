export type Kind = 'chat' | 'terminal' | 'browser' | 'file' | 'doc' | 'tasks' | 'memory' | 'config';
export type Status = 'asking' | 'running' | 'idle' | 'paused';
export interface Surface {
  id: string;
  bot: string;
  kind: Kind;
  title: string;
}
export interface Msg {
  who: 'me' | 'bot' | 'did';
  text: string;
}
export interface Bot {
  id: string;
  name: string;
  role: string;
  avatar: string;
  hue: number;
  chroma: number;
  folder: string | null;
  status: Status;
  now: string;
  ago: string;
  model: string;
  tasks: { title: string; state: 'asking' | 'running' | 'todo' | 'done' }[];
  memory: string[];
}
export interface Question {
  id: string;
  bot: string;
  surface: string;
  title: string;
  why: string;
  wait: string;
  options?: { label: string; best?: boolean }[];
  command?: string;
  then: string;
  nextNow: string;
}
type DiffLine = [' ' | '+' | '-', string];

/** 产品目前只有 9 张头像，其余角色借用。 */
const ART: Record<string, string> = { tester: 'acceptance', release: 'frontend-reviewer', reviewer: 'backend-reviewer', news: 'ops', support: 'researcher', deps: 'acceptance', docs: 'ops' };
const b = (
  id: string, name: string, role: string, hue: number, chroma: number, folder: string | null,
  status: Status, now: string, ago: string, model: string, tasks: Bot['tasks'], memory: string[],
): Bot => ({ id, name, role, avatar: `preset:${ART[id] ?? id}`, hue, chroma, folder, status, now, ago, model, tasks, memory });

export const FOLDERS = ['产品研发', '质量与发布', '日常运营'];

export const BOTS: Bot[] = [
  b('lead', '主控', '拆解任务、分派与验收', 262, 1, null, 'running', '盯连接器拆分的合并条件', '刚刚', 'Gemini 4 Neon Max',
    [{ title: '连接器拆分并可合并', state: 'running' }, { title: '12 月发布范围', state: 'done' }],
    ['合并前必须两端回归都通过', '发布说明用中文写，附英文对照', '周五下午不发版']),
  b('frontend', '前端', 'React 与 Electron 桌面端', 225, 1.2, '产品研发', 'running', '写连接器页的窄屏布局', '2 分钟', 'Claude Opus 5.5',
    [{ title: '连接器设置页按 Bot 授权', state: 'running' }, { title: '768px 以下布局', state: 'todo' }],
    ['列表超过 200 行才做虚拟滚动', '图标统一用 lucide']),
  b('backend', '后端', 'Go 控制面与存储', 298, 1.2, '产品研发', 'asking', 'OneBot 默认用哪种连接？', '4 分钟', 'GPT-5.5 Codex',
    [{ title: 'OneBot 连接器拆分', state: 'asking' }, { title: '断线重连测试', state: 'running' }],
    ['数据库只允许一个写连接', '写事务里不做网络请求']),
  b('designer', '设计', '界面方案与交互原型', 12, 1.2, '产品研发', 'asking', '连接器空状态选哪一版？', '26 分钟', 'Claude Opus 5.5',
    [{ title: '连接器空状态', state: 'asking' }, { title: '设置页改版', state: 'done' }],
    ['界面以中性色为主', '不在控件下面加解释小字']),
  b('researcher', '调研', '竞品与源码分析', 185, 1, '产品研发', 'idle', '工作树清理方案对比', '1 小时', 'Gemini 4 Hydrogen',
    [{ title: '工作树清理方案对比', state: 'done' }], ['结论必须带出处']),
  b('tester', '测试', '回归与边界验证', 88, 1.1, '质量与发布', 'running', '跑桌面端回归，已过 38 项', '6 分钟', 'GPT-5.5 Codex',
    [{ title: '桌面端主流程回归', state: 'running' }], ['失败先重跑一次再报']),
  b('release', '发布', '打包、签名与版本说明', 250, 0.35, '质量与发布', 'asking', '推送 0.9.2 发布标签', '9 分钟', 'Claude Sonnet 5.5',
    [{ title: '0.9.2 发布', state: 'asking' }], ['标签推送后会触发公开发布']),
  b('reviewer', '评审', '代码审查', 22, 1.3, '质量与发布', 'idle', '权限过滤那一处已放行', '18 分钟', 'Claude Opus 5.5',
    [{ title: '权限过滤审查', state: 'done' }], ['先看行为变化，再看写法']),
  b('support', '答疑', '回复社区与 Issue', 172, 1, '日常运营', 'idle', '今天回了 14 条', '33 分钟', 'Gemini 4 Hydrogen',
    [{ title: '本周 Issue 分类', state: 'todo' }], ['不承诺具体上线时间']),
  b('news', '早报', '每天 8 点整理技术动态', 48, 1.2, '日常运营', 'idle', '今天的早报已发出', '8 小时', 'Gemini 4 Hydrogen',
    [{ title: '每日技术早报', state: 'done' }], ['每条不超过两句话']),
  b('deps', '依赖巡检', '依赖升级与漏洞提醒', 95, 0.7, '日常运营', 'paused', '已停用', '1 天', 'Claude Haiku 5.5',
    [{ title: '每周依赖审计', state: 'todo' }], ['大版本升级单独提']),
  b('docs', '文档', '使用文档与迁移说明', 55, 1.1, null, 'idle', '迁移说明写完初稿', '12 分钟', 'Claude Sonnet 5.5',
    [{ title: '连接器迁移说明', state: 'done' }], ['先写怎么做，再写为什么']),
];

const s = (bot: string, key: string, kind: Kind, title: string): Surface => ({ id: `${bot}:${key}`, bot, kind, title });

export const SURFACES: Surface[] = [
  s('lead', 'home', 'chat', '主对话'), s('lead', 'plan', 'doc', '连接器拆分计划.md'), s('lead', 'scope', 'chat', '12 月发布范围'),
  s('frontend', 'home', 'chat', '主对话'), s('frontend', 'web', 'browser', '连接器 · Ello'), s('frontend', 'term', 'terminal', 'pnpm dev'), s('frontend', 'file', 'file', 'ConnectorList.tsx'),
  s('backend', 'home', 'chat', '主对话'), s('backend', 'file', 'file', 'onebot.go'), s('backend', 'term', 'terminal', 'go test'), s('backend', 'retry', 'chat', '断线重连测试'),
  s('designer', 'home', 'chat', '主对话'), s('designer', 'web', 'browser', '空状态 · 两版对比'),
  s('researcher', 'home', 'chat', '主对话'), s('researcher', 'doc', 'doc', '工作树清理.md'),
  s('tester', 'home', 'chat', '主对话'), s('tester', 'term', 'terminal', 'playwright'), s('tester', 'web', 'browser', '回归报告'),
  s('release', 'home', 'chat', '主对话'), s('release', 'doc', 'doc', '0.9.2 版本说明.md'), s('release', 'term', 'terminal', 'make release'),
  s('reviewer', 'home', 'chat', '主对话'), s('reviewer', 'file', 'file', 'permission.go'),
  s('support', 'home', 'chat', '主对话'), s('news', 'home', 'chat', '主对话'), s('news', 'doc', 'doc', '12 月 22 日早报.md'),
  s('deps', 'home', 'chat', '主对话'), s('docs', 'home', 'chat', '主对话'), s('docs', 'doc', 'doc', '连接器迁移说明.md'),
];

const me = (text: string): Msg => ({ who: 'me', text });
const bot = (text: string): Msg => ({ who: 'bot', text });
const did = (text: string): Msg => ({ who: 'did', text });

export const MESSAGES: Record<string, Msg[]> = {
  'lead:home': [
    me('把连接器拆分这一期推进到可以合并，需要我定的事直接问我。'),
    did('读了 3 份文档，分派 4 项任务'),
    bot('已经拆开分派下去了：\n1. **后端** 拆出 `onebot.go`，正在补重连测试\n2. **前端** 把连接器页改成按 Bot 授权\n3. **测试** 等后端推送后跑两端回归\n4. **文档** 写迁移说明，初稿已完成'),
    me('前端那边进度怎么样？'),
    bot('5 项做完 3 项，还剩空状态和窄屏布局。空状态在等你选版本，窄屏正在写，不互相挡。'),
  ],
  'lead:scope': [me('12 月这版放哪些？'), bot('建议只放连接器拆分和发布流程两件事。设置页改版挪到 1 月，它会动到同一批文件。'), me('同意。')],
  'frontend:home': [
    me('连接器页改成按 Bot 授权，空状态和窄屏也要做。'),
    did('改了 4 个文件，新增 1 个测试'),
    bot('授权列表、搜索和批量开关都好了，右边的页面是实时的，你可以直接点。\n\n接下来写 768px 以下的布局：开关保留在行内，说明文字收进详情。'),
  ],
  'backend:home': [
    me('把 OneBot 连接器拆成独立模块，跑通测试。'),
    did('新建 onebot.go，跑了 24 项测试'),
    bot('模块拆出来了，24 项测试全部通过。\n\n还差一个默认值。**正向连接**由 Ello 主动连过去，用户少配一个端口；**反向连接**是现有用户在用的方式。这个值会写进配置模板，之后再改会影响已经部署的人。'),
  ],
  'backend:retry': [me('断线重连的边界要测到。'), did('正在跑第 3 组，共 5 组'), bot('已覆盖：服务端重启、网络切换。正在跑：心跳超时。')],
  'designer:home': [
    me('连接器空状态给两个方向。'),
    did('做了 2 版页面'),
    bot('两版都放在预览里了。\n\n**甲版**只有一个添加按钮，页面安静，但用户要多点一步才知道能连什么。**乙版**直接列出能连的服务，少一步，以后每加一个服务都要改这里。'),
  ],
  'researcher:home': [me('看一下同类产品怎么清理工作树。'), did('读了 4 个产品的源码与文档'), bot('四家里有三家只提示、不自动删。唯一自动删的那家，会先确认没有未提交的改动。结论和出处写在文档里了。')],
  'tester:home': [me('后端推送之后跑一遍桌面端回归。'), did('启动了 Playwright，共 52 项'), bot('正在跑，已过 38 项，没有失败。大约还要 4 分钟。')],
  'release:home': [
    me('0.9.2 准备好就推。'),
    did('打包 3 个平台，签名通过'),
    bot('安装包签好了，版本说明也写完了。\n\n推送标签会立刻触发公开发布，推之前你确认一下。'),
  ],
  'reviewer:home': [me('权限过滤这一处重点看。'), did('审查了 2 个文件'), bot('可以合并。原来只按名称取工具，现在会按权限模式过滤一遍，行为变化只影响只读模式。')],
  'support:home': [me('今天的 Issue 过一遍。'), bot('回了 14 条，其中 3 条是同一个问题：Windows 上终端字体偏小。已经合并成一条。')],
  'news:home': [bot('今天的早报已经发出，一共 9 条。')],
  'deps:home': [bot('已停用。上次巡检没有高危漏洞。')],
  'docs:home': [me('连接器迁移说明写一版。'), bot('初稿写完了，等默认连接方式定下来，我再补最后一节。')],
};

export const QUESTIONS: Question[] = [
  { id: 'q1', bot: 'designer', surface: 'designer:home', title: '连接器空状态选哪一版？', why: '', wait: '26 分钟',
    options: [{ label: '甲版：一个添加按钮' }, { label: '乙版：直接列出服务', best: true }],
    then: '好，已经把这一版交给前端，标注和间距都写进去了。', nextNow: '整理空状态的交付标注' },
  { id: 'q2', bot: 'release', surface: 'release:home', title: '推送 0.9.2 发布标签', why: '', wait: '9 分钟',
    command: 'git push origin v0.9.2',
    then: '标签已推送，发布页正在生成，大约 3 分钟后可以下载。', nextNow: '等发布页生成' },
  { id: 'q3', bot: 'backend', surface: 'backend:home', title: 'OneBot 默认用哪种连接？', why: '', wait: '4 分钟',
    options: [{ label: '正向连接，保留反向兼容', best: true }, { label: '只用反向连接' }],
    then: '收到，默认值写进配置模板了。接着补重连测试，跑完通知测试。', nextNow: '补断线重连测试' },
];

export const TERMS: Record<string, { lines: string[]; feed?: string[] }> = {
  'frontend:term': {
    lines: ['$ pnpm dev', '', '  VITE v8.0  ready in 412 ms', '', '  ➜  Local:   http://127.0.0.1:5173/', '', '11:20:04 [vite] hmr update /src/ConnectorList.tsx'],
    feed: ['[vite] hmr update /src/ConnectorList.tsx', '[vite] hmr update /src/connector.css', '[vite] hmr update /src/ConnectorRow.tsx'],
  },
  'backend:term': {
    lines: ['$ go test ./connectors/onebot/...', 'ok   connectors/onebot/dial      0.412s', 'ok   connectors/onebot/listen    0.388s', 'ok   connectors/onebot/codec     0.127s', '', '24 passed', '', '$ go test -run Reconnect -count=5'],
    feed: ['=== RUN   TestReconnect/server_restart', '--- PASS: TestReconnect/server_restart (0.31s)', '=== RUN   TestReconnect/heartbeat_timeout', '--- PASS: TestReconnect/heartbeat_timeout (1.02s)'],
  },
  'tester:term': {
    lines: ['$ pnpm playwright test --workers=4', '', 'Running 52 tests using 4 workers', '', '  ✓  36  工作区 › 切换 Bot 后保留分屏 (1.2s)', '  ✓  37  工作区 › 终端收起后进程仍在 (2.0s)', '  ✓  38  审批 › 拒绝后不执行命令 (0.9s)'],
    feed: ['  ✓  对话 › 发送后立即显示 (0.6s)', '  ✓  浏览器 › 切回时不重新加载 (1.8s)', '  ✓  分组 › 折叠后仍显示待处理数 (0.7s)', '  ✓  设置 › 切换主题即时生效 (0.4s)'],
  },
  'release:term': { lines: ['$ make release VERSION=0.9.2', 'darwin-arm64   signed   84.2 MB', 'windows-x64    signed   91.7 MB', 'linux-x64      signed   88.0 MB', '', 'tag v0.9.2 created, not pushed', '', '$ '] },
};

export const FILES: Record<string, { path: string; lines: DiffLine[] }> = {
  'frontend:file': { path: 'src/connectors/ConnectorList.tsx', lines: [
    [' ', 'export function ConnectorList({ bot }: Props) {'], ['-', '  const items = useConnectors();'], ['+', '  const items = useConnectors(bot.id);'], ['+', '  const [query, setQuery] = useState("");'], [' ', ''], [' ', '  return ('], [' ', '    <List>'], ['-', '      {items.map((item) => <Row item={item} />)}'], ['+', '      {filter(items, query).map((item) => ('], ['+', '        <Row key={item.id} item={item} onToggle={grant} />'], ['+', '      ))}'], [' ', '    </List>'], [' ', '  );'], [' ', '}']] },
  'backend:file': { path: 'connectors/onebot/onebot.go', lines: [
    [' ', 'type Config struct {'], [' ', '    Endpoint string'], ['+', '    Mode     Mode // forward | reverse'], [' ', '}'], [' ', ''], ['-', 'func New(cfg Config) *Client {'], ['+', 'func New(cfg Config) (*Client, error) {'], ['+', '    if cfg.Mode == "" {'], ['+', '        cfg.Mode = DefaultMode'], ['+', '    }'], [' ', '    c := &Client{cfg: cfg}'], ['-', '    return c'], ['+', '    return c, c.dial()'], [' ', '}']] },
  'reviewer:file': { path: 'agents/permission.go', lines: [
    [' ', 'func (c *Catalog) Resolve(name string, mode Mode) []Tool {'], [' ', '    entry := c.entries[name]'], ['-', '    return entry.Tools'], ['+', '    return slices.DeleteFunc(entry.Tools, func(t Tool) bool {'], ['+', '        return !mode.Allows(t)'], ['+', '    })'], [' ', '}']] },
};

export const DOCS: Record<string, string> = {
  'lead:plan': '# 连接器拆分\n\n目标：每个连接器单独成模块，出问题只影响自己。\n\n## 顺序\n1. 后端拆模块，接口不变\n2. 前端改成按 Bot 授权\n3. 两端回归\n4. 写迁移说明\n\n## 可以合并的条件\n1. 两端回归全部通过\n2. 老配置不改也能用\n3. 迁移说明已发布',
  'researcher:doc': '# 工作树清理\n\n四家的做法：\n1. **只提示**：三家，列出占用空间，由用户决定\n2. **自动删**：一家，先确认没有未提交的改动\n\n## 建议\n合并后提示一次，附占用空间；有未提交改动的永远不自动删。',
  'release:doc': '# 0.9.2\n\n## 新增\n1. 连接器可以按 Bot 单独授权\n2. 终端支持搜索历史输出\n\n## 修复\n1. 切换 Bot 后分屏比例丢失\n2. Windows 上终端字体偏小',
  'news:doc': '# 12 月 22 日\n\n1. **Electron** 发布新的稳定版，改进了多窗口内存占用\n2. **Go** 的下一个版本进入测试阶段\n3. **SQLite** 修复了一处极少见的索引问题',
  'docs:doc': '# 连接器迁移说明\n\n升级后原来的配置继续有效。\n\n## 需要你做的\n1. 打开「连接器」，确认每个 Bot 的授权\n2. 不再使用的连接器可以直接关掉\n\n## 默认连接方式\n待补充。',
};

export const AUTOMATIONS = [
  { bot: 'news', title: '每日技术早报', when: '每天 08:00' },
  { bot: 'reviewer', title: 'PR 巡检', when: '工作日 18:00' },
  { bot: 'deps', title: '依赖安全审计', when: '每周一 09:00' },
];
export const CONNECTORS = [
  { name: 'GitHub', bots: ['lead', 'backend', 'reviewer', 'release'] },
  { name: '飞书', bots: ['lead', 'news'] },
  { name: 'OneBot', bots: ['support'] },
];
