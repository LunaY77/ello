use std::sync::Arc;
use std::time::Duration;

use futures_util::{SinkExt, StreamExt};
use serde::Serialize;
use tokio::net::UnixStream;
use tokio::sync::mpsc;
use tokio::task::JoinHandle;
use tokio_tungstenite::tungstenite::protocol::frame::coding::CloseCode;
use tokio_tungstenite::tungstenite::protocol::{CloseFrame, WebSocketConfig};
use tokio_tungstenite::tungstenite::Message;

use crate::BridgeError;

/// 协议 v1 的出站帧上限（`MAX_OUTBOUND_FRAME`，129 MiB）：不截断任何帧，截断会破坏 JSON-RPC。
pub const MAX_FRAME_BYTES: usize = 129 * 1024 * 1024;
/// 每连接的写队列容量；满时 `send` 等待，形成背压。
pub const WRITE_QUEUE: usize = 256;
const CLOSE_WAIT: Duration = Duration::from_secs(2);
const UNSUPPORTED_DATA: u16 = 1003;

/// 推给 webview 的事件。`Closed` 是连接结束的唯一信号，之后不会再有事件。
#[derive(Debug, Clone, PartialEq, Eq, Serialize)]
#[serde(tag = "type", rename_all = "snake_case")]
pub enum BridgeEvent {
    Frame { data: String },
    Closed { code: Option<u16>, reason: String },
}

/// 事件的接收方已不在（webview 关闭或重载）。
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub struct SinkClosed;

/// 事件的去处（桌面壳中是 tauri 的 Channel）。返回 `SinkClosed` 时读任务随即关闭这条连接，不重试、不缓冲。
pub trait EventSink: Send + Sync + 'static {
    fn send(&self, event: BridgeEvent) -> Result<(), SinkClosed>;
}

enum Outbound {
    Frame(String),
    Close,
}

/// 一条到 daemon 的 WebSocket 连接：一个读任务把帧交给 sink，一个写任务从有界队列逐帧写出。
pub struct Connection {
    outbound: mpsc::Sender<Outbound>,
    reader: tokio::sync::Mutex<Option<JoinHandle<()>>>,
    writer: JoinHandle<()>,
    finished: Arc<std::sync::atomic::AtomicBool>,
}

/// 在已连接的 Unix socket 上完成 WebSocket 升级，启动读写任务。
pub async fn open(stream: UnixStream, sink: Arc<dyn EventSink>) -> Result<Connection, BridgeError> {
    let config = WebSocketConfig::default()
        .max_message_size(Some(MAX_FRAME_BYTES))
        .max_frame_size(Some(MAX_FRAME_BYTES));
    // Unix socket 上的升级请求需要一个 URL；host 不参与路由。
    let (socket, _) =
        tokio_tungstenite::client_async_with_config("ws://localhost/", stream, Some(config))
            .await
            .map_err(|error| BridgeError::ConnectFailed {
                message: error.to_string(),
            })?;
    let (mut write, mut read) = socket.split();
    let (outbound, mut queue) = mpsc::channel::<Outbound>(WRITE_QUEUE);
    let (close_tx, mut close_rx) = mpsc::channel::<Option<CloseFrame>>(1);

    let writer = tokio::spawn(async move {
        loop {
            tokio::select! {
                // 读任务要求关闭（收到 Binary 帧或 webview 已不在）。
                frame = close_rx.recv() => {
                    let _ = write.send(Message::Close(frame.flatten())).await;
                    break;
                }
                next = queue.recv() => match next {
                    Some(Outbound::Frame(text)) => {
                        if write.send(Message::Text(text.into())).await.is_err() {
                            break;
                        }
                    }
                    Some(Outbound::Close) | None => {
                        let frame = CloseFrame { code: CloseCode::Normal, reason: "".into() };
                        let _ = write.send(Message::Close(Some(frame))).await;
                        break;
                    }
                },
            }
        }
    });

    let finished = Arc::new(std::sync::atomic::AtomicBool::new(false));
    let done = finished.clone();
    let reader = tokio::spawn(async move {
        let mut closed = (None, String::new());
        while let Some(message) = read.next().await {
            match message {
                Ok(Message::Text(text)) => {
                    if sink
                        .send(BridgeEvent::Frame {
                            data: text.to_string(),
                        })
                        .is_err()
                    {
                        let _ = close_tx.send(None).await;
                        closed = (None, "webview is gone".into());
                        break;
                    }
                }
                Ok(Message::Binary(_)) => {
                    // Binary 帧不属于协议。
                    let frame = CloseFrame {
                        code: CloseCode::from(UNSUPPORTED_DATA),
                        reason: "binary frames are not supported".into(),
                    };
                    let _ = close_tx.send(Some(frame)).await;
                    closed = (
                        Some(UNSUPPORTED_DATA),
                        "binary frames are not supported".into(),
                    );
                    break;
                }
                Ok(Message::Close(frame)) => {
                    closed = frame.map_or((None, String::new()), |frame| {
                        (Some(u16::from(frame.code)), frame.reason.to_string())
                    });
                    break;
                }
                Ok(_) => {} // Ping/Pong 由 tungstenite 处理
                Err(error) => {
                    closed = (None, error.to_string());
                    break;
                }
            }
        }
        done.store(true, std::sync::atomic::Ordering::SeqCst);
        let _ = sink.send(BridgeEvent::Closed {
            code: closed.0,
            reason: closed.1,
        });
    });

    Ok(Connection {
        outbound,
        reader: tokio::sync::Mutex::new(Some(reader)),
        writer,
        finished,
    })
}

impl Connection {
    /// 写一帧文本。返回时帧已交给写任务；队列满时等待。
    pub async fn send(&self, frame: String) -> Result<(), BridgeError> {
        self.outbound
            .send(Outbound::Frame(frame))
            .await
            .map_err(|_| BridgeError::NotConnected)
    }

    /// 发送 1000 Close 帧并等待读任务结束，最长 2 s，超时则直接丢弃连接。幂等。
    pub async fn close(&self) {
        let _ = tokio::time::timeout(CLOSE_WAIT, self.outbound.send(Outbound::Close)).await;
        let Some(mut reader) = self.reader.lock().await.take() else {
            return;
        };
        if tokio::time::timeout(CLOSE_WAIT, &mut reader).await.is_err() {
            reader.abort();
        }
        self.writer.abort();
    }

    /// 读任务已结束（daemon 关闭、读错误或 EOF）。
    pub fn is_finished(&self) -> bool {
        self.finished.load(std::sync::atomic::Ordering::SeqCst)
    }
}
