# 模块设计

本目录按模块保存实现前需要稳定的职责、接口、失败行为和不变量。模块文档不复制总体架构，只说明该模块如何落实总体边界。

- [装配根与部署 profile](assembly.md)
- [配置](config.md)
- [Environment](environment.md)
- [Session 与会话持久化](session.md)
- [Engine 与会话服务](engine.md)
- [会话操作](session-ops.md)：列表、fork、rewind、export、delete
- [Compaction](compaction.md)
- [Skill](skills.md)
- [定时任务](schedule.md)
- [Memory](memory.md)
- [Channel](channel.md)：外部消息渠道的端口与通用实现；[飞书适配器](channels/feishu.md)
- [请求级工具输出裁剪](context-pruning.md)
- [Code Mode](code-mode.md)：工具模式、`run_code`、嵌套调用与 worker
- [非交互模式 `ello -p`](print-mode.md)
- [daemon 与 Launcher](daemon.md)
- [传输层](transport.md)：WebSocket 监听、`Peer` 实现、`ello-server serve` 与测试客户端
- [存储设计](storage.md)
- [模型请求重试](model-retry.md)
- [异常与错误处理](error-handling.md)
- [错误码规范](error-codes.md)
- [可观测性](observability.md)
- [Trajectory](trajectory.md)
- [TS Client](client.md)：连接与重连、会话状态 reducer、工具视图模型、共享斜杠命令
- [TUI](tui.md)
- [App 工程](app.md)

内置工具的设计见 [docs/tools/](../tools/README.md)。新增模块文档前先判断内容是否已经有唯一权威位置。
