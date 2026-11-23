//! ello-app：Tauri 壳。窗口、系统通知与外链插件，以及外壳 HTTP API 的 token 读写命令。

mod token;

use tauri::{Manager, WindowEvent};

/// 构建并运行桌面 App。
///
/// macOS 上关闭窗口只是隐藏，App 继续运行；点 Dock 图标时重新显示窗口。
/// 退出走菜单的“退出”或 ⌘Q。
pub fn run() {
    let app = tauri::Builder::default()
        .plugin(tauri_plugin_notification::init())
        .plugin(tauri_plugin_opener::init())
        .invoke_handler(tauri::generate_handler![
            token::local_token,
            token::remote_token_load,
            token::remote_token_save,
            token::remote_token_clear,
        ])
        .on_window_event(|window, event| {
            if cfg!(target_os = "macos") {
                if let WindowEvent::CloseRequested { api, .. } = event {
                    api.prevent_close();
                    let _ = window.hide();
                }
            }
        })
        .build(tauri::generate_context!())
        .expect("failed to build the Ello app");

    app.run(|handle, event| {
        #[cfg(target_os = "macos")]
        if let tauri::RunEvent::Reopen {
            has_visible_windows: false,
            ..
        } = event
        {
            if let Some(window) = handle.get_webview_window("main") {
                let _ = window.show();
                let _ = window.set_focus();
            }
        }
        #[cfg(not(target_os = "macos"))]
        let _ = (handle, event);
    });
}
