//! ello-bridge 的集成测试：测试内起一个 Unix socket 上的 WebSocket 服务端充当 daemon。

use std::os::unix::fs::PermissionsExt;
use std::path::{Path, PathBuf};
use std::sync::Arc;
use std::time::Duration;

use ello_bridge::{
    connect_socket, open, BridgeError, BridgeEvent, DaemonPaths, EventSink, Launcher, SinkClosed,
    MAX_FRAME_BYTES,
};
use futures_util::{SinkExt, StreamExt};
use tokio::net::UnixListener;
use tokio::sync::mpsc;
use tokio_tungstenite::tungstenite::protocol::frame::coding::CloseCode;
use tokio_tungstenite::tungstenite::protocol::{CloseFrame, WebSocketConfig};
use tokio_tungstenite::tungstenite::Message;

/// 把事件交给测试的 channel；`closed` 为 true 时模拟 webview 已不在。
struct Collect {
    events: mpsc::UnboundedSender<BridgeEvent>,
    gone: bool,
}

impl EventSink for Collect {
    fn send(&self, event: BridgeEvent) -> Result<(), SinkClosed> {
        if self.gone && matches!(event, BridgeEvent::Frame { .. }) {
            return Err(SinkClosed);
        }
        self.events.send(event).map_err(|_| SinkClosed)
    }
}

fn sink(gone: bool) -> (Arc<dyn EventSink>, mpsc::UnboundedReceiver<BridgeEvent>) {
    let (events, received) = mpsc::unbounded_channel();
    (Arc::new(Collect { events, gone }), received)
}

fn paths(dir: &Path) -> DaemonPaths {
    std::fs::create_dir_all(dir.join("run")).unwrap();
    DaemonPaths {
        ello_home: dir.to_path_buf(),
        socket: dir.join("run").join("daemon.sock"),
    }
}

/// 一个回显服务端：文本帧原样返回；收到 "binary" 时回一帧 Binary；收到 "bye" 时以 1001 关闭。
fn serve_echo(socket: &Path) -> tokio::task::JoinHandle<Vec<String>> {
    let listener = UnixListener::bind(socket).unwrap();
    tokio::spawn(async move {
        let (stream, _) = listener.accept().await.unwrap();
        let config = WebSocketConfig::default()
            .max_message_size(Some(MAX_FRAME_BYTES))
            .max_frame_size(Some(MAX_FRAME_BYTES));
        let mut ws = tokio_tungstenite::accept_async_with_config(stream, Some(config))
            .await
            .unwrap();
        let mut seen = Vec::new();
        while let Some(Ok(message)) = ws.next().await {
            match message {
                Message::Text(text) if text.as_str() == "binary" => {
                    let _ = ws.send(Message::Binary(vec![1, 2, 3].into())).await;
                }
                Message::Text(text) if text.as_str() == "bye" => {
                    let _ = ws
                        .close(Some(CloseFrame {
                            code: CloseCode::Away,
                            reason: "shutting down".into(),
                        }))
                        .await;
                }
                Message::Text(text) => {
                    seen.push(text.to_string());
                    if ws.send(Message::Text(text)).await.is_err() {
                        break;
                    }
                }
                Message::Close(_) => break,
                _ => {}
            }
        }
        seen
    })
}

async fn next(events: &mut mpsc::UnboundedReceiver<BridgeEvent>) -> BridgeEvent {
    tokio::time::timeout(Duration::from_secs(10), events.recv())
        .await
        .expect("event in time")
        .expect("sink open")
}

fn launcher(program: &Path, timeout: Duration) -> Launcher {
    Launcher {
        program: program.to_path_buf(),
        timeout,
    }
}

fn script(dir: &Path, name: &str, body: &str) -> PathBuf {
    let path = dir.join(name);
    std::fs::write(&path, format!("#!/bin/sh\n{body}\n")).unwrap();
    std::fs::set_permissions(&path, std::fs::Permissions::from_mode(0o755)).unwrap();
    path
}

#[tokio::test]
async fn text_frames_round_trip_in_order() {
    let dir = tempfile::tempdir().unwrap();
    let paths = paths(dir.path());
    let server = serve_echo(&paths.socket);
    let stream = connect_socket(&paths, false, &Launcher::default())
        .await
        .unwrap();
    let (events, mut received) = sink(false);
    let connection = open(stream, events).await.unwrap();
    for n in 0..20 {
        connection.send(format!("{{\"n\":{n}}}")).await.unwrap();
    }
    for n in 0..20 {
        assert_eq!(
            next(&mut received).await,
            BridgeEvent::Frame {
                data: format!("{{\"n\":{n}}}")
            }
        );
    }
    connection.close().await;
    assert!(matches!(
        next(&mut received).await,
        BridgeEvent::Closed { .. }
    ));
    assert_eq!(server.await.unwrap().len(), 20);
}

#[tokio::test]
async fn a_large_frame_passes_whole() {
    let dir = tempfile::tempdir().unwrap();
    let paths = paths(dir.path());
    let _server = serve_echo(&paths.socket);
    let stream = connect_socket(&paths, false, &Launcher::default())
        .await
        .unwrap();
    let (events, mut received) = sink(false);
    let connection = open(stream, events).await.unwrap();
    let big = "x".repeat(20 * 1024 * 1024);
    connection.send(big.clone()).await.unwrap();
    match next(&mut received).await {
        BridgeEvent::Frame { data } => assert_eq!(data.len(), big.len()),
        other => panic!("expected a frame, got {other:?}"),
    }
    connection.close().await;
}

#[tokio::test]
async fn a_binary_frame_closes_with_1003() {
    let dir = tempfile::tempdir().unwrap();
    let paths = paths(dir.path());
    let _server = serve_echo(&paths.socket);
    let stream = connect_socket(&paths, false, &Launcher::default())
        .await
        .unwrap();
    let (events, mut received) = sink(false);
    let connection = open(stream, events).await.unwrap();
    connection.send("binary".into()).await.unwrap();
    assert_eq!(
        next(&mut received).await,
        BridgeEvent::Closed {
            code: Some(1003),
            reason: "binary frames are not supported".into()
        }
    );
    assert!(connection.is_finished());
    assert_eq!(
        connection.send("after".into()).await,
        Err(BridgeError::NotConnected)
    );
}

#[tokio::test]
async fn the_server_closing_produces_exactly_one_closed_event() {
    let dir = tempfile::tempdir().unwrap();
    let paths = paths(dir.path());
    let _server = serve_echo(&paths.socket);
    let stream = connect_socket(&paths, false, &Launcher::default())
        .await
        .unwrap();
    let (events, mut received) = sink(false);
    let connection = open(stream, events).await.unwrap();
    connection.send("bye".into()).await.unwrap();
    assert_eq!(
        next(&mut received).await,
        BridgeEvent::Closed {
            code: Some(1001),
            reason: "shutting down".into()
        }
    );
    connection.close().await;
    connection.close().await;
    assert!(
        tokio::time::timeout(Duration::from_millis(300), received.recv())
            .await
            .map_or(true, |event| event.is_none())
    );
}

#[tokio::test]
async fn a_gone_webview_closes_the_connection() {
    let dir = tempfile::tempdir().unwrap();
    let paths = paths(dir.path());
    let server = serve_echo(&paths.socket);
    let stream = connect_socket(&paths, false, &Launcher::default())
        .await
        .unwrap();
    let (events, mut received) = sink(true);
    let connection = open(stream, events).await.unwrap();
    connection.send("hello".into()).await.unwrap();
    assert!(matches!(
        next(&mut received).await,
        BridgeEvent::Closed { .. }
    ));
    // 服务端随之结束：连接已关闭，没有遗留。
    tokio::time::timeout(Duration::from_secs(5), server)
        .await
        .unwrap()
        .unwrap();
}

#[tokio::test]
async fn a_missing_socket_is_daemon_not_running_without_start() {
    let dir = tempfile::tempdir().unwrap();
    let paths = paths(dir.path());
    let missing = dir.path().join("no-such-ello");
    let result = connect_socket(&paths, false, &launcher(&missing, Duration::from_secs(1))).await;
    assert_eq!(result.err(), Some(BridgeError::DaemonNotRunning));
}

#[tokio::test]
async fn a_missing_ello_command_is_daemon_unavailable() {
    let dir = tempfile::tempdir().unwrap();
    let paths = paths(dir.path());
    let missing = dir.path().join("no-such-ello");
    match connect_socket(&paths, true, &launcher(&missing, Duration::from_secs(1))).await {
        Err(BridgeError::DaemonUnavailable { message }) => {
            assert!(message.contains("找不到"), "{message}")
        }
        other => panic!("expected DaemonUnavailable, got {:?}", other.map(|_| ())),
    }
}

#[tokio::test]
async fn a_failing_start_reports_its_stderr() {
    let dir = tempfile::tempdir().unwrap();
    let paths = paths(dir.path());
    let ello = script(
        dir.path(),
        "ello",
        "echo 'config.toml: invalid model profile' >&2\nexit 1",
    );
    match connect_socket(&paths, true, &launcher(&ello, Duration::from_secs(5))).await {
        Err(BridgeError::DaemonUnavailable { message }) => {
            assert_eq!(message, "config.toml: invalid model profile")
        }
        other => panic!("expected DaemonUnavailable, got {:?}", other.map(|_| ())),
    }
}

#[tokio::test]
async fn a_slow_start_times_out_and_is_killed() {
    let dir = tempfile::tempdir().unwrap();
    let paths = paths(dir.path());
    let marker = dir.path().join("still-running");
    let ello = script(
        dir.path(),
        "ello",
        &format!("sleep 3\ntouch {}", marker.display()),
    );
    match connect_socket(&paths, true, &launcher(&ello, Duration::from_millis(300))).await {
        Err(BridgeError::DaemonUnavailable { message }) => {
            assert!(message.contains("超时"), "{message}")
        }
        other => panic!("expected a timeout, got {:?}", other.map(|_| ())),
    }
    tokio::time::sleep(Duration::from_secs(4)).await;
    assert!(
        !marker.exists(),
        "the start command kept running after the timeout"
    );
}

#[tokio::test]
async fn start_runs_the_launcher_then_connects() {
    let dir = tempfile::tempdir().unwrap();
    let paths = paths(dir.path());
    // 假的 `ello daemon start`：检查参数与 ELLO_HOME，留下标记后稍等再退出；测试看到标记就开始监听，
    // 因此它退出时 socket 已可连接（与真实启动器“返回时 daemon 已就绪”的契约相同）。
    let marker = dir.path().join("started");
    let ello = script(
        dir.path(),
        "ello",
        &format!(
            "[ \"$1 $2\" = \"daemon start\" ] && [ \"$ELLO_HOME\" = \"{}\" ] || exit 3\ntouch {}\nsleep 0.5",
            paths.ello_home.display(),
            marker.display()
        ),
    );
    let socket = paths.socket.clone();
    let server = tokio::spawn(async move {
        while !marker.exists() {
            tokio::time::sleep(Duration::from_millis(10)).await;
        }
        serve_echo(&socket).await.unwrap()
    });
    let stream = connect_socket(&paths, true, &launcher(&ello, Duration::from_secs(5)))
        .await
        .unwrap();
    let (events, mut received) = sink(false);
    let connection = open(stream, events).await.unwrap();
    connection.send("ping".into()).await.unwrap();
    assert_eq!(
        next(&mut received).await,
        BridgeEvent::Frame {
            data: "ping".into()
        }
    );
    connection.close().await;
    assert_eq!(
        tokio::time::timeout(Duration::from_secs(5), server)
            .await
            .unwrap()
            .unwrap(),
        vec!["ping".to_string()]
    );
}
