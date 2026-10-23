use std::sync::Arc;

use ello_bridge::{connect_socket, open, resolve_paths, BridgeError, BridgeEvent, Launcher};
use serde::Serialize;
use tauri::ipc::Channel;
use tauri::{State, Webview};

use crate::connections::{ChannelSink, Connections};

/// 连接本机 daemon 的 Unix socket 并完成 WebSocket 升级；返回连接 ID，之后的帧与关闭事件经 `events` 推送。
/// `start` 为 true 时，socket 不可连接则先执行 `ello daemon start`；为 false 时直接返回 `DaemonNotRunning`。
#[tauri::command]
pub async fn daemon_connect(
    webview: Webview,
    start: bool,
    events: Channel<BridgeEvent>,
    connections: State<'_, Connections>,
) -> Result<String, BridgeError> {
    let paths = resolve_paths()?;
    let stream = connect_socket(&paths, start, &Launcher::default()).await?;
    let connection = open(stream, Arc::new(ChannelSink(events))).await?;
    Ok(connections.insert(connection, webview.label()).await)
}

/// 向连接写一帧文本。返回时帧已交给写任务（有界队列满时等待）。
#[tauri::command]
pub async fn daemon_send(
    connection_id: String,
    frame: String,
    connections: State<'_, Connections>,
) -> Result<(), BridgeError> {
    connections.get(&connection_id).await?.send(frame).await
}

/// 主动关闭连接；未知 ID 视为已关闭，直接返回 Ok。
#[tauri::command]
pub async fn daemon_close(
    connection_id: String,
    connections: State<'_, Connections>,
) -> Result<(), BridgeError> {
    connections.close(&connection_id).await;
    Ok(())
}

#[derive(Serialize)]
pub struct LocalInfo {
    ello_home: String,
    socket: String,
}

/// 本机 daemon 的信息：ELLO_HOME 与 socket 路径（设置页显示）。
#[tauri::command]
pub fn local_info() -> Result<LocalInfo, BridgeError> {
    let paths = resolve_paths()?;
    Ok(LocalInfo {
        ello_home: paths.ello_home.display().to_string(),
        socket: paths.socket.display().to_string(),
    })
}
