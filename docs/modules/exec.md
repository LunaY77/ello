# Headless 执行

状态：已确认，Phase 2 实现。

`ello-server exec` 是本机 profile 的 headless 入口，供脚本、CI、benchmark、live 验收和 dogfood 使用；与之后的 TUI 并存。daemon 出现后它仍在进程内运行，不经过 daemon（ADR-0001 的例外）：同一会话同时只有一个写入者，会话被 daemon 或另一个 exec 占用时退出码为 2，stderr 输出 `SESSION_LOCKED`（B2009）。

```text
ello-server exec "<prompt>" [--cwd DIR] [--resume SESSION_ID] [--agent FILE] [--model REF] [--json]
```

| 参数 | 说明 |
| --- | --- |
| `--cwd` | 执行目录，缺省为当前目录；`--resume` 时取会话记录的执行目录，不能同时指定 |
| `--resume` | 恢复会话并追加这一轮输入 |
| `--agent` | Agent 定义文件，缺省为 profile 的默认定义（本机为内置 `ello`）；与 `--resume` 同用时只影响本次进程 |
| `--model` | 覆盖定义中的模型引用；与 `--resume` 同用时切换会话模型并记录，之后的 `--resume` 继续使用 |
| `--json` | 每个事件一行 JSON（`agent.run.start`、`agent.event`、`agent.run.result`、`agent.run.error`）。这是过渡入口自己的行格式，模型位于 `cli/json_lines.py`，不属于[协议 v1](../protocol/README.md)，也不生成 schema；行为保持不变，直到被 `ello -p --output-format stream-json`（[stream-json](../protocol/stream-json.md)）取代 |

## 装配

```text
main(argv)
  -> parse_args(argv)
  -> assembly = build(LOCAL, Paths.from_env())          # 配置非法：退出码 2
  -> asyncio.run(run_exec(args, assembly.deps, default_agent=LOCAL.default_agent))

run_exec(args, deps, *, default_agent, stdout, stderr)
  -> Session.create(deps, cwd=args.cwd or Path.cwd(), agent=<--agent 的绝对路径> or default_agent, model=args.model, interactive=False)
     | Session.resume(deps, args.resume, agent=<--agent 的绝对路径或 None>, model=args.model)
  -> async for event in session.stream(prompt): render(event)
  -> finally: await assembly.close()                    # 释放数据库连接
```

`deps.store` 是投影存储：exec 创建或恢复的会话写入 `state/ello.sqlite`，立即出现在 daemon 的会话列表中；exec 不执行恢复扫描，也不使用持久化输入队列（[存储设计](storage.md#exec-写投影)）。

装配只发生在[装配根](assembly.md)；exec 只负责解析参数、调用 `Session` 和渲染输出。`run_exec` 接收 `SessionDeps`，单元测试以 `FunctionModel` 构造 deps 调用它，不经过 `build`。create/resume 抛出的 `ValueError`、`OSError` 输出 `error: <文案>`，`ElloError` 输出 `error: <文案> (<枚举名>, <错误码>)`（例如 `(SESSION_LOCKED, B2009)`），退出码都是 2；定义文件的 YAML 语法错误以 `ValueError("<path>: invalid YAML frontmatter: <YAML 错误首行>")` 走同一路径。

命令实现在 `ello_server/cli/`：`main.py` 解析参数（标准库 `argparse`），`render.py` 渲染事件。`app.py` 的 `ello-server` 入口把 `exec` 子命令分派给它。

## 人类可读输出

- 模型文本流式写到 stdout；thinking 不显示，只在开始时输出一行 `[thinking]` 到 stderr；
- 每个工具调用一行，写到 stderr：`● read src/app.py`、`● bash pytest -q`（参数只取最有辨识度的一项，截到 100 字符）；工具结果只显示一行摘要，例如 `  ⎿ 120 lines`、`  ⎿ exit code 1`；
- `ModelRetrying`、compaction 事件各一行，写到 stderr；
- 结束时写到 stderr：`session <id> · <turns> turns · <input>/<output> tokens`。

stdout 只含最终回答的文本，可以直接被管道消费。

## 退出码与中断

| 结果 | 退出码 |
| --- | --- |
| `RunCompleted` | 0 |
| `RunFailed` | 1，stderr 输出错误码和文案 |
| `RunCancelled`（Ctrl-C） | 130 |
| `RunCancelled`（`--resume` 的交互会话中模型提问，见下） | 1 |
| 参数或配置错误 | 2 |

Ctrl-C 取消当前运行；会话已写入的内容保留，可以 `--resume` 继续。多轮对话通过连续 `--resume` 完成，不提供交互式 REPL。

exec 没有人能回答问题，与 `ello -p` 相同（[stream-json](../protocol/stream-json.md#一次运行)）：

- 新会话以 `Session.create(..., interactive=False)` 创建，模型看不到 [request_user_input](../tools/request_user_input.md)；
- `--resume` 一个交互会话、事件流中出现 `UserInputRequested` 时，`session.cancel()`，stderr 写 `error: exec cannot answer questions; continue this session in the TUI or App`，运行以 `RunCancelled` 结束后退出码为 1（不是 130：不是用户中断）。

这是让过渡入口不挂起的最小改动，不是新能力。
