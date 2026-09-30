# 可观测性

状态：Loguru 选型、Server 集中配置、日志与会话 JSONL 分离、日志轮转和保留策略已确认。Trace、Trajectory 和 Langfuse 字段继续细化。

## 日志

Server 使用 Loguru。日志配置只由 `observability/logging.py` 负责，业务模块不自行添加 sink：

```python
def configure_logging(target: Path | TextIO) -> int:
    """替换全部 handler 并返回新 handler 的标识；可重复调用。

    target 为文件路径时创建父目录，以 JSON 写入，按 20 MB 轮转、保留 7 天的压缩历史、enqueue=True；
    为文本流时以 JSON 写入该流（claw 的 stdout、测试）。
    """
```

- 只由[装配根](assembly.md)调用，目标由部署 profile 决定：本机为 `<ELLO_HOME>/logs/ello.log`，claw 为 stdout（C2）。`observability/` 不导入 `config/`，不读取 `ELLO_HOME`。
- `ello_server/__init__.py` 调用 `logger.disable("ello_server")`，装配根在 `build` 开头 `logger.enable("ello_server")`：作为 SDK 被导入时，库内日志不输出到宿主进程的 handler。
- 开发前台可增加 stderr sink。

日志和会话记录分离。日志保存运行诊断和关联字段；本机 profile 的日志只供本机用户排障，不建立统一脱敏层（claw 的要求见 C2）。统一字段包括 `request_id`、`session_id`、`run_id`、`task_id`、`trace_id`、事件名、状态、耗时和错误摘要。

错误根因保留在 Server 本机诊断日志中；JSON-RPC 对 Client 返回稳定的字符串错误码和可读消息，不返回 traceback。错误码清单见[错误码规范](error-codes.md)。

## Trace 与 Trajectory

Agent 通过 `TraceSink` 和 `TrajectorySink` 端口发布事实；Loguru 负责本地日志，OpenTelemetry/Langfuse 负责 Trace，Benchmark/训练数据管线消费 Trajectory。三者共享关联 ID，但保留不同内容和生命周期。
