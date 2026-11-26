# Ello

Ello 是面向软件开发任务的 Coding Agent harness：在指定执行目录中调查问题、修改代码并验证结果。Python 部分是 Agent 内核 `ello-agent` 与 Ello 服务 `ello`。

入口：

- Python 进程内嵌入：直接依赖 `ello-agent`（示例见 [python/README.md](python/README.md)）。
- 常驻服务进程：运行 `ello serve` 启动 Ello 服务，提供 HTTP/SSE 控制面、任务调度、权限门禁与外部渠道接入（见 [服务与控制面](docs/modules/shell.md)）。

## 目录

```text
ello/
├── python/     # uv workspace：ello-agent（Agent 内核）与 ello（Ello 服务），见 python/README.md
├── client/     # TypeScript workspace，见 client/README.md
├── docs/       # 设计文档与模块专题，见 docs/README.md
├── AGENTS.md   # 编码与文档规范
└── Makefile    # 只编排 uv 与 pnpm
```

## 环境要求

- Python 3.12–3.13 与 [uv](https://docs.astral.sh/uv/)
- Node.js ≥ 22.18 与 pnpm 10（`client/`）
- 调用真实模型时：`~/.ello/config.toml` 中的模型配置及其 API key（见 [配置](docs/modules/config.md)）

## 快速开始

```bash
(cd python && uv sync)
make python-check
```

## 常用命令

| 命令 | 作用 |
| --- | --- |
| `make python-check` | Python 检查（ruff、pyright、pytest），全程离线 |
| `make check` | `make python-check` 加 `client/` 的检查 |
| `make test-live` | 用 `~/.ello/config.toml` 中的真实模型运行冒烟测试 |

## 文档

- [设计文档索引](docs/README.md)：架构、Agent 设计、工程基础和模块专题。
- [AGENTS.md](AGENTS.md)：分包、编码、docstring、文档和完成条件。
