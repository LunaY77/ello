# Ello Client

Ello App 的 pnpm workspace，包含 `@ello/app`（React Web/桌面渲染层）与 `@ello/desktop-electron`（Electron 桌面壳层，含原生 `WebContentsView` 内嵌浏览器、受控 Token/HTTP/SSE 代理与 CDP 代理），只经外壳的 HTTP API 读写（[App 工程](../docs/modules/app.md)、[App 设计规范](../docs/design/app-ui.md)）。

开发规范（目录分层、单向依赖、store、命名、测试）见 [AGENTS.md](AGENTS.md)。

## 命令

```bash
pnpm install
pnpm typecheck
pnpm lint                                # ESLint 与 Prettier
pnpm test                                # Vitest
pnpm --filter @ello/app dev              # Web 版开发服务器，http://127.0.0.1:5173
pnpm --filter @ello/app build            # Web 版产物 packages/app/dist/
pnpm --filter @ello/app storybook
pnpm desktop:dev                         # 一键启动 Electron 桌面版 + Vite 开发服务器
pnpm desktop:dev:mock                    # 一键启动 Electron 桌面版 + Vite + fake-backend（token dev-token）
```

仓库根目录：`make client-check`（上面的检查加 `@ello/desktop-electron` 与 `@ello/app` 构建）、`make app-smoke`（Playwright 冒烟）、`make app-live`（对着真外壳的端到端测试，见下）、`make app-desktop`（Electron 桌面壳层构建）。

`make app-live` 在 `packages/app/e2e/.artifacts/live-home/` 下建临时 `ELLO_HOME`，起 `uv run ello serve`（端口 18798）和 Vite（端口 4198），用 Playwright 走一遍主路径（连接、逐字输出、工具调用、刷新、运行中补一句、两个会话切换），截图在 `packages/app/e2e/.artifacts/live/`，跑完停掉两者并删掉临时目录。调用真实模型，不读写 `~/.ello`，不纳入 `make check`：

```bash
ELLO_LIVE_API_KEY=<key> make app-live    # 模型服务缺省是本机网关 http://127.0.0.1:3425/v1
# 可选：ELLO_LIVE_BASE_URL、ELLO_LIVE_MODEL 换模型服务；ELLO_LIVE_KEEP=1 保留临时目录便于排查
# 端口缺省 4198（Vite）和 18798（外壳）；几个 worktree 同时跑时用 ELLO_LIVE_APP_PORT、ELLO_LIVE_SHELL_PORT 各换一对
```

## 不起真外壳开发

```bash
pnpm --filter @ello/app fake-backend     # 假外壳，http://127.0.0.1:8765，token dev-token
pnpm --filter @ello/app dev
```

打开 <http://127.0.0.1:5173>，地址用缺省的 `http://127.0.0.1:8765`，token 填 `dev-token`。假外壳带一组样例会话（工具调用、失败的运行、续跑、日程、委派、飞书当前会话、可分页的旧会话）；发一条消息，它会逐步推进一次假运行。数据只在内存里，停掉就没了。

| 环境变量 | 缺省 | 作用 |
| --- | --- | --- |
| `FAKE_BACKEND_PORT` | `8765` | 端口（只绑定 127.0.0.1） |
| `FAKE_BACKEND_TOKEN` | `dev-token` | Bearer token；启动时只打印缺省的 `dev-token`，自定义的不回显 |
| `FAKE_BACKEND_STEP_MS` | `1200` | 假运行每步的间隔（毫秒） |
| `FAKE_BACKEND_CORS_ORIGINS` | 空 | 逗号分隔，在契约缺省的本地来源（5173）之外追加放行的来源 |

8765 也是真外壳的缺省端口：两者不能同时开，或者给假外壳换个端口。

## 连真外壳

外壳开着 HTTP API 时，桌面版点“使用这台 Mac 上的 Ello”，App 读 `$ELLO_HOME/run/api.token`；Web 版或远端外壳手工填地址和 `ello token` 打印的 token。远端地址必须是 `https://`。

## Electron 桌面版（macOS / 跨平台）

```bash
# 以下命令都在仓库根目录执行
pnpm --dir client install --frozen-lockfile
pnpm --dir client desktop:dev          # 连接本机真外壳（http://127.0.0.1:8765）
pnpm --dir client desktop:dev:mock     # 自动拉起 fake-backend（token dev-token）
make app-desktop                       # 编译 Electron 主进程与前端静态产物
```

Electron 桌面壳层内置真实 `WebContentsView` 内嵌浏览器、受控 Token/HTTP/SSE 代理（`safeStorage` 加密远端 Token、`$ELLO_HOME/run/api.token` 防 symlink 读取）与单实例锁；macOS 上关闭窗口仅隐藏，点击 Dock 或托盘图标重新显示，⌘Q 退出。
