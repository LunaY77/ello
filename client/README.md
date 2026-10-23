# Ello Client

Ello 的 TypeScript pnpm workspace。协议类型由 Server 的 JSON Schema 生成，Client 不维护第二套 Agent 消息语义。

## 包

| 包 | 状态 | 职责 |
| --- | --- | --- |
| `@ello/protocol` | 可用 | 由 `api/schema/v1` 生成的传输类型，以及 TypeScript 方向的合同 fixtures |
| `@ello/client` | 可用（会话分叉、导出、记忆与 request_user_input 相关部分随各自模块加入） | 纯 TypeScript Client：连接与重连、会话状态 reducer、工具视图模型、TUI 与 App 共用的斜杠命令；`node` 子路径是 Unix socket 连接与 Launcher（[设计](../docs/modules/client.md)） |
| `@ello/tui` | 可用：`ello`（交互界面）、`ello -p` 与 `ello daemon` | `ello` 命令；基于 React + Ink 的终端界面（[非交互模式](../docs/modules/print-mode.md)） |
| `@ello/app` | Web 版可用；Tauri 桌面壳待实现 | React 的 Web 与桌面 App（[App 工程](../docs/modules/app.md)） |

开发规范（目录分层、单向依赖、store、命名、测试）见 [AGENTS.md](AGENTS.md)。

## 命令

```bash
pnpm install
pnpm codegen         # 从 ../api/schema/v1 生成 packages/protocol/src/generated/，并写出 *.typescript.json fixtures
pnpm codegen:check   # 生成物过期时失败
pnpm typecheck
pnpm lint            # ESLint 与 Prettier（app、tui）
pnpm --filter @ello/tui build   # 打包 packages/tui/dist/cli.js（ello 命令）
pnpm --filter @ello/app dev     # Web 版开发服务器（127.0.0.1:5173），/ws 代理到 $ELLO_HOME/run/daemon.sock
pnpm --filter @ello/app build   # Web 版产物 packages/app/dist/
pnpm --filter @ello/app storybook
pnpm test            # fixtures 双向校验；@ello/client 的单元测试与真实 daemon 集成测试（经 uv 拉起开发检出的 Server）
```

## 协议生成流程

```text
python/packages/ello/src/ello/protocol/models.py   (Pydantic，唯一来源)
  -> uv run codegen          -> api/schema/v1/*.schema.json + api/fixtures/v1/*.json
  -> pnpm codegen            -> packages/protocol/src/generated/*.ts + api/fixtures/v1/*.typescript.json
  -> 两侧测试互相解码对方的 fixtures
```

`generated/` 下的文件不要手改；协议变更从 Server 的协议模型开始，再在仓库根目录运行 `make schema`。协议说明见 [docs/protocol](../docs/protocol/README.md)。
