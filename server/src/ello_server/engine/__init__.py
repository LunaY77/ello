"""Engine 的公共入口。

TODO(engine)：Engine、ActiveSession 与会话事件由 Engine 模块实现；目前只有它消费的持久化队列端口。
"""

from .ports import InputKind, InputQueue, QueuedInput

__all__ = ["InputKind", "InputQueue", "QueuedInput"]
