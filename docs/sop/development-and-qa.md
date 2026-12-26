# 研发流程、代码品质与三层真机验证 SOP

本文档规定 Ello 全仓的受控文件追踪边界、隔离 Worktree 分支与 PR 流程、Go 子包内聚与前端质量红线、测试卫生纪律，以及 L1/L2/L3 三层真实二进制验证与发版终验标准。
- **适用范围**：全仓 `idl/`、`server/`、`cli/`、`client/`、`integrations/`、`skills/ello/`、`docs/` 与 `.github/workflows/`
- **关联文档**：[工程基础](../architecture/engineering.md) · [前端测试与调试手册](frontend-testing-and-debugging.md) · [Go 后端与 CLI 规范](../../server/AGENTS.md) · [桌面端设计规范 `DESIGN.md`](../../DESIGN.md)

---

## 1. 仓库追踪边界与分支研发流

### 1.1 受控资产与本地草稿隔离

- **受 Git 追踪的权威资产**：
  - 双流水线 `.github/workflows/ci.yml`（按变更路径精准触发 OpenAPI 零漂移校验、`client_app`、`client_desktop`、`magpie`、`storybook` 与统一编译版 Go `go_e2e` Playwright 套件）与 `.github/workflows/go-server.yml`（覆盖 `go.work`、`idl/**`、`docs/openapi.json`、`server/**`、`cli/**`、`skills/**`、`skills-src/**`、`resources/skills/**`，在 Linux / Windows 双平台运行 `golangci-lint` 2.x、`golangci-lint fmt --diff`、`go test -race`、L1 真机回归及 `bash server/script/check_arch.sh`）；
  - `go.work`、`idl/`、`server/`、`cli/`、`client/`、`skills-src/`、`skills/`、`resources/skills/`、`integrations/`、`deploy/`、`scripts/`、`Makefile`、`DESIGN.md`、`*AGENTS.md` 与 `docs/`（34 篇横纵双轨文档 + 自动生成的 `docs/openapi.json`）。
- **严禁提交的本地工作目录（已列入 `.gitignore`）**：
  - `docs/research/`、`docs/.scratch/`、`docs/implementation/`、`design/mockups/`；仓库不设 `adr/` 目录。任何自动化工具或脚本均不得触碰未入库的本地调研目录。

### 1.2 从 Issue 立项到合入的端到端流程

```mermaid
flowchart LR
    S1["1. Issue 立项与契约对齐\n(明确边界 / IDL 契约 / 验证层级)"] --> S2["2. 独立 Worktree 开发\n(基于最新 origin/dev 隔离分支)"]
    S2 --> S3["3. 本地静态门禁 + L1/L2/L3 实测\n(make check + 隔离 ELLO_HOME 实证)"]
    S3 --> S4["4. 推送分支并开 PR -> dev\n(附真实运行证据与精确 PID 清场结果)"]
    S4 --> S5["5. 双平台 CI 全绿 + 独立审查通过\n(人类确认后 squash merge 入 dev)"]
    S5 --> S6["6. 发版阶段汇总：dev -> master\n(多 Bot 开放式亲历终验通过后合入)"]
```

**关键流程纪律**：
1. **物理隔离开发**：所有编码严格在基于 `origin/dev` 创建的独立 Git Worktree（如 `./scripts/wt.sh create <type>/<issue-id>-<slug> dev`）中执行，严禁直接向 `dev` 或 `master` 推送，也不用裸 `git stash` 跨任务暂存。
2. **契约先行、技能单源生成与 6 条防漂移门禁**：
   - 修改 `idl/` 后立即执行 `make openapi`（连跑两次必须零 `git diff`，同步更新 `docs/openapi.json` 与 `cli/internal/schemadata/openapi.json.gz`）与 `pnpm --dir client --filter @ello/app gen:api`；全量 Playwright E2E 统一在隔离临时 `ELLO_HOME` 下对接真实编译版 Go `ello-server` + 本地 `MockOpenAIServer`，前端组件单测与 Storybook 仅使用轻量内存夹具（零网络、零业务状态机复刻）；
   - 修改 CLI 命令或手册时只编辑唯一真源 `skills-src/**`，随即执行 `cd cli && go run ./tools/skillgen --write` 确定性生成 `skills/{ello,ello-help}/SKILL.md`、`cli/internal/skillsdata/bundle.json.gz`、`server/biz/service/session/prompt/bundled/{ello,ello-help}/SKILL.md` 及只增不减指纹表 `resources/skills/released-digests.json`；
   - `bash server/script/check_arch.sh` 统一执行 **6 条防漂移机械门禁**（① CI `go-server.yml` 路径覆盖 `skills/**` / `skills-src/**` / `resources/skills/**`；② `skillgen --check` 校验全部生成存根、`skillsdata` 与 `openapi.json.gz` 字节零漂移；③ 存根唯一引用共享安全块 `_shared/cli-resolution.md`；④ BPE Token 预算硬上限；⑤ `cli` 单测校验命令树与 `--reference` 交叉完整且零已删命令残留；⑥ `released-digests.json` 合法且对照 `git HEAD` 只增不减，详见 [AX-First CLI 与技能分发架构](../backend/cli-ax-and-skills-architecture.md)）。
3. **提交与 PR 规范**：Commit 标题遵循 Conventional Commits（`feat:` / `fix:` / `refactor:` / `docs:` / `test:` / `chore:`），不写临时施工编号，**严禁添加 `Co-Authored-By` 或任何 AI 署名行**；所有正式 PR 均以正常 Open PR 指向 `dev`（不使用 Draft PR 挂起流程），并在正文如实附上本地静态门禁与 L1/L2/L3 实测输出。

---

## 2. 跨栈代码品质硬红线

### 2.1 Go 控制面与独立 CLI（`server/` & `cli/`）

1. **高内聚子包组织（无 500 行机械硬限）**：
   - 仅保留薄入口 `server/cmd/ello-server/main.go` **≤ 120 行**硬上限；其余生产 `.go` 文件**不设 500 行硬限，亦不启用 `funlen` / `gocognit`**，以 **800–1,000 行**作为软性可读性参考。
   - 按业务子域划分子包（如 `biz/service/session/{journal,scheduler,sse,prompt,visuals}`、`biz/service/harness/{core,native,claude,codex,agy,skills}`），每个子域保持 3–5 个职责自然的文件；**严禁为了行数机械拆出零注释的 `*_helpers.go`、`*_update.go` 碎片文件**。
2. **强类型边界与合理动态载荷**：
   - `biz/handler/**` 必须经 `biz/pack.NewStrictBinder()` 绑定到 Proto 生成的 DTO，**Handler 层严禁出现 `map[string]any` 或手写私有请求结构体**；
   - `biz/service/**` 允许在处理外部动态 JSON 载荷时合法使用 `map[string]any`，但核心领域配置与状态模型必须使用强类型 struct。
3. **充实注释与成熟开源库优先**：
   - 每个业务包必须具备清晰的包头注释（主文件顶部或大型多入口包的 `doc.go`），所有导出符号、核心内部函数及并发/安全/协议不变量必须写出准确注释；严禁运行批量删注释脚本；
   - TOML、Cron、POSIX Shell AST、`.gitignore`、Unified Diff 等通用解析与调度能力一律选用成熟 Go 开源库，跨包共享工具集中在 `server/pkg/`，禁止手写造轮子或跨包复制粘贴；
   - 严禁留 `TODO`、`FIXME`、`not implemented` 或空 Handler 桩（由 `bash server/script/check_arch.sh` 机械阻断）。

### 2.2 前端与 Electron 桌面端（`client/`）

1. **4 项静态 UI 守卫与语义对比度门禁（`make client-check` 自动执行）**：
   - **`no-color-literals.test.ts`**：业务 `.tsx`（排除 `src/components/ui/**`）严禁硬编码 `#hex` / `rgb()` / `oklch()` / `hsl()`，所有颜色统一来自 `src/index.css` 语义 Token；
   - **`no-sluggish-motion.test.ts`**：全仓零 `transition-all` / `transition: all`、零 UI `ease-in`、零业务裸 `cubic-bezier(...)`、零 `transition-[max-height]`、严控时长预算并校验 `prefers-reduced-motion: reduce` 归零规则；
   - **`no-raw-radius-or-fontsize.test.ts`**：阻断生产 TS/TSX 中新增裸像素字号 `text-[Npx]` 与圆角 `rounded-[Npx]`，仅放行语义 CSS 变量与标准字号档位；
   - **`no-hardcoded-chinese.test.ts`**：通过 TypeScript AST 扫描阻断未接入 `src/lib/i18n/**` 或双语条件分支的裸写中文文本；
   - **`contrast.test.ts`**：校验 88 组 Light/Dark WCAG AA 对比度（文本 `>= 4.5:1`、控件描边 `>= 3:1`）、12 种代表色相 OKLCH Bot 底板对比度、4 层递增语义 `z-index` 与 `.security-surface` 隔离。
2. **克制视觉、双语完整与五态覆盖**：遵循 [`DESIGN.md`](../../DESIGN.md)，禁止在高度 `> 20px` 的容器铺设琥珀底色、禁止给具体 Bot 名称强加 `@` 前缀、禁止在控件下方堆砌灰色解释副标题或放置无后端行为的空开关；所有用户可见文案同步维护 `zh-CN` 与 `en` 字典；新增或调整组件补齐五态 Storybook 用例（Default / Empty / Loading / Error / Overflow）。

---

## 3. 测试卫生纪律（反膨胀与零抖动）

| 维度 | 硬性要求 | 严禁行为 |
| :--- | :--- | :--- |
| **测试文件归属** | 按业务领域模块就近放置 `*_test.go` 或 `*.test.ts(x)`；跨域 Go 集成测试统一放 `server/tests/{integration,live}/` | 严禁新建按里程碑或波次命名的杂烩测试文件，禁止重复覆盖已有用例 |
| **Go 时钟与并发** | 表驱动测试 + `go test -race`；定时器、心跳、租约与超时优先使用 Go 1.25 **`testing/synctest`** 虚拟时钟或确定性同步原语；通过构造器窄接口注入可控替身 | **严禁在单测中写固定 `time.Sleep` 等待异步结果** |
| **TypeScript 环境分离** | 纯逻辑、状态机、解析器与 Store 测试必须写成 **`.test.ts`**（跑在轻量 Node 环境）；仅真实挂载 React 组件树的测试使用 **`.test.tsx`**（`jsdom`） | 严禁给纯函数套 `.test.tsx` 拖慢套件，严禁编写上千次笛卡尔积循环渲染 |
| **Storybook 卫生** | 每种业务状态只写一份标准 Story，由 `verify-storybook` 自动在 Light 与 Dark 双主题下渲染并跑 `axe-core`；删除组件时同步删除孤儿 Story | **严禁手工复制 `FooLight` / `FooDark` 重复变体**，严禁把万行级 DOM 压测塞进默认无障碍巡检 |
| **端口、目录与进程清理** | 测试服务一律绑定动态端口 `127.0.0.1:0`（Playwright 通过 `scripts/free-port.mjs` 取空闲端口）；创建临时目录同时设置 `HOME` 与 `USERPROFILE`；结束后按记录的精确 PID 执行 `kill <pid>` | **严禁绑定固定端口阻塞并行任务，严禁使用 `pkill` / `killall` 误杀同机其他进程** |

---

## 4. 静态门禁与三层真机验证标准（L1 / L2 / L3）

除常规离线静态与单元测试门禁（`make check`、`make storybook-check`）外，全量 Playwright E2E（`./scripts/run-smoke.sh` / `make app-go-e2e`）统一在隔离临时 `ELLO_HOME` 下对接真实编译版 Go `ello-server` + 本地 `MockOpenAIServer`。凡触及 HTTP、SSE、WebSocket、Harness、Runtime、CLI 或桌面端联调的改动，**严禁仅凭 Mock 单测放行**，必须按改动影响面执行三层真实进程验证，并在 PR 中贴出真实输出与精确 PID 清场证明：

| 验证层级 | 运行环境与真实组件 | 必跑触发范围 | 标准执行方式与通过判据 |
| :--- | :--- | :--- | :--- |
| **`L1` 无模型编译双二进制回归** | 真实编译的 `ello-server` + `ello` CLI + SQLite WAL + 隔离临时 `ELLO_HOME` + 本地 `MockOpenAIServer`（零外部 LLM 费用） | 所有改动 `idl/`、`server/`、`cli/`、HTTP/SSE/WS 路由、前端交互或跨端契约的 PR（本地与 Linux/Windows 双平台 CI 必跑） | 编译真实双二进制（`CGO_ENABLED=0`），在临时 `--data-dir` 与 `127.0.0.1:0` 下启动 `ello-server serve`，通过 `ELLO_BIN_DIR=<dir> go test -tags live_l1 ./tests/live/...` 端到端回归 CLI 7 档语义退出码、扁平 RFC 9457 错误信封、Agent Run Fail-Closed（`ello token` / `ello devices list` 返 `3` + `auth.host_token_required`）、`ello terminal run --wait-exit` 非零子命令返 `1`、`--dry-run` 零网络、不可信输入返 `2`、空列表保留 `"items":[]`、无 GUI 独立命令（`ello worktree ps`、`ello session new/send/stop`、`ello doctor --ping`）及全部 10 份 Playwright E2E，退出后核验精确 PID 与临时目录零残留 |
| **`L2` 按需真模型本地回声实测** | 真实编译的 `ello-server` + 真实大模型 API 或本机 `claude` / `codex app-server` / `agy acp` 子进程 | 所有改动 `server/pkg/agent/`、`biz/service/harness/`、流式解析、Prompt 组装、上下文压缩、时光倒流或权限拦截的 PR | 通过 `ELLO_LIVE_LLM=1` 在隔离临时 `ELLO_HOME` 下**只读复用**宿主机凭证（严禁向 `~/.claude`、`~/.codex` 或 `~/.ello` 写入任何测试数据），跑通真实模型推理、工具调用与审批续跑，记录脱敏响应与精确 PID 清场结果 |
| **`L3` 打包态 Electron 40 冒烟与发版终验** | 真实生产打包产物（`file://.../app/dist/index.html`，零 Vite DevServer）Electron 40（`@ello/desktop-electron` + `@ello/app`）+ 编译版 `ello-server` | ① 所有 UI、Electron 主进程、内置浏览器、原生通知、工作台铺场与跨端 PR；<br>② `dev -> master` 发版合入前终验 | ① 日常跨端 PR：运行 `./scripts/run-electron-smoke.sh`（独立临时 `ELLO_HOME` 与 `user-data-dir`、动态非 `18421` 端口、`DesktopApiProxy` 无 CORS 直连、本地 HTML 围栏、`trap` 精确 PID 清场）并做四象限（`Dark/Light × 中文/English`）真机走查，验证 `~/.ello/run/server.json` 自启连接、`WebContentsView` 遮挡避让及实时 SSE；<br>② 发版前终验：从空白隔离目录冷启动打包桌面端，亲历多 Bot 创建、提案批准、工作项 `Needs you` 拍板、代码批注、每会话二叉树分屏自动铺场、Swarm 派发与飞书/GitHub 联动的开放式全链路内部自测 |
