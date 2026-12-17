package server

// walk 端点参数校验单测（F-14 Walk 浏览器）。
// 覆盖 parseWalkParams：root 默认值与归一化、非法 OID 拒绝、limit 默认/越界；
// validNumericOID 的段数/非数字/空段边界；发现页临时设备遍历 adhocWalkDevice
// 的凭证校验（host 必填、v2c community 必填、v3 用户名/口令按安全级别必填）。
import (
	"net/url"
	"testing"

	"go-mon/internal/domain"
)

func TestParseWalkParams(t *testing.T) {
	cases := []struct {
		name    string
		root    string
		limit   string
		wantOID string
		wantN   int
		wantErr bool
	}{
		{"全默认", "", "", ".1.3.6.1", 500, false},
		{"自定义 root 无前导点", "1.3.6.2.1.2", "", ".1.3.6.2.1.2", 500, false},
		{"自定义 root 带前导点", ".1.3.6", "100", ".1.3.6", 100, false},
		{"root 多余空格", " 1.3.6.1 ", "", ".1.3.6.1", 500, false},
		{"非法 OID 字母", "1.3.6.abc", "", "", 0, true},
		{"非法 OID 空段", "1..3", "", "", 0, true},
		{"非法 OID 单段", "1", "", "", 0, true},
		{"limit 非数字", "", "abc", "", 0, true},
		{"limit 为 0", "", "0", "", 0, true},
		{"limit 超上限", "", "2001", "", 0, true},
		{"limit 下界", "", "1", ".1.3.6.1", 1, false},
		{"limit 上界", "", "2000", ".1.3.6.1", 2000, false},
	}
	for _, c := range cases {
		q := url.Values{}
		if c.root != "" {
			q.Set("root", c.root)
		}
		if c.limit != "" {
			q.Set("limit", c.limit)
		}
		got, err := parseWalkParams(q)
		if (err != nil) != c.wantErr {
			t.Errorf("%s: err = %v, wantErr %v", c.name, err, c.wantErr)
			continue
		}
		if c.wantErr {
			continue
		}
		if got.Root != c.wantOID || got.Limit != c.wantN {
			t.Errorf("%s: got (%s,%d), want (%s,%d)", c.name, got.Root, got.Limit, c.wantOID, c.wantN)
		}
	}
}

func TestValidNumericOID(t *testing.T) {
	valid := []string{".1.3.6.1", "1.3.6.1.2.1.1.5", ".1.0"}
	for _, oid := range valid {
		if !validNumericOID(oid) {
			t.Errorf("%q 应为合法 OID", oid)
		}
	}
	invalid := []string{".", "", "1.", ".1..2", "1.3.x", "1.3.6 ", "1.-3"}
	for _, oid := range invalid {
		if validNumericOID(oid) {
			t.Errorf("%q 应为非法 OID", oid)
		}
	}
}

func TestAdhocWalkDevice(t *testing.T) {
	cases := []struct {
		name    string
		payload discoverWalkPayload
		wantErr string
	}{
		{"host 缺失", discoverWalkPayload{}, "host is required"},
		{"v2c community 缺失", discoverWalkPayload{Host: "10.0.0.1", Auth: authPayload{Version: "2c"}}, "auth.community is required"},
		{"版本缺省补 2c 后 community 仍必填", discoverWalkPayload{Host: "10.0.0.1"}, "auth.community is required"},
		{"非法版本", discoverWalkPayload{Host: "10.0.0.1", Auth: authPayload{Version: "1", Community: "public"}}, "auth.version must be 2c or 3"},
		{"v3 缺用户名", discoverWalkPayload{Host: "10.0.0.1", Auth: authPayload{Version: "3", V3: domain.SNMPV3Auth{AuthPass: "a", PrivPass: "p"}}}, "auth.v3.user is required"},
		{"v3 authNoPriv 缺认证口令", discoverWalkPayload{Host: "10.0.0.1", Auth: authPayload{Version: "3", V3: domain.SNMPV3Auth{UserName: "u", SecurityLevel: domain.V3SecurityAuthNoPriv}}}, "auth.v3.auth_pass is required for authNoPriv"},
		{"v3 authPriv 缺加密口令", discoverWalkPayload{Host: "10.0.0.1", Auth: authPayload{Version: "3", V3: domain.SNMPV3Auth{UserName: "u", AuthPass: "a"}}}, "auth.v3.priv_pass is required for authPriv"},
	}
	for _, c := range cases {
		_, msg := adhocWalkDevice(&c.payload)
		if msg != c.wantErr {
			t.Errorf("%s: msg = %q, want %q", c.name, msg, c.wantErr)
		}
	}
	// 合法路径：v2c 全缺省补齐（端口 161）；v3 noAuthNoPriv 无需口令；v3 缺省级别补 authPriv
	dev, msg := adhocWalkDevice(&discoverWalkPayload{Host: "10.0.0.1", Auth: authPayload{Community: "public"}})
	if msg != "" || dev.Host != "10.0.0.1" || dev.Port != 161 || dev.Auth.Version != "2c" || dev.Auth.Community != "public" {
		t.Errorf("v2c 合法载荷: msg=%q dev=%+v", msg, dev)
	}
	dev, msg = adhocWalkDevice(&discoverWalkPayload{Host: "10.0.0.1", Port: 1161,
		Auth: authPayload{Version: "3", V3: domain.SNMPV3Auth{UserName: "u", SecurityLevel: domain.V3SecurityNoAuthNoPriv}}})
	if msg != "" || dev.Port != 1161 || dev.Auth.V3.UserName != "u" {
		t.Errorf("v3 noAuthNoPriv 合法载荷: msg=%q dev=%+v", msg, dev)
	}
	dev, msg = adhocWalkDevice(&discoverWalkPayload{Host: "10.0.0.1", Auth: authPayload{Version: "3",
		V3: domain.SNMPV3Auth{UserName: "u", AuthPass: "a", PrivPass: "p"}}})
	if msg != "" || dev.Auth.V3.SecurityLevel != domain.V3SecurityAuthPriv || dev.Auth.V3.AuthProto != "SHA256" || dev.Auth.V3.PrivProto != "AES" {
		t.Errorf("v3 缺省补齐: msg=%q dev=%+v", msg, dev)
	}
}
