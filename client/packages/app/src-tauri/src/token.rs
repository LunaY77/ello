//! 外壳 HTTP API 的 token：读本机外壳写的 `run/api.token`，以及保存远端连接的 token。
//!
//! webview 不能指定任何路径：本机 token 只从 `$ELLO_HOME/run/api.token`（`ELLO_HOME` 未设置时是
//! `~/.ello`）读取；远端 token 只写进 App 数据目录里的一个固定文件，权限 0600。
//! 读、写、删都不跟随符号链接：读时路径是链接就拒绝，写时目标是链接就拒绝，删时只删链接本身。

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

/// 打开 token 文件时拒绝的情况。
#[derive(Debug, PartialEq)]
pub enum Refusal {
    /// 文件不存在。
    Missing,
    /// 路径本身是符号链接：不跟随。
    Symlink,
    /// 不是普通文件，或者打开前后不是同一个文件。
    NotFile,
    /// 权限比 0600 宽，或者有别的硬链接。
    NotPrivate,
    /// 超过上限、为空或不是 UTF-8。
    Invalid,
    /// 其他读取错误。
    Unreadable,
}

/// 读 token 文件，不跟随符号链接：先 lstat，路径是符号链接或不是普通文件时拒绝；打开后再用
/// fstat 确认打开的就是 lstat 看到的那个文件（防止两步之间被换成链接）。`private` 为真时还要求
/// 权限不宽于 0600、只有一个硬链接（App 自己写的远端 token 一定如此）。
pub fn read_token_file(path: &Path, private: bool) -> Result<String, Refusal> {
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
    let mut file = fs::File::open(path).map_err(|_| Refusal::Unreadable)?;
    let opened = file.metadata().map_err(|_| Refusal::Unreadable)?;
    if !opened.is_file() || !same_file(&before, &opened) {
        return Err(Refusal::NotFile);
    }
    if private && !is_private(&opened) {
        return Err(Refusal::NotPrivate);
    }
    if opened.len() > MAX_TOKEN_BYTES {
        return Err(Refusal::Invalid);
    }
    let mut text = String::new();
    {
        use std::io::Read;
        (&mut file)
            .take(MAX_TOKEN_BYTES + 1)
            .read_to_string(&mut text)
            .map_err(|_| Refusal::Invalid)?;
    }
    let token = text.trim();
    if token.is_empty() || token.len() as u64 > MAX_TOKEN_BYTES {
        return Err(Refusal::Invalid);
    }
    Ok(token.to_string())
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

#[cfg(unix)]
fn is_private(metadata: &fs::Metadata) -> bool {
    use std::os::unix::fs::MetadataExt;
    metadata.mode() & 0o077 == 0 && metadata.nlink() == 1
}

#[cfg(not(unix))]
fn is_private(_: &fs::Metadata) -> bool {
    true
}

/// 读本机外壳的 token：拒绝的原因都报给界面，错误只带路径。
pub fn read_local_token(path: &Path) -> Result<String, TokenError> {
    read_token_file(path, false).map_err(|refusal| {
        let shown = path.display();
        TokenError::new(match refusal {
            Refusal::Missing | Refusal::Unreadable => format!("读不到 {shown}"),
            Refusal::Symlink => format!("{shown} 是符号链接，不读取"),
            Refusal::NotFile | Refusal::NotPrivate => format!("{shown} 不是 token 文件"),
            Refusal::Invalid => format!("{shown} 不是有效的 token"),
        })
    })
}

/// 读保存的远端 token。不存在，或者是符号链接、不是普通文件、权限宽于 0600、有别的硬链接、
/// 内容无效时，都当作没有保存过：界面回到手工填写，绝不把别的文件的内容当 token 发出去。
pub fn read_remote_token(path: &Path) -> Option<String> {
    read_token_file(path, true).ok()
}

/// 写 token 文件：在同目录独占新建一个名字随机的临时文件（创建时就是 0600），写完 fsync，
/// 再改名覆盖目标。目标是符号链接时拒绝；临时文件用 `create_new`，已有同名路径（包括符号链接）时
/// 创建失败而不是跟着写到别处。随机源不可用时保存失败，不退回可预测的名字。
/// 并发保存各写各的临时文件，最后的内容是其中一次的完整内容。
pub fn write_token(path: &Path, token: &str) -> Result<(), TokenError> {
    write_token_with(path, token, |bytes| getrandom::fill(bytes).map_err(|error| error.to_string()))
}

/// `write_token` 的实现；随机字节由调用方给（测试用来模拟随机源失败或预置同名路径）。
fn write_token_with(
    path: &Path,
    token: &str,
    fill: impl FnOnce(&mut [u8]) -> Result<(), String>,
) -> Result<(), TokenError> {
    let token = token.trim();
    if token.is_empty() || token.len() as u64 > MAX_TOKEN_BYTES || token.contains(['\n', '\r']) {
        return Err(TokenError::new("token 不合法"));
    }
    let mut bytes = [0u8; 16];
    fill(&mut bytes).map_err(|error| TokenError::new(format!("无法保存 token：随机源不可用（{error}）")))?;
    let suffix: String = bytes.iter().map(|byte| format!("{byte:02x}")).collect();
    let dir = path
        .parent()
        .ok_or_else(|| TokenError::new("App 数据目录不可用"))?;
    fs::create_dir_all(dir).map_err(|error| TokenError::new(format!("无法创建数据目录：{error}")))?;
    reject_symlink(path)?;
    let temp = dir.join(format!(".{REMOTE_TOKEN_FILE}.{suffix}.tmp"));
    let mut options = fs::OpenOptions::new();
    options.write(true).create_new(true);
    #[cfg(unix)]
    {
        use std::os::unix::fs::OpenOptionsExt;
        options.mode(0o600);
    }
    let mut file = options
        .open(&temp)
        .map_err(|error| TokenError::new(format!("无法保存 token：{error}")))?;
    let written = file
        .write_all(token.as_bytes())
        .and_then(|_| file.sync_all())
        .map_err(|error| TokenError::new(format!("无法保存 token：{error}")))
        .and_then(|_| reject_symlink(path))
        .and_then(|_| {
            fs::rename(&temp, path).map_err(|error| TokenError::new(format!("无法保存 token：{error}")))
        });
    if written.is_err() {
        let _ = fs::remove_file(&temp);
    }
    written
}

/// 路径已存在且是符号链接时报错；不存在或是普通文件时通过。
fn reject_symlink(path: &Path) -> Result<(), TokenError> {
    match fs::symlink_metadata(path) {
        Ok(metadata) if metadata.file_type().is_symlink() => {
            Err(TokenError::new(format!("{} 是符号链接，拒绝写入", path.display())))
        }
        _ => Ok(()),
    }
}

/// 删除 token 文件；本来就没有时也算成功。路径是符号链接时删掉的是链接本身，不碰它指向的文件。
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
    read_local_token(&path)
}

/// 读保存的远端 token；没有保存过、或文件不可信时返回 None。
#[tauri::command]
pub fn remote_token_load(app: AppHandle) -> Result<Option<String>, TokenError> {
    Ok(read_remote_token(&remote_token_path(&app)?))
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

    #[cfg(unix)]
    fn chmod(path: &Path, mode: u32) {
        use std::os::unix::fs::PermissionsExt;
        fs::set_permissions(path, fs::Permissions::from_mode(mode)).unwrap();
    }

    #[cfg(unix)]
    fn mode(path: &Path) -> u32 {
        use std::os::unix::fs::PermissionsExt;
        fs::metadata(path).unwrap().permissions().mode() & 0o777
    }

    fn temp_files(dir: &Path) -> usize {
        fs::read_dir(dir)
            .unwrap()
            .filter_map(|entry| entry.ok())
            .filter(|entry| entry.file_name().to_string_lossy().ends_with(".tmp"))
            .count()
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
    fn local_read_does_not_follow_a_symlink() {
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
        fs::remove_dir_all(dir).unwrap();
    }

    #[cfg(unix)]
    #[test]
    fn remote_read_treats_untrusted_files_as_not_saved() {
        let dir = temp_dir("remote-read");
        let path = dir.join(REMOTE_TOKEN_FILE);
        assert_eq!(read_remote_token(&path), None);

        // 指向本机 run/api.token 的链接：不跟随，当作没有保存。
        let local = dir.join("api.token");
        fs::write(&local, "local-secret").unwrap();
        chmod(&local, 0o600);
        std::os::unix::fs::symlink(&local, &path).unwrap();
        assert_eq!(read_remote_token(&path), None);
        fs::remove_file(&path).unwrap();

        // 指向同一文件的硬链接：同样不认。
        fs::hard_link(&local, &path).unwrap();
        assert_eq!(read_remote_token(&path), None);
        fs::remove_file(&path).unwrap();

        // 权限宽于 0600。
        fs::write(&path, "remote-secret").unwrap();
        chmod(&path, 0o644);
        assert_eq!(read_remote_token(&path), None);
        chmod(&path, 0o600);
        assert_eq!(read_remote_token(&path), Some("remote-secret".to_string()));
        fs::remove_file(&path).unwrap();

        // 目录。
        fs::create_dir(&path).unwrap();
        assert_eq!(read_remote_token(&path), None);
        fs::remove_dir_all(dir).unwrap();
    }

    #[test]
    fn write_is_private_and_roundtrips() {
        let dir = temp_dir("write");
        let path = dir.join("nested").join(REMOTE_TOKEN_FILE);
        write_token(&path, " secret-token ").unwrap();
        assert_eq!(read_remote_token(&path), Some("secret-token".to_string()));
        #[cfg(unix)]
        assert_eq!(mode(&path), 0o600);
        assert!(write_token(&path, "").is_err());
        assert!(write_token(&path, "a\nb").is_err());
        assert!(write_token(&path, &"a".repeat(5000)).is_err());
        remove_token(&path).unwrap();
        remove_token(&path).unwrap();
        assert!(!path.exists());
        fs::remove_dir_all(dir).unwrap();
    }

    #[cfg(unix)]
    #[test]
    fn write_refuses_a_symlinked_target() {
        let dir = temp_dir("symlink");
        let elsewhere = dir.join("elsewhere");
        fs::write(&elsewhere, "keep").unwrap();
        let path = dir.join(REMOTE_TOKEN_FILE);
        std::os::unix::fs::symlink(&elsewhere, &path).unwrap();
        assert!(write_token(&path, "secret-token").is_err());
        assert_eq!(fs::read_to_string(&elsewhere).unwrap(), "keep");
        assert!(fs::symlink_metadata(&path).unwrap().file_type().is_symlink());
        // 失败时不留下临时文件。
        assert_eq!(temp_files(&dir), 0);
        fs::remove_dir_all(dir).unwrap();
    }

    #[cfg(unix)]
    #[test]
    fn write_does_not_follow_a_symlink_at_the_temp_path() {
        let dir = temp_dir("temp-symlink");
        let elsewhere = dir.join("elsewhere");
        fs::write(&elsewhere, "keep").unwrap();
        let path = dir.join(REMOTE_TOKEN_FILE);
        // 随机字节全为 0 时的临时文件名，预先放一个链接。
        let temp = dir.join(format!(".{REMOTE_TOKEN_FILE}.{}.tmp", "00".repeat(16)));
        std::os::unix::fs::symlink(&elsewhere, &temp).unwrap();
        let zeros = |bytes: &mut [u8]| {
            bytes.fill(0);
            Ok(())
        };
        assert!(write_token_with(&path, "secret-token", zeros).is_err());
        assert_eq!(fs::read_to_string(&elsewhere).unwrap(), "keep");
        assert!(!path.exists());
        fs::remove_dir_all(dir).unwrap();
    }

    #[test]
    fn write_fails_when_the_random_source_fails() {
        let dir = temp_dir("no-random");
        let path = dir.join(REMOTE_TOKEN_FILE);
        let broken = |_: &mut [u8]| Err("unavailable".to_string());
        let error = write_token_with(&path, "secret-token", broken).unwrap_err();
        assert!(error.message.contains("随机源不可用"));
        assert!(!error.message.contains("secret-token"));
        assert!(!path.exists());
        assert_eq!(temp_files(&dir), 0);
        fs::remove_dir_all(dir).unwrap();
    }

    #[cfg(unix)]
    #[test]
    fn remove_deletes_a_symlink_itself_not_its_target() {
        let dir = temp_dir("remove-symlink");
        let elsewhere = dir.join("elsewhere");
        fs::write(&elsewhere, "keep").unwrap();
        let path = dir.join(REMOTE_TOKEN_FILE);
        std::os::unix::fs::symlink(&elsewhere, &path).unwrap();
        remove_token(&path).unwrap();
        assert!(fs::symlink_metadata(&path).is_err());
        assert_eq!(fs::read_to_string(&elsewhere).unwrap(), "keep");
        fs::remove_dir_all(dir).unwrap();
    }

    #[test]
    fn concurrent_saves_leave_one_complete_token() {
        let dir = temp_dir("concurrent");
        let path = dir.join(REMOTE_TOKEN_FILE);
        let tokens: Vec<String> = (0..8).map(|index| format!("token-{index}-{}", "x".repeat(2000))).collect();
        for _ in 0..20 {
            let handles: Vec<_> = tokens
                .iter()
                .cloned()
                .map(|token| {
                    let path = path.clone();
                    std::thread::spawn(move || write_token(&path, &token))
                })
                .collect();
            for handle in handles {
                handle.join().unwrap().unwrap();
            }
            let saved = read_remote_token(&path).unwrap();
            assert!(tokens.contains(&saved));
            #[cfg(unix)]
            assert_eq!(mode(&path), 0o600);
        }
        assert_eq!(fs::read_dir(&dir).unwrap().count(), 1);
        fs::remove_dir_all(dir).unwrap();
    }
}
