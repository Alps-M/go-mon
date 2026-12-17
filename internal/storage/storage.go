// Package storage 提供元数据（设备、模板、实例、用户、agent、设置）的
// PostgreSQL 访问层。SNMP 凭据在读写边界自动加解密，密文不出本包。
package storage

import (
	"github.com/jackc/pgx/v5/pgxpool"

	"go-mon/internal/secret"
)

// Store 聚合全部元数据访问方法。
type Store struct {
	pool   *pgxpool.Pool
	cipher *secret.Cipher
}

// New 构造 Store。
func New(pool *pgxpool.Pool, cipher *secret.Cipher) *Store {
	return &Store{pool: pool, cipher: cipher}
}

// Pool 暴露连接池（供 tsdb 与批量写入使用）。
func (s *Store) Pool() *pgxpool.Pool { return s.pool }
