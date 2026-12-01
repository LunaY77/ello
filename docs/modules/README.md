# 模块设计

本目录按模块保存实现中需要稳定的职责、接口、失败行为和不变量。模块文档不复制总体架构，只说明该模块如何落实总体边界。

## 常驻服务与控制面

- [服务与控制面](shell.md)：单进程常驻守护 `ello serve`、SQLite 控制面、事件流水线、Worker、外发队列与 HTTP/SSE 协议
- [装配根](assembly.md)：`$ELLO_HOME` 目录布局、配置加载与进程级共享依赖组装
- [配置](config.md)：`$ELLO_HOME/config.toml` 强类型校验、模型配置与角色映射
- [分派与 Harness](delegation.md)：主助手异步分派、子会话生命周期、原生与外部 Harness 及执行边界
- [权限门禁与审批流](permissions.md)：原生工具权限规则、人工审批挂起与批准回放
- [主动性与定时器](schedule.md)：单次提醒、周期日程、免打扰时段顺延与默认沉默机制
- [Connector](connector.md)：外部平台连接器入站端口、外发队列拆片排程与幂等出站契约
- [飞书连接器](connectors/feishu.md)：独立长连接子进程、先落盘后 ACK、消息卡片降级与错误分类
- [QQ 连接器](connectors/qq.md)：OneBot v11 正向/反向 WebSocket、严格私聊白名单、合并转发解包与出站分片节流

## 内核与公共能力

- [Session 与会话持久化](session.md)：会话记录格式、存储端口、create/resume 生命周期与 SDK 嵌入
- [会话操作](session-ops.md)：会话列表过滤与删除契约
- [Memory](memory.md)：topic 记忆存储、索引注入、主助手读写桥接、后台抽取、`dream` 与 HTTP API
- [Environment](environment.md)：文件系统、进程执行与环境变量抽象端口及本机实现
- [Compaction](compaction.md)：上下文压缩触发、切点选择、摘要生成与请求视图
- [请求级工具输出裁剪](context-pruning.md)：大工具输出的请求级水位控制与截断规则
- [Skill](skills.md)：Skill 发现、覆盖优先级、catalog 注入与加载机制
- [模型请求重试](model-retry.md)：模型层 429/5xx 错误分类、退避策略与流式重试边界
- [异常与错误处理](error-handling.md)：跨层异常体系、取消语义与错误边界映射
- [错误码规范](error-codes.md)：统一错误码分级、编号与可重试语义
- [可观测性](observability.md)：结构化日志、Trace 上下文与 Langfuse 集成

## 客户端与部署

- [App 工程](app.md)：`client/packages/app` 技术栈、HTTP 长轮询/SSE 数据层、状态管理、Tauri 桥接与测试
- [部署与 Magpie 模型集成](deployment.md)：Docker、systemd、launchd 运行部署与 Magpie 模型清单热切换

内置工具与主助手工具的权威参考见 [docs/tools/](../tools/README.md)。新增模块文档前先判断内容是否已经有唯一权威位置。
