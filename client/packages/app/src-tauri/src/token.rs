//! Ello 服务 HTTP API 的 Token：读本机服务写的 `run/api.token`，以及通过系统钥匙串保存远端连接的 Token。
//!
//! webview 不能指定任何路径：本机 token 只从 `$ELLO_HOME/run/api.token`（`ELLO_HOME` 未设置时是
//! `~/.ello`）读取；远端 token 只保存在系统钥匙串（macOS Keychain / Windows Credential Manager /
//! Linux Secret Service），不再明文落盘。
//! 读本机 token 不跟随符号链接，Unix 下使用 `O_NOFOLLOW | O_NONBLOCK` 打开并检查父目录符号链接，
//! 内存中的敏感字符串使用 `zeroize` 擦除。

use std::fs;
use std::io::Read;
use std::path::{Path, PathBuf};

use serde::Serialize;
use tauri::{AppHandle, Manager};
use zeroize::Zeroizing;

/// token 的上限；`ello serve` 生成的是 43 个字符的 URL-safe base64。
const MAX_TOKEN_BYTES: u64 = 4096;
const KEYRING_SERVICE: &str = "dev.ello.app";
const KEYRING_REMOTE_USER: &str = "remote-token";

/// 命令失败；序列化为 `{ message }` 返回给 webview。
#[derive(Debug, Serialize, PartialEq)]
pub struct TokenError {
    pub(crate) message: String,
}

impl TokenError {
    fn new(message: impl Into<String>) -> Self {
        Self {
            message: message.into(),
        }
    }
}

/// 远端 token 存储抽象：生产环境使用系统钥匙串，单元测试使用内存实现。
pub trait SecretStore {
    fn load(&self) -> Result<Option<String>, TokenError>;
    fn save(&self, token: &str) -> Result<(), TokenError>;
    fn clear(&self) -> Result<(), TokenError>;
}

struct KeyringStore {
    service: &'static str,
    user: &'static str,
}

impl KeyringStore {
    const REMOTE: Self = Self {
        service: KEYRING_SERVICE,
        user: KEYRING_REMOTE_USER,
    };

    fn entry(&self) -> Result<keyring::Entry, TokenError> {
        keyring::Entry::new(self.service, self.user)
            .map_err(|error| TokenError::new(format!("无法访问系统钥匙串：{error}")))
    }
}

impl SecretStore for KeyringStore {
    fn load(&self) -> Result<Option<String>, TokenError> {
        let entry = self.entry()?;
        match entry.get_password() {
            Ok(raw) => {
                let raw = Zeroizing::new(raw);
                Ok(validate_token(&raw).ok().map(|token| (*token).clone()))
            }
            Err(keyring::Error::NoEntry) => Ok(None),
            Err(error) => Err(TokenError::new(format!("无法读取系统钥匙串：{error}"))),
        }
    }

    fn save(&self, token: &str) -> Result<(), TokenError> {
        let valid = validate_token(token)?;
        let entry = self.entry()?;
        entry
            .set_password(&valid)
            .map_err(|error| TokenError::new(format!("无法保存 token 到系统钥匙串：{error}")))
    }

    fn clear(&self) -> Result<(), TokenError> {
        let entry = self.entry()?;
        match entry.delete_credential() {
            Ok(()) | Err(keyring::Error::NoEntry) => Ok(()),
            Err(error) => Err(TokenError::new(format!("无法清除系统钥匙串中的 token：{error}"))),
        }
    }
}

/// 校验并修剪 token；返回带自动擦除的 `Zeroizing<String>`。
pub fn validate_token(token: &str) -> Result<Zeroizing<String>, TokenError> {
    let trimmed = token.trim();
    if trimmed.is_empty()
        || trimmed.len() as u64 > MAX_TOKEN_BYTES
        || trimmed.contains(['\n', '\r'])
    {
        return Err(TokenError::new("token 不合法"));
    }
    Ok(Zeroizing::new(trimmed.to_string()))
}

/// 本机服务的 Token 文件路径：`ELLO_HOME` 有值时用它，否则是 home 下的 `.ello`。
pub fn local_token_path(ello_home: Option<&str>, home: Option<&Path>) -> Option<PathBuf> {
    let root = match ello_home.filter(|value| !value.is_empty()) {
        Some(value) => PathBuf::from(value),
        None => home?.join(".ello"),
    };
    Some(root.join("run").join("api.token"))
}

/// 打开 token 文件时拒绝的情况。
#[derive(Debug, PartialEq)]
pub enum Refusal {
    /// 文件不存在。
    Missing,
    /// 路径或直接父目录是符号链接：不跟随。
    Symlink,
    /// 不是普通文件，或者打开前后不是同一个文件。
    NotFile,
    /// 超过上限、为空或不是 UTF-8。
    Invalid,
    /// 其他读取错误。
    Unreadable,
}

/// 读本机 token 文件，不跟随符号链接：
/// 1. 检查直接父目录与目标路径本身是否为符号链接；
/// 2. Unix 下以 `O_NOFOLLOW | O_NONBLOCK` 打开，防止 TOCTOU 替换与 FIFO 阻塞；
/// 3. 打开后通过 `fstat` 确认仍是同一普通文件；
/// 4. 读取后立即用 `Zeroizing` 管理缓冲，避免明文残留在堆内存。
pub fn read_token_file(path: &Path) -> Result<String, Refusal> {
    if let Some(parent) = path.parent() {
        match fs::symlink_metadata(parent) {
            Ok(meta) if meta.file_type().is_symlink() => return Err(Refusal::Symlink),
            Ok(meta) if !meta.is_dir() => return Err(Refusal::NotFile),
            Err(error) if error.kind() == std::io::ErrorKind::NotFound => {
                return Err(Refusal::Missing);
            }
            Err(_) => return Err(Refusal::Unreadable),
            Ok(_) => {}
        }
    }

    let before = match fs::symlink_metadata(path) {
        Ok(metadata) => metadata,
        Err(error) if error.kind() == std::io::ErrorKind::NotFound => return Err(Refusal::Missing),
        Err(_) => return Err(Refusal::Unreadable),
    };
    if before.file_type().is_symlink() {
        return Err(Refusal::Symlink);
    }
    if !before.is_file() {
        return Err(Refusal::NotFile);
    }

    let mut file = open_no_follow(path)?;
    let opened = file.metadata().map_err(|_| Refusal::Unreadable)?;
    if !opened.is_file() || !same_file(&before, &opened) {
        return Err(Refusal::NotFile);
    }
    if opened.len() > MAX_TOKEN_BYTES {
        return Err(Refusal::Invalid);
    }

    let mut text = Zeroizing::new(String::new());
    (&mut file)
        .take(MAX_TOKEN_BYTES + 1)
        .read_to_string(&mut text)
        .map_err(|_| Refusal::Invalid)?;
    let token = text.trim();
    if token.is_empty() || token.len() as u64 > MAX_TOKEN_BYTES {
        return Err(Refusal::Invalid);
    }
    Ok(token.to_string())
}

#[cfg(unix)]
fn open_no_follow(path: &Path) -> Result<fs::File, Refusal> {
    use std::os::unix::fs::OpenOptionsExt;
    let mut options = fs::OpenOptions::new();
    options
        .read(true)
        .custom_flags(libc::O_NOFOLLOW | libc::O_NONBLOCK);
    options.open(path).map_err(|error| {
        if error.raw_os_error() == Some(libc::ELOOP) {
            Refusal::Symlink
        } else if error.kind() == std::io::ErrorKind::NotFound {
            Refusal::Missing
        } else {
            Refusal::Unreadable
        }
    })
}

#[cfg(not(unix))]
fn open_no_follow(path: &Path) -> Result<fs::File, Refusal> {
    fs::File::open(path).map_err(|error| {
        if error.kind() == std::io::ErrorKind::NotFound {
            Refusal::Missing
        } else {
            Refusal::Unreadable
        }
    })
}

#[cfg(unix)]
fn same_file(a: &fs::Metadata, b: &fs::Metadata) -> bool {
    use std::os::unix::fs::MetadataExt;
    a.dev() == b.dev() && a.ino() == b.ino()
}

#[cfg(not(unix))]
fn same_file(_: &fs::Metadata, _: &fs::Metadata) -> bool {
    true
}

/// 读本机服务的 Token：拒绝的原因都报给界面，错误只带路径。
pub fn read_local_token(path: &Path) -> Result<String, TokenError> {
    read_token_file(path).map_err(|refusal| {
        let shown = path.display();
        TokenError::new(match refusal {
            Refusal::Missing | Refusal::Unreadable => format!("读不到 {shown}"),
            Refusal::Symlink => format!("{shown} 是符号链接，不读取"),
            Refusal::NotFile => format!("{shown} 不是 token 文件"),
            Refusal::Invalid => format!("{shown} 不是有效的 token"),
        })
    })
}

/// 解析本机服务 Token 路径并读取内容（返回带自动擦除的 `Zeroizing<String>`）。
pub(crate) fn resolve_local_token(app: &AppHandle) -> Result<Zeroizing<String>, TokenError> {
    let ello_home = std::env::var("ELLO_HOME").ok();
    let home = app.path().home_dir().ok();
    let path = local_token_path(ello_home.as_deref(), home.as_deref())
        .ok_or_else(|| TokenError::new("找不到用户目录"))?;
    read_local_token(&path).map(Zeroizing::new)
}

/// 从系统钥匙串读取远端 token（返回带自动擦除的 `Zeroizing<String>`）。
pub(crate) fn load_remote_token_secret() -> Result<Option<Zeroizing<String>>, TokenError> {
    KeyringStore::REMOTE.load().map(|opt| opt.map(Zeroizing::new))
}

/// 读本机服务的 Token（异步命令，阻塞 I/O 放进 `spawn_blocking`）。
#[tauri::command]
pub async fn local_token(app: AppHandle) -> Result<String, TokenError> {
    tokio::task::spawn_blocking(move || resolve_local_token(&app).map(|z| (*z).clone()))
        .await
        .map_err(|error| TokenError::new(format!("读取本机 token 失败：{error}")))?
}

/// 从系统钥匙串读保存的远端 token；没有保存过时返回 None。
#[tauri::command]
pub async fn remote_token_load() -> Result<Option<String>, TokenError> {
    tokio::task::spawn_blocking(|| KeyringStore::REMOTE.load())
        .await
        .map_err(|error| TokenError::new(format!("读取远端 token 失败：{error}")))?
}

/// 将远端 token 写入系统钥匙串。
#[tauri::command]
pub async fn remote_token_save(token: String) -> Result<(), TokenError> {
    let token = Zeroizing::new(token);
    tokio::task::spawn_blocking(move || KeyringStore::REMOTE.save(&token))
        .await
        .map_err(|error| TokenError::new(format!("保存远端 token 失败：{error}")))?
}

/// 从系统钥匙串清除远端 token。
#[tauri::command]
pub async fn remote_token_clear() -> Result<(), TokenError> {
    tokio::task::spawn_blocking(|| KeyringStore::REMOTE.clear())
        .await
        .map_err(|error| TokenError::new(format!("清除远端 token 失败：{error}")))?
}

#[cfg(test)]
mod tests {
    use std::sync::Mutex;

    use super::*;

    fn temp_dir(name: &str) -> PathBuf {
        let dir = std::env::temp_dir().join(format!("ello-app-token-{name}-{}", std::process::id()));
        let _ = fs::remove_dir_all(&dir);
        fs::create_dir_all(&dir).unwrap();
        dir
    }

    #[derive(Default)]
    struct MemoryStore {
        secret: Mutex<Option<Zeroizing<String>>>,
    }

    impl SecretStore for MemoryStore {
        fn load(&self) -> Result<Option<String>, TokenError> {
            let guard = self.secret.lock().unwrap();
            Ok(guard.as_ref().map(|s| (**s).clone()))
        }

        fn save(&self, token: &str) -> Result<(), TokenError> {
            let valid = validate_token(token)?;
            let mut guard = self.secret.lock().unwrap();
            *guard = Some(valid);
            Ok(())
        }

        fn clear(&self) -> Result<(), TokenError> {
            let mut guard = self.secret.lock().unwrap();
            *guard = None;
            Ok(())
        }
    }

    #[test]
    fn local_path_prefers_ello_home() {
        let home = Path::new("/Users/someone");
        assert_eq!(
            local_token_path(Some("/srv/ello"), Some(home)),
            Some(PathBuf::from("/srv/ello/run/api.token"))
        );
        assert_eq!(
            local_token_path(None, Some(home)),
            Some(PathBuf::from("/Users/someone/.ello/run/api.token"))
        );
        assert_eq!(
            local_token_path(Some(""), Some(home)),
            Some(PathBuf::from("/Users/someone/.ello/run/api.token"))
        );
        assert_eq!(local_token_path(None, None), None);
    }

    #[test]
    fn local_read_trims_and_rejects_missing_empty_or_oversized() {
        let dir = temp_dir("read");
        let path = dir.join("api.token");
        assert!(read_local_token(&path).is_err());
        fs::write(&path, "  \n").unwrap();
        assert!(read_local_token(&path).is_err());
        fs::write(&path, "abc123\n").unwrap();
        assert_eq!(read_local_token(&path), Ok("abc123".to_string()));
        fs::write(&path, vec![b'a'; 5000]).unwrap();
        assert!(read_local_token(&path).is_err());
        fs::write(&path, [0xff, 0xfe]).unwrap();
        assert!(read_local_token(&path).is_err());
        fs::remove_dir_all(dir).unwrap();
    }

    #[cfg(unix)]
    #[test]
    fn local_read_does_not_follow_a_symlink_or_symlinked_parent() {
        let dir = temp_dir("local-symlink");
        let elsewhere = dir.join("elsewhere");
        fs::write(&elsewhere, "someone-elses-secret").unwrap();
        let path = dir.join("api.token");
        std::os::unix::fs::symlink(&elsewhere, &path).unwrap();
        let error = read_local_token(&path).unwrap_err();
        assert!(error.message.contains("符号链接"));
        assert!(!error.message.contains("someone-elses-secret"));

        // 目录或别的非普通文件也拒绝。
        fs::remove_file(&path).unwrap();
        fs::create_dir(&path).unwrap();
        assert!(read_local_token(&path).is_err());
        fs::remove_dir(&path).unwrap();

        // 父目录是符号链接也拒绝。
        let real_run = dir.join("real-run");
        fs::create_dir(&real_run).unwrap();
        fs::write(real_run.join("api.token"), "secret").unwrap();
        let linked_run = dir.join("run");
        std::os::unix::fs::symlink(&real_run, &linked_run).unwrap();
        let parent_err = read_local_token(&linked_run.join("api.token")).unwrap_err();
        assert!(parent_err.message.contains("符号链接"));

        fs::remove_dir_all(dir).unwrap();
    }

    #[test]
    fn secret_store_validates_roundtrips_and_clears() {
        let store = MemoryStore::default();
        assert_eq!(store.load().unwrap(), None);
        store.save(" secret-token ").unwrap();
        assert_eq!(store.load().unwrap(), Some("secret-token".to_string()));
        assert!(store.save("").is_err());
        assert!(store.save("a\nb").is_err());
        assert!(store.save(&"a".repeat(5000)).is_err());
        store.clear().unwrap();
        store.clear().unwrap();
        assert_eq!(store.load().unwrap(), None);
    }

    #[test]
    fn spawn_blocking_runs_token_validation_and_file_read() {
        let rt = tokio::runtime::Builder::new_current_thread()
            .enable_all()
            .build()
            .unwrap();
        let dir = temp_dir("async-read");
        let path = dir.join("api.token");
        fs::write(&path, "async-tok\n").unwrap();
        let path_clone = path.clone();
        let result = rt.block_on(async move {
            tokio::task::spawn_blocking(move || read_local_token(&path_clone))
                .await
                .unwrap()
        });
        assert_eq!(result, Ok("async-tok".to_string()));
        fs::remove_dir_all(dir).unwrap();
    }
}
