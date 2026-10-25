use ello_bridge::{remote_config, remotes_path, resolve_paths, BridgeError, RemoteInput, RemoteSummary};

/// 远端连接配置（`<ELLO_HOME>/remotes.toml`）；token 只在 Rust 侧读写磁盘。
#[tauri::command]
pub fn remotes_list() -> Result<Vec<RemoteSummary>, BridgeError> {
    remote_config::list(&remotes_path(&resolve_paths()?.ello_home))
}

#[tauri::command]
pub fn remote_save(remote: RemoteInput) -> Result<(), BridgeError> {
    remote_config::save(&remotes_path(&resolve_paths()?.ello_home), &remote)
}

#[tauri::command]
pub fn remote_delete(name: String) -> Result<(), BridgeError> {
    remote_config::delete(&remotes_path(&resolve_paths()?.ello_home), &name)
}

/// webview 在建立该远端连接时取得 token，只保存在连接的内存中。
#[tauri::command]
pub fn remote_token(name: String) -> Result<String, BridgeError> {
    remote_config::token(&remotes_path(&resolve_paths()?.ello_home), &name)
}
