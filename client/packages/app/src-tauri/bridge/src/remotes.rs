use std::fs;
use std::io::ErrorKind;
use std::os::unix::fs::{OpenOptionsExt, PermissionsExt};
use std::path::{Path, PathBuf};

use serde::{Deserialize, Serialize};
use toml_edit::{DocumentMut, Item, Table};

use crate::BridgeError;

/// 远端连接配置：`<ELLO_HOME>/remotes.toml`，与 Server 的 `config.toml` 分开（App 会写它，Server 配置只读）。
///
/// ```toml
/// [remotes.claw]
/// url = "wss://claw.example.com/ws"
/// token = "..."
/// ```
///
/// 写入时保留用户的注释与未知键，权限保持 0600。token 只在这里读写，不进入 webview 的存储。
pub fn remotes_path(ello_home: &Path) -> PathBuf {
    ello_home.join("remotes.toml")
}

#[derive(Debug, Clone, PartialEq, Eq, Serialize)]
pub struct RemoteSummary {
    pub name: String,
    pub url: String,
    pub has_token: bool,
}

#[derive(Debug, Clone, Deserialize)]
pub struct RemoteInput {
    pub name: String,
    pub url: String,
    /// None 表示不修改已保存的 token。
    pub token: Option<String>,
}

fn read(path: &Path) -> Result<DocumentMut, BridgeError> {
    match fs::read_to_string(path) {
        Ok(text) => text.parse::<DocumentMut>().map_err(|error| config(path, error)),
        Err(error) if error.kind() == ErrorKind::NotFound => Ok(DocumentMut::new()),
        Err(error) => Err(config(path, error)),
    }
}

fn config(path: &Path, error: impl std::fmt::Display) -> BridgeError {
    BridgeError::Config { message: format!("{}: {error}", path.display()) }
}

fn table(document: &DocumentMut) -> Option<&Table> {
    document.get("remotes").and_then(Item::as_table)
}

/// 按文件中的顺序列出远端。
pub fn list(path: &Path) -> Result<Vec<RemoteSummary>, BridgeError> {
    let document = read(path)?;
    let Some(remotes) = table(&document) else { return Ok(Vec::new()) };
    let mut out = Vec::new();
    for (name, item) in remotes.iter() {
        let url = item.get("url").and_then(Item::as_str).unwrap_or_default().to_string();
        let has_token = item.get("token").and_then(Item::as_str).is_some_and(|token| !token.is_empty());
        out.push(RemoteSummary { name: name.to_string(), url, has_token });
    }
    Ok(out)
}

/// 新增或修改一个远端。名称为小写字母、数字与 `-`；地址必须是 `wss://`（本机回环地址允许 `ws://`，供开发与测试）。
pub fn save(path: &Path, input: &RemoteInput) -> Result<(), BridgeError> {
    validate(input)?;
    let mut document = read(path)?;
    let remotes = document.entry("remotes").or_insert(Item::Table(Table::new()));
    let remotes = remotes.as_table_mut().ok_or_else(|| config(path, "`remotes` is not a table"))?;
    remotes.set_implicit(true);
    let entry = remotes.entry(&input.name).or_insert(Item::Table(Table::new()));
    let entry = entry.as_table_mut().ok_or_else(|| config(path, format!("`remotes.{}` is not a table", input.name)))?;
    entry["url"] = toml_edit::value(input.url.as_str());
    if let Some(token) = &input.token {
        entry["token"] = toml_edit::value(token.as_str());
    }
    if entry.get("token").and_then(Item::as_str).is_none_or(str::is_empty) {
        return Err(BridgeError::Config { message: "a token is required for a new remote".into() });
    }
    write(path, &document.to_string())
}

/// 删除一个远端；不存在时什么也不做。
pub fn delete(path: &Path, name: &str) -> Result<(), BridgeError> {
    let mut document = read(path)?;
    let removed = document.get_mut("remotes").and_then(Item::as_table_mut).and_then(|remotes| remotes.remove(name));
    if removed.is_some() {
        write(path, &document.to_string())?;
    }
    Ok(())
}

/// 一个远端的 token；webview 在建立该连接时取得，只保存在连接的内存中。
pub fn token(path: &Path, name: &str) -> Result<String, BridgeError> {
    let document = read(path)?;
    table(&document)
        .and_then(|remotes| remotes.get(name))
        .and_then(|entry| entry.get("token"))
        .and_then(Item::as_str)
        .map(str::to_string)
        .ok_or_else(|| BridgeError::Config { message: format!("remote {name} has no token") })
}

fn validate(input: &RemoteInput) -> Result<(), BridgeError> {
    let name_ok = !input.name.is_empty()
        && input.name.len() <= 40
        && input.name.chars().all(|c| c.is_ascii_lowercase() || c.is_ascii_digit() || c == '-');
    if !name_ok {
        return Err(BridgeError::Config { message: "names are 1–40 lowercase letters, digits or -".into() });
    }
    let url = input.url.trim();
    let loopback = ["ws://127.0.0.1", "ws://localhost", "ws://[::1]"].iter().any(|prefix| url.starts_with(prefix));
    if !(url.starts_with("wss://") || loopback) {
        return Err(BridgeError::Config { message: "the address must start with wss://".into() });
    }
    Ok(())
}

/// 先写同目录下的临时文件（0600）再改名：失败不留下半个文件，也不会短暂地以更宽的权限存在。
fn write(path: &Path, text: &str) -> Result<(), BridgeError> {
    let temporary = path.with_extension(format!("toml.{}.tmp", std::process::id()));
    let result = (|| {
        use std::io::Write;
        let mut file = fs::OpenOptions::new().write(true).create(true).truncate(true).mode(0o600).open(&temporary)?;
        file.write_all(text.as_bytes())?;
        file.sync_all()?;
        fs::rename(&temporary, path)?;
        fs::set_permissions(path, fs::Permissions::from_mode(0o600))
    })();
    result.map_err(|error| {
        let _ = fs::remove_file(&temporary);
        BridgeError::Io { message: format!("{}: {error}", path.display()) }
    })
}

#[cfg(test)]
mod tests {
    use super::*;

    fn input(name: &str, url: &str, token: Option<&str>) -> RemoteInput {
        RemoteInput { name: name.into(), url: url.into(), token: token.map(str::to_string) }
    }

    #[test]
    fn save_list_token_delete_round_trip_and_keep_comments() {
        let dir = tempfile::tempdir().unwrap();
        let path = remotes_path(dir.path());
        fs::write(&path, "# my remotes\n[remotes.home]\nurl = \"wss://home.example/ws\"\ntoken = \"aaaa\"\nnote = \"keep me\"\n").unwrap();
        save(&path, &input("claw", "wss://claw.example/ws", Some("bbbb"))).unwrap();
        save(&path, &input("home", "wss://home2.example/ws", None)).unwrap();
        let listed = list(&path).unwrap();
        assert_eq!(
            listed,
            vec![
                RemoteSummary { name: "home".into(), url: "wss://home2.example/ws".into(), has_token: true },
                RemoteSummary { name: "claw".into(), url: "wss://claw.example/ws".into(), has_token: true },
            ]
        );
        assert_eq!(token(&path, "home").unwrap(), "aaaa");
        let text = fs::read_to_string(&path).unwrap();
        assert!(text.contains("# my remotes") && text.contains("note = \"keep me\""), "{text}");
        assert_eq!(fs::metadata(&path).unwrap().permissions().mode() & 0o777, 0o600);
        delete(&path, "home").unwrap();
        delete(&path, "absent").unwrap();
        assert_eq!(list(&path).unwrap().len(), 1);
    }

    #[test]
    fn invalid_input_and_files_are_config_errors() {
        let dir = tempfile::tempdir().unwrap();
        let path = remotes_path(dir.path());
        assert!(list(&path).unwrap().is_empty());
        assert!(matches!(save(&path, &input("Bad Name", "wss://x/ws", Some("t"))), Err(BridgeError::Config { .. })));
        assert!(matches!(save(&path, &input("x", "http://x/ws", Some("t"))), Err(BridgeError::Config { .. })));
        assert!(matches!(save(&path, &input("x", "ws://remote.example/ws", Some("t"))), Err(BridgeError::Config { .. })));
        assert!(matches!(save(&path, &input("x", "wss://x/ws", None)), Err(BridgeError::Config { .. })));
        save(&path, &input("dev", "ws://127.0.0.1:8765/ws", Some("t"))).unwrap();
        fs::write(&path, "[remotes\n").unwrap();
        assert!(matches!(list(&path), Err(BridgeError::Config { .. })));
    }
}
