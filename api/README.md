# app gRPC 契约

`github.com/goairix/app/api` 由 app 维护，单独发布 Go 模块版本。`proto/` 是协议源文件，`generated/go/` 包含客户端和服务端共用的消息类型与 gRPC 绑定。

## 在其他服务中使用

安装已发布的契约版本：

```sh
go get github.com/goairix/app/api@v0.1.0
```

调用方在 gRPC 客户端适配器中导入生成包，复用已建立的连接：

```go
import (
	"context"

	filev1 "github.com/goairix/app/api/generated/go/proto/file/v1"
	"google.golang.org/grpc"
)

func fileInfo(ctx context.Context, conn grpc.ClientConnInterface, id string) (*filev1.FileInfoResponse, error) {
	client := filev1.NewFileServiceClient(conn)
	return client.FileInfo(ctx, &filev1.FileInfoRequest{Id: id})
}
```

服务端使用同一包的 `RegisterFileServiceServer` 注册实现。在同一个连接上，`FileService.Metadata` 和 `commonv1.NewMetadataServiceClient(conn).Metadata` 返回相同的文件服务元数据。公共客户端位于 `github.com/goairix/app/api/generated/go/proto/common/v1`，服务发现沿用 `file.FileService`。通信两端可以分别锁定兼容版本。

## 维护与发布

1. 修改本目录的 `proto/`，在 app 仓库根目录执行 `make proto-lint proto-gen`。提交协议及生成代码。
2. 执行 `make proto-breaking` 与本地最新的契约标签比较。可以用 `make proto-breaking PROTO_BASE_TAG=api/v0.1.0` 指定已发布的基线。保持现有服务全名、RPC 方法名和字段编号兼容。
3. 在本目录执行 `GOWORK=off go test ./...`。为契约提交创建并推送 `api/vX.Y.Z` 标签，调用方在自己的 `go.mod` 中依赖 `github.com/goairix/app/api vX.Y.Z`。

联调尚未发布的协议时，可在个人 Go workspace 中同时加入 app 和 app/api。关闭 workspace 单独构建 app 时，使用 app 根 `go.mod` 锁定的契约版本。
