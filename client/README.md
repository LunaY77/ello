# Ello Client

Ello App 的 pnpm workspace，只有一个包 `@ello/app`：React 写的 Web 与 Tauri 桌面 App，只经外壳的 HTTP API 读写（[App 工程](../docs/modules/app.md)、[App 设计规范](../docs/design/app-ui.md)）。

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
pnpm --filter @ello/app tauri:dev        # 桌面版开发
```

仓库根目录：`make client-check`（上面的检查加 build 与 `src-tauri` 的 `cargo test`）、`make app-smoke`（Playwright 冒烟）、`make app-live`（对着真外壳的端到端测试，见下）、`make app-desktop`（桌面包）。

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
| `FAKE_BACKEND_CORS_ORIGINS` | 空 | 逗号分隔，在契约缺省的来源（Tauri 与 5173）之外追加放行的来源 |

8765 也是真外壳的缺省端口：两者不能同时开，或者给假外壳换个端口。

## 连真外壳

外壳开着 HTTP API 时，桌面版点“使用这台 Mac 上的 Ello”，App 读 `$ELLO_HOME/run/api.token`；Web 版或远端外壳手工填地址和 `ello token` 打印的 token。远端地址必须是 `https://`。

## 桌面包（macOS）

```bash
# 以下命令都在仓库根目录执行
pnpm --dir client install --frozen-lockfile    # 需要 Rust（rustup）与 Xcode 命令行工具
make app-desktop                                # 首次约 1.5 分钟
open client/packages/app/src-tauri/target/release/bundle/macos/Ello.app
```

只产出未签名、未公证的 `Ello.app`，没有 dmg。首次打开可能被 Gatekeeper 拦下，在访达里右键“打开”。桌面版来源是 `tauri://localhost`，外壳的 CORS 缺省已放行；“使用这台 Mac 上的 Ello”固定连 `http://127.0.0.1:8765`，外壳用别的端口时在连接页手填地址和 `ello token` 打印的 token。关闭窗口只隐藏，点 Dock 图标重新显示，⌘Q 退出。
