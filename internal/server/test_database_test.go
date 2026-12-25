package server

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"sync"
	"testing"

	"xianyu-go/internal/db"
	"xianyu-go/internal/db/dbtest"
	"xianyu-go/internal/xianyu/egress/egresstest"
)

var (
	// serverTestTemplate 缓存已完成迁移并预置固定管理员与测试账号夹具的 SQLite 快照。
	serverTestTemplate = dbtest.NewSQLiteTemplate(func(ctx context.Context, database *sql.DB) error {
		return seedServerTestTemplate(database, db.DialectSQLite)
	})
	// openAPISuccessOperations 收集当前 Go 测试进程中经真实 Router 成功响应校验的 operationId。
	openAPISuccessOperations sync.Map
)

// TestMain 在整个 server 测试进程启动前安装严格出站解析器。
func TestMain(m *testing.M) {
	egresstest.InstallStrict() // 严格出站解析器：服务端路径若漏标账号作用域，带 Cookie 的请求会失败
	os.Exit(m.Run())
}

// serverTestDatabasePath 创建当前测试专属的 SQLite 副本并返回文件路径。
func serverTestDatabasePath(t *testing.T) string {
	t.Helper()
	return serverTestTemplate.WriteCopy(t, "test.db")
}

// seedServerTestTemplate 向已迁移的模板写入所有普通 server 测试共同需要的固定数据。
func seedServerTestTemplate(database *sql.DB, dialect db.Dialect) error {
	// ctx 是模板初始化期间复用的无取消数据库上下文。
	ctx := context.Background()
	// store 聚合模板初始化所需的用户和账号 repository。
	store := db.NewStore(database, dialect)
	// createErr 表示创建固定管理员账户失败的原因。
	if _, createErr := store.Users.Create(ctx, "admin", "a@e.com", "pw"); createErr != nil {
		return fmt.Errorf("创建 server 测试管理员: %w", createErr)
	}
	// adminErr 表示把固定账户标记为管理员失败的原因。
	if adminErr := store.Users.SetAdmin(ctx, "admin"); adminErr != nil {
		return fmt.Errorf("设置 server 测试管理员: %w", adminErr)
	}
	// admin 是账号 cookie 所属的固定管理员用户。
	admin, adminErr := store.Users.GetByUsername(ctx, "admin")
	if adminErr != nil {
		return fmt.Errorf("读取 server 测试管理员: %w", adminErr)
	}
	// cookieErr 表示创建测试账号 cookie 夹具失败的原因。
	if cookieErr := store.Cookies.Save(ctx, "acc1", "unb=123; _m_h5_tk=tk1_1;", admin.ID); cookieErr != nil {
		return fmt.Errorf("创建 server 测试账号: %w", cookieErr)
	}
	return nil
}

// openServerTestDatabase 直接打开已迁移的 SQLite 副本，避免每个测试再次执行 goose。
func openServerTestDatabase(path string) (*sql.DB, error) {
	return dbtest.OpenSQLitePath(path)
}
