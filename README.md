<h1 align="center">
  <img src="docs/images/downplus.svg" alt="DownPlus" width="100%">
</h1>

<p align="center">
  <strong>下载排好队，文件归好位。</strong><br>
  DownPlus 是一款桌面下载管理器，支持断点续传、文件预览和下载后自动归档。
</p>

<p align="center">
  <a href="#获取开发包">开发包</a> · <a href="#快速上手">快速上手</a> · <a href="#自动归档">自动归档</a> · <a href="#从源码运行">源码</a> · <a href="#服务端与命令行">命令行</a>
</p>

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/images/queue-dark.png">
  <img src="docs/images/queue-light.png" alt="DownPlus 下载队列：按分组查看任务进度、实时速度、剩余时间和队列预计完成时间" width="100%">
</picture>

<p align="center"><sub>下载队列 · 示例数据　／　简体中文 · 繁體中文 · English · 日本語 · 한국어</sub></p>

## 获取开发包

登录 GitHub，打开本仓库的 **Actions → Desktop verification**，选择一次来自可信分支的成功构建。在页面底部的 **Artifacts** 中下载对应压缩包，解压后可找到安装包和同名的 `.sha256` 校验文件。

| 系统 | x64（Intel / AMD） | ARM64 | 安装包 |
| :--- | :--- | :--- | :--- |
| Windows | `DownPlus-dev-windows-amd64` | `DownPlus-dev-windows-arm64` | `.exe` |
| macOS | `DownPlus-dev-darwin-amd64` | `DownPlus-dev-darwin-arm64`（Apple 芯片） | `.pkg` |
| Linux（Debian 系） | `DownPlus-dev-linux-amd64` | `DownPlus-dev-linux-arm64` | `.deb` |

推送代码或提交拉取请求时，GitHub Actions 会自动构建全部六个目标。有运行权限的维护者也可以点击 **Run workflow**，在 `target` 中选择单个目标（如 `windows-amd64`）或 `all`。

> [!NOTE]
> 这些是**未签名的开发包**，由[构建工作流](.github/workflows/desktop.yml)生成并保留 7 天。如果还没有成功构建，或产物已过期，可以直接[从源码运行](#从源码运行)。

## 快速上手

1. **添加资源。** 按 <kbd>Ctrl</kbd> + <kbd>N</kbd>，粘贴下载地址，选好保存目录。批量添加普通 HTTP(S) 链接时，每行一个；磁力链接和种子文件也可以单独添加。
2. **安排队列。** 大文件可以定时下载，急用的任务可以提高优先级。底栏显示全局速度和预计完成时间；有任务大小未知或暂无有效速度时，估算显示为 `—`。
3. **找到文件。** 按 <kbd>Ctrl</kbd> + <kbd>K</kbd>，输入文件名打开详情，或输入“文件维护”直接进入工具箱。已完成的本地文件可按类型预览，无需先打开所在目录。

| 想做什么 | 在哪里操作 |
| :--- | :--- |
| 一次下载多个来源的文件 | **新建任务** · HTTP(S)、FTP(S)、SFTP、磁力链接、种子文件；支持解析 Metalink、HLS 和 DASH |
| 从大量任务中找出想要的那一批 | **下载管理** · 切换列表或卡片视图，按标签、智能文件夹和历史时间轴筛选 |
| 不解压就查看压缩包内容 | **任务详情** · 浏览 ZIP、TAR、TGZ 目录，也可预览图片、音视频、PDF 和文本 |
| 整理占用空间的大文件 | **工具箱 → 文件维护** · 分析磁盘占用，批量移动、找回丢失文件，或校验 SHA-256 / SHA-512 |
| 把下载交给另一台电脑 | **工具箱 → 多设备任务** · 搜索已授权节点上的任务，核对来源和目标设备后再接力 |
| 用手机看进度 | **工具箱 → 手机互联** · 扫码配对，单独授权查看、控制或新建任务。暂停、恢复和新建请求仍需本机确认 |

## 自动归档

假设你每周都会收到名为 `素材包.zip` 的文件。可以让 DownPlus 在下载完成后先校验，再给文件名加上日期，最后移入素材库。

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/images/workflows-dark.png">
  <img src="docs/images/workflows-light.png" alt="下载工作流示例：ZIP 和 7Z 素材包经校验、重命名后移入归档目录，视频经校验后复制到 NAS" width="100%">
</picture>

在 **工具箱 → 自动化规则 → 下载工作流** 中选择 **新建工作流**：

1. 将文件类型填为 `zip, 7z`，保留第一步 **校验文件**。
2. 添加 **重命名**，模板填入 `{date}-{name}{ext}`。`{ext}` 已包含扩展名前的点。
3. 添加 **移动文件**，选择已有的归档目录，保存并启用规则。需要保留本地原件时，可以改用 **同步到 NAS**，选择已挂载的网络目录。

工作流只处理新完成的非 BT 文件，按顺序执行第一条匹配且已启用的规则。遇到同名目标不会覆盖，某一步失败后会停止后续步骤。可在同一页面查看执行记录。

<details>
<summary><strong>文件夹同步和定期备份有什么区别？</strong></summary>

两者都在 **工具箱 → 监控与迁移** 中设置，定时任务需要 DownPlus 保持运行。

- **文件夹同步**复制文件本身。可先预览差异，再将目标目录缺少的文件单向复制过去。遇到冲突保留双方原件，不会按源目录的删除操作清理目标目录。
- **定期备份**保存任务记录、下载设置、标签和规则等信息。它不包含下载文件、续传数据、凭据或任务备注，不能代替文件备份。

</details>

## 从源码运行

桌面端使用 **Go + Wails 3**，界面使用 **React + TypeScript**。在仓库根目录执行以下命令，无需全局安装 Wails CLI。

**准备工具**：[Go](https://go.dev/dl/) 1.26.3、[Node.js](https://nodejs.org/) 22.22.0、[pnpm](https://pnpm.io/installation) 10.14.0 和 [Task](https://taskfile.dev/installation/) 3.42.1。版本与项目构建配置一致。

<details>
<summary><strong>各平台依赖：Windows / macOS / Linux</strong></summary>

- **Windows**：需要 WebView2 Runtime。`task build` 还需要可通过 `python` 调用的 Python 3；制作安装包时需要 Inno Setup 6.3 或更高版本。
- **macOS**：安装 Xcode Command Line Tools，可运行 `xcode-select --install`。
- **Ubuntu 24.04**：安装 GTK 4、WebKitGTK 及构建依赖：

```bash
sudo apt-get update
sudo apt-get install -y build-essential pkg-config libgtk-4-dev libwebkitgtk-6.0-dev libx11-dev dpkg-dev
```

</details>

```bash
task deps
task dev
```

`task dev` 会先构建前端资源，再启动桌面程序。只想调试网页样式时可运行 `task dev:web`，浏览器环境不提供原生桌面接口。

<details>
<summary><strong>构建、测试与打包</strong></summary>

| 命令 | 作用 |
| :--- | :--- |
| `task build` | 为当前平台编译桌面端、守护进程和命令行工具 |
| `task test` | 运行 Go 测试与前端单元测试 |
| `task lint` | 运行 Go 静态检查与 TypeScript 类型检查 |
| `task test:e2e` | 运行 Playwright 界面测试，首次使用前执行 `pnpm --dir frontend exec playwright install chromium` |
| `task package` | 生成本机开发安装包和 SHA-256 校验文件，不会自动安装或发布 |

编译产物位于 `build/bin/v<版本>/<系统>-<架构>/native/`。完整命令见 [Taskfile.yml](Taskfile.yml)。

</details>

## 服务端与命令行

如果希望关掉桌面窗口后仍有独立的下载服务，可以运行[守护进程](cmd/daemon/)。它有自己的任务库和 Web 控制台，[命令行工具](cmd/cli/)管理的是这个服务，而不是桌面窗口里的队列。

```bash
# 终端 1：启动本机服务，默认监听 http://127.0.0.1:17890
go run ./cmd/daemon
```

```bash
# 终端 2：查询任务；按 JSON 格式输出便于脚本处理
go run ./cmd/cli list
go run ./cmd/cli -json list
```

<details>
<summary><strong>批量添加链接与 Docker / NAS 部署</strong></summary>

`add` 和 `batch` 从标准输入读取 HTTP(S) 地址。下面的示例读取本地 `links.txt`，每行一个地址，创建后先保持暂停，方便检查。

```bash
# Bash，单批最多 100 个地址
go run ./cmd/cli batch -paused < links.txt
```

远程部署请先阅读 [compose.yaml](compose.yaml) 和 [Dockerfile](Dockerfile)。在仓库外准备相互独立的状态、下载和配置目录，设置 `DOWNPLUS_DATA`、`DOWNPLUS_DOWNLOADS`、`DOWNPLUS_CONFIG` 和对外 HTTPS 地址 `DOWNPLUS_ORIGIN`。配置目录需要 `tls.crt`、`tls.key` 和 `access.token`，容器用户必须有对应的读写权限。

```bash
docker compose config --quiet
docker compose up -d --build
```

Compose 默认只把端口映射到宿主机的 `127.0.0.1`。远程访问需要 HTTPS 和独立的访问令牌。请勿把令牌、TLS 私钥或带签名的下载链接提交到仓库。

</details>

---

**反馈问题**时，请附上系统与架构、DownPlus 版本、复现步骤和预期结果。粘贴日志或截图前，请先遮挡私人路径、链接参数、配对码和访问令牌。
