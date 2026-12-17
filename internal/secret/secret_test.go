package secret

// secret_test.go：AES-256-GCM 凭据加解密与主密钥装载单测。
// 密钥经临时文件（t.TempDir()）装载；全程不打印密钥/密文明文，
// 仅断言行为结果。覆盖：
//   - NewCipher 密钥长度校验（32 字节才可）；
//   - 加解密往返、随机 nonce 密文不可复现、空串约定原样返回；
//   - Decrypt 兼容语义（明文透传 + ErrNotCiphertext）与拒绝分支
//     （hex 非法 / 密文过短 / 篡改认证失败 / 换密钥）；
//   - GenerateKey/ParseKey 与"生成→落盘→读回→装载"密钥文件链路。
import (
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const (
	// testKeyHex32 是 32 字节测试主密钥的 hex 编码（仅测试用，非生产密钥）。
	testKeyHex32 = "000102030405060708090a0b0c0d0e0f101112131415161718191a1b1c1d1e1f"
	// testKeyHex32B 是另一把测试主密钥的 hex 编码（换钥拒绝分支用）。
	testKeyHex32B = "1f1e1d1c1b1a191817161514131211100f0e0d0c0b0a09080706050403020100"
)

func mustCipher(t *testing.T, keyHex string) *Cipher {
	t.Helper()
	key, err := ParseKey(keyHex)
	if err != nil {
		t.Fatalf("ParseKey: %v", err)
	}
	c, err := NewCipher(key)
	if err != nil {
		t.Fatalf("NewCipher: %v", err)
	}
	return c
}

func TestNewCipherKeyLength(t *testing.T) {
	for n, wantErr := range map[int]bool{0: true, 16: true, 31: true, 32: false, 33: true, 64: true} {
		_, err := NewCipher(make([]byte, n))
		if (err != nil) != wantErr {
			t.Fatalf("%d 字节密钥 err=%v, wantErr=%v", n, err, wantErr)
		}
	}
}

func TestEncryptDecryptRoundTrip(t *testing.T) {
	c := mustCipher(t, testKeyHex32)
	for _, pt := range []string{"p@ssw0rd 中文", "snmp-community", "x"} {
		ct, err := c.Encrypt(pt)
		if err != nil {
			t.Fatalf("Encrypt(%q): %v", pt, err)
		}
		if !strings.HasPrefix(ct, prefix) {
			t.Fatalf("密文应带 %q 前缀", prefix)
		}
		got, err := c.Decrypt(ct)
		if err != nil || got != pt {
			t.Fatalf("往返不符: got=%q err=%v", got, err)
		}
	}
	// 随机 nonce：同一明文两次密文不同（可比较不可复现，不落日志）。
	ct1, _ := c.Encrypt("same")
	ct2, _ := c.Encrypt("same")
	if ct1 == ct2 {
		t.Fatal("同明文两次加密应产生不同密文（随机 nonce）")
	}
	// 空串约定：原样返回空串，不加密。
	if out, err := c.Encrypt(""); err != nil || out != "" {
		t.Fatalf("Encrypt 空串 = %q err=%v, want \"\"", out, err)
	}
	if out, err := c.Decrypt(""); err != nil || out != "" {
		t.Fatalf("Decrypt 空串 = %q err=%v, want \"\"", out, err)
	}
}

func TestDecryptRejects(t *testing.T) {
	c := mustCipher(t, testKeyHex32)

	// 无前缀值：按明文原样透传并返回 ErrNotCiphertext（兼容手工写入数据）。
	got, err := c.Decrypt("plain-password")
	if !errors.Is(err, ErrNotCiphertext) {
		t.Fatalf("明文透传 err=%v, want ErrNotCiphertext", err)
	}
	if got != "plain-password" {
		t.Fatalf("明文透传值 = %q", got)
	}

	// 前缀命中但 hex 非法 → 报错不吐值。
	if v, err := c.Decrypt(prefix + "zz-not-hex"); err == nil || v != "" {
		t.Fatalf("hex 非法应报错: v=%q err=%v", v, err)
	}

	// 前缀命中但密文过短（不足 nonce 长度）→ 报错。
	if v, err := c.Decrypt(prefix + "abcd"); err == nil || v != "" {
		t.Fatalf("密文过短应报错: v=%q err=%v", v, err)
	}

	// 篡改密文：GCM 认证失败。
	ct, _ := c.Encrypt("secret-value")
	raw, _ := hex.DecodeString(ct[len(prefix):])
	raw[len(raw)-1] ^= 0xFF
	if v, err := c.Decrypt(prefix + hex.EncodeToString(raw)); err == nil || v != "" {
		t.Fatalf("篡改密文应报错: v=%q err=%v", v, err)
	}

	// 错误密钥：认证失败。
	other := mustCipher(t, testKeyHex32B)
	if v, err := other.Decrypt(ct); err == nil || v != "" {
		t.Fatalf("换密钥解密应报错: v=%q err=%v", v, err)
	}
}

// TestKeyFileLoadFlow 密钥装载链路：GenerateKey → 写临时密钥文件 →
// 读回 → ParseKey → NewCipher → 加解密往返。密钥内容全程不打印。
func TestKeyFileLoadFlow(t *testing.T) {
	encoded, err := GenerateKey()
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	if len(encoded) != 64 { // hex(32B)
		t.Fatalf("GenerateKey 长度 = %d, want 64", len(encoded))
	}

	path := filepath.Join(t.TempDir(), "master.key")
	if err := os.WriteFile(path, []byte(encoded), 0o600); err != nil {
		t.Fatalf("写密钥文件: %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("读密钥文件: %v", err)
	}
	key, err := ParseKey(strings.TrimSpace(string(data)))
	if err != nil || len(key) != 32 {
		t.Fatalf("读回装载失败: len=%d err=%v", len(key), err)
	}

	c, err := NewCipher(key)
	if err != nil {
		t.Fatalf("NewCipher: %v", err)
	}
	ct, err := c.Encrypt("round-trip")
	if err != nil {
		t.Fatalf("Encrypt: %v", err)
	}
	if got, err := c.Decrypt(ct); err != nil || got != "round-trip" {
		t.Fatalf("密钥文件链路往返不符: %q err=%v", got, err)
	}

	// 两次生成结果不同（随机熵）。
	enc2, err := GenerateKey()
	if err != nil || enc2 == encoded {
		t.Fatalf("两次 GenerateKey 不应相同: err=%v", err)
	}
}

func TestParseKeyRejects(t *testing.T) {
	// 非 hex / 空 / 长度不符（0 或 16 字节）均拒绝。
	for _, bad := range []string{"zz-not-hex", "", hex.EncodeToString(make([]byte, 16))} {
		if key, err := ParseKey(bad); err == nil || len(key) != 0 {
			t.Fatalf("ParseKey(%q…) 应拒绝: key=%d err=%v", bad[:min(len(bad), 8)], len(key), err)
		}
	}
}
