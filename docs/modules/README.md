# 模块设计

本目录按模块保存实现前需要稳定的职责、接口、失败行为和不变量。模块文档不复制总体架构，只说明该模块如何落实总体边界。

- [存储设计](storage.md)
- [模型请求重试](model-retry.md)
- [异常与错误处理](error-handling.md)
- [错误码规范](error-codes.md)
- [可观测性](observability.md)

后续模块文档按能力新增，例如 `context.md`、`tool-scheduler.md`、`environment.md` 或 `observability.md`；新增前先判断内容是否已经有唯一权威位置。
