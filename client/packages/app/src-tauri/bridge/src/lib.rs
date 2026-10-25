//! ello-bridge：Ello App 的桌面壳与本机 daemon 之间的帧转发。
//!
//! 不解析 JSON-RPC：WebSocket 文本帧原样进出，握手、请求关联与重连都由 webview 中的
//! `@ello/client` 完成，协议演进不需要改这里。不依赖 tauri，集成测试不需要 GUI 依赖。

mod connection;
mod daemon;
mod error;
mod remotes;

pub use connection::{
    open, BridgeEvent, Connection, EventSink, SinkClosed, MAX_FRAME_BYTES, WRITE_QUEUE,
};
pub use daemon::{connect_socket, resolve_paths, DaemonPaths, Launcher, START_TIMEOUT};
pub use error::BridgeError;
pub use remotes::{remotes_path, RemoteInput, RemoteSummary};

/// 远端连接配置的读写（`remotes.toml`）。
pub mod remote_config {
    pub use crate::remotes::{delete, list, save, token};
}
