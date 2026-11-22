use std::path::PathBuf;

use serde::Serialize;
use tauri::AppHandle;
use tauri_plugin_dialog::DialogExt;

/// 导出保存失败；序列化为 `{ message }` 返回给 webview。
#[derive(Debug, Serialize)]
pub struct ExportError {
    message: String,
}

/// 导出内容的上限（会话导出的 `EXPORT_MAX_BYTES`）。
const MAX_EXPORT_BYTES: usize = 64 * 1024 * 1024;

/// 弹出系统保存对话框，把内容写入用户所选的路径；返回写入的路径，用户取消时返回 None。
/// webview 不能指定写入路径：即使页面被注入脚本，也只能触发一次需要用户确认的保存。
/// 这是 App 唯一的写文件入口，不授予 fs 插件。
#[tauri::command]
pub async fn export_save(
    app: AppHandle,
    name: String,
    content: String,
) -> Result<Option<String>, ExportError> {
    if content.len() > MAX_EXPORT_BYTES {
        return Err(ExportError {
            message: "导出内容超过 64 MiB".into(),
        });
    }
    let file_name = sanitize(&name);
    let chosen = tokio::task::spawn_blocking(move || {
        app.dialog()
            .file()
            .set_file_name(file_name)
            .blocking_save_file()
    })
    .await
    .map_err(|error| ExportError {
        message: error.to_string(),
    })?;
    let Some(chosen) = chosen else {
        return Ok(None);
    };
    let path: PathBuf = chosen.into_path().map_err(|error| ExportError {
        message: error.to_string(),
    })?;
    tokio::fs::write(&path, content.as_bytes())
        .await
        .map_err(|error| ExportError {
            message: format!("无法写入 {}：{error}", path.display()),
        })?;
    Ok(Some(path.display().to_string()))
}

/// 缺省文件名只保留最后一段，去掉路径分隔符与控制字符。
fn sanitize(name: &str) -> String {
    let base = name.rsplit(['/', '\\']).next().unwrap_or(name);
    let cleaned: String = base.chars().filter(|c| !c.is_control()).collect();
    if cleaned.trim().is_empty() {
        "ello-export.md".to_string()
    } else {
        cleaned
    }
}

#[cfg(test)]
mod tests {
    use super::sanitize;

    #[test]
    fn default_names_cannot_point_elsewhere() {
        assert_eq!(sanitize("../../etc/passwd"), "passwd");
        assert_eq!(sanitize("a\\b\u{7}.md"), "b.md");
        assert_eq!(sanitize(""), "ello-export.md");
    }
}
