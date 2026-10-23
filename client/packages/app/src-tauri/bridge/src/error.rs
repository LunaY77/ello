use serde::Serialize;

/// App 进程内的桥接错误；不进入协议，也不分配错误码。webview 侧按 `kind` 区分文案
/// （`daemon_not_running` -> “本机服务未运行”）。
#[derive(Debug, Clone, PartialEq, Eq, Serialize, thiserror::Error)]
#[serde(tag = "kind", rename_all = "snake_case")]
pub enum BridgeError {
    /// 不启动 daemon，且 socket 不存在或拒绝连接。
    #[error("the local Ello service is not running")]
    DaemonNotRunning,
    /// 找不到 ello 命令、启动命令失败或超时。
    #[error("cannot start the local Ello service: {message}")]
    DaemonUnavailable { message: String },
    /// socket 存在但连接或 WebSocket 升级失败。
    #[error("cannot connect to the local Ello service: {message}")]
    ConnectFailed { message: String },
    /// 发送时连接已关闭或 ID 未知。
    #[error("the connection is closed")]
    NotConnected,
    /// 配置不可读或格式错误。
    #[error("invalid configuration: {message}")]
    Config { message: String },
    /// 导出文件写入失败。
    #[error("{message}")]
    Io { message: String },
}
