package di

import (
	"github.com/google/wire"

	"github.com/goairix/app/internal/di/modules"
	"github.com/goairix/app/internal/infrastructure/config"
)

// ModulesSet 汇总业务模块及其启动依赖。新增业务 provider 时，修改对应的模块集合。
var ModulesSet = wire.NewSet(
	modules.PassportModuleSet,
	modules.FileModuleSet,
	provideProfileCache,
	provideWeChatLogin,
	requiredComponents,
)

// requiredComponents 在 Wire 运行第一个资源 provider 前报告启用入口缺少的组件。
func requiredComponents(cfg *config.Config, entries []entrySpec) requirements {
	req, err := resolveComponents(cfg, entries)
	if err != nil {
		panic(err)
	}
	return req
}
