# 研发流程、代码品味与三层真机验证 SOP

本文档规定 Ello 全仓的分支与提交规范、反过度防御代码品味准则、跨端测试卫生硬纪律、`make check` 与 `check_arch.sh` 22 条机械静态门禁、云端 CI 与按需可选 `go-test-cloud` 分流说明，以及 L1 / L2 / L3 三层真实进程验证标准。

- **适用范围**：全仓 `idl/`、`server/`、`cli/`、`client/`、`skills-src/`、`skills/`、`resources/skills/`、`integrations/`、`deploy/`、`docs/` 与 `.github/workflows/`
- **关联文档**：[工程基础](../architecture/engineering.md) · [前端测试与调试手册](frontend-testing-and-debugging.md) · [Go 后端工程规范](../../server/AGENTS.md) · [独立 CLI 规范](../../cli/AGENTS.md) · [Client 开发规范](../../client/AGENTS.md)

---

## 1. 研发分支流、追踪边界与 Conventional Commits 规范

### 1.1 受控追踪边界与未入库目录保护

- **受 Git 追踪资产**：`go.work`、`Makefile`、`idl/`（12 个公开 `.proto` + 3 个注解 `.proto`）、`server/`、`cli/`、`client/`、`skills-src/`（唯一手写技能源）、`skills/` & `resources/skills/`（`skillgen` 生成物）、`integrations/`、`deploy/`、`scripts/`、`.github/workflows/{ci,go-server}.yml`、根目录契约门面（`README.md`、`DESIGN.md`、`*AGENTS.md`）以及 `docs/`（**33 篇 Markdown** + 机器生成的 `docs/openapi.json`）。
- **严禁入库或触碰的本地草稿目录**：`docs/research/`、`docs/adr/`、`docs/_build/`、`docs/.scratch/`、`docs/implementation/` 与 `design/mockups/` 已列入 `.gitignore`。任何脚本、门禁或 Agent 均不得将它们提交入库，也不得清理或改动开发者本机未追踪的调研资料。
- **公开仓库隐私红线**：全仓任何受追踪代码、测试、注释与文档**严禁出现**私有内网/组网隧道 IP、私有域名、云平台项目名、个人主机名或开发者本机绝对路径；文档与配置示例一律使用 `127.0.0.1:18421`、`~/.ello`、`https://otel.example.com` 等通用占位符。

### 1.2 独立 Worktree 分支流与提交规范

```mermaid
flowchart LR
  W1["1. 基于 origin/dev 创建独立 Git Worktree"]
  W2["2. 契约先行编码 (IDL -> Server -> CLI -> Client)"]
  W3["3. 本地门禁 (make check + L1/L2/L3 隔离实测)"]
  W4["4. 推送特性分支并开 Open PR -> dev"]
  W5["5. Linux/Windows 双平台 CI 全绿 + 独立审查通过"]
  W6["6. 人工确认后 squash merge 入 dev (发版汇总入 master)"]

  W1 --> W2 --> W3 --> W4 --> W5 --> W6
```

1. **物理隔离开发**：所有日常迭代均在基于最新 `origin/dev` 创建的独立 Git Worktree 中进行，严禁直接向 `dev` 或 `master` 推送提交，也不使用跨任务 `git stash` 混放改动。
2. **Conventional Commits 硬约束**：
   - Commit 标题统一采用标准前缀（`feat:`、`fix:`、`refactor:`、`docs:`、`test:`、`chore:`），聚焦说明本次改动的真实工程意图，不写临时施工编号或本地路径；
   - **绝对禁止附加 `Co-Authored-By` 或任何工具/模型署名行**；
   - PR 统一以正式 Open PR 指向 `dev`，正文如实附上受影响模块、本地门禁结果、L1/L2/L3 实测输出与精确 PID 清场证明。
3. **洁净代码与文档措辞**：全仓受追踪源码、标识符、注释、Storybook 标题、界面文案与文档一律直接描述当前系统的真实设计与行为，不写内部版本号或新旧前后对比措辞。

---

## 2. 反过度防御与跨栈代码品味准则

1. **信任内部已校验不变量，只在系统边界做严密防御**：
   - 在外部不可信输入边界（HTTP Handler `pack.NewStrictBinder()`、CLI 参数、环境变量、Webhook 验签、`safefs` 跨平台文件路径与 NTFS Junction 拦截、外部引擎子进程输出、渲染器 IPC `assertTrustedMainRendererSender`）必须 Fail-Closed 严格校验；
   - 一旦穿过边界转换成强类型领域结构体进入内部 Service 或纯函数层，**拒绝层层叠加冗余的空指针防御分支、无意义的深拷贝包装、吞错兜底或永远不会触发的死代码分支**，让核心业务状态机直白易读。
2. **Go 子包内聚、开源优先与充实注释（`server/` & `cli/`）**：
   - 仅对薄入口 `server/cmd/ello-server/main.go` 施加 `<= 120` 行硬约束；业务 `.go` 文件按自然职责内聚组织（以 `800–1,000` 行为软性可读性参考，每个业务子域保持 `3–5` 个职责清晰的文件），**严禁机械拆出零注释的 `*_helpers.go`、`*_update.go` 碎片文件**；
   - TOML、Cron、POSIX Shell 词法 AST、`.gitignore`、Unified Diff 等通用能力优先选用成熟 Go 开源库，跨包通用设施统一沉淀在 `server/pkg/`，禁止跨包复制粘贴；
   - 每个包须有清晰的包头说明（主文件顶部或大型多入口包 `doc.go`），导出符号、关键内部函数与并发/安全/协议不变量必须配有准确注释；严禁留 `TODO`、`FIXME`、`not implemented` 或空桩。
3. **前端薄投影与视觉克制（`client/`）**：
   - 严守 [`DESIGN.md`](../../DESIGN.md)：零硬编码颜色字面量、零新增裸像素圆角/字号、零高度 `> 20px` 的琥珀色容器铺底、具体 Bot 名称零 `@` 前缀、控件下方零灰色说明副行、后端未接通能力零假开关，全量可见文案同步维护 `zh-CN` / `en` 双语。

---

## 3. 跨端测试卫生硬纪律（反膨胀与零抖动）

| 纪律维度 | 硬性执行标准 | 严禁出现的反模式 |
| :--- | :--- | :--- |
| **测试文件归属** | 按业务模块就近放置 `*_test.go` 或 `*.test.ts(x)`；跨模块 Go 集成与真机测试放入 `server/tests/{integration,live}/` | **严禁创建按里程碑、批次或日期命名的大杂烩测试文件**；严禁重复堆砌已覆盖的同类断言 |
| **虚拟时钟与并发确定性** | Go 统一使用表驱动测试 + `-race`；涉及定时器、心跳、退避、租约超时的用例优先使用 Go 1.25 **`testing/synctest`** 虚拟时钟或显式通道同步 | **严禁在单测中写固定 `time.Sleep` 赌异步时序** |
| **Vitest `node` / `jsdom` 分离** | 纯逻辑、纯函数布局引擎、解析器、同步桥与 AST 守卫一律写为 **`.test.ts`**（默认自动运行于零 DOM 开销的 `node` Project）；仅真实挂载 React 组件的测试写为 **`.test.tsx`**（运行于 `jsdom` Project） | 严禁把纯逻辑测试命名为 `.test.tsx`，严禁编写上千次笛卡尔积循环渲染组件 |
| **Storybook 套件卫生** | 全仓维护规范分组的 `*.stories.tsx`（当前 **81 份**），每个组件覆盖典型业务状态；删除组件时同步删除对应 Story | **严禁手工复制 `FooLight` / `FooDark` 重复主题 Story**（`verify-storybook` 自动在同一套件上连跑亮/暗双主题）；严禁将万行级 DOM 压测放入默认 `axe-core` 扫描 |
| **动态端口与精确 PID 清场** | 所有测试 HTTP/WS 服务一律绑定动态端口 **`127.0.0.1:0`**（前端脚本用 `scripts/free-port.mjs` / `PORT=0`），使用独立临时目录同时隔离 `ELLO_HOME`/`HOME`/`USERPROFILE`；退出时按记录的精确 PID 执行 `kill <pid>` | **严禁硬编码固定测试端口阻塞并行工作树；严禁调用 `pkill` 或 `killall` 误杀宿主机进程** |

---

## 4. `make pre-pr`、`make check` 与 `check_arch.sh` 26 条静态门禁

本地提交前可执行 `make pre-pr`（或完整 `make check`，串联 `go-check` 与 `client-check`）。其中 `bash server/script/check_arch.sh` 依次运行 `go run ./cmd/archcheck`、`cli/tools/skillgen --check` 与双模块 `golangci-lint fmt --diff ./...`。

### 4.1 `server/cmd/archcheck` 机械规则清单（26 条）

| 规则分组 | 精确规则名 | 机械拦截内容 |
| :--- | :--- | :--- |
| **核心分层与无桩防线（9 条）**<br>`rules.go` | `no-fake-model-anchor`<br>`di-handler-missing-bind`<br>`di-handler-private-body-struct`<br>`no-duplicate-handler-helper`<br>`handler-map-string-any`<br>`max-main-lines`<br>`no-internal-code-ids`<br>`no-dal-adapters`<br>`no-stubs` | 拦截伪模型占位；强制 9 个 DI Handler 包统一走 `pack.Bind`/`BindPatch`，严禁在 Handler 手写私有请求体 struct、重复绑定辅助函数或 `map[string]any`；强制 `cmd/ello-server/main.go <= 120` 行；拦截内部临时编号写入源码、冗余 DAL 适配层以及任何 `TODO`/`FIXME`/空桩实现 |
| **物理隔离与公开契约（3 条）**<br>`isolation.go` | `cli-module-isolation`<br>`node-stateless-isolation`<br>`openapi-public-contract` | • 强制 `cli/go.mod` 零 `server/` 依赖；<br>• 强制无状态 `cmd/ello-node` 传递导入链零 SQLite / GORM / Hertz / `biz/dal` / `hostbridge/hub`；<br>• 强制 `docs/openapi.json` 为合法 OpenAPI 3.0.3、0 条 `/internal/` 路径、包含 14 字段 `ProblemDetail`（含 `trace_id`）且 `ErrorCode` 枚举与后端 34 码严格一致 |
| **错误码全链路治理（5 条）**<br>`errno_rules.go` | `no-unregistered-errno`<br>`errno-owner-boundary`<br>`no-raw-http-error-write`<br>`no-orphan-errno`<br>**`errno-client-sync`** | 拦截未在 `pkg/errno` 注册的野错误码、跨域越权抛码、绕过 `pack.ErrorContext` 直接手写裸 HTTP 错误响应与无人引用的孤儿错误码；**强制 `server/pkg/errno` 34 码与前端 `client/packages/app/src/lib/errors.ts` 中英双语词典 100% 同步** |
| **Skills 与内嵌 Schema 防漂移（5 条）**<br>`skills_gates.go` | `ci-skills-paths`<br>`skills-generated-sync`<br>`skills-shared-stub-include`<br>`skills-token-budget`<br>`skills-released-digests` | 校验 `go-server.yml` 监听技能路径；校验 `cli/internal/schemadata/openapi.json.gz`、`skills/`、`bundled/`、`bundle.json.gz` 与真源逐字节同步；强制共享 `_shared/cli-resolution.md` 模板；卡控 BPE Token 预算（`ello` stub ≤ 1000、`ello-help` stub ≤ 800、主指南 ≤ 2800、单篇参考 ≤ 3200 tokens）；校验 `released-digests.json` SHA-256 单调只增 |
| **静态安全与测试卫生防线（4 条）**<br>`static_guards.go` | `no-migration-traces`<br>`no-raw-http-client`<br>`no-raw-go-in-handler`<br>`no-parallel-with-setenv` | 拦截生产源码与文档历史对比痕迹词、非 `netguard` 裸出网 HTTP 客户端、Handler 层裸起 `go func()` 以及单测混用 `t.Parallel()` 与 `t.Setenv()` |

### 4.2 双平台 GitHub Actions CI 与可选 `go-test-cloud` 云端测试分流

- **权威云端 CI 工作流**：
  - `.github/workflows/go-server.yml`：在 `ubuntu-latest` 与 `windows-latest` 双平台并行执行 `check_arch.sh`、双模块 `golangci-lint`（含 `--build-tags=live_l1`）、三二进制交叉编译、24 份 `live_l1` 双二进制回归，以及 `CGO_ENABLED=1 go test -race` 全量单测与集成测试；
  - `.github/workflows/ci.yml`：按变更路径精准调度 `client`（Linux OpenAPI `gen:api` 零漂移校验、类型/Lint/格式、Vitest 与生产构建）、`windows-client`（Windows 构建与 Vitest）、`storybook`（80 份 Story 双主题 + `axe-core`）及 `go-e2e`（编译版 `ello-server` + 10 份 Playwright Web E2E）。
- **按需可选 `go-test-cloud` 本地开发测试分流说明**：
  - 当开发者在本机多 Worktree 并行编码、希望减轻本地 CPU/内存跑全量 `go test -race ./...` 的负载时，若个人开发环境已配置可选的外部 `go-test-cloud` 远端 Go 测试分流工具，可按需将大批量 Go 包单测卸载到远端测试算力执行以加速迭代反馈；
  - `go-test-cloud` 仅作为开发者个人环境的本地可选加速手段，仓库本身不绑定任何特定远端测试机器：提交前仍须确保本地 `bash server/script/check_arch.sh` 与受影响层级的 L1/L2/L3 验证通过，且**严禁在仓库任何文件、脚本或文档中写入私有 IP、域名、云平台项目名或账号信息**。

---

## 5. 三层真机验证规范（L1 / L2 / L3）

凡改动 HTTP、SSE、WebSocket、Harness、Agent Runtime、`ello` CLI 或 Electron 主进程/前端联调的 PR，**严禁仅凭内存 Mock 单测放行**。所有真机测试均须在隔离临时 `ELLO_HOME` 下对真实编译产物执行，并在 PR 中记录真实命令输出与精确 PID 清场结果：

| 层级 | 真实运行组件与标准命令 | 必跑触发条件 | 核心覆盖项与放行硬标准 |
| :--- | :--- | :--- | :--- |
| **`L1`<br>无模型编译双二进制回归** | • 编译：`make build`<br>• Go 端：`cd server && ELLO_BIN_DIR=<dist_dir> go test -tags live_l1 -v -count=1 -parallel 4 -timeout 180s ./tests/live/...`<br>• Web 全栈：`make app-go-e2e`（`./scripts/run-smoke.sh`） | 触及 `idl/`、`server/`、`cli/`、公开路由、实时流协议或前端交互的所有 PR（本地与 Linux/Windows CI 必跑） | • 运行 `server/tests/live/` 全部 **22 份 `live_l1` 测试文件** + **10 份 Web Playwright E2E**（隔离 `ELLO_HOME` + 动态 `127.0.0.1:0` + 本地 `MockOpenAIServer`，零外部模型费用）；<br>• 端到端验证 CLI 7 档退出码、14 字段扁平 RFC 9457、`agent_run`（`ert_*`）越权返 `403 auth.host_token_required`、`--dry-run` 零网络、双通道 SSE 同步、分屏工作台与四档响应断点零裁切，结束后零残留进程 |
| **`L2`<br>按需真模型本地回声实测** | 在隔离临时 `ELLO_HOME` 下设置 **`ELLO_LIVE_LLM=1`**，只读复用宿主机模型 API Key 或本机已登录的 `claude` / `codex app-server` / `agy acp` 凭据运行真实会话推理 | 触及 `server/pkg/agent/`、`biz/service/harness/`、流式解析、Prompt 组装、上下文压缩、会话回退（`Rewind`）或工具权限拦截的所有 PR | • **严禁修改或污染宿主机 `~/.claude`、`~/.codex`、`~/.ello` 真实配置**；<br>• 真实跑通目标引擎的模型问答回声、工具执行、权限审批挂起与批准续跑，留存脱敏输出与精确 PID 清场证明 |
| **`L3`<br>打包态 Electron 40 冒烟与 `verify-ello` 终验** | • 自动化打包冒烟：`./scripts/run-electron-smoke.sh`<br>• 交互式真机验证技能：`./.agents/skills/verify-ello/scripts/control-ello.mjs launch\|doctor\|run-script\|screenshot\|inspect\|cleanup` | ① 触及 UI、Electron 主进程、桌面代理、网页预览板、原生通知或跨端联动的 PR；<br>② `dev -> master` 发版合入前全链路终验 | • **`run-electron-smoke.sh`**：编译 `ello-server` 并构建 `@ello/desktop-electron` 与 `@ello/app` 生产包，直接从 `file://.../app/dist/index.html`（**零 Vite DevServer**）启动独立 `user-data-dir` 与非 `18421` 动态端口，验证零白屏、`preload-entry.cjs` 沙箱挂载、`run/server.json` 自动发现、`DesktopApiProxy` 无 CORS 二进制直传、`allowedLocalRoot` 本地 HTML 围栏与 `trap` 精确 PID 清场；<br>• **`verify-ello` AI Echo Proof 三件套**：在真实窗口完成四象限（`Dark/Light × 中文/English`）走查，产出 **真机随机 Nonce 模型回声 + `animations: "disabled"` 无闪烁实机截图 + SQLite / `.v4.jsonl` 落盘记录核验** |
