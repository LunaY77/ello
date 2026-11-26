//! 受控 HTTP/SSE 代理：在 Rust 侧持有并注入主 Bearer Token，确保桌面端主 Token 永不进入 WebView JS。
//!
//! 安全边界：
//! - `local` 连接强制校验目标为回环地址（`127.0.0.1`、`localhost`、`::1`），禁止将本机 Token 发往外网；
//! - `manual` 连接强制校验目标为 `https://` 或回环 `http://`，拒绝明文非回环地址及内嵌凭证 URL；
//! - 请求路径强制以 `/v1` 开头且禁止 `..` 路径穿越与换行/控制字符；
//! - 禁止 WebView 覆盖 `Authorization`、`Host`、`Cookie`、`Proxy-Authorization` 等敏感请求头。

use std::collections::HashMap;
use std::sync::Mutex;
use std::time::Duration;

use base64::engine::general_purpose::STANDARD as BASE64;
use base64::Engine;
use reqwest::header::{HeaderMap, HeaderName, HeaderValue, AUTHORIZATION};
use reqwest::{Client, Method};
use serde::{Deserialize, Serialize};
use tauri::{AppHandle, Emitter, Manager, State};
use tokio::sync::oneshot;
use url::{Host, Url};
use uuid::Uuid;
use zeroize::Zeroizing;

use crate::token::{
    load_remote_token_secret, resolve_local_token, validate_token, TokenError,
};

const DEFAULT_TIMEOUT_MS: u64 = 30_000;
const MAX_TIMEOUT_MS: u64 = 120_000;
const MAX_RESPONSE_BYTES: usize = 32 * 1024 * 1024;

/// 代理错误；序列化为 `{ message }` 返回给 WebView。
#[derive(Debug, Serialize, PartialEq)]
pub struct ProxyError {
    pub message: String,
}

impl ProxyError {
    fn new(message: impl Into<String>) -> Self {
        Self {
            message: message.into(),
        }
    }
}

impl From<TokenError> for ProxyError {
    fn from(error: TokenError) -> Self {
        Self::new(error.message)
    }
}

/// 连接来源：决定 Token 从本机文件读取还是从系统钥匙串读取，以及允许的目标地址范围。
#[derive(Debug, Clone, Copy, Deserialize, PartialEq, Eq)]
#[serde(rename_all = "lowercase")]
pub enum TokenSource {
    Local,
    Manual,
}

/// 代理状态：复用 HTTP 连接池并追踪活跃的 SSE 流以便取消。
pub struct ProxyState {
    client: Client,
    streams: Mutex<HashMap<String, oneshot::Sender<()>>>,
}

impl Default for ProxyState {
    fn default() -> Self {
        let client = Client::builder()
            .pool_idle_timeout(Duration::from_secs(60))
            .build()
            .unwrap_or_else(|error| {
                log::warn!("构建自定义 reqwest Client 失败，回退默认配置: {error}");
                Client::new()
            });
        Self {
            client,
            streams: Mutex::new(HashMap::new()),
        }
    }
}

impl ProxyState {
    fn register_stream(&self, id: String, cancel: oneshot::Sender<()>) {
        let mut guard = self.streams.lock().unwrap_or_else(|e| e.into_inner());
        guard.insert(id, cancel);
    }

    fn take_stream(&self, id: &str) -> Option<oneshot::Sender<()>> {
        let mut guard = self.streams.lock().unwrap_or_else(|e| e.into_inner());
        guard.remove(id)
    }
}

#[derive(Debug, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct ProxyHttpRequest {
    pub source: TokenSource,
    pub base_url: String,
    pub method: String,
    pub path: String,
    pub headers: Option<HashMap<String, String>>,
    pub body: Option<String>,
    pub timeout_ms: Option<u64>,
    pub ephemeral_token: Option<String>,
}

#[derive(Debug, Serialize)]
#[serde(rename_all = "camelCase")]
pub struct ProxyHttpResponse {
    pub status: u16,
    pub headers: Vec<(String, String)>,
    pub body_base64: String,
}

#[derive(Debug, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct ProxySseRequest {
    pub source: TokenSource,
    pub base_url: String,
    pub path: String,
    pub headers: Option<HashMap<String, String>>,
    pub ephemeral_token: Option<String>,
}

#[derive(Debug, Serialize)]
#[serde(rename_all = "camelCase")]
pub struct ProxySseStartResponse {
    pub stream_id: String,
    pub status: u16,
    pub headers: Vec<(String, String)>,
    pub body_base64: Option<String>,
}

#[derive(Debug, Clone, Serialize)]
#[serde(tag = "type", rename_all = "camelCase")]
enum ProxySseEvent {
    Data { chunk_base64: String },
    Error { message: String },
    End,
}

/// 判断主机是否为回环地址。
fn is_loopback_host(url: &Url) -> bool {
    match url.host() {
        Some(Host::Domain(domain)) => domain.eq_ignore_ascii_case("localhost"),
        Some(Host::Ipv4(ip)) => ip.is_loopback(),
        Some(Host::Ipv6(ip)) => ip.is_loopback(),
        None => false,
    }
}

/// 校验并拼接目标 URL，防止 SSRF 与路径穿越。
pub fn validate_target_url(
    source: TokenSource,
    base_url: &str,
    path: &str,
) -> Result<Url, ProxyError> {
    let trimmed_base = base_url.trim().trim_end_matches('/');
    let trimmed_base = trimmed_base.strip_suffix("/v1").unwrap_or(trimmed_base);
    let parsed_base =
        Url::parse(trimmed_base).map_err(|e| ProxyError::new(format!("无效的服务地址: {e}")))?;

    if !parsed_base.username().is_empty() || parsed_base.password().is_some() {
        return Err(ProxyError::new("服务地址不允许包含用户名或密码"));
    }

    match (source, parsed_base.scheme()) {
        (TokenSource::Local, "http" | "https") => {
            if !is_loopback_host(&parsed_base) {
                return Err(ProxyError::new("本机连接只允许访问回环地址"));
            }
        }
        (TokenSource::Manual, "https") => {}
        (TokenSource::Manual, "http") => {
            if !is_loopback_host(&parsed_base) {
                return Err(ProxyError::new("远端连接仅允许 HTTPS 或回环 HTTP 地址"));
            }
        }
        _ => return Err(ProxyError::new("不支持的协议，仅允许 http/https")),
    }

    let trimmed_path = path.trim();
    if trimmed_path.contains(['\r', '\n', '\\', '@']) {
        return Err(ProxyError::new("请求路径包含非法字符"));
    }
    if !(trimmed_path == "/v1"
        || trimmed_path.starts_with("/v1/")
        || trimmed_path.starts_with("/v1?"))
    {
        return Err(ProxyError::new("代理仅允许访问 /v1/* 接口"));
    }

    let path_without_query = trimmed_path.split('?').next().unwrap_or(trimmed_path);
    if path_without_query
        .split('/')
        .any(|segment| segment == ".." || segment == ".")
    {
        return Err(ProxyError::new("请求路径不允许包含相对跳转段"));
    }

    let full = format!("{trimmed_base}{trimmed_path}");
    let target =
        Url::parse(&full).map_err(|e| ProxyError::new(format!("拼接目标地址失败: {e}")))?;
    if target.host() != parsed_base.host() || target.port() != parsed_base.port() {
        return Err(ProxyError::new("请求路径试图改变目标主机或端口"));
    }
    Ok(target)
}

/// 校验 HTTP 方法白名单。
fn parse_method(method: &str) -> Result<Method, ProxyError> {
    match method.trim().to_ascii_uppercase().as_str() {
        "GET" => Ok(Method::GET),
        "POST" => Ok(Method::POST),
        "PUT" => Ok(Method::PUT),
        "PATCH" => Ok(Method::PATCH),
        "DELETE" => Ok(Method::DELETE),
        "HEAD" => Ok(Method::HEAD),
        other => Err(ProxyError::new(format!("不支持的 HTTP 方法: {other}"))),
    }
}

/// 过滤并构造请求头，强制注入 Rust 持有的 Bearer Token。
fn build_headers(
    raw: Option<&HashMap<String, String>>,
    token: &Zeroizing<String>,
) -> Result<HeaderMap, ProxyError> {
    let mut headers = HeaderMap::new();
    if let Some(map) = raw {
        for (key, value) in map {
            let lower = key.trim().to_ascii_lowercase();
            if matches!(
                lower.as_str(),
                "authorization" | "host" | "cookie" | "proxy-authorization" | "content-length"
            ) {
                continue;
            }
            let name = HeaderName::from_bytes(lower.as_bytes())
                .map_err(|e| ProxyError::new(format!("非法请求头名 {key}: {e}")))?;
            let val = HeaderValue::from_str(value)
                .map_err(|e| ProxyError::new(format!("非法请求头值 {key}: {e}")))?;
            headers.insert(name, val);
        }
    }
    let auth_value = Zeroizing::new(format!("Bearer {}", token.as_str()));
    let auth_header = HeaderValue::from_str(&auth_value)
        .map_err(|e| ProxyError::new(format!("无法构造 Authorization 头: {e}")))?;
    headers.insert(AUTHORIZATION, auth_header);
    Ok(headers)
}

fn collect_response_headers(headers: &HeaderMap) -> Vec<(String, String)> {
    headers
        .iter()
        .filter_map(|(name, value)| {
            value
                .to_str()
                .ok()
                .map(|val| (name.as_str().to_string(), val.to_string()))
        })
        .collect()
}

/// 在 Rust 侧解析主 Bearer Token；`Local` 永不接受外部传入 token。
async fn resolve_token(
    app: AppHandle,
    source: TokenSource,
    ephemeral_token: Option<String>,
) -> Result<Zeroizing<String>, ProxyError> {
    match source {
        TokenSource::Local => {
            tokio::task::spawn_blocking(move || resolve_local_token(&app))
                .await
                .map_err(|e| ProxyError::new(format!("读取本机 token 失败: {e}")))?
                .map_err(ProxyError::from)
        }
        TokenSource::Manual => {
            if let Some(raw) = ephemeral_token {
                return validate_token(&raw).map_err(ProxyError::from);
            }
            let loaded = tokio::task::spawn_blocking(load_remote_token_secret)
                .await
                .map_err(|e| ProxyError::new(format!("读取远端 token 失败: {e}")))?
                .map_err(ProxyError::from)?;
            loaded.ok_or_else(|| ProxyError::new("未找到已保存的远端 token"))
        }
    }
}

/// 检查桌面端是否已持有对应来源的 token（不返回明文）。
#[tauri::command]
pub async fn proxy_has_token(app: AppHandle, source: TokenSource) -> Result<bool, ProxyError> {
    match source {
        TokenSource::Local => {
            let res = tokio::task::spawn_blocking(move || resolve_local_token(&app).is_ok())
                .await
                .map_err(|e| ProxyError::new(format!("检查本机 token 失败: {e}")))?;
            Ok(res)
        }
        TokenSource::Manual => {
            let loaded = tokio::task::spawn_blocking(load_remote_token_secret)
                .await
                .map_err(|e| ProxyError::new(format!("检查远端 token 失败: {e}")))?
                .map_err(ProxyError::from)?;
            Ok(loaded.is_some())
        }
    }
}

/// 受控 HTTP 代理命令：在 Rust 侧附加 Bearer Token 并转发请求。
#[tauri::command]
pub async fn proxy_http(
    app: AppHandle,
    state: State<'_, ProxyState>,
    request: ProxyHttpRequest,
) -> Result<ProxyHttpResponse, ProxyError> {
    let url = validate_target_url(request.source, &request.base_url, &request.path)?;
    let method = parse_method(&request.method)?;
    let token = resolve_token(app, request.source, request.ephemeral_token).await?;
    let headers = build_headers(request.headers.as_ref(), &token)?;
    let timeout_ms = request
        .timeout_ms
        .unwrap_or(DEFAULT_TIMEOUT_MS)
        .clamp(100, MAX_TIMEOUT_MS);

    let mut req = state
        .client
        .request(method, url)
        .headers(headers)
        .timeout(Duration::from_millis(timeout_ms));
    if let Some(body) = request.body {
        req = req.body(body);
    }

    let response = req
        .send()
        .await
        .map_err(|e| ProxyError::new(format!("代理请求失败: {e}")))?;
    let status = response.status().as_u16();
    let resp_headers = collect_response_headers(response.headers());
    let bytes = response
        .bytes()
        .await
        .map_err(|e| ProxyError::new(format!("读取响应体失败: {e}")))?;
    if bytes.len() > MAX_RESPONSE_BYTES {
        return Err(ProxyError::new("响应体超过 32MB 上限"));
    }

    Ok(ProxyHttpResponse {
        status,
        headers: resp_headers,
        body_base64: BASE64.encode(&bytes),
    })
}

/// 启动受控 SSE 代理流：在 Rust 侧附加 Bearer Token，收到响应头后立即返回状态与 `streamId`，
/// 后续数据块通过 `ello://proxy-sse/{streamId}` 事件推送。
#[tauri::command]
pub async fn proxy_sse_start(
    app: AppHandle,
    state: State<'_, ProxyState>,
    request: ProxySseRequest,
) -> Result<ProxySseStartResponse, ProxyError> {
    let url = validate_target_url(request.source, &request.base_url, &request.path)?;
    let token = resolve_token(app.clone(), request.source, request.ephemeral_token).await?;
    let mut headers = build_headers(request.headers.as_ref(), &token)?;
    headers.insert(
        HeaderName::from_static("accept"),
        HeaderValue::from_static("text/event-stream"),
    );

    let mut response = state
        .client
        .get(url)
        .headers(headers)
        .send()
        .await
        .map_err(|e| ProxyError::new(format!("SSE 代理连接失败: {e}")))?;

    let status = response.status().as_u16();
    let resp_headers = collect_response_headers(response.headers());
    let stream_id = Uuid::new_v4().to_string();

    if !response.status().is_success() {
        let bytes = response
            .bytes()
            .await
            .map_err(|e| ProxyError::new(format!("读取 SSE 错误响应失败: {e}")))?;
        return Ok(ProxySseStartResponse {
            stream_id,
            status,
            headers: resp_headers,
            body_base64: Some(BASE64.encode(&bytes)),
        });
    }

    let (cancel_tx, mut cancel_rx) = oneshot::channel::<()>();
    state.register_stream(stream_id.clone(), cancel_tx);

    let event_name = format!("ello://proxy-sse/{stream_id}");
    let id_for_task = stream_id.clone();

    tauri::async_runtime::spawn(async move {
        loop {
            tokio::select! {
                _ = &mut cancel_rx => {
                    break;
                }
                next = response.chunk() => {
                    match next {
                        Ok(Some(chunk)) => {
                            let payload = ProxySseEvent::Data {
                                chunk_base64: BASE64.encode(&chunk),
                            };
                            if let Err(err) = app.emit(&event_name, payload) {
                                log::warn!("推送 SSE 分片事件失败 ({id_for_task}): {err}");
                                break;
                            }
                        }
                        Ok(None) => {
                            if let Err(err) = app.emit(&event_name, ProxySseEvent::End) {
                                log::warn!("推送 SSE 结束事件失败 ({id_for_task}): {err}");
                            }
                            break;
                        }
                        Err(err) => {
                            log::warn!("读取 SSE 流失败 ({id_for_task}): {err}");
                            if let Err(emit_err) = app.emit(
                                &event_name,
                                ProxySseEvent::Error {
                                    message: format!("读取 SSE 流失败: {err}"),
                                },
                            ) {
                                log::warn!("推送 SSE 错误事件失败 ({id_for_task}): {emit_err}");
                            }
                            break;
                        }
                    }
                }
            }
        }
        if let Some(proxy_state) = app.try_state::<ProxyState>() {
            proxy_state.take_stream(&id_for_task);
        }
    });

    Ok(ProxySseStartResponse {
        stream_id,
        status,
        headers: resp_headers,
        body_base64: None,
    })
}

/// 停止活跃的 SSE 代理流。
#[tauri::command]
pub async fn proxy_sse_stop(state: State<'_, ProxyState>, stream_id: String) -> Result<(), ProxyError> {
    if let Some(cancel) = state.take_stream(&stream_id) {
        let _ = cancel.send(());
    }
    Ok(())
}

#[cfg(test)]
mod tests {
    use tokio::io::{AsyncReadExt, AsyncWriteExt};
    use tokio::net::TcpListener;

    use super::*;

    #[test]
    fn validate_target_url_enforces_loopback_for_local() {
        assert!(validate_target_url(TokenSource::Local, "http://127.0.0.1:8765", "/v1/health").is_ok());
        assert!(validate_target_url(TokenSource::Local, "http://localhost:8765/v1", "/v1/sessions").is_ok());
        assert!(validate_target_url(TokenSource::Local, "http://[::1]:8765", "/v1/health").is_ok());

        assert!(validate_target_url(TokenSource::Local, "https://evil.example.com", "/v1/health").is_err());
        assert!(validate_target_url(TokenSource::Local, "http://10.0.0.2:8765", "/v1/health").is_err());
    }

    #[test]
    fn validate_target_url_enforces_https_or_loopback_for_manual_and_safe_paths() {
        assert!(validate_target_url(TokenSource::Manual, "https://ello.example.com/proxy", "/v1/health").is_ok());
        assert!(validate_target_url(TokenSource::Manual, "http://127.0.0.1:8765", "/v1/health").is_ok());

        assert!(validate_target_url(TokenSource::Manual, "http://ello.example.com", "/v1/health").is_err());
        assert!(validate_target_url(TokenSource::Manual, "https://user:pass@ello.example.com", "/v1/health").is_err());
        assert!(validate_target_url(TokenSource::Manual, "https://ello.example.com", "/etc/passwd").is_err());
        assert!(validate_target_url(TokenSource::Manual, "https://ello.example.com", "/v1/../secret").is_err());
        assert!(validate_target_url(TokenSource::Manual, "https://ello.example.com", "/v1/sessions\r\nX-Inject: 1").is_err());
    }

    #[test]
    fn build_headers_strips_sensitive_headers_and_injects_bearer() {
        let mut raw = HashMap::new();
        raw.insert("Authorization".to_string(), "Bearer attacker".to_string());
        raw.insert("Host".to_string(), "evil.com".to_string());
        raw.insert("Accept".to_string(), "application/json".to_string());
        let token = Zeroizing::new("secret-master-token".to_string());

        let headers = build_headers(Some(&raw), &token).unwrap();
        assert_eq!(
            headers.get(AUTHORIZATION).unwrap().to_str().unwrap(),
            "Bearer secret-master-token"
        );
        assert!(headers.get("host").is_none());
        assert_eq!(headers.get("accept").unwrap().to_str().unwrap(), "application/json");
    }

    #[test]
    fn proxy_forwards_http_with_injected_bearer_token() {
        let rt = tokio::runtime::Builder::new_current_thread()
            .enable_all()
            .build()
            .unwrap();

        rt.block_on(async {
            let listener = TcpListener::bind("127.0.0.1:0").await.unwrap();
            let addr = listener.local_addr().unwrap();

            let server = tokio::spawn(async move {
                let (mut socket, _) = listener.accept().await.unwrap();
                let mut buf = vec![0u8; 4096];
                let n = socket.read(&mut buf).await.unwrap();
                let req = String::from_utf8_lossy(&buf[..n]).to_string();
                assert!(req.contains("GET /v1/health HTTP/1.1"));
                assert!(req.to_ascii_lowercase().contains("authorization: bearer test-secret"));
                let resp = "HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Length: 11\r\n\r\n{\"ok\":true}";
                socket.write_all(resp.as_bytes()).await.unwrap();
            });

            let state = ProxyState::default();
            let token = Zeroizing::new("test-secret".to_string());
            let url = validate_target_url(
                TokenSource::Local,
                &format!("http://{addr}"),
                "/v1/health",
            )
            .unwrap();
            let headers = build_headers(None, &token).unwrap();
            let resp = state.client.get(url).headers(headers).send().await.unwrap();
            assert_eq!(resp.status().as_u16(), 200);
            assert_eq!(resp.text().await.unwrap(), "{\"ok\":true}");

            server.await.unwrap();
        });
    }
}
