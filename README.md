# Go App Service 项目模板

[![Go Reference](https://pkg.go.dev/badge/github.com/goairix/app.svg)](https://pkg.go.dev/github.com/goairix/app)
[![Go Report Card](https://goreportcard.com/badge/github.com/goairix/app)](https://goreportcard.com/report/github.com/goairix/app)
[![License](https://img.shields.io/github/license/goairix/app.svg)](https://github.com/goairix/app/blob/main/LICENSE)
[![Ask DeepWiki](https://deepwiki.com/badge.svg)](https://deepwiki.com/goairix/app)

一个基于 Go 语言的现代化微服务项目模板，采用领域驱动设计（DDD）架构，集成了常用的中间件和工具，可快速启动新的服务项目。

## 🚀 特性

- **现代化架构**: 采用领域驱动设计（DDD）和清洁架构
- **多协议支持**: HTTP、gRPC、WebSocket 多协议服务
- **依赖注入**: 使用 Google Wire 进行依赖注入
- **数据库支持**: 支持 PostgreSQL、MySQL，集成 GORM ORM
- **缓存支持**: Redis 缓存，支持单机、集群、哨兵模式
- **消息队列**: 支持 AMQP 消息队列
- **可观测性**: 集成 OpenTelemetry，支持链路追踪、指标监控、日志收集
- **文件存储**: 支持本地存储、MinIO 对象存储
- **第三方集成**: 微信小程序、阿里云服务等
- **开发工具**: 热重载、代码检查、Git hooks

## 配置生效回执

设置 `GOAIRIX_CONFIG_STATUS_FILE` 后，进程在已启用的服务完成启动和注册时写入配置回执，后续随配置中心更新。新请求可读取更新后的 JWT 签名密钥和微信小程序凭据。若同一次变更还涉及监听端口、数据库连接、缓存驱动等启动设置，回执显示 `restart_required`，重启后才会完整生效。

## 📁 项目结构

```
├── cmd/                   # 应用程序入口
│   └── app/               # 主应用
├── configs/               # 配置文件
├── internal/              # 内部代码
│   ├── application/       # 应用层
│   │   ├── file/          # 文件服务
│   │   └── passport/      # 认证服务
│   ├── di/                # 依赖注入
│   ├── domain/            # 领域层
│   │   ├── file/          # 文件领域
│   │   ├── passport/      # 认证领域
│   │   ├── shared/        # 共享领域
│   │   └── user/          # 用户领域
│   ├── infrastructure/    # 基础设施层
│   │   ├── config/        # 配置管理
│   │   ├── event/         # 事件处理
│   │   ├── migration/     # 数据库迁移
│   │   ├── persistence/   # 数据持久化
│   │   ├── server/        # 服务器
│   │   └── shared/        # 共享基础设施
│   └── interfaces/        # 接口层
│       ├── grpc/          # gRPC 接口
│       ├── http/          # HTTP 接口
│       └── websocket/     # WebSocket 接口
├── scripts/               # 脚本文件
├── uploads/               # 上传文件目录
└── var/                   # 运行时文件
    ├── data/              # 数据文件
    ├── logs/              # 日志文件
    └── tmp/               # 临时文件
```

## 🛠️ 技术栈

### 核心框架
- **Go**: 1.26.11+
- **Gin**: HTTP Web 框架
- **gRPC**: 高性能 RPC 框架
- **WebSocket**: 实时通信

### 数据存储
- **GORM**: ORM 框架
- **PostgreSQL/MySQL**: 关系型数据库
- **Redis**: 缓存和会话存储

### 中间件和工具
- **Google Wire**: 依赖注入
- **Viper**: 配置管理
- **Zap**: 结构化日志
- **JWT**: 身份认证
- **OpenTelemetry**: 可观测性
- **AMQP**: 消息队列

### 第三方服务
- **微信小程序**: 微信生态集成
- **阿里云**: 云服务集成
- **MinIO**: 对象存储

## 🚀 快速开始

### 环境要求

- Go 1.26.11+
- PostgreSQL 或 MySQL。启用 PostgreSQL 迁移前，目标库须提供 `uuid_generate_v7() RETURNS uuid`，账户与文件表用它生成 UUID 主键。
- Redis
- RabbitMQ (可选)

### 安装

1. **克隆项目**
```bash
git clone https://github.com/goairix/app.git
cd app
```

2. **初始化项目**
```bash
make init
```
这个命令会：
- 安装 Git hooks
- 安装 fresh 热重载工具
- 复制 `.env.example` 到 `.env`
- 下载依赖

3. **配置环境变量**
```bash
cp .env.example .env
# 编辑 .env 文件，配置数据库、Redis 等连接信息
```

4. **生成依赖注入代码**
```bash
make wire
```

### 运行

#### 开发模式（热重载）
```bash
make run
```

#### 生产模式
```bash
go build -o app main.go
./app
```

### 测试

```bash
# 运行测试
make test

# 代码检查
make lint
```

## ⚙️ 配置说明

### 环境变量配置

主要的环境变量配置项：

```bash
# 应用配置
APP_ENV=dev                    # 环境：dev/prod
APP_DEBUG=true                 # 调试模式
APP_DOMAIN=http://127.0.0.1:8080  # 供业务读取的对外 URL，监听地址由 server 配置

# 服务端口
SERVER_HTTP_PORT=8080          # HTTP 服务端口
SERVER_GRPC_PORT=3000          # gRPC 服务端口
SERVER_HEALTH_CHECK_PORT=5000  # 健康检查端口

# 数据库配置
MAIN_DB_HOST=localhost
MAIN_DB_PORT=5432
MAIN_DB_DATABASE=app
MAIN_DB_TRACER_ENABLE=false    # 配合 monitor.enabled 开启请求内 SQL span
MAIN_DB_USERNAME=postgres
MAIN_DB_PASSWORD=your_password

# Redis 配置
MAIN_REDIS_HOST=127.0.0.1
MAIN_REDIS_PORT=6379
MAIN_REDIS_PASSWORD=
MAIN_REDIS_KEY_PREFIX=app

# JWT 配置
SECURITY_JWT_SECRET=your-secret-key

# 可观测性配置
MONITOR_SERVICE_NAME=app
MONITOR_TRACER_OTLP_ENABLED=false
MONITOR_TRACER_OTLP_PROTOCOL=http/protobuf
MONITOR_TRACER_OTLP_ENDPOINT=http://127.0.0.1:4318
```

### HTTP 服务注册到网关

app 默认关闭网关接入。`gateway.enabled: false` 时，app 跳过网关接入和服务注册，不会为网关创建 etcd 客户端。本机 HTTP 服务仍由 `server.http.enabled` 控制，gRPC 服务和注册使用各自的配置。

需要接入网关时，在 YAML 中开启 `gateway.enabled` 和 `server.http.enabled`，将 `gateway.etcd.endpoints`、`prefix` 指向网关用于服务发现的 etcd 集群和前缀。环境变量 `GATEWAY_ETCD_ENDPOINTS` 支持以逗号分隔多个地址。

服务启动后以 `app.name` 注册 HTTP 实际监听端口。监听通配地址时使用本机出口 IP，多网卡部署可将 `server.http.host` 绑定到网关可达的地址。实例版本优先取 `app.version`（`APP_VERSION`），留空时取 `monitor.service_version`。注册失败会中止启动并清理已启动的服务，正常退出时先从网关下线。修改注册配置后重启生效。

### gRPC 服务发布与直连

`server.grpc.enabled` 控制本机监听。默认随监听器发布服务，设置 `etcd.grpc.enabled: false` 或 `GRPC_ETCD_ENABLED=false` 可以保留监听并关闭发布。客户端按服务声明的发现名（例如 `file.FileService`）查找端点，再用生成的 protobuf 客户端直连。动态发现按需装配，固定地址调用可以独立使用。

同一 etcd 集群上，HTTP 与 gRPC 使用分开的 key 前缀，两者应避免相同或互为父子目录。gRPC 默认前缀为 `/grpc/`，本项目示例配置显式使用 `/app/`。更改前缀时应同步核对调用方的发现配置。

### YAML 配置文件

详细配置请参考 `configs/config.yaml` 文件。

## 🏗️ 架构设计

本项目采用领域驱动设计（DDD）和清洁架构：

### 分层架构

1. **接口层 (Interfaces)**: 处理外部请求（HTTP、gRPC、WebSocket）
2. **应用层 (Application)**: 业务用例和应用服务
3. **领域层 (Domain)**: 核心业务逻辑和领域模型
4. **基础设施层 (Infrastructure)**: 数据持久化、外部服务集成

### 依赖注入

应用只有一个 Wire 注入函数 `internal/di/wire.go` 中的 `initApp`。各业务模块在 `internal/di/modules/` 维护自己的 provider set。后台任务也可以通过构造函数注入相同的应用服务。

`grpc_client.targets` 按逻辑名称配置下游。例如，`accounts: {mode: fixed, address: "127.0.0.1:9000"}` 直连地址，`accounts: {mode: discovery, service_name: "user.MemberService"}` 使用发现服务。默认的 `di.InitApp(ctx)` 只装配本地业务。需要下游时，在进程入口改用 `di.InitAppWithTargets(ctx, []string{"accounts"})` 并将连接传给对应的业务适配器。两种模式均可以单独关闭本地 gRPC 监听和发布。

## 📊 可观测性

### 链路追踪
- 支持 OpenTelemetry
- HTTP 和 gRPC 入口接续上游追踪上下文，没有上游上下文时生成新的 `trace_id`。关闭 `monitor.enabled` 或 OTLP 上报时，HTTP 统一响应和带请求上下文的本地日志仍可按同一个 ID 关联。
- 追踪、指标和 OTel 日志可分别配置 `monitor.{tracer,metrics,log}.otlp_protocol`，修改后重启生效。默认使用 `http/protobuf`。例如，要向本机 Collector 上报 gRPC 追踪，将 `monitor.tracer` 的 `otlp_enabled` 设为 `true`、`otlp_protocol` 设为 `grpc`、`otlp_endpoint` 设为 `http://127.0.0.1:4317`。使用 TLS 时填写 `https://` 地址。开启 `monitor.log.otlp_enabled` 后，业务 Zap 日志同时写入本地文件并按 `monitor.log` 配置上报。两处使用相同的日志级别，传入请求上下文时可用同一个 trace ID 关联。
- 自动追踪 HTTP、gRPC、数据库请求

### 指标监控
- 应用性能指标
- 业务指标
- 系统资源指标

### 日志
- 结构化日志（JSON 格式）
- 日志轮转
- 可配置日志级别

## 🔧 开发工具

### 热重载
```bash
make run  # 使用 fresh 工具进行热重载
```

### 代码生成
```bash
make wire      # 生成依赖注入代码
make wire-show # 查看依赖关系图
```

### 代码质量
```bash
make lint  # 运行 golangci-lint
make test  # 运行测试
```

### Git Hooks
Windows 安装 Git for Windows 后，可以在 PowerShell 或 CMD 中从项目根目录运行：

```powershell
.\scripts\install-hooks.cmd
```

每个新克隆的工作副本安装一次。随后从 PowerShell、CMD 或 IDE 执行 `git commit` 时，Git for Windows 会调用自带的 Bash 运行钩子。首次提交 Go 文件前，安装项目使用的检查工具，并确保 Go 的工具安装目录（默认 `%USERPROFILE%\go\bin`）已加入 `PATH`。

```powershell
go install golang.org/x/tools/cmd/goimports@v0.47.0
go install golang.org/x/tools/go/analysis/passes/shadow/cmd/shadow@v0.47.0
go install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.11.3
```

项目包含预配置的 Git hooks：
- `pre-commit`: 提交前代码检查
- `commit-msg`: 提交信息格式检查

## 🚀 部署

### Docker 部署

项目包含多阶段生产 `Dockerfile` 与 `.dockerignore`（非 root `app` 用户运行，默认暴露 `8080/3000/4000/5000`，并对 `SERVER_HEALTH_PORT` 执行 TCP 健康检查）。支持通过构建参数覆盖私有镜像仓库的基础镜像、Alpine 软件源与 Go 模块代理：

```bash
# 默认构建（本机架构）
docker build -t app-service .

# 自定义私有仓库基础镜像、Alpine 源与 GOPROXY
docker build \
  --build-arg BUILDER_IMAGE=harbor.corp.internal/base/golang:1.26.11-alpine \
  --build-arg RUNTIME_IMAGE=harbor.corp.internal/base/alpine:3.21 \
  --build-arg ALPINE_MIRROR=mirrors.aliyun.com \
  --build-arg GOPROXY=https://goproxy.cn,direct \
  -t app-service .

# 或直接使用 goairix CLI 构建（支持多架构 --platform linux/amd64,linux/arm64）
goairix build --tag v1.0.0 --builder-image harbor.corp.internal/base/golang:1.26.11-alpine --runtime-image harbor.corp.internal/base/alpine:3.21

# 运行容器
docker run -p 8080:8080 -p 5000:5000 app-service
```

可用构建参数：`BUILDER_IMAGE`（默认 `golang:${GO_VERSION}-alpine`）、`RUNTIME_IMAGE`（默认 `alpine:${ALPINE_VERSION}`）、`GO_VERSION`、`ALPINE_VERSION`、`ALPINE_MIRROR`、`GOPROXY`。

### 生产环境

1. 设置环境变量 `APP_ENV=prod`
2. 配置生产数据库和 Redis
3. 启用可观测性监控
4. 配置负载均衡和反向代理

### 升级后回收旧 Redis 缓存键

用户资料标签版本保留 1 小时。新实例在读写时会替换旧的永久版本键。所有旧实例下线后，可在配置的 Redis Cache 库对长期未访问的键做一次清理。使用 `SCAN` 按游标分批匹配 `<CACHE_REDIS_KEY_PREFIX>:__cv:user:tag:user:*`，逐键执行 `EXPIRE <key> 3600 NX`，直到游标返回 0。匹配时按实际前缀转义 Redis 通配符，前缀为空时保留开头的冒号。此命令保留键值，只给无 TTL 的键设置过期时间。

在同一 Redis Cache 库分批扫描 `wx:mini_program_session_key:*`。仅对无 TTL 的旧会话哈希执行 `EXPIRE <key> 1800 NX`。两个扫描都应连接主节点，集群模式下逐个主节点扫描。`EXPIRE ... NX` 适用于 Redis 7+，旧版本可用单键 Lua 脚本在 `TTL == -1` 时执行 `EXPIRE`，使判断与设置原子完成。

## 📝 开发指南

app 的 gRPC 契约由独立 Go 模块 `github.com/goairix/app/api` 发布。其他服务可直接导入指定版本的生成包。使用示例、兼容性检查和标签规则见 [gRPC 契约说明](api/README.md)。

### 添加新功能

1. **创建领域模型** (`internal/domain/`)
2. **实现应用服务** (`internal/application/`)
3. **添加基础设施** (`internal/infrastructure/`)
4. **创建接口层** (`internal/interfaces/`)
5. **配置依赖注入** (`internal/di/`)

业务构造函数放进 `internal/di/modules/` 对应模块的 Wire provider set。已有入口新增依赖时，更新 provider 或接口绑定，运行 `make wire`。Wire 会沿 handler、应用服务、领域服务和仓储推导构造顺序。

HTTP 路由和 gRPC 服务分别在接口层注册。协议开关控制监听和发布，业务模块的 provider set 不随协议开关切换。

### 最佳实践

- 遵循 SOLID 原则
- 使用接口进行解耦
- 编写单元测试
- 保持代码简洁
- 添加适当的日志和监控

## 🤝 贡献

1. Fork 项目
2. 创建功能分支
3. 提交更改
4. 推送到分支
5. 创建 Pull Request

## 📄 许可证

本项目采用 MIT 许可证 - 查看 [LICENSE](LICENSE) 文件了解详情。

## 可选组件与内存 MQ 迁移

数据库、存储和 MQ 可由各自的开关单独启用，供后台业务复用。旧配置省略数据库或存储开关时，按迁移和已启用协议的需要打开资源。协议或迁移缺少必需组件时，启动会在监听和发布前报出对应配置键。仅运行健康监听时，请关闭迁移和用不到的组件。

旧配置省略 `message_queue.enabled` 或设置为 `false` 时曾使用内存队列。升级前应为仍需内存收发的服务设置以下配置，新旧版本均支持：

```yaml
message_queue:
  enabled: true
  driver: memory
```

升级后省略开关或设置为 `false` 均关闭 MQ。

## 文件上传与分片回收

普通上传的请求体上限等于最大允许文件大小加 1 MiB 表单开销。当前最大文件为 2 GiB 视频，各文件类型仍按各自策略校验。单个分片最大 16 MiB，请求体最大 17 MiB。已知长度和流式上传超出上限都会返回 HTTP 413。

启用 HTTP 的实例在启动时扫描一次，此后每小时扫描。初始化上传、成功写入分片或成功查询进度后，会话可继续使用 24 小时。清理任务与上传、合并使用同一行数据库锁。会话过期后，任务先取消存储端上传并清除分片，再删除数据库记录。删除失败会保留状态，下一轮重试。Redis 分片清单保留到文件清理成功。

升级时请先运行文件迁移 `file_202612060100`。数据库自动迁移关闭的部署也需要先完成该迁移。旧版正在上传的记录首次被扫描时获得 24 小时宽限。请在宽限期内切换所有写入实例，旧版本不会为活动上传续期。本地驱动的多实例部署需要所有实例通过相同绝对路径共享上传目录和系统临时目录（`TMPDIR`），选择 Redis 清单时也须共享分片文件。清理任务依赖清单中的文件路径，迁移存储或删除清单前应先完成或回收进行中的会话。
