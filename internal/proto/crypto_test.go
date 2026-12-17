package proto

// crypto_test.go：会话加密层单测（整改 D-2，加密主路径此前零测试）。
// 覆盖：双端协商往返、方向隔离、AAD 篡改拒绝、密文篡改拒绝、明文兼容、
// 封套密封/解封往返、HKDF 派生确定性。
import (
	"bytes"
	"crypto/ecdh"
	"testing"
)

// mustPair 生成一对会话密钥（agent 侧 + hub 侧）。
func mustPair(t *testing.T) (agentPub string, agentPriv *ecdh.PrivateKey, hubPub string, hubPriv *ecdh.PrivateKey) {
	t.Helper()
	pubA, privA, err := GenECDHKeyPair()
	if err != nil {
		t.Fatalf("gen agent keypair: %v", err)
	}
	pubH, privH, err := GenECDHKeyPair()
	if err != nil {
		t.Fatalf("gen hub keypair: %v", err)
	}
	return pubA, privA, pubH, privH
}

// TestSessionCipherRoundTrip 双端按真实握手形态各自派生收发密钥后，
// agent→hub 与 hub→agent 两个方向都能完整加解密往返。
func TestSessionCipherRoundTrip(t *testing.T) {
	agentPub, agentPriv, hubPub, hubPriv := mustPair(t)
	const token = "reg-token-xyz"
	// agent 发送密钥（c2s）：agent 私钥 + hub 公钥；hub 收密钥（c2s）：hub 私钥 + agent 公钥。
	c2sSend, err := NewSessionCipher(agentPriv, hubPub, token, "c2s")
	if err != nil {
		t.Fatalf("agent c2s cipher: %v", err)
	}
	c2sRecv, err := NewSessionCipher(hubPriv, agentPub, token, "c2s")
	if err != nil {
		t.Fatalf("hub c2s cipher: %v", err)
	}
	s2cSend, err := NewSessionCipher(hubPriv, agentPub, token, "s2c")
	if err != nil {
		t.Fatalf("hub s2c cipher: %v", err)
	}
	s2cRecv, err := NewSessionCipher(agentPriv, hubPub, token, "s2c")
	if err != nil {
		t.Fatalf("agent s2c cipher: %v", err)
	}

	pt := []byte(`{"heartbeat":{"agent_id":6}}`)
	sealed, err := c2sSend.Seal("heartbeat", pt)
	if err != nil {
		t.Fatalf("seal: %v", err)
	}
	if bytes.Equal(sealed, pt) {
		t.Fatal("sealed output must differ from plaintext")
	}
	got, err := c2sRecv.Open("heartbeat", sealed)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	if !bytes.Equal(got, pt) {
		t.Fatalf("roundtrip mismatch: %q", got)
	}

	sealed, err = s2cSend.Seal("welcome", []byte("ack"))
	if err != nil {
		t.Fatalf("seal s2c: %v", err)
	}
	if got, err = s2cRecv.Open("welcome", sealed); err != nil || string(got) != "ack" {
		t.Fatalf("s2c roundtrip failed: %q %v", got, err)
	}
}

// TestSessionCipherDirectionIsolation 收发方向密钥不同：c2s 加密的帧不能用 s2c 密钥解。
func TestSessionCipherDirectionIsolation(t *testing.T) {
	agentPub, agentPriv, hubPub, hubPriv := mustPair(t)
	const token = "tok"
	send, _ := NewSessionCipher(agentPriv, hubPub, token, "c2s")
	wrongRecv, _ := NewSessionCipher(hubPriv, agentPub, token, "s2c")
	sealed, err := send.Seal("m", []byte("payload"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := wrongRecv.Open("m", sealed); err == nil {
		t.Fatal("cross-direction open must fail")
	}
}

// TestSessionCipherTamperReject AAD（消息类型）或密文任一被篡改都必须解密失败。
func TestSessionCipherTamperReject(t *testing.T) {
	agentPub, agentPriv, hubPub, hubPriv := mustPair(t)
	const token = "tok"
	send, _ := NewSessionCipher(agentPriv, hubPub, token, "c2s")
	recv, _ := NewSessionCipher(hubPriv, agentPub, token, "c2s")

	sealed, _ := send.Seal("heartbeat", []byte("secret"))
	// 消息类型（AAD）被换
	if _, err := recv.Open("plan", sealed); err == nil {
		t.Fatal("mismatched AAD must fail")
	}
	// 密文字节被翻
	sealed2, _ := send.Seal("heartbeat", []byte("secret"))
	sealed2[len(sealed2)-1] ^= 0x01
	if _, err := recv.Open("heartbeat", sealed2); err == nil {
		t.Fatal("tampered ciphertext must fail")
	}
	// token 不同（握手重放/中间人）→ 派生密钥不同 → 解密失败
	other, _ := NewSessionCipher(hubPriv, agentPub, "different-token", "c2s")
	sealed3, _ := send.Seal("heartbeat", []byte("secret"))
	if _, err := other.Open("heartbeat", sealed3); err == nil {
		t.Fatal("token mismatch must fail")
	}
}

// TestPlaintextCompatibility 未启用加密的 cipher（nil 或明文会话）Seal/Open 原样透传；
// 明文会话收到加密帧必须报错（防降级）。
func TestPlaintextCompatibility(t *testing.T) {
	var nilCipher *SessionCipher
	pt := []byte("plain")
	if out, err := nilCipher.Seal("m", pt); err != nil || !bytes.Equal(out, pt) {
		t.Fatalf("nil cipher seal must passthrough: %v", err)
	}
	if out, err := nilCipher.Open("m", pt); err != nil || !bytes.Equal(out, pt) {
		t.Fatalf("nil cipher open must passthrough: %v", err)
	}

	agentPub, agentPriv, hubPub, hubPriv := mustPair(t)
	_ = agentPub // 明文兼容用例不需要对端公钥
	send, _ := NewSessionCipher(agentPriv, hubPub, "tok", "c2s")
	_ = hubPriv
	sealed, _ := send.Seal("m", []byte("data"))

	env := Envelope{Type: "m", EncData: string(sealed), Enc: true}
	var disabledCipher *SessionCipher
	if err := disabledCipher.OpenEnvelope(&env); err == nil {
		t.Fatal("plaintext session must reject encrypted frame (downgrade guard)")
	}
}

// TestSealEnvelopeRoundTrip 封套级密封/解封往返：EncData 编码 + Data 清空 + Enc 标志。
func TestSealEnvelopeRoundTrip(t *testing.T) {
	agentPub, agentPriv, hubPub, hubPriv := mustPair(t)
	const token = "tok"
	send, _ := NewSessionCipher(agentPriv, hubPub, token, "c2s")
	recv, _ := NewSessionCipher(hubPriv, agentPub, token, "c2s")

	env := Envelope{Type: "samples", Data: []byte(`{"n":1}`)}
	if err := send.SealEnvelope(&env); err != nil {
		t.Fatal(err)
	}
	if env.Data != nil || env.EncData == "" || !env.Enc {
		t.Fatalf("sealed envelope invariants broken: %+v", env)
	}
	if err := recv.OpenEnvelope(&env); err != nil {
		t.Fatalf("open envelope: %v", err)
	}
	if string(env.Data) != `{"n":1}` || env.Enc || env.EncData != "" {
		t.Fatalf("opened envelope invariants broken: %+v", env)
	}
}

// TestHKDFDeterminism 派生确定性：同输入同输出、不同 salt/info 产出不同密钥。
func TestHKDFDeterminism(t *testing.T) {
	salt := []byte("salt-1")
	ikm := []byte("shared-secret")
	info := []byte("go-mon-ws-v1:c2s")
	a := hkdfExtractExpand(salt, ikm, info, 32)
	b := hkdfExtractExpand(salt, ikm, info, 32)
	if !bytes.Equal(a, b) {
		t.Fatal("hkdf must be deterministic")
	}
	c := hkdfExtractExpand([]byte("salt-2"), ikm, info, 32)
	if bytes.Equal(a, c) {
		t.Fatal("different salt must derive different key")
	}
	d := hkdfExtractExpand(salt, ikm, []byte("go-mon-ws-v1:s2c"), 32)
	if bytes.Equal(a, d) {
		t.Fatal("different info (direction) must derive different key")
	}
}
