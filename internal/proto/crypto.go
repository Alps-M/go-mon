// Package proto 的会话加密：agent ↔ hub WebSocket 帧 payload 的端到端加密。
//
// 密码套件（对齐 TLS 1.3 / WireGuard 的现代选择，全部 Go 标准库，零第三方依赖）：
//   - 密钥交换：X25519 ECDH（每次连接临时密钥对，具备前向保密）
//   - 密钥派生：HKDF-SHA256（salt = agent 认证 token 的 SHA-256，绑定认证防中间人重放）
//   - 帧加密：AES-256-GCM（随机 96bit nonce，AAD = 消息类型，防类型混淆篡改）
//
// 握手流程：
//   agent → hub  hello   { token, version, ecdh_pub(≈43B b64), crypto: ["aes256gcm"] }
//   hub  → agent welcome { agent_id, ecdh_pub, crypto: "aes256gcm" }   ← 明文但无敏感数据
//   双方各自 X25519共享秘密 + HKDF(token_hash salt) → 读写密钥，之后所有帧 payload 加密。
//
// 兼容：hello 不带 ecdh_pub 的旧 agent 走明文（hub 记 warning）；hub 侧支持与否
// 由 welcome 是否携带 ecdh_pub 决定，agent 无脑兼容。
package proto

import (
	"crypto/aes"
	"crypto/hmac"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
)

// CryptoCapability 标识支持的帧加密算法（版本化协商预留）。
const CryptoCapabilityAES256GCM = "aes256gcm"

// ErrCrypto 协议层加密错误（解密失败/帧损坏一律断连，防降级攻击）。
var ErrCrypto = errors.New("proto: session crypto error")

// HelloCrypto 是 hello 消息中的加密协商字段。
type HelloCrypto struct {
	PubKey    string   `json:"ecdh_pub,omitempty"`  // agent 临时 X25519 公钥（b64）
	Algs      []string `json:"crypto,omitempty"`    // 支持的算法（按优先序）
}

// WelcomeCrypto 是 welcome 消息中的加密确认字段。
type WelcomeCrypto struct {
	PubKey string `json:"ecdh_pub,omitempty"` // hub 临时 X25519 公钥（b64）
	Alg    string `json:"crypto,omitempty"`   // 选定算法（空=明文兼容）
}

// SessionCipher 是单向（收或发）的 AES-256-GCM 帧加解密器。
// 读写方向各一把（HKDF info 区分），nonce 纯随机。
type SessionCipher struct {
	aead    cipher.AEAD
	enabled bool
}

// NewSessionCipher 由 X25519 双方公私钥 + agent token 派生会话密钥。
// direction 区分收发方向（"c2s"/"s2c"），两端对称地各用一把。
func NewSessionCipher(priv *ecdh.PrivateKey, peerPubB64, agentToken, direction string) (*SessionCipher, error) {
	pubB, err := base64.RawStdEncoding.DecodeString(peerPubB64)
	if err != nil || len(pubB) != 32 {
		return nil, fmt.Errorf("%w: bad peer pubkey", ErrCrypto)
	}
	peerPub, err := ecdh.X25519().NewPublicKey(pubB)
	if err != nil {
		return nil, fmt.Errorf("%w: bad peer pubkey", ErrCrypto)
	}
	shared, err := priv.ECDH(peerPub)
	if err != nil {
		return nil, fmt.Errorf("%w: ecdh failed", ErrCrypto)
	}
	// HKDF-SHA256：salt=token 哈希（认证绑定），info=协议版本+方向
	salt := sha256.Sum256([]byte(agentToken))
	hk := hkdfExtractExpand(salt[:], shared, []byte("go-mon-ws-v1:"+direction), 32)
	block, err := aes.NewCipher(hk)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrCrypto, err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrCrypto, err)
	}
	return &SessionCipher{aead: aead, enabled: true}, nil
}

// hkdfExtractExpand 最小 HKDF-SHA256 实现（extract + expand，标准 RFC5869）。
func hkdfExtractExpand(salt, ikm, info []byte, length int) []byte {
	// extract
	prk := hmacSHA256(salt, ikm)
	// expand
	out := make([]byte, 0, length)
	var t []byte
	counter := byte(1)
	for len(out) < length {
		t = hmacSHA256(prk, append(append(append([]byte{}, t...), info...), counter))
		out = append(out, t...)
		counter++
	}
	return out[:length]
}

// Enabled 报告该方向是否启用加密。
func (c *SessionCipher) Enabled() bool { return c != nil && c.enabled }

// Seal 加密一条帧 payload：随机 nonce 前缀 + 密文，AAD = msgType。
func (c *SessionCipher) Seal(msgType string, plaintext []byte) ([]byte, error) {
	if !c.Enabled() {
		return plaintext, nil
	}
	nonce := make([]byte, c.aead.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return nil, fmt.Errorf("%w: nonce: %v", ErrCrypto, err)
	}
	out := c.aead.Seal(nonce, nonce, plaintext, []byte(msgType)) // dst=nonce → 输出 nonce||ct
	return out, nil
}

// Open 解密一条帧 payload。
func (c *SessionCipher) Open(msgType string, sealed []byte) ([]byte, error) {
	if !c.Enabled() {
		return sealed, nil
	}
	ns := c.aead.NonceSize()
	if len(sealed) < ns {
		return nil, fmt.Errorf("%w: frame too short", ErrCrypto)
	}
	pt, err := c.aead.Open(nil, sealed[:ns], sealed[ns:], []byte(msgType))
	if err != nil {
		return nil, fmt.Errorf("%w: open failed (frame tampered or key mismatch)", ErrCrypto)
	}
	return pt, nil
}

// GenECDHKeyPair 生成 X25519 临时密钥对，返回 b64 公钥与私钥句柄。
func GenECDHKeyPair() (pubB64 string, priv *ecdh.PrivateKey, err error) {
	priv, err = ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return "", nil, err
	}
	return base64.RawStdEncoding.EncodeToString(priv.PublicKey().Bytes()), priv, nil
}

// ConstantTimeEq 恒时比较（token 等敏感比对用）。
func ConstantTimeEq(a, b string) bool {
	return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}

// EncryptJSON 加密封装 payload。
func (c *SessionCipher) EncryptJSON(msgType string, v any) ([]byte, error) {
	pt, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	return c.Seal(msgType, pt)
}

// hmacSHA256 标准 HMAC（crypto/hmac 包装）。
func hmacSHA256(key, data []byte) []byte {
	m := hmac.New(sha256.New, key)
	m.Write(data)
	return m.Sum(nil)
}


// SealEnvelope 加密封套：EncData=b64(nonce||ct)，Data 清空，Enc=true。
func (c *SessionCipher) SealEnvelope(env *Envelope) error {
	if !c.Enabled() || env.Data == nil {
		return nil
	}
	sealed, err := c.Seal(env.Type, env.Data)
	if err != nil {
		return err
	}
	env.EncData = base64.StdEncoding.EncodeToString(sealed)
	env.Data = nil
	env.Enc = true
	return nil
}

// OpenEnvelope 解密封套：Enc=true 时从 EncData 解出明文 Data；否则原样（明文兼容）。
func (c *SessionCipher) OpenEnvelope(env *Envelope) error {
	if !env.Enc {
		return nil
	}
	if !c.Enabled() {
		return fmt.Errorf("%w: received encrypted frame but session is plaintext (downgrade?)", ErrCrypto)
	}
	sealed, err := base64.StdEncoding.DecodeString(env.EncData)
	if err != nil {
		return fmt.Errorf("%w: bad b64: %v", ErrCrypto, err)
	}
	pt, err := c.Open(env.Type, sealed)
	if err != nil {
		return err
	}
	env.Data = pt
	env.EncData, env.Enc = "", false
	return nil
}
