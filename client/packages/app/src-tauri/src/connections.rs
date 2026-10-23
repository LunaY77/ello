use std::collections::HashMap;
use std::sync::atomic::{AtomicU64, Ordering};
use std::sync::Arc;

use ello_bridge::{BridgeError, BridgeEvent, Connection, EventSink, SinkClosed};
use tauri::ipc::Channel;
use tokio::sync::Mutex;

/// 一个 webview 的 Channel：投递失败说明 webview 已不在，读任务随之关闭连接。
pub struct ChannelSink(pub Channel<BridgeEvent>);

impl EventSink for ChannelSink {
    fn send(&self, event: BridgeEvent) -> Result<(), SinkClosed> {
        self.0.send(event).map_err(|_| SinkClosed)
    }
}

struct Entry {
    connection: Arc<Connection>,
    webview: String,
}

/// 连接表：一连接一 Client。锁只在增删条目时持有，不跨 socket IO 持有。
#[derive(Default)]
pub struct Connections {
    next: AtomicU64,
    table: Mutex<HashMap<String, Entry>>,
}

impl Connections {
    pub async fn insert(&self, connection: Connection, webview: &str) -> String {
        let id = format!("c{}", self.next.fetch_add(1, Ordering::Relaxed) + 1);
        let mut table = self.table.lock().await;
        // 顺手清掉读任务已结束（daemon 关闭）的条目。
        table.retain(|_, entry| !entry.connection.is_finished());
        table.insert(
            id.clone(),
            Entry {
                connection: Arc::new(connection),
                webview: webview.to_string(),
            },
        );
        id
    }

    pub async fn get(&self, id: &str) -> Result<Arc<Connection>, BridgeError> {
        let table = self.table.lock().await;
        let entry = table.get(id).ok_or(BridgeError::NotConnected)?;
        if entry.connection.is_finished() {
            return Err(BridgeError::NotConnected);
        }
        Ok(entry.connection.clone())
    }

    /// 关闭一条连接；未知 ID 视为已关闭。
    pub async fn close(&self, id: &str) {
        let entry = self.table.lock().await.remove(id);
        if let Some(entry) = entry {
            close(entry.connection).await;
        }
    }

    /// webview 重新加载或关闭：关闭它的全部连接，旧页面的连接不成为孤儿。
    pub async fn close_webview(&self, webview: &str) {
        let closing: Vec<Arc<Connection>> = {
            let mut table = self.table.lock().await;
            let ids: Vec<String> = table
                .iter()
                .filter(|(_, entry)| entry.webview == webview)
                .map(|(id, _)| id.clone())
                .collect();
            ids.into_iter()
                .filter_map(|id| table.remove(&id))
                .map(|entry| entry.connection)
                .collect()
        };
        for connection in closing {
            close(connection).await;
        }
    }

    pub async fn close_all(&self) {
        let closing: Vec<Arc<Connection>> = self
            .table
            .lock()
            .await
            .drain()
            .map(|(_, entry)| entry.connection)
            .collect();
        for connection in closing {
            close(connection).await;
        }
    }
}

async fn close(connection: Arc<Connection>) {
    connection.close().await;
}
