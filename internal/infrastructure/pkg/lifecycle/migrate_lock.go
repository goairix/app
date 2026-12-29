package lifecycle

import (
	"context"
	"fmt"
	"hash/fnv"
	"log/slog"
	"strings"
	"time"

	"gorm.io/gorm"
)

// WithPGAdvisoryLock 在独立的物理数据库连接上获取 PostgreSQL 会话级 Advisory Lock 串行化执行迁移，
// 避免多副本同时启动执行 DDL 迁移时发生并发冲突；进程异常退出时 PostgreSQL 自动释放锁。
//
// 注意：必须将原始 db（而非 gorm.DB.Connection 的 clone=0 tx）传给 fn，
// 否则 gormigrate 在 tx 上调用 tx.Table("migrations") 会污染 Statement.Table，
// 导致后续业务表 AutoMigrate 误将字段加到 migrations 表。
// 若底层方言非 postgres（例如 MySQL 或单元测试使用 sqlite），则直接执行 fn。
func WithPGAdvisoryLock(
	ctx context.Context,
	db *gorm.DB,
	lockName string,
	fn func(lockedDB *gorm.DB) error,
) error {
	if db == nil {
		return fmt.Errorf("lifecycle: migration db is nil")
	}
	if fn == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if db.Dialector == nil || db.Name() != "postgres" {
		return fn(db)
	}

	lockName = strings.TrimSpace(lockName)
	if lockName == "" {
		return fmt.Errorf("lifecycle: migration lock name is empty")
	}

	sqlDB, err := db.DB()
	if err != nil {
		return fmt.Errorf("lifecycle: get sql.DB for migration lock %q failed: %w", lockName, err)
	}
	conn, err := sqlDB.Conn(ctx)
	if err != nil {
		return fmt.Errorf("lifecycle: acquire sql.Conn for migration lock %q failed: %w", lockName, err)
	}
	defer func() {
		if closeErr := conn.Close(); closeErr != nil {
			slog.Warn("lifecycle: close migration lock conn failed", "lock", lockName, "error", closeErr)
		}
	}()

	h := fnv.New64a()
	_, _ = h.Write([]byte("goairix:migrate:" + lockName))
	lockKey := int64(h.Sum64())

	if _, err := conn.ExecContext(ctx, "SELECT pg_advisory_lock($1)", lockKey); err != nil {
		return fmt.Errorf("lifecycle: acquire pg advisory lock %q failed: %w", lockName, err)
	}
	defer func() {
		unlockCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if _, unlockErr := conn.ExecContext(unlockCtx, "SELECT pg_advisory_unlock($1)", lockKey); unlockErr != nil {
			slog.Warn("lifecycle: release pg advisory lock failed", "lock", lockName, "error", unlockErr)
		}
	}()

	return fn(db)
}
