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
APP_DOMAIN=http://127.0.0.1:8080

# 服务端口
SERVER_HTTP_PORT=8080          # HTTP 服务端口
SERVER_GRPC_PORT=3000          # gRPC 服务端口
SERVER_HEALTH_CHECK_PORT=5000  # 健康检查端口

# 数据库配置
MAIN_DB_HOST=localhost
MAIN_DB_PORT=5432
MAIN_DB_DATABASE=app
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

在 `internal/di/components.go` 为每个业务入口声明必需组件、出站 gRPC 目标和装配函数。启动时统一校验，再为所选入口共享连接。新增入口的 Wire 构造函数放在 `internal/di/wire.go`，在 `internal/di/entries.go` 挂载到对应协议。变更后运行 `make wire`。

`grpc_client.targets` 按逻辑名称配置下游。例如，`accounts: {mode: fixed, address: "127.0.0.1:9000"}` 直连地址，`accounts: {mode: discovery, service_name: "user.MemberService"}` 使用发现服务。仅声明使用 `accounts` 的入口会取得该连接。两种模式均可以单独关闭本地 gRPC 监听和发布。

## 📊 可观测性

### 链路追踪
- 支持 OpenTelemetry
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
项目包含预配置的 Git hooks：
- `pre-commit`: 提交前代码检查
- `commit-msg`: 提交信息格式检查

## 🚀 部署

### Docker 部署

项目包含 `.dockerignore` 文件，可以构建 Docker 镜像：

```bash
# 构建镜像
docker build -t app-service .

# 运行容器
docker run -p 8080:8080 app-service
```

### 生产环境

1. 设置环境变量 `APP_ENV=prod`
2. 配置生产数据库和 Redis
3. 启用可观测性监控
4. 配置负载均衡和反向代理

## 📝 开发指南

### 添加新功能

1. **创建领域模型** (`internal/domain/`)
2. **实现应用服务** (`internal/application/`)
3. **添加基础设施** (`internal/infrastructure/`)
4. **创建接口层** (`internal/interfaces/`)
5. **配置依赖注入** (`internal/di/`)

业务构造函数放进 `internal/di/modules/` 对应模块的 Wire provider set。已有入口新增依赖时，更新 provider 或接口绑定，运行 `make wire`。Wire 会沿 handler、应用服务、领域服务和仓储推导构造顺序。

新增可选入口时，在 `internal/di/components.go` 声明启用条件和必需资源，在 `wire_entries.go` 声明该入口的 injector。`wire.go` 的应用级 injector 为已选入口创建共享资源。入口复用同一组连接池，配置关闭的入口会跳过整个业务依赖图。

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

启动时只为已启用的业务入口装配依赖。显式关闭业务必需的组件会在监听和注册前触发 panic，错误包含入口和配置键。数据库迁移本身也需要 SQL。仅运行健康监听时请关闭迁移。

旧配置省略 `message_queue.enabled` 或设置为 `false` 时曾使用内存队列。升级前应为仍需内存收发的服务设置以下配置，新旧版本均支持：

```yaml
message_queue:
  enabled: true
  driver: memory
```

升级后省略开关或设置为 `false` 均关闭 MQ。
