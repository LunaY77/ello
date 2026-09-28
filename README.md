# Ello

Ello 是面向软件开发任务的 Coding Agent：在指定执行目录中调查问题、修改代码并验证结果。本仓库是 Ello 的重构版本，采用 Python Server + TypeScript Client 的结构，两者通过由 Python 生成的协议 schema 对齐。

当前状态：Agent 本体已可用——声明式 AgentDefinition、直接实现的 ReAct Loop、类型化工具与调度、后台任务、steer/follow_up、真实模型接入（Anthropic / OpenAI Responses / OpenAI Chat / 兼容端点）和模型请求重试。daemon、传输层、持久化和 TUI 尚未实现。

## 目录

```text
ello/
├── server/     # Python Server：Agent 本体、模型接入、协议模型（见 server/README.md）
├── client/     # TypeScript workspace：协议类型、Client、TUI（见 client/README.md）
├── api/        # 由 Server 生成的 JSON Schema 与双向 fixtures
├── docs/       # 设计文档与模块专题（见 docs/README.md）
├── AGENTS.md   # 编码与文档规范
└── Makefile    # 只编排 uv 与 pnpm
```

## 环境要求

- Python 3.12–3.13 与 [uv](https://docs.astral.sh/uv/)
- Node.js ≥ 22.18 与 pnpm 10
- 调用真实模型时：`~/.ello/config.toml` 中的模型档案及其 API key（见 [配置](docs/modules/config.md)）

## 快速开始

```bash
cd server && uv sync && cd ..
pnpm --dir client install
make check
```

## 常用命令

| 命令 | 作用 |
| --- | --- |
| `make check` | Server 检查（ruff、pyright、pytest、schema 漂移）+ Client 检查（生成物漂移、tsc、Vitest），全程离线 |
| `make schema` | 从 Python 协议模型重新生成 `api/` 与 TypeScript 类型 |
| `make schema-check` | 只检查生成物是否过期 |
| `make test-live` | 用 `~/.ello/config.toml` 中的真实模型运行冒烟测试 |

## 文档

- [设计文档索引](docs/README.md)：架构、Agent 设计、工程基础和模块专题。
- [AGENTS.md](AGENTS.md)：分包、编码、docstring、文档和完成条件。
