# app 开发指南

`github.com/goairix/app` 可以独立运行，也可以按配置接入配置中心、网关和可观测性组件。以下命令均在本仓库根目录执行。

## 使用 Goairix CLI 技能（AI Agent 优先）

在动手改造、扩展或排查之前，AI Agent 应优先读取并遵循 Goairix CLI 技能（[`.agents/skills/goairix-cli/SKILL.md`](.agents/skills/goairix-cli/SKILL.md) 及其 `references/` 参考手册）；若当前仓库尚未安装或版本落后，运行 `goairix skill install`（升级加 `--update`）获取最新内置技能。

- **先用只读快照摸清全局**：优先执行 `goairix context --json` 一次性获取组件、模板新鲜度、Proto 契约、DDD/replace 违规与上层工作区信息；排查工具链用 `goairix doctor --json`。
- **脚手架、生成与治理走 CLI**：新增业务模块用 `goairix module add <name>`、新增/发版 Proto 契约用 `goairix proto new|status|release`、追加组件用 `goairix add <component...>`、统一生成 Buf/Wire 用 `goairix gen`、DDD 与 `go.mod` 红线巡检用 `goairix check [--staged] [--json]`、安全升级模板用 `goairix upgrade --dry-run`、构建单/多架构镜像用 `goairix build --dry-run --json`（所有写操作先 `--dry-run` 预览）。
- **多微服务联调遵循工作区技能**：若当前服务归属于上层 `goairix.stack.yaml` 工作区，跨服务 `api/` 联调一律用 `goairix stack link`（通过工作区 `go.work` 解析，严禁手写跨仓库 `go.mod replace`），启停与日志排查遵守技能中的非交互防阻塞红线。

## DDD 分层（强制）

本项目采用领域驱动设计（DDD）。新增和修改业务代码时，必须先确定它属于哪个业务域、承担哪一层的职责。同一条业务规则由所属领域统一维护，HTTP、gRPC、WebSocket 和事件消费者通过应用用例复用它。

| 层 | 目录 | 职责与边界 |
| --- | --- | --- |
| 接口层 | `internal/interfaces/` | 解析请求、校验协议格式，将输入转换为用例参数，调用应用服务，再把结果和错误映射为协议响应。禁止在 handler 中判断业务状态、直接调用仓储或访问数据库。 |
| 应用层 | `internal/application/` | 编排用例，组织领域对象、仓储、事务和事件发布。通过构造函数接收所需接口。禁止在应用服务中复制领域规则，或直接使用数据库、缓存、消息队列及外部 SDK 的具体实现。 |
| 领域层 | `internal/domain/` | 按业务域组织实体、值对象、领域服务、领域事件及仓储和端口接口。实体和值对象维护自身的不变量与状态转换。领域层禁止依赖应用层、接口层和基础设施层，领域接口中也禁止出现 Gin、Protobuf、GORM 或外部 SDK 类型。 |
| 基础设施层 | `internal/infrastructure/` | 实现仓储和外部能力端口，封装数据库、缓存、消息、存储及第三方客户端，负责持久化实体与领域模型的转换。业务决策归所属领域。 |

业务调用方向为 **接口层 → 应用层 → 领域层**。领域服务运行时可以调用数据库仓储或存储适配器，源码只依赖内层契约。基础设施层依赖这些契约和领域类型，`internal/di/` 在启动时注入具体实现。

### 领域层放什么

先按业务概念选定所属领域（如 `file`、`user`、`permission`），再在 `internal/domain/<领域>/` 下按需建立子包。

| 子包 | 应放入的内容 | 项目示例 |
| --- | --- | --- |
| `model/` | 有业务身份和生命周期的实体、聚合根及其内部对象。创建条件和状态变更写在构造函数或模型方法中，由聚合根维护需要同时成立的规则。 | `MultipartUpload` 持有分片，通过 `AddPart`、`Complete`、`Abort` 表达上传进度和状态变化。 |
| `valueobject/` | 由值决定含义的业务类型，以及构造、规范化、校验和比较等行为。 | `user/valueobject.Avatar` 表达头像取值和默认值。登录响应所需的公开 URL 由应用层通过适配器生成。 |
| `service/` | 无法自然归属单个实体或值对象的业务规则，特别是需要查询仓储或协调多个领域对象的规则。领域服务契约和业务实现都放在这里。 | `FileDomainService.CheckFileNameAvailable` 调用仓储检查重名，并决定返回哪个领域错误。 |
| `repository/` | 按领域语言定义读取、保存和查找聚合所需的接口，以及接口所需的查询条件。参数和结果使用领域类型。 | `FileRepository` 和 `FileQuery` 定义文件查询能力，`FindByID` 返回领域模型 `*model.File`。 |
| `port/` | 领域规则需要、由外部提供的其他能力。方法名、参数和错误语义按业务需要设计。 | `FileStorage` 描述文件与分片操作，`FilePolicy` 提供上传类型及大小限制。 |
| `event/`、`errors/` | 事件表示已经发生的业务事实，定义事件名和负载。错误表示调用方需要识别的业务失败，定义错误码和错误值。 | `file/event` 定义 `file.uploaded` 及其负载，`file/errors` 定义 `ErrFileNameExists`。事件的业务响应放在应用层，例如 `internal/application/file/event/handler/`。消息投递由基础设施处理，协议错误响应由接口层映射。 |

`internal/domain/shared/` 只放跨领域且**业务含义相同**的概念，例如 `valueobject.BinaryStatus`、领域事件和错误的公共类型，以及共享的事务和事件发布端口。只在一个域内使用的规则留在所属域。仅名称相同不足以提取到 `shared`。

### 契约在哪里定义、在哪里实现

定义接口前先写清**哪个调用方需要哪些方法**。已有契约满足需求就直接复用。仓储接口描述聚合的存取，其他出站端口描述内层需要外部完成的动作。契约要说明调用方依赖的行为，例如记录不存在时返回什么、重复执行是否安全。SQL、Redis key、SDK 请求以及重试细节由实现维护。

| 契约 | 定义位置 | 实现与装配 |
| --- | --- | --- |
| 领域仓储 | `internal/domain/<领域>/repository/` | `internal/infrastructure/persistence/repository/<领域>/` 实现读写和领域模型转换。GORM 表映射在 `internal/infrastructure/persistence/entity/`。例如 [FileRepository 契约](internal/domain/file/repository/file.go) 和[数据库实现](internal/infrastructure/persistence/repository/file/file.go)。 |
| 领域外部能力 | `internal/domain/<领域>/port/` | `internal/infrastructure/adapter/<领域>/` 将 SDK、存储或配置转换为领域所需能力。例如 [FileStorage 契约](internal/domain/file/port/storage.go) 和[存储适配器](internal/infrastructure/adapter/file/storage_adapter.go)。 |
| 跨域共享能力 | `internal/domain/shared/port/` | `internal/infrastructure/adapter/shared/` 实现共享端口。例如 `TransactionManager` 的调用方提供事务回调，适配器委托持久化层执行。`EventPublisher` 的适配器把领域事件交给基础设施事件总线。 |
| 领域服务 | `internal/domain/<领域>/service/` | 在同包实现业务规则，构造函数接收仓储或端口。例如 [FileDomainService 及其实现](internal/domain/file/service/file.go)。追踪等装饰器可在外层实现同一契约，并把业务调用委托给领域服务。 |
| 应用用例 | `internal/application/<模块>/service/` | 同包的应用服务实现用例编排，组织领域调用、事务及事件发布。`dto/command`、`dto/response` 属于应用模块。HTTP、gRPC 等入口将协议类型与用例输入输出相互转换。 |
| 仅供某个用例或入口使用的能力 | 在实际消费它的应用包或接口层包定义最小接口 | 例如 [登录用例](internal/application/passport/service/passport.go) 定义 `AvatarURLResolver`，由[头像适配器](internal/infrastructure/adapter/user/avatar.go) 实现。WebSocket 入口定义 `TokenVerifier`，由认证应用服务实现。底层驱动之间的接口留在对应基础设施包。 |

新增契约时沿一条真实调用链核对装配。例如文件存储由领域服务通过构造函数接收 `FileStorage`，[端口 provider](internal/di/provider/port.go) 用应用持有的存储实例构造适配器，[文件模块的 Wire 集合](internal/di/modules/file.go) 将它与仓储、领域服务和应用服务一起装配。其他业务模块沿用 `internal/di/modules/` 的组织方式。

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
- app 对外的 gRPC 契约由 `github.com/goairix/app/api` 独立发布。只在 `api/proto/` 维护源文件，运行 `make proto-lint proto-gen` 更新 `api/generated/go/`，用 `make proto-breaking` 对照已发布的契约标签。服务端和调用方均依赖发布版本，标签格式为 `api/vX.Y.Z`。详见 [gRPC 契约说明](api/README.md)。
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
