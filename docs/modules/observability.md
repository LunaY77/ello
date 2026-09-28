# 可观测性

状态：Loguru 选型、Server 集中配置、日志与会话 JSONL 分离、日志轮转和保留策略已确认。Trace、Trajectory 和 Langfuse 字段继续细化。

## 日志

Server 使用 Loguru。daemon 将本机日志写入 `ELLO_HOME/logs/ello.log`；默认 `ELLO_HOME` 对应 `~/.ello/`。输出使用结构化 JSON 和 `enqueue=True`；单文件达到 20 MB 时轮转，历史日志保留 7 天并压缩。开发前台可增加 stderr sink。日志配置只由 `observability/logging.py` 负责，业务模块不自行添加 sink。

日志和会话 JSONL 分离。日志保存运行诊断和关联字段；日志只供本机用户排障，不建立统一脱敏层。统一字段包括 `request_id`、`session_id`、`run_id`、`task_id`、`trace_id`、事件名、状态、耗时和错误摘要。

错误根因保留在 Server 本机诊断日志中；JSON-RPC 对 Client 返回稳定的字符串错误码和可读消息，不返回 traceback。错误码清单见[错误码规范](error-codes.md)。

## Trace 与 Trajectory

Agent 通过 `TraceSink` 和 `TrajectorySink` 端口发布事实；Loguru 负责本地日志，OpenTelemetry/Langfuse 负责 Trace，Benchmark/训练数据管线消费 Trajectory。三者共享关联 ID，但保留不同内容和生命周期。
