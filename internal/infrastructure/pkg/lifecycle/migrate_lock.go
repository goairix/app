package lifecycle

import (
	"context"
	"database/sql"
	"fmt"
	"hash/fnv"
	"log/slog"
	"strings"
	"time"
)

// WithPGAdvisoryLock 在独立的物理数据库连接上获取 PostgreSQL 会话级 Advisory Lock 串行化执行回调，
// 避免多副本同时启动执行 DDL 迁移或种子数据初始化时发生并发冲突；进程异常退出时 PostgreSQL 自动释放锁。
//
// 本函数仅依赖标准库 *sql.DB，保持 lifecycle 包零第三方依赖；调用方若使用 GORM，
// 应在回调中继续使用原始根 *gorm.DB 实例，避免 clone=0 事务污染 Statement.Table。
func WithPGAdvisoryLock(
	ctx context.Context,
	db *sql.DB,
	lockName string,
	fn func() error,
) error {
	if db == nil {
		return fmt.Errorf("lifecycle: migration sql.DB is nil")
	}
	if fn == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}

	lockName = strings.TrimSpace(lockName)
	if lockName == "" {
		return fmt.Errorf("lifecycle: migration lock name is empty")
	}

	conn, err := db.Conn(ctx)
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

	return fn()
}
