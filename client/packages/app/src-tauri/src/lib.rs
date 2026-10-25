//! ello-app：Tauri 胶水。命令、连接表、Channel 转发与导出保存；桥接逻辑在 ello-bridge。

mod commands;
mod connections;
mod export;
mod remotes;

use tauri::webview::PageLoadEvent;
use tauri::{Manager, RunEvent};

use connections::Connections;

/// 构建并运行桌面 App。
pub fn run() {
    let app = tauri::Builder::default()
        .plugin(tauri_plugin_dialog::init())
        .plugin(tauri_plugin_opener::init())
        .manage(Connections::default())
        .on_page_load(|webview, payload| {
            // 页面开始重新加载：关闭旧页面的全部连接，新页面由 @ello/client 重新连接并从快照恢复。
            if payload.event() == PageLoadEvent::Started {
                let label = webview.label().to_string();
                let handle = webview.app_handle().clone();
                tauri::async_runtime::spawn(async move {
                    handle.state::<Connections>().close_webview(&label).await;
                });
            }
        })
        .invoke_handler(tauri::generate_handler![
            commands::daemon_connect,
            commands::daemon_send,
            commands::daemon_close,
            commands::local_info,
            export::export_save,
            remotes::remotes_list,
            remotes::remote_save,
            remotes::remote_delete,
            remotes::remote_token,
        ])
        .build(tauri::generate_context!())
        .expect("failed to build the Ello app");
    app.run(|handle, event| {
        if let RunEvent::ExitRequested { .. } = event {
            let handle = handle.clone();
            tauri::async_runtime::block_on(async move {
                handle.state::<Connections>().close_all().await
            });
        }
    });
}
