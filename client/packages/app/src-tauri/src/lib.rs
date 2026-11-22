//! ello-app：Tauri 壳。窗口、外链插件，以及外壳 HTTP API 的 token 读写命令。

mod token;

/// 构建并运行桌面 App。
pub fn run() {
    tauri::Builder::default()
        .plugin(tauri_plugin_opener::init())
        .invoke_handler(tauri::generate_handler![
            token::local_token,
            token::remote_token_load,
            token::remote_token_save,
            token::remote_token_clear,
        ])
        .run(tauri::generate_context!())
        .expect("failed to run the Ello app");
}
