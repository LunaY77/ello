//! 外壳 HTTP API 的 token：读本机外壳写的 `run/api.token`，以及保存远端连接的 token。
//!
//! webview 不能指定任何路径：本机 token 只从 `$ELLO_HOME/run/api.token`（`ELLO_HOME` 未设置时是
//! `~/.ello`）读取；远端 token 只写进 App 数据目录里的一个固定文件，权限 0600。

use std::fs;
use std::io::Write;
use std::path::{Path, PathBuf};

use serde::Serialize;
use tauri::{AppHandle, Manager};

/// token 文件的上限；`ello serve` 生成的是 43 个字符的 URL-safe base64。
const MAX_TOKEN_BYTES: u64 = 4096;
const REMOTE_TOKEN_FILE: &str = "remote-token";

/// 命令失败；序列化为 `{ message }` 返回给 webview。
#[derive(Debug, Serialize, PartialEq)]
pub struct TokenError {
    message: String,
}

impl TokenError {
    fn new(message: impl Into<String>) -> Self {
        Self {
            message: message.into(),
        }
    }
}

/// 本机外壳的 token 文件路径：`ELLO_HOME` 有值时用它，否则是 home 下的 `.ello`。
pub fn local_token_path(ello_home: Option<&str>, home: Option<&Path>) -> Option<PathBuf> {
    let root = match ello_home.filter(|value| !value.is_empty()) {
        Some(value) => PathBuf::from(value),
        None => home?.join(".ello"),
    };
    Some(root.join("run").join("api.token"))
}

/// 读一个 token 文件：去掉首尾空白；不存在、为空、过大或不是 UTF-8 时报错。
pub fn read_token(path: &Path) -> Result<String, TokenError> {
    let metadata = fs::metadata(path)
        .map_err(|_| TokenError::new(format!("读不到 {}", path.display())))?;
    if !metadata.is_file() || metadata.len() > MAX_TOKEN_BYTES {
        return Err(TokenError::new(format!("{} 不是 token 文件", path.display())));
    }
    let text = fs::read_to_string(path)
        .map_err(|_| TokenError::new(format!("读不到 {}", path.display())))?;
    let token = text.trim();
    if token.is_empty() {
        return Err(TokenError::new(format!("{} 是空的", path.display())));
    }
    Ok(token.to_string())
}

/// 写 token 文件：先写同目录的临时文件（0600），再改名覆盖，避免留下半个文件或宽权限的文件。
pub fn write_token(path: &Path, token: &str) -> Result<(), TokenError> {
    let token = token.trim();
    if token.is_empty() || token.len() as u64 > MAX_TOKEN_BYTES || token.contains(['\n', '\r']) {
        return Err(TokenError::new("token 不合法"));
    }
    let dir = path
        .parent()
        .ok_or_else(|| TokenError::new("App 数据目录不可用"))?;
    fs::create_dir_all(dir).map_err(|error| TokenError::new(format!("无法创建数据目录：{error}")))?;
    let temp = dir.join(format!(".{REMOTE_TOKEN_FILE}.tmp"));
    let mut options = fs::OpenOptions::new();
    options.write(true).create(true).truncate(true);
    #[cfg(unix)]
    {
        use std::os::unix::fs::OpenOptionsExt;
        options.mode(0o600);
    }
    let mut file = options
        .open(&temp)
        .map_err(|error| TokenError::new(format!("无法保存 token：{error}")))?;
    #[cfg(unix)]
    {
        use std::os::unix::fs::PermissionsExt;
        // 临时文件已存在时 mode 不生效，显式收紧一次。
        fs::set_permissions(&temp, fs::Permissions::from_mode(0o600))
            .map_err(|error| TokenError::new(format!("无法保存 token：{error}")))?;
    }
    file.write_all(token.as_bytes())
        .and_then(|_| file.sync_all())
        .map_err(|error| TokenError::new(format!("无法保存 token：{error}")))?;
    fs::rename(&temp, path).map_err(|error| TokenError::new(format!("无法保存 token：{error}")))
}

/// 删除 token 文件；本来就没有时也算成功。
pub fn remove_token(path: &Path) -> Result<(), TokenError> {
    match fs::remove_file(path) {
        Ok(()) => Ok(()),
        Err(error) if error.kind() == std::io::ErrorKind::NotFound => Ok(()),
        Err(error) => Err(TokenError::new(format!("无法删除 token：{error}"))),
    }
}

fn remote_token_path(app: &AppHandle) -> Result<PathBuf, TokenError> {
    let dir = app
        .path()
        .app_data_dir()
        .map_err(|_| TokenError::new("App 数据目录不可用"))?;
    Ok(dir.join(REMOTE_TOKEN_FILE))
}

/// 读本机外壳的 token。
#[tauri::command]
pub fn local_token(app: AppHandle) -> Result<String, TokenError> {
    let ello_home = std::env::var("ELLO_HOME").ok();
    let home = app.path().home_dir().ok();
    let path = local_token_path(ello_home.as_deref(), home.as_deref())
        .ok_or_else(|| TokenError::new("找不到用户目录"))?;
    read_token(&path)
}

/// 读保存的远端 token；没有保存过时返回 None。
#[tauri::command]
pub fn remote_token_load(app: AppHandle) -> Result<Option<String>, TokenError> {
    let path = remote_token_path(&app)?;
    if !path.exists() {
        return Ok(None);
    }
    read_token(&path).map(Some)
}

#[tauri::command]
pub fn remote_token_save(app: AppHandle, token: String) -> Result<(), TokenError> {
    write_token(&remote_token_path(&app)?, &token)
}

#[tauri::command]
pub fn remote_token_clear(app: AppHandle) -> Result<(), TokenError> {
    remove_token(&remote_token_path(&app)?)
}

#[cfg(test)]
mod tests {
    use super::*;

    fn temp_dir(name: &str) -> PathBuf {
        let dir = std::env::temp_dir().join(format!("ello-app-token-{name}-{}", std::process::id()));
        let _ = fs::remove_dir_all(&dir);
        fs::create_dir_all(&dir).unwrap();
        dir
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
    fn read_trims_and_rejects_missing_or_empty() {
        let dir = temp_dir("read");
        let path = dir.join("api.token");
        assert!(read_token(&path).is_err());
        fs::write(&path, "  \n").unwrap();
        assert!(read_token(&path).is_err());
        fs::write(&path, "abc123\n").unwrap();
        assert_eq!(read_token(&path), Ok("abc123".to_string()));
        fs::write(&path, vec![b'a'; 5000]).unwrap();
        assert!(read_token(&path).is_err());
        fs::remove_dir_all(dir).unwrap();
    }

    #[test]
    fn write_is_private_and_roundtrips() {
        let dir = temp_dir("write");
        let path = dir.join("nested").join(REMOTE_TOKEN_FILE);
        write_token(&path, " secret-token ").unwrap();
        assert_eq!(read_token(&path), Ok("secret-token".to_string()));
        #[cfg(unix)]
        {
            use std::os::unix::fs::PermissionsExt;
            let mode = fs::metadata(&path).unwrap().permissions().mode() & 0o777;
            assert_eq!(mode, 0o600);
        }
        assert!(write_token(&path, "").is_err());
        assert!(write_token(&path, "a\nb").is_err());
        remove_token(&path).unwrap();
        remove_token(&path).unwrap();
        assert!(!path.exists());
        fs::remove_dir_all(dir).unwrap();
    }
}
