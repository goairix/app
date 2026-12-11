package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"net/url"
	"strconv"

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
		dbConnector = postgres.Open(postgresDSN(cfg.Database))
	default:
		return nil, fmt.Errorf("unsupported database driver %q", cfg.Database.Driver)
	}

	return openDatabase(ctx, dbConnector, cfg)
}

func postgresDSN(cfg config.DatabaseConfig) string {
	params := url.Values{}
	params.Set("host", cfg.Host)
	params.Set("port", strconv.Itoa(cfg.Port))
	params.Set("dbname", cfg.Database)
	params.Set("sslmode", "disable")
	dsn := url.URL{
		Scheme: "postgres",
		User:   url.UserPassword(cfg.Username, cfg.Password),
		// The GORM dialector reads the IANA time zone from the raw DSN.
		RawQuery: "TimeZone=Asia/Shanghai&" + params.Encode(),
	}
	return dsn.String()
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

func openDatabase(ctx context.Context, dbConnector gorm.Dialector, cfg *config.Config) (*gorm.DB, error) {
	db, err := gorm.Open(dbConnector, &gorm.Config{
		// PingContext below keeps startup cancellation and pool ownership together.
		DisableAutomaticPing:                     true,
		SkipDefaultTransaction:                   true, // 禁用默认事务
		DisableForeignKeyConstraintWhenMigrating: true, // 禁用创建外键约束
		NamingStrategy: schema.NamingStrategy{
			SingularTable: true, // 禁止表名复数
		},
		Logger: NewGormLogger(cfg), // db日志
	})
	if err != nil {
		return nil, fmt.Errorf("connect main database: %w", err)
	}

	sqlDB, err := db.DB()
	if err != nil {
		return nil, err
	}

	sqlDB.SetMaxOpenConns(cfg.Database.MaxOpenConns)
	sqlDB.SetMaxIdleConns(cfg.Database.MaxIdleConns)
	sqlDB.SetConnMaxLifetime(cfg.Database.ConnMaxLifetime)
	sqlDB.SetConnMaxIdleTime(cfg.Database.ConnMaxIdleTime)
	if err := sqlDB.PingContext(ctx); err != nil {
		return nil, errors.Join(fmt.Errorf("ping main database: %w", err), sqlDB.Close())
	}

	log.Println("main database connection successful")

	// GORM v1.31 keeps a permanent expiry goroutine per prepared-statement cache.
	// Leave statement caching to the SQL driver so this pool can shut down completely.
	return db, nil
}
