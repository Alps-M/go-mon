// Package database 负责 PostgreSQL 连接管理与 schema 迁移。
// 迁移文件以 embed 方式随二进制发布，按文件名序号顺序执行一次。
package database

import (
	"context"
	"embed"
	"fmt"
	"io/fs"
	"sort"
	"strings"

	"github.com/jackc/pgx/v5/pgxpool"
)

//go:embed migrations/*.sql
var migrationFS embed.FS

// Connect 建立连接池。池参数按采集系统的写入特征设置：
// 单写者批量 flush + 少量 API 查询，无需大池。
func Connect(ctx context.Context, databaseURL string) (*pgxpool.Pool, error) {
	pool, err := pgxpool.New(ctx, databaseURL)
	if err != nil {
		return nil, fmt.Errorf("database: parse connection url: %w", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("database: ping: %w", err)
	}
	return pool, nil
}

// Migrate 将 migrations/*.sql 按序应用到数据库。
// 已应用版本记录在 schema_migrations 表，重复调用是幂等的。
func Migrate(ctx context.Context, pool *pgxpool.Pool) error {
	// TimescaleDB 扩展（0014 时序重构依赖）。CREATE EXTENSION 不能在事务块内
	// 首次加载 TimescaleDB，故在迁移事务之外独立执行（ha 镜像通常已预创建，幂等）。
	if _, err := pool.Exec(ctx, `CREATE EXTENSION IF NOT EXISTS timescaledb`); err != nil {
		return fmt.Errorf("database: create timescaledb extension: %w", err)
	}
	if _, err := pool.Exec(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (
		version    int PRIMARY KEY,
		filename   text NOT NULL,
		applied_at timestamptz NOT NULL DEFAULT now()
	)`); err != nil {
		return fmt.Errorf("database: ensure schema_migrations: %w", err)
	}

	files, err := fs.Glob(migrationFS, "migrations/*.sql")
	if err != nil {
		return fmt.Errorf("database: list migrations: %w", err)
	}
	sort.Strings(files)

	// 版本号唯一性守卫：同号双文件经「文件名序 + version 跳过」会让排行靠后者
	// 被静默吞掉——空库更会因依赖先 ALTER 后建表而 fatal 断链
	// （曾因 0017/0019 撞号导致新部署 hub 起不来）。这里提前显式报错，防再犯。
	seenVersion := map[int]string{}
	for _, filename := range files {
		version, err := parseVersion(filename)
		if err != nil {
			return fmt.Errorf("database: %w", err)
		}
		if prev, dup := seenVersion[version]; dup {
			return fmt.Errorf("database: duplicate migration version %d in %q and %q", version, prev, filename)
		}
		seenVersion[version] = filename
	}

	for _, filename := range files {
		version, err := parseVersion(filename)
		if err != nil {
			return fmt.Errorf("database: %w", err)
		}
		applied, err := isApplied(ctx, pool, version)
		if err != nil {
			return err
		}
		if applied {
			continue
		}
		if err := applyMigration(ctx, pool, version, filename); err != nil {
			return err
		}
	}
	return nil
}

func parseVersion(filename string) (int, error) {
	base := strings.TrimSuffix(strings.TrimPrefix(filename, "migrations/"), ".sql")
	var version int
	if _, err := fmt.Sscanf(base, "%d", &version); err != nil {
		return 0, fmt.Errorf("migration filename must start with a number: %s", filename)
	}
	return version, nil
}

func isApplied(ctx context.Context, pool *pgxpool.Pool, version int) (bool, error) {
	var exists bool
	err := pool.QueryRow(ctx,
		`SELECT EXISTS (SELECT 1 FROM schema_migrations WHERE version = $1)`, version).Scan(&exists)
	if err != nil {
		return false, fmt.Errorf("database: check migration %d: %w", version, err)
	}
	return exists, nil
}

func applyMigration(ctx context.Context, pool *pgxpool.Pool, version int, filename string) error {
	sqlBytes, err := migrationFS.ReadFile(filename)
	if err != nil {
		return fmt.Errorf("database: read %s: %w", filename, err)
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("database: begin migration %s: %w", filename, err)
	}
	defer tx.Rollback(ctx)

	if _, err := tx.Exec(ctx, string(sqlBytes)); err != nil {
		return fmt.Errorf("database: apply %s: %w", filename, err)
	}
	if _, err := tx.Exec(ctx,
		`INSERT INTO schema_migrations (version, filename) VALUES ($1, $2)`, version, filename); err != nil {
		return fmt.Errorf("database: record migration %s: %w", filename, err)
	}
	return tx.Commit(ctx)
}
