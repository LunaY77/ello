//! 与真实 daemon 的集成测试：`ELLO_BRIDGE_CLI` 指向 `ello` 命令（例如 `client/packages/tui/dist/cli.js`
//! 的包装脚本）时运行，否则跳过。临时 ELLO_HOME 在 /tmp 下（socket 路径不超过 103 字节），不调用模型。

use std::path::PathBuf;
use std::process::Command;
use std::sync::Arc;
use std::time::Duration;

use ello_bridge::{
    connect_socket, open, BridgeError, BridgeEvent, DaemonPaths, EventSink, Launcher, SinkClosed,
};
use tokio::sync::mpsc;

struct Collect(mpsc::UnboundedSender<BridgeEvent>);

impl EventSink for Collect {
    fn send(&self, event: BridgeEvent) -> Result<(), SinkClosed> {
        self.0.send(event).map_err(|_| SinkClosed)
    }
}

async fn next(events: &mut mpsc::UnboundedReceiver<BridgeEvent>) -> BridgeEvent {
    tokio::time::timeout(Duration::from_secs(20), events.recv())
        .await
        .expect("event in time")
        .expect("sink open")
}

/// 发送握手，返回 daemon_id。
async fn handshake(
    paths: &DaemonPaths,
    launcher: &Launcher,
) -> (
    String,
    mpsc::UnboundedReceiver<BridgeEvent>,
    ello_bridge::Connection,
) {
    let stream = connect_socket(paths, true, launcher)
        .await
        .expect("connect with start");
    let (events, mut received) = mpsc::unbounded_channel();
    let connection = open(stream, Arc::new(Collect(events))).await.unwrap();
    connection
        .send(
            r#"{"jsonrpc":"2.0","id":1,"method":"handshake","params":{"protocol_version":1}}"#
                .into(),
        )
        .await
        .unwrap();
    let BridgeEvent::Frame { data } = next(&mut received).await else {
        panic!("expected the handshake response")
    };
    let response: serde_json::Value = serde_json::from_str(&data).unwrap();
    let id = response["result"]["daemon_id"]
        .as_str()
        .expect("daemon_id")
        .to_string();
    (id, received, connection)
}

#[tokio::test]
async fn a_real_daemon_is_started_reached_stopped_and_restarted() {
    let Some(cli) = std::env::var_os("ELLO_BRIDGE_CLI").map(PathBuf::from) else {
        eprintln!("skipped: set ELLO_BRIDGE_CLI to an `ello` command");
        return;
    };
    let home = tempfile::Builder::new()
        .prefix("ello-bridge-")
        .tempdir_in("/tmp")
        .unwrap();
    let paths = DaemonPaths {
        ello_home: home.path().to_path_buf(),
        socket: home.path().join("run").join("daemon.sock"),
    };
    let launcher = Launcher {
        program: cli.clone(),
        timeout: Duration::from_secs(60),
    };

    let (first, mut received, _connection) = handshake(&paths, &launcher).await;
    let stopped = Command::new(&cli)
        .args(["daemon", "stop"])
        .env("ELLO_HOME", home.path())
        .status()
        .unwrap();
    assert!(stopped.success());
    assert!(matches!(
        next(&mut received).await,
        BridgeEvent::Closed { .. }
    ));

    let again = connect_socket(&paths, false, &launcher).await;
    assert_eq!(again.err(), Some(BridgeError::DaemonNotRunning));

    let (second, _, connection) = handshake(&paths, &launcher).await;
    assert_ne!(first, second, "a restarted daemon has a new daemon_id");
    connection.close().await;
    let _ = Command::new(&cli)
        .args(["daemon", "stop", "--force"])
        .env("ELLO_HOME", home.path())
        .status();
}
