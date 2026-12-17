package agent

// spool.go：agent 本地断链缓冲（SQLite，modernc 纯 Go 驱动）。
// hub 不可达时采集消息落盘，重连成功后按序补传并清理；
// 超过保留期的记录自动清除，避免磁盘无限增长。
import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"time"

	_ "modernc.org/sqlite"

	"go-mon/internal/proto"
)

// spoolKeep 是落盘记录的保留时长：超过即视为过期清理（断链太久的数据补传意义有限）。
const spoolKeep = 48 * time.Hour

// spoolReplayBatch 是补传时单批读取的记录数。
const spoolReplayBatch = 100

// Spool 是基于 SQLite 的本地消息缓冲。
type Spool struct {
	db       *sql.DB
	path     string        // SQLite 文件路径（":memory:" 为内存库，无文件大小可报）
	maxAge   time.Duration // 记录保留时长（默认 48h，--spool-max-age 可配）
	maxBytes int64         // 文件大小上限（默认 100MB，--spool-max-size-mb 可配；超限清理最旧记录）
}

// SpoolOptions 是断链缓冲的可配置项（生命周期管理）。
type SpoolOptions struct {
	MaxAge   time.Duration // 记录保留时长（0 = 默认 48h）
	MaxBytes int64         // 文件大小上限（0 = 默认 100MB）
}

// DefaultSpoolOptions 返回默认配置。
func DefaultSpoolOptions() SpoolOptions {
	return SpoolOptions{MaxAge: 48 * time.Hour, MaxBytes: 100 << 20}
}

// OpenSpool 打开（必要时创建）缓冲数据库，并执行 schema 与清理。
// path 为 ":memory:" 时仅用于测试。
func OpenSpool(path string, opts SpoolOptions) (*Spool, error) {
	if opts.MaxAge <= 0 {
		opts.MaxAge = 48 * time.Hour
	}
	if opts.MaxBytes <= 0 {
		opts.MaxBytes = 100 << 20
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, fmt.Errorf("spool: open %s: %w", path, err)
	}
	// SQLite 单写者：限制连接数并启用 WAL 提高读写并发。
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(`PRAGMA journal_mode=WAL; PRAGMA synchronous=NORMAL;`); err != nil {
		db.Close()
		return nil, fmt.Errorf("spool: pragmas: %w", err)
	}
	_, err = db.Exec(`
		CREATE TABLE IF NOT EXISTS pending_messages (
			id         INTEGER PRIMARY KEY AUTOINCREMENT,
			created_at INTEGER NOT NULL,
			kind       TEXT    NOT NULL,
			payload    TEXT    NOT NULL
		);
		CREATE INDEX IF NOT EXISTS pending_messages_created_idx ON pending_messages (created_at);
	`)
	if err != nil {
		db.Close()
		return nil, fmt.Errorf("spool: schema: %w", err)
	}
	s := &Spool{db: db, path: path, maxAge: opts.MaxAge, maxBytes: opts.MaxBytes}
	s.PurgeOld()
	s.EnforceMaxSize()
	return s, nil
}

// Add 将一条上行消息落盘。
func (s *Spool) Add(env proto.Envelope) error {
	data, err := json.Marshal(env)
	if err != nil {
		return fmt.Errorf("spool: marshal: %w", err)
	}
	_, err = s.db.Exec(`INSERT INTO pending_messages (created_at, kind, payload) VALUES (?, ?, ?)`,
		time.Now().Unix(), env.Type, string(data))
	if err != nil {
		return fmt.Errorf("spool: insert: %w", err)
	}
	return nil
}

// ReplayBatch 按序读取一批待补传消息。返回空切片表示缓冲已清空。
func (s *Spool) ReplayBatch() ([]proto.Envelope, []int64, error) {
	rows, err := s.db.Query(`SELECT id, payload FROM pending_messages ORDER BY id LIMIT ?`, spoolReplayBatch)
	if err != nil {
		return nil, nil, fmt.Errorf("spool: query batch: %w", err)
	}
	defer rows.Close()

	var envs []proto.Envelope
	var ids []int64
	for rows.Next() {
		var id int64
		var payload string
		if err := rows.Scan(&id, &payload); err != nil {
			return nil, nil, fmt.Errorf("spool: scan: %w", err)
		}
		var env proto.Envelope
		if err := json.Unmarshal([]byte(payload), &env); err != nil {
			// 单条损坏直接跳过并删除，不阻断补传。
			ids = append(ids, id)
			continue
		}
		envs = append(envs, env)
		ids = append(ids, id)
	}
	return envs, ids, rows.Err()
}

// DeleteBatch 补传成功后删除对应记录。
func (s *Spool) DeleteBatch(ids []int64) error {
	if len(ids) == 0 {
		return nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return fmt.Errorf("spool: begin delete: %w", err)
	}
	defer tx.Rollback()
	for _, id := range ids {
		if _, err := tx.Exec(`DELETE FROM pending_messages WHERE id = ?`, id); err != nil {
			return fmt.Errorf("spool: delete %d: %w", id, err)
		}
	}
	return tx.Commit()
}

// PendingCount 返回当前缓冲的消息数（诊断用）。
func (s *Spool) PendingCount() int {
	var n int
	if err := s.db.QueryRow(`SELECT count(*) FROM pending_messages`).Scan(&n); err != nil {
		return -1
	}
	return n
}

// PurgeOld 清理超过保留期的记录（maxAge 可配置）。
func (s *Spool) PurgeOld() {
	cutoff := time.Now().Add(-s.maxAge).Unix()
	if _, err := s.db.Exec(`DELETE FROM pending_messages WHERE created_at < ?`, cutoff); err != nil {
		return
	}
}

// EnforceMaxSize 超出文件大小上限时删除最旧的一半记录（防止磁盘被断链缓冲占满）。
func (s *Spool) EnforceMaxSize() {
	if s.path == "" || s.path == ":memory:" {
		return
	}
	info, err := os.Stat(s.path)
	if err != nil || info.Size() <= s.maxBytes {
		return
	}
	// 删除最旧一半：按 id 排序取前半段 id
	rows, err := s.db.Query(`SELECT id FROM pending_messages ORDER BY id LIMIT
		(SELECT count(*)/2 FROM pending_messages)`)
	if err != nil {
		return
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if rows.Scan(&id) == nil {
			ids = append(ids, id)
		}
	}
	rows.Close()
	if len(ids) > 0 {
		s.DeleteBatch(ids)
	}
}

// SizeBytes 返回缓冲数据库文件占用大小（字节）；内存库返回 0。
func (s *Spool) SizeBytes() int64 {
	if s.path == "" || s.path == ":memory:" {
		return 0
	}
	info, err := os.Stat(s.path)
	if err != nil {
		return 0
	}
	return info.Size()
}

// EarliestAt 返回缓冲中最早记录的 Unix 时间戳（0 = 空）。
func (s *Spool) EarliestAt() int64 {
	var t int64
	if err := s.db.QueryRow(`SELECT COALESCE(MIN(created_at), 0) FROM pending_messages`).Scan(&t); err != nil {
		return 0
	}
	return t
}

// RunPurgeLoop 周期清理，直到 ctx 取消。
func (s *Spool) RunPurgeLoop(ctx context.Context) {
	ticker := time.NewTicker(time.Hour)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.PurgeOld()
		}
	}
}

// Close 关闭数据库。
func (s *Spool) Close() error {
	return s.db.Close()
}
