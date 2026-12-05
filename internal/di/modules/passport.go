package modules

import (
	"github.com/google/wire"

	"github.com/goairix/app/internal/application/passport/service"
	userDomainService "github.com/goairix/app/internal/domain/user/service"
	userAdapter "github.com/goairix/app/internal/infrastructure/adapter/user"
	cacheRepository "github.com/goairix/app/internal/infrastructure/persistence/repository/cache"
	permissionRepository "github.com/goairix/app/internal/infrastructure/persistence/repository/permission"
	"github.com/goairix/app/internal/interfaces/http/handler/passport"
)

// PassportModuleSet 认证模块依赖注入聚合
var PassportModuleSet = wire.NewSet(
	userAdapter.NewAvatarPaths,
	wire.Bind(new(service.AvatarURLResolver), new(*userAdapter.AvatarPaths)),
	// 仓储层
	cacheRepository.NewCachedUserRepository,
	permissionRepository.NewAdminRepository,

	// 领域层
	userDomainService.NewUserDomainService,

	// 应用层
	service.NewPassportApplicationService,

	// 控制器层
	passport.NewPassportHandler,
)
