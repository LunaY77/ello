//! ello-app：Tauri 壳。窗口、系统对话框与外链插件，以及导出保存命令。

mod export;

/// 构建并运行桌面 App。
pub fn run() {
    tauri::Builder::default()
        .plugin(tauri_plugin_dialog::init())
        .plugin(tauri_plugin_opener::init())
        .invoke_handler(tauri::generate_handler![export::export_save])
        .run(tauri::generate_context!())
        .expect("failed to run the Ello app");
}
