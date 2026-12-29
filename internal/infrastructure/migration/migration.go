package migration

import (
	"cmp"
	"context"
	"fmt"
	"slices"

	"github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"

	"github.com/goairix/app/internal/infrastructure/config"
	"github.com/goairix/app/internal/infrastructure/persistence/entity/permission"
	"github.com/goairix/app/internal/infrastructure/persistence/transactions"
	"github.com/goairix/app/internal/infrastructure/pkg/lifecycle"
	"github.com/goairix/app/internal/infrastructure/pkg/logger"
)

func migrationLockName() string {
	if cfg := config.Current(); cfg != nil {
		return cmp.Or(cfg.App.Name, "app")
	}
	return "app"
}

// withMigrationLock 在 PostgreSQL 下通过独立物理连接的会话级 Advisory Lock 串行化迁移与种子数据写入，
// 并将原始根 *gorm.DB 透传给回调，防止 gormigrate 污染 Statement.Table；非 PostgreSQL 方言直接执行。
func withMigrationLock(ctx context.Context, gdb *gorm.DB, fn func(lockedDB *gorm.DB) error) error {
	if gdb == nil {
		return fmt.Errorf("migration db is nil")
	}
	if gdb.Dialector == nil || gdb.Name() != "postgres" {
		return fn(gdb)
	}
	sqlDB, err := gdb.DB()
	if err != nil {
		return fmt.Errorf("get sql.DB for migration lock: %w", err)
	}
	return lifecycle.WithPGAdvisoryLock(ctx, sqlDB, migrationLockName(), func() error {
		return fn(gdb)
	})
}

// migrations returns each migration once for each startup, including after a failed attempt.
func migrations() []*gormigrate.Migration {
	return slices.Concat(permissionMigrations, userMigrations, fileMigrations)
}

// Migrate 执行数据库迁移
func Migrate(ctx context.Context, tx transactions.TransactionManager) error {
	logger.Info(ctx, "开始数据库迁移")

	steps := migrations()
	if len(steps) == 0 {
		return nil
	}

	// 自动迁移数据库表结构（PostgreSQL 环境下通过会话级 Advisory Lock 避免多副本并发 DDL 冲突）
	err := withMigrationLock(
		ctx,
		tx.GetTx(ctx),
		func(lockedDB *gorm.DB) error {
			return gormigrate.New(lockedDB, gormigrate.DefaultOptions, steps).Migrate()
		},
	)
	if err != nil {
		logger.Error(ctx, "数据库迁移失败", logger.ErrorField(err))
		return err
	}

	logger.Info(ctx, "数据库迁移完成")
	return nil
}

// Rollback 执行数据库回滚
func Rollback(ctx context.Context, tx transactions.TransactionManager, version ...string) error {
	logger.Info(ctx, "开始数据库迁移回滚")

	steps := migrations()
	if len(steps) == 0 {
		return nil
	}

	var err error
	if len(version) > 0 {
		err = gormigrate.New(tx.GetTx(ctx), gormigrate.DefaultOptions, steps).RollbackTo(version[0])
	} else {
		err = gormigrate.New(tx.GetTx(ctx), gormigrate.DefaultOptions, steps).RollbackLast()
	}
	if err != nil {
		logger.Error(ctx, "数据库迁移回滚失败", logger.ErrorField(err))
		return err
	}

	logger.Info(ctx, "数据库迁移回滚完成")
	return nil
}

// Seed 填充初始数据
func Seed(ctx context.Context, tx transactions.TransactionManager) error {
	logger.Info(ctx, "开始填充初始数据")

	err := withMigrationLock(
		ctx,
		tx.GetTx(ctx),
		func(lockedDB *gorm.DB) error {
			// 检查是否已有管理员用户
			var count int64
			if err := lockedDB.Model(&permission.Admin{}).Count(&count).Error; err != nil {
				return err
			}

			// 如果没有管理员用户，就创建一个
			if count == 0 {
				adminUser := &permission.Admin{
					Username:     "admin",
					SafePassword: "$2a$04$Vq4xCFDY9Iorlv89QcYrDubHZ4LRcRs6e4l4SVDKzkhd4BGWGbc7u", // 密码: 12345678
					RealName:     "超级管理员",
					IsSuper:      1,
					Status:       1,
				}

				if err := lockedDB.Create(adminUser).Error; err != nil {
					logger.Error(ctx, "创建管理员用户失败", logger.ErrorField(err))
					return err
				}

				logger.Info(ctx, "创建管理员用户成功")
			}
			return nil
		},
	)
	if err != nil {
		return err
	}

	logger.Info(ctx, "初始数据填充完成")
	return nil
}
