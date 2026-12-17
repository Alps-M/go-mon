package collector

// WalkBrowse 辅助函数单测（F-14 Walk 浏览器）。
// 覆盖 pduText 的全部 PDU 值类型渲染（数值保留原始位宽、OID/IP 原样、
// OctetString 可读文本或 hex 降级）与 octetStringText 的二进制/UTF-8 判定边界。
// WalkBrowse 主路径需真实 SNMP 交互，不在此覆盖（与 lldp/discover 同口径）。
import (
	"strings"
	"testing"

	gosnmp "github.com/gosnmp/gosnmp"
)

func TestPduText(t *testing.T) {
	cases := []struct {
		name string
		pdu  gosnmp.SnmpPDU
		want string
	}{
		{"integer", gosnmp.SnmpPDU{Type: gosnmp.Integer, Value: int(-42)}, "-42"},
		{"gauge32", gosnmp.SnmpPDU{Type: gosnmp.Gauge32, Value: uint32(7)}, "7"},
		{"counter32", gosnmp.SnmpPDU{Type: gosnmp.Counter32, Value: uint32(1 << 20)}, "1048576"},
		{"counter64 保位宽", gosnmp.SnmpPDU{Type: gosnmp.Counter64, Value: uint64(1 << 40)}, "1099511627776"},
		{"timeticks", gosnmp.SnmpPDU{Type: gosnmp.TimeTicks, Value: uint32(123456)}, "123456"},
		{"uint", gosnmp.SnmpPDU{Type: gosnmp.Uinteger32, Value: uint(99)}, "99"},
		{"oid 值原样", gosnmp.SnmpPDU{Type: gosnmp.ObjectIdentifier, Value: ".1.3.6.1.4.1.25506"}, ".1.3.6.1.4.1.25506"},
		{"ipaddress", gosnmp.SnmpPDU{Type: gosnmp.IPAddress, Value: "10.0.0.1"}, "10.0.0.1"},
		{"octetstring 可读", gosnmp.SnmpPDU{Type: gosnmp.OctetString, Value: []byte("H3C S5560X")}, "H3C S5560X"},
		{"octetstring 带换行保留", gosnmp.SnmpPDU{Type: gosnmp.OctetString, Value: []byte("a\nb\tc")}, "a\nb\tc"},
		{"octetstring 控制字符 hex", gosnmp.SnmpPDU{Type: gosnmp.OctetString, Value: []byte{'a', 0x01, 'b'}}, "610162"},
		{"octetstring 非法 utf8 hex", gosnmp.SnmpPDU{Type: gosnmp.OctetString, Value: []byte{0xff, 0xfe}}, "fffe"},
		{"octetstring 空", gosnmp.SnmpPDU{Type: gosnmp.OctetString, Value: []byte{}}, ""},
		{"no such object", gosnmp.SnmpPDU{Type: gosnmp.NoSuchObject}, ""},
	}
	for _, c := range cases {
		if got := pduText(c.pdu); got != c.want {
			t.Errorf("%s: pduText = %q, want %q", c.name, got, c.want)
		}
	}
}

func TestOctetStringText(t *testing.T) {
	if got := octetStringText([]byte("路由器 RT-A")); got != "路由器 RT-A" {
		t.Errorf("utf8 文本被误转 hex: %q", got)
	}
	if got := octetStringText([]byte{0xff, 0x00}); got != "ff00" {
		t.Errorf("二进制应输出 hex: %q", got)
	}
	if got := octetStringText([]byte("mixed\xff\xfe")); !strings.HasPrefix(got, "6d69786564") {
		t.Errorf("非法 utf8 混排应整体 hex: %q", got)
	}
}
