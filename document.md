# Product Server 使用文档

本文介绍 Product Server 的安装、配置、服务管理、HTTP API 和 CI Action 使用方式。

## 安装方法

### 使用 Release 二进制（推荐）

Release 中已经包含嵌入前端页面的完整可执行文件，不需要安装 Go、Node.js 或 npm。进入 [GitHub Releases](https://github.com/zouXH-god/productServer/releases/latest)，根据系统和 CPU 架构下载：

- Linux：`productserver-linux-amd64.tar.gz` 或 `productserver-linux-arm64.tar.gz`
- Windows：`productserver-windows-amd64.zip` 或 `productserver-windows-arm64.zip`
- macOS：`productserver-darwin-amd64.tar.gz` 或 `productserver-darwin-arm64.tar.gz`

Linux amd64 示例：

```bash
mkdir -p productserver && cd productserver
curl -LO https://github.com/zouXH-god/productServer/releases/latest/download/productserver-linux-amd64.tar.gz
tar -xzf productserver-linux-amd64.tar.gz
mv productserver-linux-amd64 productserver
chmod +x productserver
```

创建 `.env`，至少设置以下内容：

```dotenv
HTTP_ADDR=:8080
DB_DRIVER=sqlite
DB_DSN=data/productserver.db
STORAGE_DIR=data/artifacts
JWT_SECRET=replace-with-a-long-random-secret
ADMIN_USERNAME=admin
ADMIN_PASSWORD=replace-with-a-strong-password
SECRET_ENCRYPTION_KEY=0123456789abcdef0123456789abcdef
```

分别启动 HTTP 服务和 Worker：

```bash
./productserver server
./productserver worker
```

不传子命令时默认启动 `server`。生产环境必须同时运行至少一个 Server 和一个 Worker；Server 负责 API、前端、调度与事件分发，Worker 负责领取并执行工作流任务。多个实例可共用同一 MySQL 或 PostgreSQL 数据库，生产环境不建议多机共享 SQLite。

### Docker Compose 部署

如果希望使用容器运行，仓库提供三套 Compose 配置，均会启动一个 Server 和一个 Worker。Compose 部署建议先使用 SQLite 版本。

#### SQLite 快速版

不需要额外数据库，应用数据、产物、日志和工作目录保存在 Docker 命名卷中：

```bash
docker compose -f deploy/docker/compose.sqlite.yml up -d --build
```

打开 <http://localhost:8080>，默认账号为 `admin` / `admin123456`。SQLite 已启用 WAL 和 busy timeout，适合单机及轻量使用。

#### 内置 PostgreSQL 版

该版本同时启动 PostgreSQL 16，适合希望直接体验 PostgreSQL 或准备运行多个 Worker 的环境：

```bash
docker compose -f deploy/docker/compose.postgres.yml up -d --build
```

可以在项目根目录创建 `.env` 覆盖默认值：

```dotenv
PRODUCTSERVER_PORT=8080
POSTGRES_USER=productserver
POSTGRES_PASSWORD=replace-with-a-strong-password
POSTGRES_DB=productserver
JWT_SECRET=replace-with-a-long-random-secret
ADMIN_USERNAME=admin
ADMIN_PASSWORD=replace-with-a-strong-password
SECRET_ENCRYPTION_KEY=0123456789abcdef0123456789abcdef
```

#### 外置数据库版

外置版不会创建数据库容器，支持 MySQL、PostgreSQL 或兼容服务。以下变量必须提前配置：

```dotenv
DB_DRIVER=postgres
DB_DSN=host=database.example.com user=productserver password=strong-password dbname=productserver port=5432 sslmode=require TimeZone=Asia/Shanghai
JWT_SECRET=replace-with-a-long-random-secret
ADMIN_PASSWORD=replace-with-a-strong-password
SECRET_ENCRYPTION_KEY=0123456789abcdef0123456789abcdef
```

启动服务：

```bash
docker compose -f deploy/docker/compose.external.yml up -d --build
```

数据库地址必须能从容器内部访问。数据库运行在宿主机时，Docker Desktop 通常可以使用 `host.docker.internal`，Linux 环境应使用宿主机可达地址或自行配置网络。

三种版本都支持以下常用命令：

```bash
# 查看状态和日志
docker compose -f deploy/docker/compose.sqlite.yml ps
docker compose -f deploy/docker/compose.sqlite.yml logs -f server worker

# 停止服务但保留数据
docker compose -f deploy/docker/compose.sqlite.yml down

# 停止并删除命名卷中的全部数据（不可恢复）
docker compose -f deploy/docker/compose.sqlite.yml down -v
```

生产环境务必通过 `.env` 设置强随机 `JWT_SECRET`、管理员密码和恰好 32 字节的 `SECRET_ENCRYPTION_KEY`，并在反向代理层启用 HTTPS。命名卷 `productserver-data` 包含产物、日志和任务工作目录，需要纳入备份。

### 从源码构建

需要 Go 1.22+、Node.js 20+ 和 npm。

```bash
git clone https://gitea.s1f.ren/shiran/productServer.git
cd productServer
cd frontend
npm ci
npm test
npm run build
cd ..
go test ./...
go build -trimpath -o productserver .
```

前端构建结果输出到 `internal/server/frontend/dist`，随后由 Go 编译器嵌入单一二进制。Windows 也可以运行 `build.ps1`，Linux/macOS 可以运行 `build.sh`。

### 首次启动

应用会自动迁移数据库。仅当用户表为空时，使用 `ADMIN_USERNAME` 和 `ADMIN_PASSWORD` 创建初始系统管理员。浏览器打开 `http://服务器地址:端口/` 登录。

## 环境变量说明

程序启动时读取当前工作目录的 `.env`，系统中已经存在的同名环境变量优先。

| 变量 | 默认值 | 说明 |
| --- | --- | --- |
| `HTTP_ADDR` | `:8080` | HTTP 监听地址，例如 `127.0.0.1:8080`。 |
| `DB_DRIVER` | `sqlite` | 数据库类型：`sqlite`、`mysql`、`postgres` 或 `pgsql`。 |
| `DB_DSN` | `productserver.db` | 数据库连接串。 |
| `STORAGE_DIR` | `data/artifacts` | 发布产物存储目录。 |
| `JWT_SECRET` | `change-me-in-production` | JWT 签名密钥，生产环境必须使用高强度随机值。 |
| `JWT_EXPIRY` | `24h` | 登录 Token 有效期，使用 Go duration 格式。 |
| `MAX_FILE_BYTES` | `1073741824` | 单文件上传上限，单位字节。 |
| `MAX_BATCH_BYTES` | `2147483648` | 单批上传上限，必须大于等于单文件上限。 |
| `ADMIN_USERNAME` | `admin` | 首次启动管理员用户名。 |
| `ADMIN_PASSWORD` | `admin123456` | 首次启动管理员密码，生产环境必须修改。 |
| `SECRET_ENCRYPTION_KEY` | 空 | 敏感数据 AES-GCM 主密钥，必须为 32 字节；缺失时不能创建或执行敏感配置。 |
| `WORKER_GLOBAL_CONCURRENCY` | `4` | 全局工作流节点执行槽数量。 |
| `WORKER_LEASE_DURATION` | `30s` | Worker 任务租约时长。 |
| `WORKER_HEARTBEAT_INTERVAL` | `10s` | Worker 心跳间隔，应小于租约时长。 |
| `WORKFLOW_LOG_DIR` | `data/logs` | 工作流 JSONL 日志目录。 |
| `WORKFLOW_WORK_DIR` | `data/work` | 工作流临时工作目录。 |
| `FAILED_WORKSPACE_RETENTION` | `72h` | 失败或取消任务工作目录保留时间。 |
| `WEBHOOK_ALLOWLIST` | 空 | HTTP 回调允许的域名或 CIDR，逗号分隔；为空时拒绝全部目标。 |
| `AI_MAX_CONTEXT_CHARS` | `200000` | AI 会话发送给模型的最大上下文字符数。 |
| `AI_MAX_TOOL_ROUNDS` | `12` | 单轮 AI 自动编排最大工具调用轮数。 |
| `AI_REQUEST_TIMEOUT` | `120s` | AI 接口请求超时。 |
| `AI_MAX_RESPONSE_BYTES` | `8388608` | AI 单次响应最大字节数。 |

数据库 DSN 示例：

```dotenv
# SQLite
DB_DRIVER=sqlite
DB_DSN=data/productserver.db

# MySQL
DB_DRIVER=mysql
DB_DSN=productserver:password@tcp(127.0.0.1:3306)/productserver?charset=utf8mb4&parseTime=True&loc=Local

# PostgreSQL
DB_DRIVER=postgres
DB_DSN=host=127.0.0.1 user=productserver password=password dbname=productserver port=5432 sslmode=disable TimeZone=Asia/Shanghai
```

## systemd 示例

以下示例假设程序位于 `/opt/productserver`，使用独立用户 `productserver`。先准备目录：

```bash
sudo useradd --system --home /opt/productserver --shell /usr/sbin/nologin productserver
sudo mkdir -p /opt/productserver/data/{artifacts,logs,work}
sudo chown -R productserver:productserver /opt/productserver
sudo chmod 600 /opt/productserver/.env
```

Server 服务 `/etc/systemd/system/productserver.service`：

```ini
[Unit]
Description=Product Server HTTP Service
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
User=productserver
Group=productserver
WorkingDirectory=/opt/productserver
EnvironmentFile=/opt/productserver/.env
ExecStart=/opt/productserver/productserver server
Restart=on-failure
RestartSec=3
NoNewPrivileges=true

[Install]
WantedBy=multi-user.target
```

Worker 服务 `/etc/systemd/system/productserver-worker.service`：

```ini
[Unit]
Description=Product Server Workflow Worker
After=network-online.target productserver.service
Wants=network-online.target

[Service]
Type=simple
User=productserver
Group=productserver
WorkingDirectory=/opt/productserver
EnvironmentFile=/opt/productserver/.env
ExecStart=/opt/productserver/productserver worker
Restart=on-failure
RestartSec=3
NoNewPrivileges=true

[Install]
WantedBy=multi-user.target
```

加载并启动：

```bash
sudo systemctl daemon-reload
sudo systemctl enable --now productserver productserver-worker
sudo systemctl status productserver productserver-worker
```

## API 列表

除特别说明外，接口位于 `/api` 下并使用 `Authorization: Bearer <JWT>`。错误统一返回 `{"error":{"code":"...","message":"..."}}`。

### 公共接口与项目 Token

| 方法 | 路径 | 说明 |
| --- | --- | --- |
| `GET` | `/healthz` | 进程存活检查。 |
| `GET` | `/readyz` | 数据库和存储就绪检查。 |
| `POST` | `/api/auth/login` | 用户登录。 |
| `POST` | `/api/auth/register` | 用户注册，受系统注册开关控制。 |
| `POST` | `/api/upload` | 使用项目 Token Bearer 上传产物。 |
| `GET` | `/api/upload/proxies` | 使用项目 Token 获取启用且近期检测可用的全局 HTTP 代理，含认证凭据，响应禁止缓存。 |
| `POST` | `/api/upload/probe` | 使用项目 Token 上传恰好 1,048,576 字节原始二进制测速数据，10 秒读取超时，返回 `received_bytes`。 |
| `GET` | `/api/download?token=...&version=...&file=...` | 使用项目 Token 下载；`version` 默认 `latest`，`file` 缺省时选择唯一上传压缩包。 |
| `GET` | `/api/shares/:shareId?version=...` | 无需登录，下载分享链接绑定的文件；`version` 可覆盖链接默认版本。未设置默认版本时取最新发布，文件不存在返回 `404`。 |

### 用户、管理与概览

| 方法 | 路径 | 说明 |
| --- | --- | --- |
| `GET` | `/api/auth/me` | 当前用户。 |
| `PUT` | `/api/auth/profile` | 修改个人资料。 |
| `POST` | `/api/auth/password` | 修改密码并撤销旧 JWT。 |
| `GET/POST` | `/api/admin/users` | 管理员查看或创建用户。 |
| `PUT` | `/api/admin/users/:userId` | 修改用户状态和管理员权限。 |
| `POST` | `/api/admin/users/:userId/reset-password` | 重置用户密码。 |
| `GET/PUT` | `/api/admin/settings` | 获取或修改系统设置。 |
| `GET/POST` | `/api/admin/proxies` | 管理员查看或添加全局 HTTP 代理。 |
| `PUT/DELETE` | `/api/admin/proxies/:id` | 管理员编辑、启停或删除代理。 |
| `GET` | `/api/dashboard` | 仪表盘聚合数据。 |
| `GET` | `/api/runs` | 当前用户可访问的全部运行记录。 |

### 项目、成员、Token 与发布

| 方法 | 路径 | 说明 |
| --- | --- | --- |
| `GET/POST` | `/api/projects` | 项目列表或创建项目。 |
| `GET/PUT/DELETE` | `/api/projects/:id` | 项目详情、更新或删除。 |
| `GET/POST` | `/api/projects/:id/members` | 成员列表或添加成员。 |
| `PUT/DELETE` | `/api/projects/:id/members/:userId` | 修改角色或移除成员。 |
| `POST` | `/api/projects/:id/transfer-owner` | 转移所有权。 |
| `GET` | `/api/projects/:id/token` | 获取唯一 Token 的脱敏信息。 |
| `POST` | `/api/projects/:id/token/rotate` | 轮换 Token，仅本次返回明文。 |
| `GET/POST` | `/api/projects/:id/tokens` | 旧版兼容 Token 列表；创建等价于轮换。 |
| `DELETE` | `/api/projects/:id/tokens/:tokenId` | 旧版兼容 Token 禁用接口。 |
| `GET` | `/api/projects/:id/releases` | 发布版本列表。 |
| `GET` | `/api/projects/:id/releases/:releaseId` | 发布及文件详情。 |
| `GET` | `/api/projects/:id/releases/:releaseId/accesses` | 产物访问记录。 |
| `GET` | `/api/projects/:id/releases/:releaseId/files/:fileId/download` | JWT 下载产物。 |
| `GET/POST` | `/api/projects/:id/shares` | 所有者或管理员列出或创建文件分享链接。创建参数：`file`（文件完整路径，必填）、`version`（默认版本，可选，空值或 `latest` 跟随最新发布）。创建时校验版本和文件存在，返回含相对 `url` 的链接信息。 |
| `DELETE` | `/api/projects/:id/shares/:shareId` | 所有者或管理员撤销文件分享链接，立即失效。 |

### 环境变量、SSH 与 AI

| 方法 | 路径 | 说明 |
| --- | --- | --- |
| `GET/POST` | `/api/environment-variables` | 用户全局环境变量列表或创建。 |
| `PUT/DELETE` | `/api/environment-variables/:variableId` | 修改或删除全局变量。 |
| `GET/POST` | `/api/projects/:id/environment-variables` | 项目变量列表或创建。 |
| `GET` | `/api/projects/:id/environment-variables/available` | 工作流可用变量合并视图。 |
| `PUT/DELETE` | `/api/projects/:id/environment-variables/:variableId` | 修改或删除项目变量。 |
| `GET/POST` | `/api/ssh-credentials` | SSH 凭据列表或创建。 |
| `PUT/DELETE` | `/api/ssh-credentials/:credentialId` | 修改或删除当前用户的 SSH 凭据。更新时必填 `name`；`private_key`、`passphrase` 留空或省略则保留原值，`clear_passphrase: true` 显式清除口令。更换私钥时校验有效口令并更新公钥与指纹，关联连接继续使用同一凭据 ID。 |
| `GET/POST` | `/api/ssh-connections` | SSH 连接列表或创建。 |
| `PUT/DELETE` | `/api/ssh-connections/:connectionId` | 修改或删除当前用户的连接。编辑密码认证连接时，`password` 留空保留原密码；从私钥切换到密码认证时必须提供密码。切换认证方式会清除旧方式的凭据引用或密码。 |
| `POST` | `/api/ssh-connections/:connectionId/test` | 测试连接。 |
| `GET/POST` | `/api/ai/providers` | AI 模型配置列表或创建。 |
| `PUT/DELETE` | `/api/ai/providers/:providerId` | 修改或删除模型配置。 |
| `POST` | `/api/ai/providers/:providerId/test` | 测试模型接口。 |
| `GET/POST` | `/api/projects/:id/ai/conversations` | AI 会话列表或创建。 |
| `GET/PATCH/DELETE` | `/api/projects/:id/ai/conversations/:conversationId` | 会话详情、重命名或删除。 |
| `POST` | `/api/projects/:id/ai/conversations/:conversationId/messages` | 发送消息并启动自动编排。 |
| `POST` | `/api/projects/:id/ai/conversations/:conversationId/stop` | 停止当前生成任务。 |
| `GET` | `/api/projects/:id/ai/conversations/:conversationId/stream` | AI 文本及画布操作 SSE 流。 |

### 工作流、计划与运行

| 方法 | 路径 | 说明 |
| --- | --- | --- |
| `GET/POST` | `/api/projects/:id/workflows` | 工作流列表或创建。 |
| `GET/PUT/DELETE` | `/api/projects/:id/workflows/:workflowId` | 工作流读取、保存或删除。 |
| `GET` | `/api/projects/:id/workflows/:workflowId/history` | 保存历史列表。 |
| `GET` | `/api/projects/:id/workflows/:workflowId/history/:revisionId` | 历史版本详情。 |
| `POST` | `/api/projects/:id/workflows/:workflowId/copy` | 复制到目标项目。 |
| `POST` | `/api/projects/:id/workflows/:workflowId/runs` | 手动创建运行。 |
| `GET/PUT/DELETE` | `/api/projects/:id/workflows/:workflowId/schedule` | 定时计划读取、保存或删除。 |
| `GET` | `/api/projects/:id/workflows/:workflowId/schedule-events` | 计划触发记录。 |
| `POST` | `/api/projects/:id/workflows/:workflowId/schedule/trigger` | 立即测试计划。 |
| `GET` | `/api/projects/:id/runs` | 项目运行列表。 |
| `GET` | `/api/projects/:id/runs/:runId` | 运行、节点和输出详情。 |
| `POST` | `/api/projects/:id/runs/:runId/rerun` | 开发者及以上角色直接重新运行已结束任务，无需请求体。沿用原工作流快照和产物版本，读取当前环境变量，创建新的手动运行并返回 `201`。不修改原运行；活动任务返回 `409`，已删除的工作流或产物返回 `404`。 |
| `GET` | `/api/projects/:id/runs/:runId/logs` | 历史日志。 |
| `GET` | `/api/projects/:id/runs/:runId/logs/stream` | SSE 实时日志。 |
| `POST` | `/api/projects/:id/runs/:runId/cancel` | 请求取消运行。 |

## SSH 文件上传重试与续传

`sftp_upload`（SFTP 上传）和 `sftp_extract`（上传并解压）节点的“重试次数”默认是 `5`，表示首次执行失败后最多再试 5 次，共 6 次尝试；设置为 `0` 可关闭重试，允许范围为 `0–10`。新节点以及未传 `retries` 字段的节点使用默认值，已有节点明确保存的数值（包括 `0`）保持不变。

同一次节点执行的自动重试会重新建立 SSH/SFTP 连接，从服务器已确认写入的连续字节位置续传，不会清空已经上传的前缀；丢失确认的尾部会先截断后重新发送。多文件上传会跳过本节点已经完成且远端未改变的文件。“上传并解压”也使用相同的上传进度，上传完成后继续执行远端解压流程。远端文件被删除或源文件改变时，会重新上传对应文件。

日志包含上传百分比、续传位置、跳过文件和重试次数。重试之间有 1–5 秒的递增等待，取消任务会中断等待和传输；自动重试仍受节点总超时约束。达到重试上限后，节点和整条运行记录标记失败。进度限定于当前节点的自动重试，不会复用其他任务或手动重新运行的上传进度。

## Action 调用说明

Action 会将匹配的文件确定性打包为一个 ZIP，并以 multipart 流式上传。Tag 构建使用 Tag 名作为版本；其他构建使用完整 commit SHA；也可以显式传入 `version`。

### Gitea Actions

```yaml
- name: Upload artifact
  uses: https://gitea.s1f.ren/shiran/product-server-action@v1.2
  with:
    url: ${{ vars.ARTIFACT_SERVER_URL }}
    token: ${{ vars.ARTIFACT_SERVER_TOKEN }}
    path: |
      dist/**
      checksums.txt
    name: web-build
```

### GitHub Actions

```yaml
- name: Upload artifact
  uses: zouXH-god/product-server-action@v1.2
  with:
    url: ${{ vars.ARTIFACT_SERVER_URL }}
    token: ${{ secrets.ARTIFACT_SERVER_TOKEN }}
    path: |
      dist/**
      checksums.txt
    name: web-build
```

输入参数：

| 参数 | 必填 | 默认值 | 说明 |
| --- | --- | --- | --- |
| `url` | 是 | 无 | Product Server 根 URL，末尾 `/` 会自动移除。 |
| `token` | 是 | 无 | 目标产物项目的唯一 Token。 |
| `path` | 是 | 无 | 换行分隔的文件、目录或 glob。 |
| `name` | 否 | `artifact.zip` | 上传的 ZIP 文件名，缺少 `.zip` 时自动补充。 |
| `version` | 否 | Tag 或完整 SHA | 手动覆盖发布版本。 |
| `probe-concurrency` | 否 | `5` | 测速并发数，必须为正整数，直连也占一个名额。 |

### 上传线路与测速

管理员在“网络代理”页面维护全局节点。代理地址使用 `http://host:port`，支持无认证或可选 Basic 认证；用户名和密码通过独立字段填写，不放在 URL 中。密码使用 `SECRET_ENCRYPTION_KEY` 加密保存，编辑时密码留空保持原值，勾选“清除用户名和密码”可以移除认证。管理接口不返回明文密码。

创建和更新代理的 JSON 字段为 `name`、`url`、`username`、`password`、`enabled`，另可传 `clear_auth: true` 清除认证。管理响应包含 `password_set`、`available`、`health_status`、`last_checked_at` 和 `last_check_error`；项目 Token 列表接口仅返回启用且近期检测可用节点的 `id`、`name`、`url`、`username`、`password`，这些凭据会交给持有有效项目 Token 的 CI。

Server 启动时立即检测一次，之后每分钟检查全部启用节点，最多并发 5 个，每个节点连接超时 10 秒。新增、编辑或重新启用节点时也会立即检测，保存操作最多等待一次连接超时。检测从 Server 直接建立到代理地址的 TCP 连接（未填写端口时使用 80），不发送文件，也不验证代理认证或转发能力。连接失败会标记不可用，后续定时检查连接成功后自动恢复；禁用节点不检测。旧检测结果不能覆盖已修改的节点配置。

`health_status` 分别为 `available`（可用）、`unavailable`（不可用）、`pending`（待检测）、`stale`（结果超过 3 分钟）和 `disabled`（已禁用）。只有启用且最近 3 分钟内检测通过的节点会下发；升级前的节点初始为待检测，启动后的首轮检查通过后即可使用。管理页面每 15 秒刷新状态。此检测反映 Server 侧的端口连通性，CI 仍按原有流程验证其网络环境下的实际上传速度和代理认证。

Action 打包后先通过直连拉取节点列表（总超时 10 秒），再以默认 5 路并发分别测试直连和每个代理。每条线路发送相同的 1MiB 随机数据，完整请求总超时 10 秒，包含连接、代理握手、TLS 握手和服务端确认。测速请求不创建产物、发布版本或工作流事件，也不计入项目存储配额。所有测试结束后按耗时选择最快的成功线路；并发测试可能竞争本地出口带宽，可用 `probe-concurrency: '1'` 改为串行。

获取列表失败（包括旧后端不支持接口）或所有线路测速失败时，Action 尝试直连上传。正式上传不限制总时长，网络无活动 120 秒超时；网络错误、代理认证失败、HTTP 408、429 或 5xx 会按测速排名切换到下一条成功线路，每条线路最多尝试一次。401、403、409 等业务错误直接终止。换线时重新读取同一 ZIP 并保留版本和元数据，服务端按原有幂等规则处理重复请求。

直连明确绕过环境代理；HTTPS 目标通过 HTTP CONNECT 隧道传输并校验目标证书。代理列表首次获取依赖直连，不支持通过预置代理引导发现。部署时先升级后端，再发布并更新 CI 使用的 Action 版本；Action 的 `dist/index.js` 必须与源码一起更新。本功能不影响 Worker 的 SFTP 上传。

### 上传输出

输出参数包括 `version`、`branch`、`file`、`sha256` 和不含 Token 的 `download-url`。上传成功后，产物项目会保留原始 ZIP，并在独立目录中提供自动解压后的文件树。生产环境应使用 HTTPS；通过查询参数下载时，项目 Token 可能出现在浏览器历史或代理日志中。

下载示例：

```bash
curl -fL "https://product.example.com/api/download?token=ps_xxx&version=latest&file=artifact.zip" -o artifact.zip
```
