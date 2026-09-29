# Ello

Ello 是面向软件开发任务的 Coding Agent：在指定执行目录中调查问题、修改代码并验证结果。本仓库是 Ello 的重构版本，采用 Python Server + TypeScript Client 的结构，两者通过由 Python 生成的协议 schema 对齐。

当前状态：单进程内可以完成真实 coding 任务——`ello-server exec` 在执行目录中用 read、write、edit、glob、grep、bash 调查和修改代码，读取项目 `AGENTS.md`，会话以 JSONL 持久化并可 `--resume`，长会话自动 compaction。daemon、传输层、SQLite 投影和 TUI 尚未实现。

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

## 执行任务

```bash
cd your-project
ello-server exec "修好失败的测试"            # 新会话，执行目录为当前目录
ello-server exec --resume <id> "改了哪些文件？"  # 继续上一个会话
ello-server exec --json "..."                  # 每个事件一行 JSON
```

模型回答写到 stdout，工具调用和进度写到 stderr，最后一行给出会话 ID；详见 [Headless 执行](docs/modules/exec.md)。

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
