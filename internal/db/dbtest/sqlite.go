// Package dbtest 提供只供测试使用的 SQLite 模板快照复用工具，
// 让每个测试继续获得独立的 SQLite 文件与一致的 WAL/外键/忙等待配置，而无需在每个测试里重复执行全部 goose 迁移。
package dbtest

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	_ "modernc.org/sqlite"

	"xianyu-go/internal/db"
)

// SQLiteTemplate 缓存一次完成全部 SQLite 迁移与可选预置数据后的数据库字节快照。
//
// 并发：once 保护 data 与 err 的单次初始化；初始化完成后只读访问，可跨测试并发复用。
type SQLiteTemplate struct {
	// once 保证同一模板在当前测试进程中只构建一次。
	once sync.Once
	// seed 是在迁移完成后、打包快照前执行的可选预置数据回调；可为 nil。
	seed func(context.Context, *sql.DB) error
	// data 保存已完成 WAL 检查点且不含未合并日志的完整 SQLite 文件字节。
	data []byte
	// err 保存模板首次构建时遇到的错误。
	err error
}

// emptySQLiteTemplate 保存不含任何业务数据的全量迁移 SQLite 快照，供无需预置数据的测试复用。
var emptySQLiteTemplate = NewSQLiteTemplate(nil)

// NewSQLiteTemplate 创建一个按需惰性构建的 SQLite 测试模板；seed 可选，用于在快照中写入共享只读夹具。
// seed 不应写入依赖易变环境变量（如测试级 XIANYU_DATA_KEY）的加密数据，避免不同测试密钥不一致。
func NewSQLiteTemplate(seed func(context.Context, *sql.DB) error) *SQLiteTemplate {
	return &SQLiteTemplate{seed: seed}
}

// OpenSQLite 返回基于空迁移模板复制出的独立 SQLite 连接与仓储聚合，供调用方按需清理连接。
func OpenSQLite(t *testing.T) (*sql.DB, *db.Store) {
	t.Helper()
	return emptySQLiteTemplate.Open(t)
}

// Open 从模板复制出当前测试专属的 SQLite 文件并打开连接与仓储聚合。
func (tpl *SQLiteTemplate) Open(t *testing.T) (*sql.DB, *db.Store) {
	t.Helper()
	// dbPath 是当前测试专属临时目录中的独立 SQLite 副本路径。
	dbPath := tpl.WriteCopy(t, "test.db")
	// database、openErr 保存打开独立 SQLite 副本后的连接池及错误。
	database, openErr := OpenSQLitePath(dbPath)
	if openErr != nil {
		t.Fatalf("打开 SQLite 测试副本失败: %v", openErr)
	}
	return database, db.NewStore(database, db.DialectSQLite)
}

// WriteCopy 将模板字节写入当前测试临时目录的 filename 文件并返回路径。
func (tpl *SQLiteTemplate) WriteCopy(t *testing.T, filename string) string {
	t.Helper()
	// snapshot、snapshotErr 保存惰性初始化后的模板字节与构建错误。
	snapshot, snapshotErr := tpl.bytes()
	if snapshotErr != nil {
		t.Fatalf("构建 SQLite 测试模板失败: %v", snapshotErr)
	}
	// destPath 是当前测试独立的 SQLite 文件路径。
	destPath := filepath.Join(t.TempDir(), filename)
	// writeErr 表示把模板字节落盘到独立测试文件时的文件系统错误。
	if writeErr := os.WriteFile(destPath, snapshot, 0o600); writeErr != nil {
		t.Fatalf("写入 SQLite 测试副本失败: %v", writeErr)
	}
	return destPath
}

// bytes 在当前进程首次调用时执行一次完整迁移并把单文件快照读入内存，随后立即删除临时目录。
func (tpl *SQLiteTemplate) bytes() ([]byte, error) {
	tpl.once.Do(func() {
		// tempDir 仅用于首次构建快照，完成后立即清理不留残留目录。
		tempDir, mkErr := os.MkdirTemp("", "ydisks-dbtest-sqlite-")
		if mkErr != nil {
			tpl.err = fmt.Errorf("创建临时目录: %w", mkErr)
			return
		}
		defer func() { _ = os.RemoveAll(tempDir) }()
		// templatePath 是首次迁移生成的临时 SQLite 文件路径。
		templatePath := filepath.Join(tempDir, "template.db")
		// ctx 是模板构建阶段使用的无取消上下文。
		ctx := context.Background()
		// database、_, openErr 执行一次真实 db.Open，保证迁移结果与生产入口完全一致。
		database, _, openErr := db.Open(ctx, templatePath)
		if openErr != nil {
			tpl.err = fmt.Errorf("初始化 SQLite 模板: %w", openErr)
			return
		}
		// 模板库在预置数据与合并日志阶段固定为单连接，防止多连接导致 SQLite 静默维持 WAL 模式。
		database.SetMaxIdleConns(1)
		database.SetMaxOpenConns(1)
		if tpl.seed != nil {
			// seedErr 保存可选夹具预置回调返回的错误。
			if seedErr := tpl.seed(ctx, database); seedErr != nil {
				_ = database.Close()
				tpl.err = fmt.Errorf("预置 SQLite 模板数据: %w", seedErr)
				return
			}
		}
		// 显式把 WAL 日志刷回主库并切回 DELETE 日志模式，确保单文件快照包含全部迁移与预置页。
		if _, ckptErr := database.ExecContext(ctx, "PRAGMA wal_checkpoint(TRUNCATE);"); ckptErr != nil { // ckptErr 是合并 WAL 日志失败原因。
			_ = database.Close()
			tpl.err = fmt.Errorf("合并 SQLite 模板 WAL: %w", ckptErr)
			return
		}
		// journalMode 保存切换日志模式后的返回值，必须显式确认为 delete 才允许打包单文件快照。
		var journalMode string
		if modeErr := database.QueryRowContext(ctx, "PRAGMA journal_mode=DELETE;").Scan(&journalMode); modeErr != nil { // modeErr 是切换并读取日志模式失败原因。
			_ = database.Close()
			tpl.err = fmt.Errorf("切换 SQLite 模板日志模式: %w", modeErr)
			return
		}
		if !strings.EqualFold(strings.TrimSpace(journalMode), "delete") {
			_ = database.Close()
			tpl.err = fmt.Errorf("切换 SQLite 模板日志模式未生效: 当前为 %q", journalMode)
			return
		}
		// closeErr 保存关闭模板连接时的错误；必须先关闭再读取文件字节。
		if closeErr := database.Close(); closeErr != nil {
			tpl.err = fmt.Errorf("关闭 SQLite 模板连接: %w", closeErr)
			return
		}
		// raw、readErr 保存单文件 SQLite 模板的完整字节与读取错误。
		raw, readErr := os.ReadFile(templatePath)
		if readErr != nil {
			tpl.err = fmt.Errorf("读取 SQLite 模板字节: %w", readErr)
			return
		}
		tpl.data = raw
	})
	return tpl.data, tpl.err
}

// OpenSQLitePath 按与生产 db.Open 一致的 SQLite 参数打开已迁移文件并返回已校验连通性的连接池。
func OpenSQLitePath(path string) (*sql.DB, error) {
	// database、openErr 保存新打开的 SQLite 连接池及驱动初始化错误。
	database, openErr := sql.Open("sqlite", sqliteDSN(path))
	if openErr != nil {
		return nil, fmt.Errorf("打开 SQLite 测试副本: %w", openErr)
	}
	database.SetMaxOpenConns(8)
	database.SetMaxIdleConns(4)
	// pingErr 保存校验连接可用性时的错误。
	if pingErr := database.PingContext(context.Background()); pingErr != nil {
		_ = database.Close()
		return nil, fmt.Errorf("连接 SQLite 测试副本: %w", pingErr)
	}
	return database, nil
}

// sqliteDSN 构造与生产 db.Open 完全一致的 SQLite 连接参数（WAL、外键、忙等待与立即写锁）。
func sqliteDSN(path string) string {
	return fmt.Sprintf("file:%s?_pragma=journal_mode(WAL)&_pragma=foreign_keys(ON)&_pragma=busy_timeout(5000)&_pragma=synchronous(NORMAL)&_txlock=immediate", path)
}
