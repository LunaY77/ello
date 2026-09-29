# Headless 执行

状态：已确认，Phase 2 实现。

`ello-server exec` 是正式的非交互入口，供脚本、CI、benchmark、live 验收和 dogfood 使用；与之后的 TUI 并存。Phase 3 出现 `ello` Client 后再决定是否改名为 `ello exec` 以及是否经过 daemon。

```text
ello-server exec "<prompt>" [--cwd DIR] [--resume SESSION_ID] [--agent FILE] [--model REF] [--json]
```

| 参数 | 说明 |
| --- | --- |
| `--cwd` | 执行目录，缺省为当前目录；`--resume` 时取会话记录的执行目录，不能同时指定 |
| `--resume` | 恢复会话并追加这一轮输入 |
| `--agent` | Agent 定义文件，缺省为内置 `ello` |
| `--model` | 覆盖定义中的模型引用 |
| `--json` | 每个事件一行 JSON，复用 `protocol/` 的事件编码 |

## 装配

```text
ElloConfig.load()
  -> configure_logging()
  -> AgentRuntime(CatalogResolver(config), retry=config.model_retry, compaction=config.context, home=ello_home())
  -> Session.create(cwd=..., definition=..., agent=...) | Session.resume(id, definition=..., model=...)
  -> async for event in session.stream(prompt): render(event)
```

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
| 参数或配置错误 | 2 |

Ctrl-C 取消当前运行；会话已写入的内容保留，可以 `--resume` 继续。多轮对话通过连续 `--resume` 完成，不提供交互式 REPL。
