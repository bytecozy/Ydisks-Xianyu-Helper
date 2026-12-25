package dbtest

import (
	"context"
	"database/sql"
	"errors"
	"testing"

	"xianyu-go/internal/db"
)

// TestOpenSQLiteProvidesIsolatedMigratedDatabases 验证每次 OpenSQLite 返回独立且已完成全部迁移的数据库副本。
func TestOpenSQLiteProvidesIsolatedMigratedDatabases(t *testing.T) {
	// ctx 是读写隔离校验使用的上下文。
	ctx := context.Background()
	// firstDB、firstStore 是第一个测试数据库副本与仓储聚合。
	firstDB, firstStore := OpenSQLite(t)
	defer firstDB.Close()
	// created、createErr 在第一个副本中写入管理员用户。
	created, createErr := firstStore.Users.Create(ctx, "admin", "admin@example.com", "pw")
	if createErr != nil || !created {
		t.Fatalf("首个副本写入用户失败: created=%v err=%v", created, createErr)
	}

	// secondDB、secondStore 是第二个测试数据库副本，必须不受第一个副本写入影响。
	secondDB, secondStore := OpenSQLite(t)
	defer secondDB.Close()
	// initialized、initErr 检查第二个副本保持空库状态。
	initialized, initErr := secondStore.Users.IsSystemInitialized(ctx)
	if initErr != nil || initialized {
		t.Fatalf("第二个副本应保持独立空库: initialized=%v err=%v", initialized, initErr)
	}
}

// TestNewSQLiteTemplateSeedsOnceAndIsolatesCopies 验证带 seed 的模板只预置一次且各副本互不干扰。
func TestNewSQLiteTemplateSeedsOnceAndIsolatesCopies(t *testing.T) {
	// seedCalls 统计预置回调被触发的次数，期望整个模板只调用一次。
	seedCalls := 0
	// tpl 是带预置管理员夹具的测试模板。
	tpl := NewSQLiteTemplate(func(ctx context.Context, database *sql.DB) error {
		seedCalls++
		// store 是模板预置阶段使用的仓储聚合。
		store := db.NewStore(database, db.DialectSQLite)
		// _, err 保存创建管理员用户的错误。
		_, err := store.Users.Create(ctx, "seeded", "seeded@example.com", "pw")
		return err
	})
	// firstDB、firstStore 是模板复制出的第一份独立数据库与仓储聚合。
	firstDB, firstStore := tpl.Open(t)
	defer firstDB.Close()
	// secondDB、secondStore 是模板复制出的第二份独立数据库与仓储聚合。
	secondDB, secondStore := tpl.Open(t)
	defer secondDB.Close()
	if seedCalls != 1 {
		t.Fatalf("模板 seed 应只执行 1 次，实际 %d 次", seedCalls)
	}
	// ctx 是读取与写入校验上下文。
	ctx := context.Background()
	// user、loadErr 检查第二个副本能读到预置用户。
	user, loadErr := secondStore.Users.GetByUsername(ctx, "seeded")
	if loadErr != nil || user == nil {
		t.Fatalf("副本应包含预置用户: user=%+v err=%v", user, loadErr)
	}
	// _, createErr 在第一个副本写入额外用户，验证不会泄漏到第二个副本。
	if _, createErr := firstStore.Users.Create(ctx, "only-first", "first@example.com", "pw"); createErr != nil {
		t.Fatal(createErr)
	}
	// leaked、_ 检查第二个副本不存在第一个副本的新增用户。
	if leaked, _ := secondStore.Users.GetByUsername(ctx, "only-first"); leaked != nil {
		t.Fatalf("副本写入不应泄漏到其他副本: %+v", leaked)
	}
}

// TestSQLiteTemplatePropagatesSeedError 验证预置回调失败时模板返回错误且不会缓存损坏快照。
func TestSQLiteTemplatePropagatesSeedError(t *testing.T) {
	// expectedErr 是模拟的预置失败原因。
	expectedErr := errors.New("seed failed")
	// tpl 是必然失败的测试模板。
	tpl := NewSQLiteTemplate(func(context.Context, *sql.DB) error { return expectedErr })
	// data、err 保存模板构建结果。
	data, err := tpl.bytes()
	if len(data) != 0 || !errors.Is(err, expectedErr) {
		t.Fatalf("预期透传预置错误，实际 len=%d err=%v", len(data), err)
	}
}
