package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"

	"gorm.io/driver/mysql"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/schema"

	"github.com/goairix/app/internal/infrastructure/config"
)

func initMainDB(ctx context.Context, cfg *config.Config) (*gorm.DB, error) {
	var dbConnector gorm.Dialector
	switch cfg.Database.Driver {
	case "mysql":
		dsn := fmt.Sprintf(
			"%s:%s@tcp(%s:%d)/%s",
			cfg.Database.Username,
			cfg.Database.Password,
			cfg.Database.Host,
			cfg.Database.Port,
			cfg.Database.Database,
		) + "?charset=utf8mb4&parseTime=True&loc=Asia%2FShanghai"
		dbConnector = &mysqlStartup{
			Dialector: mysql.Open(dsn).(*mysql.Dialector),
			ctx:       ctx,
		}
	case "postgres":
		dsn := fmt.Sprintf(
			"host=%s user=%s password=%s dbname=%s port=%d sslmode=disable TimeZone=Asia/Shanghai",
			cfg.Database.Host,
			cfg.Database.Username,
			cfg.Database.Password,
			cfg.Database.Database,
			cfg.Database.Port,
		)
		dbConnector = postgres.Open(dsn)
	default:
		return nil, fmt.Errorf("unsupported database driver %q", cfg.Database.Driver)
	}

	return openDatabase(ctx, dbConnector, cfg.Database)
}

// MySQL uses a version query during dialect initialization to enable server-specific SQL.
type mysqlStartup struct {
	*mysql.Dialector
	ctx context.Context
}

func (m *mysqlStartup) Initialize(db *gorm.DB) error {
	pool, err := sql.Open(mysql.DefaultDriverName, m.DSN)
	if err != nil {
		return err
	}
	m.Conn = mysqlVersionQuery{
		DB:  pool,
		ctx: m.ctx,
	}
	err = m.Dialector.Initialize(db)
	// Restore the original dialector and pool before GORM wraps statements or closes a failed initialization.
	m.Conn = pool
	db.ConnPool = pool
	db.Dialector = m.Dialector
	return err
}

type mysqlVersionQuery struct {
	*sql.DB
	ctx context.Context
}

// QueryRowContext applies startup cancellation to GORM's SELECT VERSION(), which uses a background context.
func (p mysqlVersionQuery) QueryRowContext(_ context.Context, query string, args ...any) *sql.Row {
	return p.DB.QueryRowContext(p.ctx, query, args...)
}

func openDatabase(ctx context.Context, dbConnector gorm.Dialector, cfg config.DatabaseConfig) (*gorm.DB, error) {
	db, err := gorm.Open(dbConnector, &gorm.Config{
		// PingContext below keeps startup cancellation and pool ownership together.
		DisableAutomaticPing:                     true,
		SkipDefaultTransaction:                   true, // 禁用默认事务
		DisableForeignKeyConstraintWhenMigrating: true, // 禁用创建外键约束
		NamingStrategy: schema.NamingStrategy{
			SingularTable: true, // 禁止表名复数
		},
		Logger: NewGormLogger(), // db日志
	})
	if err != nil {
		return nil, fmt.Errorf("connect main database: %w", err)
	}

	sqlDB, err := db.DB()
	if err != nil {
		return nil, err
	}

	sqlDB.SetMaxOpenConns(cfg.MaxOpenConns)
	sqlDB.SetMaxIdleConns(cfg.MaxIdleConns)
	sqlDB.SetConnMaxLifetime(cfg.ConnMaxLifetime)
	if err := sqlDB.PingContext(ctx); err != nil {
		return nil, errors.Join(fmt.Errorf("ping main database: %w", err), sqlDB.Close())
	}

	log.Println("main database connection successful")

	// GORM v1.31 keeps a permanent expiry goroutine per prepared-statement cache.
	// Leave statement caching to the SQL driver so this pool can shut down completely.
	return db, nil
}
