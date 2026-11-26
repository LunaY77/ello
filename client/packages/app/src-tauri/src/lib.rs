//! ello-app：Tauri 壳。单实例锁、结构化日志、系统托盘、窗口生命周期与受控 HTTP/SSE 代理。

mod proxy;
mod token;

use tauri::menu::{Menu, MenuItem};
use tauri::tray::{MouseButton, MouseButtonState, TrayIconBuilder, TrayIconEvent};
use tauri::{AppHandle, Manager, WebviewUrl, WebviewWindowBuilder, WindowEvent};

/// 显示、取消最小化并聚焦主窗口。
fn show_main_window(app: &AppHandle) {
    let Some(window) = app.get_webview_window("main") else {
        log::warn!("未找到主窗口 main，无法显示");
        return;
    };
    if let Err(error) = window.unminimize() {
        log::warn!("取消最小化主窗口失败: {error}");
    }
    if let Err(error) = window.show() {
        log::warn!("显示主窗口失败: {error}");
    }
    if let Err(error) = window.set_focus() {
        log::warn!("聚焦主窗口失败: {error}");
    }
}

/// 构建主窗口（统一收口桌面与 macOS 标题栏配置，避免多份配置文件漂移）。
fn build_main_window(app: &tauri::App) -> tauri::Result<()> {
    let builder = WebviewWindowBuilder::new(app, "main", WebviewUrl::App("index.html".into()))
        .title("Ello")
        .inner_size(1200.0, 800.0)
        .min_inner_size(720.0, 480.0)
        .disable_drag_drop_handler()
        .zoom_hotkeys_enabled(false);

    #[cfg(target_os = "macos")]
    let builder = builder
        .title_bar_style(tauri::TitleBarStyle::Overlay)
        .hidden_title(true)
        .traffic_light_position(tauri::LogicalPosition::new(16.0, 18.0));

    builder.build()?;
    Ok(())
}

/// 构建系统托盘图标与菜单。
fn build_tray(app: &tauri::App) -> tauri::Result<()> {
    let show_item = MenuItem::with_id(app, "show", "显示 Ello", true, None::<&str>)?;
    let quit_item = MenuItem::with_id(app, "quit", "退出 Ello", true, None::<&str>)?;
    let menu = Menu::with_items(app, &[&show_item, &quit_item])?;

    let mut tray = TrayIconBuilder::with_id("main-tray")
        .tooltip("Ello")
        .menu(&menu)
        .show_menu_on_left_click(false)
        .on_menu_event(|app, event| match event.id.as_ref() {
            "show" => show_main_window(app),
            "quit" => app.exit(0),
            _ => {}
        })
        .on_tray_icon_event(|tray, event| {
            if let TrayIconEvent::Click {
                button: MouseButton::Left,
                button_state: MouseButtonState::Up,
                ..
            } = event
            {
                show_main_window(tray.app_handle());
            }
        });

    if let Some(icon) = app.default_window_icon() {
        tray = tray.icon(icon.clone());
    } else {
        log::warn!("未配置默认窗口图标，托盘图标将使用系统默认样式");
    }

    tray.build(app)?;
    Ok(())
}

/// 构建并运行桌面 App。
///
/// macOS 上关闭窗口只是隐藏，App 继续运行；点 Dock 图标或托盘时重新显示窗口。
/// 退出走托盘/菜单的“退出”或 ⌘Q。
pub fn run() {
    let log_level = if cfg!(debug_assertions) {
        log::LevelFilter::Debug
    } else {
        log::LevelFilter::Info
    };

    let app = tauri::Builder::default()
        .manage(proxy::ProxyState::default())
        .plugin(
            tauri_plugin_log::Builder::new()
                .level(log_level)
                .build(),
        )
        .plugin(tauri_plugin_single_instance::init(|app, _args, _cwd| {
            show_main_window(app);
        }))
        .plugin(tauri_plugin_notification::init())
        .plugin(tauri_plugin_opener::init())
        .setup(|app| {
            build_main_window(app)?;
            if let Err(error) = build_tray(app) {
                log::error!("初始化系统托盘失败: {error}");
            }
            Ok(())
        })
        .invoke_handler(tauri::generate_handler![
            token::local_token,
            token::remote_token_load,
            token::remote_token_save,
            token::remote_token_clear,
            proxy::proxy_has_token,
            proxy::proxy_http,
            proxy::proxy_sse_start,
            proxy::proxy_sse_stop,
        ])
        .on_window_event(|window, event| {
            if cfg!(target_os = "macos") {
                if let WindowEvent::CloseRequested { api, .. } = event {
                    api.prevent_close();
                    if let Err(error) = window.hide() {
                        log::warn!("隐藏主窗口失败: {error}");
                    }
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
            show_main_window(handle);
        }
        #[cfg(not(target_os = "macos"))]
        let _ = (handle, event);
    });
}
