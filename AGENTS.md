# app 开发指南

`github.com/goairix/app` 可以独立运行，也可以按配置接入配置中心、网关和可观测性组件。以下命令均在本仓库根目录执行。

## DDD 分层（强制）

本项目采用领域驱动设计（DDD）。新增和修改业务代码时，必须先确定它属于哪个业务域、承担哪一层的职责。同一条业务规则由所属领域统一维护，HTTP、gRPC、WebSocket 和事件消费者通过应用用例复用它。

| 层 | 目录 | 职责与边界 |
| --- | --- | --- |
| 接口层 | `internal/interfaces/` | 解析请求、校验协议格式，将输入转换为用例参数，调用应用服务，再把结果和错误映射为协议响应。禁止在 handler 中判断业务状态、直接调用仓储或访问数据库。 |
| 应用层 | `internal/application/` | 编排用例，组织领域对象、仓储、事务和事件发布。通过构造函数接收所需接口。禁止在应用服务中复制领域规则，或直接使用数据库、缓存、消息队列及外部 SDK 的具体实现。 |
| 领域层 | `internal/domain/` | 按业务域组织实体、值对象、领域服务、领域事件及仓储和端口接口。实体和值对象维护自身的不变量与状态转换。领域层禁止依赖应用层、接口层和基础设施层，领域接口中也禁止出现 Gin、Protobuf、GORM 或外部 SDK 类型。 |
| 基础设施层 | `internal/infrastructure/` | 实现仓储和外部能力端口，封装数据库、缓存、消息、存储及第三方客户端，负责持久化实体与领域模型的转换。业务决策归所属领域。 |

业务调用方向为 **接口层 → 应用层 → 领域层**。需要外部能力时，由使用方所在的内层定义或复用接口，基础设施层实现接口，`internal/di/` 负责将具体实现注入。以文件存储为例，领域端口 `FileStorage` 定义在 `internal/domain/file/port/storage.go`，适配器位于 `internal/infrastructure/adapter/file/storage_adapter.go`，两者在 `internal/di/provider/port.go` 装配。

提交前检查本次变更的 import、构造函数参数和对外方法签名，确认没有反向依赖、绕过用例的调用或泄漏到内层的技术类型。遇到已有越层代码，新代码仍须遵守上述边界。

## Go 编码规范

1. 表示空接口时统一使用 `any`，禁止使用 `interface{}`。
2. 相邻的函数或方法声明之间空一行。后一个声明有文档注释时，空行放在注释之前，注释紧贴声明。
3. 判断错误是否匹配指定错误值时，统一使用 `errors.Is(err, target)`，禁止使用 `err == target` 或 `err != target`，以兼容包装后的错误。判断是否发生错误仍使用 `err != nil` 或 `err == nil`。需要提取具体错误类型时使用 `errors.As`。
4. `import` 按标准库、第三方包、当前 Go 模块的本地包依次分组，相邻组之间空一行。其他 `github.com/goairix/...` 模块归入第三方组，导入别名不影响分组。

```go
import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sync"
	"time"

	mqv2 "github.com/goairix/mq/v2"
	"go.uber.org/zap"

	"github.com/goairix/app/internal/di/provider"
	"github.com/goairix/app/internal/infrastructure/config"
	"github.com/goairix/app/internal/infrastructure/migration"
)
```

5. Go 代码建议每行控制在 **120 列以内**，以可读性为准。参数较多、调用嵌套或条件复杂时，即使未到 120 列也应主动换行。拆开会破坏可读性的长字符串和 URL 可以保留完整。
   - 函数和方法的声明、调用都适用。需要换行时，在左括号后换行，每个参数独占一行，末项保留逗号，右括号另起一行。简短清晰的声明和调用可以写在一行。
   - 长条件和表达式按逻辑分段，换行时将 `&&`、`||` 等二元运算符留在上一行末尾。函数体中的多条语句各占一行。

```go
adapter, err := rabbitadapter.NewReconnecting(
	ctx,
	rabbitDialer(rabbitURL(cfg)),
	rabbitadapter.Options{Prefix: QueuePrefix},
)
```

6. 使用结构体字面量初始化多个字段时，左花括号后换行，每个字段独占一行并以逗号结尾，右花括号另起一行。字段值由 `gofmt` 对齐。此规则同样适用于赋值、函数传参和直接返回。

```go
return &App{
	Config:          cfg,
	lifetime:        owner,
	Monitor:         owner.monitor,
	Logger:          logger,
	TxManager:       tx,
	RedisMain:       clients.main,
	RedisCache:      clients.cache,
	MessageQueue:    queue,
	Storage:         st,
	GRPCClients:     outbound,
	HandlerRegistry: routes,
	HTTPServer:      httpServer,
	HealthServer:    healthServer,
	GRPCServer:      grpcServer,
	WSServer:        wsServer,
	EventServer:     consumer,
}, nil
```

## Go 代码注释

- 重要常量、变量、结构体及其字段都必须有注释。说明它们的业务含义，并按需写明单位、取值范围或零值语义。例如，超时字段应说明单位以及设为零时的行为。
- 重要函数和方法必须有注释，说明用途和调用约定。涉及事务、并发或资源生命周期时，写明事务边界、并发保证或由谁负责关闭资源。导出声明的文档注释以标识符名称开头。
- 复杂或关键逻辑必须在对应代码处说明原因，例如状态迁移的前置条件、重试的幂等条件或关闭顺序的依据。修改行为时同步更新注释。

## 启动、装配与生成

- 应用启动和关闭流程在 `cmd/app/app.go`。新增需要释放的资源时，在 `internal/di/app.go` 核对初始化失败和正常关闭两条路径。
- 依赖装配在 `internal/di/`。修改 Wire provider、构造函数签名或绑定后，运行 `make wire`，将生成的 `internal/di/wire_gen.go` 随源码一起提交。
- Protobuf 定义在 `api/proto/`。修改协议后运行 `make proto-lint proto-gen`，同步更新 `api/generated/go/`。
- 跨仓库的微服务设计和实施文档放在同级工作区的 `../docs/superpowers/specs/` 和 `../docs/superpowers/plans/`。

## 配置与组件

- 应用配置结构和环境变量绑定在 `internal/infrastructure/config/`。新增配置项时，同步更新 `configs/config.yaml`。支持环境变量覆盖的项也更新 `.env.example`。本机凭据放在未纳入版本控制的 `.env`。
- 一次业务操作只读取一次 `config.Current()`，复用同一份配置快照。通过 `config.Publish()` 发布后，快照及其内部字段均按只读处理。
- 配置加载使用 `github.com/goairix/config`，etcd 客户端通过独立的 `github.com/goairix/config/source/etcd` 接入。可观测性使用 `github.com/goairix/observability`。服务发布和发现使用 `github.com/goairix/registry` 的 `backend/etcd` 子模块，出站 gRPC 客户端按需装配 `registry/grpc` resolver。HTTP 网关路由与服务间 gRPC 直连各自选址。同级源码用于联调，发布依赖版本以 `go.mod` 为准。

## 验证

Go 版本要求见 `go.mod`。以下命令允许 Go 按需选择工具链，并关闭上层 `go.work`，以验证独立检出时的依赖。环境变量仅对当前命令生效，保留开发机的默认 Go 版本。

```sh
GOTOOLCHAIN=auto GOWORK=off make test
GOTOOLCHAIN=auto GOWORK=off make lint
```

- 修改并发、热更新或关闭流程时，补跑 `GOTOOLCHAIN=auto GOWORK=off go test -race ./...`。
- 配置中心和网关的 etcd 集成测试通过 `CONFIG_TEST_ETCD_ENDPOINT` 启用。地址应指向可写的临时 etcd 实例，配置中心测试还需要 PATH 中有 `etcdctl`。未设置地址时，这些用例会跳过。
- 账号仓储的 PostgreSQL 集成测试通过 `APP_TEST_POSTGRES_DSN` 启用，测试账号需要在测试库创建临时表的权限。
- 迁移与事件启动集成测试通过 `APP_TEST_MIGRATION_POSTGRES_DSN` 启用。使用有建库权限的临时 PostgreSQL 账号，测试会创建并清理独立数据库。
- 修改的 Go 文件使用 `goimports` 和 `gofmt` 格式化。

## Git 规范

- 主动提交。代理完成任务并验证通过后，必须在汇报前自行提交本次改动，无需等待用户提醒或再次确认。
- 小步提交。较大任务按可独立验证的改动拆分，每一步验证通过后立即提交。每个提交聚焦一个目的，相关实现、测试和生成文件一起提交，多个任务分别提交。
- 提交检查和提交信息格式以 `scripts/hooks/pre-commit` 和 `scripts/hooks/commit-msg` 为准。用 `make install-hooks` 安装钩子。提交标题写清本次改动，例如 `fix(config): preserve snapshot on reload failure`。
- 需要创建开发分支时，按 `{feat|bugfix|hotfix}/功能描述` 命名。新功能用 `feat/`，常规缺陷修复用 `bugfix/`，紧急修复用 `hotfix/`，例如 `bugfix/config-reload-race`。
