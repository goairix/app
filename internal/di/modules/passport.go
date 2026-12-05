package modules

import (
	"github.com/google/wire"

	"github.com/goairix/app/internal/application/passport/service"
	admin "github.com/goairix/app/internal/domain/permission/repository"
	userDomainService "github.com/goairix/app/internal/domain/user/service"
	userAdapter "github.com/goairix/app/internal/infrastructure/adapter/user"
	"github.com/goairix/app/internal/infrastructure/config"
	cacheRepository "github.com/goairix/app/internal/infrastructure/persistence/repository/cache"
	permissionRepository "github.com/goairix/app/internal/infrastructure/persistence/repository/permission"
	account "github.com/goairix/app/internal/infrastructure/persistence/repository/user"
	"github.com/goairix/app/internal/infrastructure/pkg/redis"
	"github.com/goairix/app/internal/infrastructure/pkg/wx"
	"github.com/goairix/app/internal/interfaces/http/handler/passport"
	ws "github.com/goairix/app/internal/interfaces/websocket"
)

// PassportModuleSet 认证模块依赖注入聚合
var PassportModuleSet = wire.NewSet(
	userAdapter.NewAvatarPaths,
	wire.Bind(new(service.AvatarURLResolver), new(*userAdapter.AvatarPaths)),
	// 仓储层
	ProvideWeChatLogin,
	cacheRepository.NewCachedUserRepository,
	permissionRepository.NewAdminRepository,

	// 领域层
	userDomainService.NewUserDomainService,

	// 应用层
	service.NewPassportApplicationService,

	// 控制器层
	passport.NewPassportHandler,
	account.NewAccountStatusReader,
	ProvideWebSocketVerifier,
	ws.NewWebSocket,
)

// ProvideWeChatLogin shares the configured Redis cache with the WeChat login client.
func ProvideWeChatLogin(cfg *config.Config, client redis.Client) service.WeChatLogin {
	if client == nil {
		return nil
	}
	return wx.NewLogin(client, cfg.Redis.Cache.KeyPrefix)
}

// ProvideWebSocketVerifier exposes account verification to the WebSocket handshake.
func ProvideWebSocketVerifier(users *account.AccountStatusReader, admins admin.AdminRepository) ws.TokenVerifier {
	return service.NewTokenVerifier(users, admins)
}
