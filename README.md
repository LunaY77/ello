# Ello

Ello 是面向软件开发任务的 Coding Agent harness：在指定执行目录中调查问题、修改代码并验证结果。Python 部分是 Agent 框架与 harness，TypeScript 部分是 Client 与 TUI，两者通过由 Python 生成的协议 schema 对齐。

入口：

- `ello`：终端 TUI；`ello -r`、`ello -c` 恢复会话。
- `ello -p "<prompt>"`：非交互执行，输出 text / json / stream-json。
- `ello daemon <start|status|stop>`：本机 daemon，TUI 与 `ello -p` 按需拉起。
- Python 进程内嵌入：直接依赖 `ello-agent`。

## 目录

```text
ello/
├── python/     # uv workspace：ello-agent（Agent 框架）与 ello（harness），见 python/README.md
├── client/     # TypeScript workspace：协议类型、Client、TUI，见 client/README.md
├── api/        # 由 Python 生成的 JSON Schema 与双向 fixtures
├── docs/       # 设计文档与模块专题，见 docs/README.md
├── AGENTS.md   # 编码与文档规范
└── Makefile    # 只编排 uv 与 pnpm
```

## 环境要求

- Python 3.12–3.13 与 [uv](https://docs.astral.sh/uv/)
- Node.js ≥ 22.18 与 pnpm 10
- 调用真实模型时：`~/.ello/config.toml` 中的模型档案及其 API key（见 [配置](docs/modules/config.md)）

## 快速开始

```bash
(cd python && uv sync)
pnpm --dir client install
make check
pnpm --dir client --filter @ello/tui build    # 打包 ello 命令：client/packages/tui/dist/cli.js
```

还没有安装包，`ello` 从开发检出运行；Launcher 经 `uv run --project python ello-server` 拉起本机 daemon：

```bash
cd your-project
node <checkout>/client/packages/tui/dist/cli.js              # TUI
node <checkout>/client/packages/tui/dist/cli.js -p "修好失败的测试"
```

## 常用命令

| 命令 | 作用 |
| --- | --- |
| `make check` | Python 检查（ruff、pyright、pytest、schema 漂移）+ Client 检查（生成物漂移、tsc、Vitest），全程离线 |
| `make schema` | 从 Python 协议模型重新生成 `api/` 与 TypeScript 类型 |
| `make schema-check` | 只检查生成物是否过期 |
| `make test-live` | 用 `~/.ello/config.toml` 中的真实模型运行冒烟测试 |

## 文档

- [设计文档索引](docs/README.md)：架构、Agent 设计、工程基础和模块专题。
- [AGENTS.md](AGENTS.md)：分包、编码、docstring、文档和完成条件。
