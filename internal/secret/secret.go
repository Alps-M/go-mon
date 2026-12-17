// Package secret 提供 SNMP 凭据等敏感信息的对称加解密（AES-256-GCM），
// 并负责主密钥的生成与装载。主密钥存放于 settings 表，环境变量优先。
package secret

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
)

// prefix 是密文的标记前缀，用于区分明文与密文并承载版本。
const prefix = "enc:v1:"

// ErrNotCiphertext 表示输入不是本包生成的密文。
var ErrNotCiphertext = errors.New("secret: value is not an encrypted ciphertext")

// Cipher 封装 AES-256-GCM 加解密。
type Cipher struct {
	aead cipher.AEAD
}

// NewCipher 由 32 字节主密钥构造 Cipher。
func NewCipher(key []byte) (*Cipher, error) {
	if len(key) != 32 {
		return nil, fmt.Errorf("secret: master key must be 32 bytes, got %d", len(key))
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("secret: create cipher: %w", err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("secret: create gcm: %w", err)
	}
	return &Cipher{aead: aead}, nil
}

// Encrypt 加密明文，返回带版本前缀的 hex 密文。
func (c *Cipher) Encrypt(plaintext string) (string, error) {
	if plaintext == "" {
		return "", nil
	}
	nonce := make([]byte, c.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", fmt.Errorf("secret: generate nonce: %w", err)
	}
	sealed := c.aead.Seal(nonce, nonce, []byte(plaintext), nil)
	return prefix + hex.EncodeToString(sealed), nil
}

// Decrypt 解密本包生成的密文；明文输入原样返回（兼容手工写入的数据）。
func (c *Cipher) Decrypt(value string) (string, error) {
	if value == "" {
		return "", nil
	}
	if len(value) < len(prefix) || value[:len(prefix)] != prefix {
		return value, ErrNotCiphertext
	}
	raw, err := hex.DecodeString(value[len(prefix):])
	if err != nil {
		return "", fmt.Errorf("secret: decode hex: %w", err)
	}
	nonceSize := c.aead.NonceSize()
	if len(raw) < nonceSize {
		return "", errors.New("secret: ciphertext too short")
	}
	plaintext, err := c.aead.Open(nil, raw[:nonceSize], raw[nonceSize:], nil)
	if err != nil {
		return "", fmt.Errorf("secret: decrypt: %w", err)
	}
	return string(plaintext), nil
}

// GenerateKey 生成 32 字节随机主密钥的 hex 表示。
func GenerateKey() (string, error) {
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return "", fmt.Errorf("secret: generate key: %w", err)
	}
	return hex.EncodeToString(key), nil
}

// ParseKey 解析 hex 编码的主密钥。
func ParseKey(encoded string) ([]byte, error) {
	key, err := hex.DecodeString(encoded)
	if err != nil {
		return nil, fmt.Errorf("secret: parse key: %w", err)
	}
	if len(key) != 32 {
		return nil, fmt.Errorf("secret: key must decode to 32 bytes, got %d", len(key))
	}
	return key, nil
}
