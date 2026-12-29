package migration

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"slices"
	"sync"
	"testing"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"gorm.io/gorm/schema"
)

type fakePGDriver struct {
	mu      sync.Mutex
	queries []string
}

func (d *fakePGDriver) Open(string) (driver.Conn, error) {
	return &fakePGConn{drv: d}, nil
}

type fakePGConn struct {
	drv *fakePGDriver
}

func (c *fakePGConn) Prepare(string) (driver.Stmt, error) { return nil, errors.New("not implemented") }
func (c *fakePGConn) Close() error                        { return nil }
func (c *fakePGConn) Begin() (driver.Tx, error)           { return nil, errors.New("not implemented") }

func (c *fakePGConn) ExecContext(
	_ context.Context,
	query string,
	_ []driver.NamedValue,
) (driver.Result, error) {
	c.drv.mu.Lock()
	c.drv.queries = append(c.drv.queries, query)
	c.drv.mu.Unlock()
	return driver.RowsAffected(0), nil
}

type fakePGDialector struct {
	conn *sql.DB
}

func (d fakePGDialector) Name() string { return "postgres" }

func (d fakePGDialector) Initialize(db *gorm.DB) error {
	db.ConnPool = d.conn
	return nil
}

func (d fakePGDialector) Migrator(*gorm.DB) gorm.Migrator                { return nil }
func (d fakePGDialector) DataTypeOf(*schema.Field) string                { return "" }
func (d fakePGDialector) DefaultValueOf(*schema.Field) clause.Expression { return clause.Expr{} }
func (d fakePGDialector) BindVarTo(clause.Writer, *gorm.Statement, any)  {}
func (d fakePGDialector) QuoteTo(clause.Writer, string)                  {}
func (d fakePGDialector) Explain(sql string, _ ...any) string            { return sql }

func TestWithMigrationLockDoesNotPolluteGormStatement(t *testing.T) {
	drv := &fakePGDriver{}
	sql.Register("fake_pg_migration_lock_test", drv)
	sqlDB, err := sql.Open("fake_pg_migration_lock_test", "")
	if err != nil {
		t.Fatalf("sql.Open failed: %v", err)
	}
	defer func() { _ = sqlDB.Close() }()

	gdb, err := gorm.Open(fakePGDialector{conn: sqlDB}, &gorm.Config{})
	if err != nil {
		t.Fatalf("gorm.Open failed: %v", err)
	}

	err = withMigrationLock(t.Context(), gdb, func(lockedDB *gorm.DB) error {
		// 模拟 gormigrate 先在 lockedDB 上调用 Table("migrations")。
		_ = lockedDB.Table("migrations")
		// lockedDB 必须保持 clone=1 的根实例语义，Statement.Table 不得被污染。
		if lockedDB.Statement != nil && lockedDB.Statement.Table != "" {
			t.Fatalf("lockedDB.Statement.Table was polluted: %q", lockedDB.Statement.Table)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("withMigrationLock failed: %v", err)
	}

	want := []string{
		"SELECT pg_advisory_lock($1)",
		"SELECT pg_advisory_unlock($1)",
	}
	if !slices.Equal(drv.queries, want) {
		t.Fatalf("queries = %v, want %v", drv.queries, want)
	}
}
