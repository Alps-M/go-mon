package collector

import (
	"strings"
	"testing"
)

// LLDP 标识/地址格式化单测（整改 F-3）：覆盖 MAC、IPv4/IPv6 网络地址、
// 可读文本与二进制兜底，保证邻居表/拓扑连线标签的展示质量。

func TestFormatLldpID(t *testing.T) {
	cases := []struct {
		name    string
		subtype int
		macSub  int
		netSub  int
		raw     []byte
		want    string
	}{
		// ChassisIdSubtype 语义（mac=4、net=5）
		{"chassis MAC", 4, lldpChassisSubMAC, lldpChassisSubNet, []byte{0xde, 0xad, 0xbe, 0xef, 0x00, 0x01}, "de:ad:be:ef:00:01"},
		{"chassis IPv4 带地址族前缀", 5, lldpChassisSubMAC, lldpChassisSubNet, []byte{1, 10, 0, 0, 1}, "10.0.0.1"},
		{"chassis IPv6 带地址族前缀", 5, lldpChassisSubMAC, lldpChassisSubNet, append([]byte{2}, append([]byte{0x20, 0x01, 0x0d, 0xb8}, make([]byte, 12)...)...), "2001:db8::"},
		{"chassis 接口名", 6, lldpChassisSubMAC, lldpChassisSubNet, []byte("Gi0/0"), "Gi0/0"},
		{"chassis 本地名称", 7, lldpChassisSubMAC, lldpChassisSubNet, []byte("switch-01"), "switch-01"},
		// PortIdSubtype 语义（mac=3、net=4）——两个枚举表数值不同
		{"port MAC", 3, lldpPortSubMAC, lldpPortSubNet, []byte{0xde, 0xad, 0xbe, 0xef, 0x00, 0x01}, "de:ad:be:ef:00:01"},
		{"port 网络地址", 4, lldpPortSubMAC, lldpPortSubNet, []byte{1, 10, 0, 0, 1}, "10.0.0.1"},
		{"port 接口名", 5, lldpPortSubMAC, lldpPortSubNet, []byte("GigabitEthernet1/0/24"), "GigabitEthernet1/0/24"},
		{"ifAlias 文本", 1, lldpChassisSubMAC, lldpChassisSubNet, []byte("uplink"), "uplink"},
		{"二进制兜底转十六进制", 7, lldpChassisSubMAC, lldpChassisSubNet, []byte{0x00, 0x01, 0xff}, "0001ff"},
		{"空值", 4, lldpChassisSubMAC, lldpChassisSubNet, nil, ""},
		{"MAC 长度异常仍冒号分隔", 4, lldpChassisSubMAC, lldpChassisSubNet, []byte{1, 2, 3, 4, 5}, "01:02:03:04:05"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := formatLldpID(c.subtype, c.raw, c.macSub, c.netSub); got != c.want {
				t.Fatalf("formatLldpID(%d, %v, %d, %d) = %q, want %q", c.subtype, c.raw, c.macSub, c.netSub, got, c.want)
			}
		})
	}
}

func TestParseLldpAddress(t *testing.T) {
	cases := []struct {
		name string
		raw  []byte
		want string
	}{
		{"ipv4", []byte{1, 192, 168, 1, 10}, "192.168.1.10"},
		{"ipv6", append([]byte{2}, append([]byte{0xfe, 0x80}, make([]byte, 14)...)...), "fe80::"},
		{"mac", append([]byte{3}, []byte{0xaa, 0xbb, 0xcc, 0xdd, 0xee, 0xff}...), "aa:bb:cc:dd:ee:ff"},
		{"未知地址族十六进制兜底", []byte{9, 1, 2}, "090102"},
		{"地址族不匹配但内容可读", []byte("Gi0/28"), "Gi0/28"},
		{"长度不足", []byte{1}, ""},
		{"空", nil, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := parseLldpAddress(c.raw); got != c.want {
				t.Fatalf("parseLldpAddress(%v) = %q, want %q", c.raw, got, c.want)
			}
		})
	}
}

func TestLldpTextOrHex(t *testing.T) {
	if got := lldpTextOrHex([]byte("GigabitEthernet0/1")); got != "GigabitEthernet0/1" {
		t.Fatalf("可读文本应原样返回，got %q", got)
	}
	if got := lldpTextOrHex([]byte("端口-上联")); got != "端口-上联" {
		t.Fatalf("UTF-8 文本应原样返回，got %q", got)
	}
	if got := lldpTextOrHex([]byte{0x00, 0x01, 0x02}); got != "000102" {
		t.Fatalf("二进制应转十六进制，got %q", got)
	}
	if got := lldpTextOrHex([]byte{'a', 0x01}); !strings.Contains(got, "61") {
		t.Fatalf("含控制字符应转十六进制，got %q", got)
	}
	if got := lldpTextOrHex(nil); got != "" {
		t.Fatalf("空应返回空，got %q", got)
	}
}
