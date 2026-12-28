# 跨平台双二进制打包与持续发行指南

本文档定义 Ello 的跨平台双二进制（`ello-server` + `ello`）、Electron 40 桌面客户端、统一 `SHA256SUMS.txt` 校验清单、多架构 `ghcr.io` 容器镜像、一键安装与自升级链路，以及 `.github/workflows/release.yml` 双通道 GitHub Actions CD 流水线。
- **相关脚本与配置**：`server/script/build.sh`、`cli/internal/commands/upgrade.go`、`scripts/install.sh`、`scripts/install.ps1`、`client/packages/desktop-electron/electron-builder.yml`、`deploy/docker/Dockerfile`、`.github/workflows/release.yml`
- **关联文档**：[Electron 40 桌面端实现](../frontend/desktop-electron.md) · [配置、错误码、可观测性与部署](config-errors-and-observability.md) · [独立 Go CLI 规范](../../cli/AGENTS.md)

---

## 1. 发行产物矩阵

每次 GitHub Release 构建统一输出以下标准化制品与 `SHA256SUMS.txt` 校验清单：

| 类别 | 产物文件名 | 包含内容 | 消费方 |
| :--- | :--- | :--- | :--- |
| **Go 双二进制归档（5 架构）** | `ello-binaries_<ver>_darwin_arm64.tar.gz`<br>`ello-binaries_<ver>_darwin_amd64.tar.gz`<br>`ello-binaries_<ver>_linux_amd64.tar.gz`<br>`ello-binaries_<ver>_linux_arm64.tar.gz`<br>`ello-binaries_<ver>_windows_amd64.zip` | `ello-server`、`ello`（Windows 带 `.exe`，Unix `0755`）、`LICENSE`（若存在）及平台服务模板（Linux `ello.service` / macOS `local.ello.serve.plist`） | `scripts/install.sh`、`scripts/install.ps1`、`ello upgrade`、无头服务器裸机部署 |
| **macOS 桌面客户端** | `Ello-<ver>-arm64.dmg`<br>`Ello-<ver>-arm64.zip`<br>*（可选开启 `x64` 同构产物）* | Electron 40 桌面壳层 + `@ello/app` 静态渲染包 + `Contents/Resources/bin/darwin-<arch>/` 内置同架构 `ello-server` 与 `ello`（`0755` + 签名） | macOS 桌面安装、`scripts/install.sh --with-desktop` |
| **Windows 桌面客户端** | `Ello-Setup-<ver>-x64.exe`<br>`Ello-<ver>-x64-portable.zip` | Electron 40 用户态 NSIS 安装程序（支持自选目录、免管理员权限）及便携免安装包，内置 `resources/bin/win32-x64/{ello-server.exe,ello.exe}` | Windows 桌面安装、`scripts/install.ps1 -WithDesktop` |
| **统一哈希清单** | `SHA256SUMS.txt` | 该 Release 下所有归档与桌面安装包的 SHA-256 校验值 | `install.sh`、`install.ps1`、`ello upgrade` 强制逐字节校验 |
| **多架构容器镜像** | `ghcr.io/lunay77/ello:<ver>`<br>`ghcr.io/lunay77/ello:latest`（正式版）<br>`ghcr.io/lunay77/ello:nightly`（每日构建） | `linux/amd64` + `linux/arm64` 多架构镜像（纯静态 `CGO_ENABLED=0` `ello-server` + `ello`） | 云主机与自托管容器部署 |
| **Android 安装包（条件挂载）** | `ello-android-<ver>-release.apk` | 当仓库存在 `mobile/android/gradlew` 且配置 Android 签名密钥时自动构建并随同一 Release 发布 | Android 移动端伴侣应用 |

---

## 2. 版本注入与本地构建打包

### 2.1 Go 双二进制编译与归档（`server/script/build.sh`）

`ello-server` 与 `ello` 均通过 `-ldflags` 注入 `Version`、`Commit` 与 `BuildTime`，同时支持 `--version` / `-v` 与结构化 `version --json`（输出 `version`、`commit`、`build_time`、`os`、`arch`）：

```bash
# 交叉编译全部 5 个平台架构的双二进制并生成标准发行归档
bash server/script/build.sh \
  --all \
  --dual-binary \
  --version 0.2.0 \
  --commit "$(git rev-parse --short=12 HEAD)" \
  --build-time "$(date -u +%Y-%m-%dT%H:%M:%SZ)" \
  --package-dir dist/packages

# 编译当前宿主机双二进制并暂存至 Electron extraResources 目录
bash server/script/build.sh --dual-binary --stage-electron
```

### 2.2 Electron 40 桌面客户端本地打包

`client/packages/desktop-electron` 通过 `scripts/stage-electron-app.mjs` 将主进程编译产物、`@ello/app/dist` 渲染层与 `@ello/desktop-contract/dist` 组装为无悬空符号链接的 `.pack-stage` 目录，再交由 `electron-builder` 打包：

```bash
# 1. 先编译并暂存当前平台 Go 双二进制
bash server/script/build.sh --dual-binary --stage-electron

# 2. 构建前端与桌面主进程代码
pnpm --dir client build

# 3. 执行 electron-builder 打包（macOS 输出 .dmg + .zip；Windows 输出 NSIS .exe + portable .zip）
pnpm --dir client --filter @ello/desktop-electron pack:mac
# 仅输出免压缩目录包用于快速本地调试：
pnpm --dir client --filter @ello/desktop-electron pack:dir
```

---

## 3. 代码签名策略与 Secrets 槽位表

CD 流水线默认支持**零证书全自动出包**，同时预留正式代码签名与公证 Secrets 槽位；配置对应 GitHub Actions Secrets 后无需改动工作流即可自动切换至正式签名链路。

| 平台 | 未配置证书时的默认行为 | 预留 GitHub Secrets 槽位 | 配置 Secrets 后的自动行为 |
| :--- | :--- | :--- | :--- |
| **macOS Desktop** | 自动关闭钥匙串身份探测（`CSC_IDENTITY_AUTO_DISCOVERY=false`），在 `afterPack` 钩子中对内置 `ello-server`、`ello` 及外层 `Ello.app` 执行 `codesign --force --deep -s -`（Apple Silicon ad-hoc 签名），并在 Release 说明附上 `xattr -cr` 指引 | `CSC_LINK`（Developer ID `.p12` Base64）<br>`CSC_KEY_PASSWORD`<br>`APPLE_API_KEY`（App Store Connect `.p8` 私钥 PEM 原文、Base64 内容或本地 `.p8` 文件路径，构建脚本自动落地为 `0600` 临时 `.p8` 并在结束时擦除）<br>`APPLE_API_KEY_ID`、`APPLE_API_ISSUER` | 使用 Developer ID Application 正式签名并自动提交 Apple Notary Service 公证 |
| **Windows Desktop** | 直接产出免签用户态 NSIS 安装器与便携 `.zip` | `WIN_CSC_LINK`<br>`WIN_CSC_KEY_PASSWORD` | `electron-builder` 自动对内置 `.exe` 与 NSIS 安装包执行 Authenticode 签名 |
| **Android APK** | 自动跳过 `package-android-apk` Job，零报错 | `ANDROID_KEYSTORE_BASE64`<br>`ANDROID_KEYSTORE_PASSWORD`<br>`ANDROID_KEY_ALIAS`、`ANDROID_KEY_PASSWORD` | 检测到 `mobile/android/gradlew` 时自动编译签名 Release APK 并汇入 Release |

桌面端内置 `DesktopUpdateChecker`（`client/packages/desktop-electron/src/update-checker.ts`），启动后延迟非阻塞查询一次 GitHub Releases API（设置 `ELLO_DISABLE_UPDATE_CHECK=1` 可关闭），在「设置 -> 通用 -> 关于」分区低调展示当前版本与可用更新下载链接，不在无正式证书的 macOS 上调用 `Squirrel.Mac`。`electron-builder.yml` 已配置 `publish: { provider: github, owner: LunaY77, repo: ello }`，具备正式证书后可直接启用静默增量更新。

---

## 4. 双通道 GitHub Actions CD 流程（`.github/workflows/release.yml`）

工作流由 7 个阶段组成：`prepare-meta` → `build-go-binaries` → 并行 `package-desktop-macos` / `package-desktop-windows` / `publish-ghcr` / `package-android-apk`（条件挂载） → `publish-release`。

1. **正式版与预发布 Tag 通道（`push: tags: ['v*.*.*']`）**：
   - 推送不带后缀的正式版标签（如 `v0.2.0`）时，`prepare-meta` 强制校验该提交必须位于 `origin/master` 历史链上，否则立即阻断发版；
   - 推送带 `-alpha` / `-beta` / `-rc` 等预发布后缀的标签（如 `v0.2.0-rc.1`）时，自动标记为 GitHub Pre-release；
   - 正式版同步推送 `ghcr.io/lunay77/ello:<ver>` 与 `:latest` 多架构镜像。
2. **Nightly 滚动自测通道（`schedule` + `workflow_dispatch`）**：
   - **每日定时巡检（UTC 20:00）**：`prepare-meta` 读取 `origin/dev` 最新提交 SHA 并与现有 `nightly` Release 记录的 `<!-- ello-commit: <sha> -->` 比对；若无新提交则直接跳过后续全部构建 Job，零多余 CI 消耗；
   - **手动按需触发（`workflow_dispatch`）**：可选 `channel`（`nightly` 滚动覆盖 `nightly` Pre-release 标签，或 `prerelease` 生成独立时间戳预发布标签）、`macos_include_x64`（是否额外构建 Intel Mac 安装包）与 `publish_docker`（是否推送 `ghcr.io` 镜像）。

---

## 5. 一键安装、自升级与容器部署

### 5.1 macOS / Linux 一键安装（`scripts/install.sh`）

```bash
# 安装最新正式版 ello 与 ello-server 至 ~/.local/bin（自动校验 SHA256SUMS.txt）
curl -fsSL https://raw.githubusercontent.com/LunaY77/ello/master/scripts/install.sh | sh

# 安装最新 Nightly 预发布版，并在 macOS 上同时安装 /Applications/Ello.app（自动清除 quarantine 并完成 ad-hoc 签名校准）
curl -fsSL https://raw.githubusercontent.com/LunaY77/ello/dev/scripts/install.sh | sh -s -- --pre --with-desktop

# 仅安装 CLI 至指定目录并锁定版本
sh scripts/install.sh --version v0.2.0 --components cli --dir "$HOME/bin"
```

若手动从 `.dmg` 或 `.zip` 将无正式证书的 `Ello.app` 拖入 `/Applications`，首次启动前在终端执行一次：

```bash
xattr -cr /Applications/Ello.app
```

### 5.2 Windows PowerShell 用户态安装（`scripts/install.ps1`）

默认安装至 `%LOCALAPPDATA%\Ello\bin` 并幂等写入当前用户 `PATH`（无需管理员权限）：

```powershell
# 安装最新正式版 ello.exe 与 ello-server.exe
irm https://raw.githubusercontent.com/LunaY77/ello/master/scripts/install.ps1 | iex

# 安装最新 Nightly 并拉起桌面安装器
.\scripts\install.ps1 -Pre -WithDesktop
```

### 5.3 纯标准库 `ello upgrade` 原地升级

`ello upgrade` 严格遵守 AX JSON 与 RFC 9457 错误契约，全程强制 HTTPS 与 `SHA256SUMS.txt` 校验（设置 `GITHUB_TOKEN` 可避免 GitHub API 匿名限流）：

```bash
# 仅检查更新（输出紧凑单行 JSON：current_version / latest_version / update_available / download_url 等）
ello upgrade --check
ello upgrade --check --pre

# 原地升级当前 ello 二进制（Unix 同目录临时文件原子替换；Windows 自动轮换 ello.exe.old）
ello upgrade

# 同时升级同目录下的 ello 与 ello-server（若检测到本地 ello-server 正在运行，将安全退出并提示先停止服务）
ello upgrade --all
```

### 5.4 Docker 多架构镜像部署

```bash
docker run -d \
  --name ello-server \
  -p 127.0.0.1:18421:18421 \
  -v ello-data:/data \
  ghcr.io/lunay77/ello:latest
```
