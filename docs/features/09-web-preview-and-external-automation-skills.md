# 桌面分屏网页预览板、元素批注与外部自动化技能边界

本文档说明 Ello 桌面端分屏网页预览板（`BrowserTab`，基于 Electron `WebContentsView`）、受控本地 `.html` 预览围栏、元素圈选局部截图批注、`ello open url/file` 轻量导航，以及内置预览板与外部独立自动化技能（`ego-browser` / `cua-driver`）的架构职责边界。关联桌面主进程细节见 [Electron 40 桌面端实现](../frontend/desktop-electron.md)。

---

## 1. 设计背景与概念边界

前端联调与交互原型验收如果频繁在外部浏览器与工作台之间来回切换，会打断对话上下文并增加截图标注成本。Ello 在桌面端单会话分屏工作台（`SplitWorkbenchCanvas`）内集成轻量原生网页预览板（`BrowserTab`，基于 Electron `WebContentsView`），专注服务「人类在分屏中预览本地开发服务与静态 `.html` 报告、随手圈选元素带局部截图发给 Bot 修改」的同屏体验。

在架构职责上，Ello 严格区分「桌面轻量同屏网页预览」与「外部自动化能力」：
- **桌面分屏网页预览与圈选批注（`BrowserTab` / `ello open url`）**：纯桌面端轻量预览，支持加载 `localhost` 开发服务与受管工作树 `.html` 报告、地址栏导航/前进后退/刷新/DevTools、`250ms` JPEG 85 冻结帧遮挡避让、`6-LRU` 视口缓存池、四边取整 DIP 缩放以及本地框选截图批注直发 Composer；全链路不依赖任何后端浏览器控制面、浏览器数据库表或远程调试协议。
- **外部网页自动化与原生桌面 GUI 自动化**：
  - 当需要执行带登录态网页自动化、表单交互、数据抓取或 Web QA 测试时，直接调用外部 **`ego-browser`（`ego-lite`）** Skill / CLI；
  - 当需要执行原生桌面 GUI 应用自动化时，直接调用外部 **`cua-driver`** Skill / CLI。

**功能范围**：
- **当前覆盖**：Electron `WebContentsView` 视口几何同步、侧栏动画与浮层遮挡自动避让（含 `captureBrowserFreezeFrame` 静态冻结帧防闪烁穿模）与 `6-LRU` 隐藏标签回收池、受管 `~/.ello/worktrees/` 本地 `.html` 安全预览、多子标签切换、元素圈选裁剪图批注随消息直发、以及 `ello open url <url>` / `ello open file <path>` 经轻量 `ui.navigate` Global SSE 温和打开分屏预览页签。
- **明确边界**：控制面不内置后端浏览器自动化驱动（无 `/v1/browser/*` 路由或 `ello browser` 命令）、无 CDP 远程控制代理或人工接管状态机；严禁任何自动破解或绕过 CAPTCHA / 2FA / 反爬门禁的行为。

---

## 2. 界面布局与交互主链路

1. **极简工具栏与视口几何同步（`BrowserTab`）**：
   - 从会话顶栏 `NewTabLauncher`、点击工作树 `.html` 文件或执行 `ello open url <url>` 在右侧分屏打开网页预览标签页。顶栏采用单行布局：左侧为后退、前进、刷新/停止，中间为带协议安全锁标识与失焦校验的地址栏（输入 `localhost:5173` 自动补全 `http://`，公网域名默认补全 `https://`），右侧固定 3 个高频动作：`元素批注拾取（Inspect）`、`截取当前视口入输入框` 与 `更多菜单`（新建子标签、外部浏览器打开、独立打开 DevTools）。
   - **视口跟随与冻结帧无闪烁避让**：视口区域由 `ResizeObserver` 联合布局过渡事件将 CSS 像素矩形按帧同步至 Electron 主进程 `WebContentsView`（经 `scaleCssBoundsToDip` 四边取整对齐，避免缩放露缝）。当左侧栏执行 `240ms` 推开/收起动画，或检测到顶层弹窗、下拉菜单、命令面板、全局一叠（`LiveDeckOverlay`）、图片全屏灯箱、分屏拖拽态及切往全页路由时，先调用 `captureBrowserFreezeFrame` 抓取静态画面贴在占位层，再将原生视图置为 `visible: false`，杜绝原生窗口穿透浮层或动画过程白闪，避让结束立即无缝恢复（展开左侧 `BrowserCommentsPopover` 批注详情浮层时豁免隐藏，便于边看批注边核对右侧页面）。
   - **受管工作树本地 HTML 预览**：直接点击工作树中的 `.html`/`.htm` 文件或调用 `ello open url` / `ello open file` 时，Electron 主进程围栏统一放行已绑定项目根目录及 `~/.ello/worktrees/<project>/<wt>/` 受管工作树下的本地静态预览。
2. **元素圈选拾取与随消息多模态直发**：
   - 点击工具栏拾取按钮进入 `inspect_mode`：鼠标悬停网页元素时高亮边框与标签选择器，点击目标元素弹出轻量批注框；提交评语后，主进程先撤除高亮框再按元素包围盒截取高清局部图，在页面右侧边缘挂上蓝色定位图钉，并将草稿写入配对会话的前端内存状态。
   - 左栏 `Composer` 顶部随即出现 `N 条网页批注` 汇总胶囊，点击展开按站点分组的批注浮层（展示局部裁剪图、选择器文本片段、定位编辑与删除按钮）。
   - 发送消息时，前端自动将每条批注的局部裁剪图附件与元素定位元数据拼入多模态消息体送达当前引擎；已发出的 `UserMessage` 气泡将其渲染为干净的只读 `N 条网页批注` 触发胶囊（点击可随时回看分组截图，不裸露底层序列化文本）。

---

## 3. 视口生命周期与轻量导航时序

### 3.1 桌面视口 6-LRU 生命周期

```mermaid
stateDiagram-v2
    state "桌面视口 6-LRU 生命周期" as ViewportSM {
        [*] --> visible_active: 打开或切换到前台 BrowserTab
        visible_active --> hidden_warm: 切去其他标签 / 侧栏动画或遮挡浮层 (冻结帧覆盖, 后台保留 <= 6 个)
        hidden_warm --> visible_active: 切回标签 / 关闭浮层 (0ms 恢复原页面状态)
        hidden_warm --> evicted_cold: 隐藏标签超出 6 个触发 LRU 淘汰 (回收视图归还预热池)
        evicted_cold --> visible_active: 用户再次点开该标签 (按内存快照 URL 重新挂载)
    }
```

### 3.2 `ello open url` 轻量分屏导航时序

```mermaid
sequenceDiagram
    participant Caller as Agent / 宿主机终端 (ello open url)
    participant Server as ello-server (workbench.Service)
    participant SSE as Global Delta SSE (?client=gui)
    participant UI as Electron UI (ChangeSyncBridge & BrowserTab)

    Caller->>Server: POST /v1/workbench/focus (target_type="url", target_id="http://127.0.0.1:5173")
    Server->>Server: 校验 URL 协议与作用域（Agent Run 强制 focus=false）
    Server-->>SSE: 广播 ui.navigate (request_id, target_type="url", url, bot_id, session_id)
    Server-->>Caller: 200 OK (ack_status="dispatched" 或无桌面在线时 "no_gui_connected")
    SSE-->>UI: workbench-command-dispatcher 在右分屏打开或复用同源 BrowserTab
    UI->>Server: POST /v1/workbench/ack (command_id, status="navigated")
```

---

## 4. 核心安全不变量

1. **本地 `file://` 单次解码与受管目录白名单**：`file://` URL 只允许执行**单次**百分号解码并剥离扩展路径前缀，仅放行已注册项目目录与 `~/.ello/worktrees/` 受管工作树下的静态 `.html`/`.htm` 及同目录静态资源；无条件拦截 `$ELLO_HOME` 下其他目录（`api.token`、SQLite 库、`bots/`、`connector.key`、`run/`）、宿主机 `~/.ssh` / `~/.aws` / `~/.claude` / `~/.codex` / Keychain、目录外符号链接/Junction，并在 Electron `WebContentsView` 层阻断 `file://` 页面向外发起跨源或任意本地路径 `fetch`/`XHR`。
2. **Closed Shadow DOM 批注隔离**：页面内圈选与图钉 UI 通过 `inspect-script.ts` 封装于 Closed Shadow DOM 内，仅接受带每页随机 Nonce 验签的消息回传，不污染宿主业务页面样式与脚本状态。
3. **非阻塞防抢焦导航**：`ello open url` 在无桌面 GUI 连接时立即返回 `ack_status: "no_gui_connected"`，绝不阻塞或擅自拉起 Electron；Agent Run 调用时服务端强制 `focus = false`，避免打断人类正在查看的窗口。

---

## 5. 跨端接口与 CLI 契约

### 5.1 轻量工作台导航接口

- **`POST /v1/workbench/focus`**（`target_type = "url"`）：
  - 校验目标 URL（放行 `http://`、`https://` 与授权工作区 `.html` 本地文件，拦截 `javascript:`/`data:`）并通过 Global Delta SSE 发送 `ui.navigate` 温和通知桌面端打开或复用同源预览标签；不落库任何浏览器表，无桌面在线时直接返回 `no_gui_connected`。
- **`POST /v1/workbench/browser/open`**：
  - 在当前会话分屏工作台派发 `workbench.command`（`tab_kind = "browser"`），支持 `reuse_origin` 同源标签复用与 `lease_id` 绑定，纯轻事件派发不落库。

### 5.2 `ello` CLI 与外部自动化工具边界

```bash
# 1. 在桌面右侧分屏打开本地前端开发服或静态 HTML 报告供人类预览
ello open url 'http://127.0.0.1:5173' --json
ello open file './reports/summary.html' --json

# 2. 需要带登录态网页自动化 / 表单交互 / Web QA 时，使用外部 ego-browser (ego-lite)
# 3. 需要原生桌面 GUI 应用自动化时，使用外部 cua-driver
```

---

## 6. 关键设计取舍

1. **预览归桌面工作台、自动化归专业外部工具**：桌面端 `WebContentsView` 专注低延迟同屏预览与人类视觉走查，彻底剥离重型远程调试协议与后端无头浏览器池，保持控制面极简可控；真实浏览器自动化与原生 GUI 操控交由专用的 `ego-browser` 与 `cua-driver` 承担。
2. **网页元素批注采用前端内存草稿加局部裁剪图直发**：UI 视觉走查是高频即圈即发动作，把元素裁剪截图和 CSS 选择器直接随当轮用户消息送入多模态上下文，无需后端维护草稿同步表，四套引擎均能直接理解局部截图与目标节点。
