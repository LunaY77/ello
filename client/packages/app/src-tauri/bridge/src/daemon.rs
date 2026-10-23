use std::env;
use std::io::ErrorKind;
use std::path::{Path, PathBuf};
use std::process::Stdio;
use std::time::Duration;

use tokio::io::AsyncReadExt;
use tokio::net::UnixStream;
use tokio::process::Command;

use crate::BridgeError;

/// 启动器自身约 20 s 上限加一次探测；开发检出首次 `uv run` 可能更久。
pub const START_TIMEOUT: Duration = Duration::from_secs(30);
const STDERR_LINES: usize = 20;

/// 本机 daemon 的位置：`ELLO_HOME`（缺省 `~/.ello`）与 `<ELLO_HOME>/run/daemon.sock`。
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct DaemonPaths {
    pub ello_home: PathBuf,
    pub socket: PathBuf,
}

/// 按 `ELLO_HOME` 环境变量（缺省 `~/.ello`）得到 socket 路径。
pub fn resolve_paths() -> Result<DaemonPaths, BridgeError> {
    let home = match env::var_os("ELLO_HOME").filter(|value| !value.is_empty()) {
        Some(home) => PathBuf::from(home),
        None => {
            let user = env::var_os("HOME").ok_or_else(|| BridgeError::Config {
                message: "HOME is not set".into(),
            })?;
            PathBuf::from(user).join(".ello")
        }
    };
    let ello_home = home.canonicalize().unwrap_or(home);
    let socket = ello_home.join("run").join("daemon.sock");
    Ok(DaemonPaths { ello_home, socket })
}

/// 拉起本机 daemon 的命令：`<program> daemon start`，`ello` 从 PATH 查找。
#[derive(Debug, Clone)]
pub struct Launcher {
    /// 缺省为环境变量 `ELLO_CLI`，没有时为 `ello`。
    pub program: PathBuf,
    pub timeout: Duration,
}

impl Default for Launcher {
    fn default() -> Self {
        let program = env::var_os("ELLO_CLI")
            .filter(|value| !value.is_empty())
            .map(PathBuf::from);
        Self {
            program: program.unwrap_or_else(|| PathBuf::from("ello")),
            timeout: START_TIMEOUT,
        }
    }
}

impl Launcher {
    /// 执行 `ello daemon start` 并等它退出；它的语义（幂等、失败时退出 1 且 stderr 为根因、并发安全）
    /// 由 Launcher 提供，这里不实现锁或健康探测。超时时结束它启动的那个进程。
    pub async fn start(&self, paths: &DaemonPaths) -> Result<(), BridgeError> {
        let mut child = Command::new(&self.program)
            .args(["daemon", "start"])
            .env("ELLO_HOME", &paths.ello_home)
            .stdin(Stdio::null())
            .stdout(Stdio::null())
            .stderr(Stdio::piped())
            .kill_on_drop(true)
            .spawn()
            .map_err(|error| match error.kind() {
                ErrorKind::NotFound => BridgeError::DaemonUnavailable {
                    message: format!(
                        "找不到 {} 命令，请先安装 Ello 或设置 ELLO_CLI",
                        self.program.display()
                    ),
                },
                _ => BridgeError::DaemonUnavailable {
                    message: error.to_string(),
                },
            })?;
        let mut stderr = child.stderr.take();
        let mut captured = Vec::new();
        let result = tokio::time::timeout(self.timeout, async {
            if let Some(pipe) = stderr.as_mut() {
                let _ = pipe.read_to_end(&mut captured).await;
            }
            child.wait().await
        })
        .await;
        match result {
            Err(_) => {
                let _ = child.kill().await;
                Err(BridgeError::DaemonUnavailable {
                    message: format!("启动本机服务超时（{} s）", self.timeout.as_secs()),
                })
            }
            Ok(Err(error)) => Err(BridgeError::DaemonUnavailable {
                message: error.to_string(),
            }),
            Ok(Ok(status)) if status.success() => Ok(()),
            Ok(Ok(status)) => Err(BridgeError::DaemonUnavailable {
                message: tail(&captured, status.code()),
            }),
        }
    }
}

/// stderr 的最后 20 行；没有输出时给出退出码。
fn tail(stderr: &[u8], code: Option<i32>) -> String {
    let text = String::from_utf8_lossy(stderr);
    let lines: Vec<&str> = text
        .lines()
        .filter(|line| !line.trim().is_empty())
        .collect();
    if lines.is_empty() {
        return format!(
            "ello daemon start exited with {}",
            code.map_or("a signal".to_string(), |code| code.to_string())
        );
    }
    lines[lines.len().saturating_sub(STDERR_LINES)..].join("\n")
}

/// socket 可连接时直接返回；否则 `start` 为 true 时执行 `ello daemon start` 再连接，为 false 时返回
/// `DaemonNotRunning`（自动重连不拉起用户刚停止的 daemon）。
pub async fn connect_socket(
    paths: &DaemonPaths,
    start: bool,
    launcher: &Launcher,
) -> Result<UnixStream, BridgeError> {
    match try_connect(&paths.socket).await {
        Ok(stream) => return Ok(stream),
        Err(Missing::No(error)) => return Err(error),
        Err(Missing::Yes) if !start => return Err(BridgeError::DaemonNotRunning),
        Err(Missing::Yes) => {}
    }
    launcher.start(paths).await?;
    match try_connect(&paths.socket).await {
        Ok(stream) => Ok(stream),
        Err(Missing::Yes) => Err(BridgeError::DaemonUnavailable {
            message: format!(
                "ello daemon start succeeded but {} is not accepting connections",
                paths.socket.display()
            ),
        }),
        Err(Missing::No(error)) => Err(error),
    }
}

enum Missing {
    /// socket 不存在或拒绝连接：daemon 没有在运行。
    Yes,
    No(BridgeError),
}

async fn try_connect(socket: &Path) -> Result<UnixStream, Missing> {
    match UnixStream::connect(socket).await {
        Ok(stream) => Ok(stream),
        Err(error)
            if matches!(
                error.kind(),
                ErrorKind::NotFound | ErrorKind::ConnectionRefused
            ) =>
        {
            Err(Missing::Yes)
        }
        Err(error) => Err(Missing::No(BridgeError::ConnectFailed {
            message: error.to_string(),
        })),
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn tail_keeps_the_last_twenty_non_empty_lines() {
        let text: String = (1..=30).map(|n| format!("line {n}\n\n")).collect();
        let kept = tail(text.as_bytes(), Some(1));
        assert_eq!(kept.lines().count(), 20);
        assert!(kept.starts_with("line 11"));
        assert_eq!(tail(b"", Some(1)), "ello daemon start exited with 1");
    }
}
