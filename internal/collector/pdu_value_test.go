package collector

// pduValue 类型解析单测：覆盖标量采集会遇到的全部 PDU 值类型。
// 回归背景：sysObjectID（.1.3.6.1.2.1.1.2.0）返回 OID 类型值，此前未支持导致
// 「标量读取失败: collector: unsupported value type」采集异常。
import (
	"testing"

	gosnmp "github.com/gosnmp/gosnmp"
)

func TestPduValue(t *testing.T) {
	cases := []struct {
		name string
		pdu  gosnmp.SnmpPDU
		want any
		ok   bool
	}{
		{"integer", gosnmp.SnmpPDU{Type: gosnmp.Integer, Value: int(42)}, float64(42), true},
		{"gauge", gosnmp.SnmpPDU{Type: gosnmp.Gauge32, Value: uint32(7)}, float64(7), true},
		{"counter32", gosnmp.SnmpPDU{Type: gosnmp.Counter32, Value: uint32(1 << 20)}, float64(1 << 20), true},
		{"counter64", gosnmp.SnmpPDU{Type: gosnmp.Counter64, Value: uint64(1 << 40)}, float64(1 << 40), true},
		{"timeticks", gosnmp.SnmpPDU{Type: gosnmp.TimeTicks, Value: uint32(123456)}, float64(123456), true},
		{"octetstring", gosnmp.SnmpPDU{Type: gosnmp.OctetString, Value: []byte("H3C S5560X")}, "H3C S5560X", true},
		{"oid sysObjectID", gosnmp.SnmpPDU{Type: gosnmp.ObjectIdentifier, Value: ".1.3.6.1.4.1.25506.11.1.200"}, ".1.3.6.1.4.1.25506.11.1.200", true},
		{"ipaddress", gosnmp.SnmpPDU{Type: gosnmp.IPAddress, Value: "10.0.0.1"}, "10.0.0.1", true},
		{"null", gosnmp.SnmpPDU{Type: gosnmp.Null}, nil, false},
		{"no such object", gosnmp.SnmpPDU{Type: gosnmp.NoSuchObject}, nil, false},
	}
	for _, c := range cases {
		got, ok := pduValue(c.pdu)
		if ok != c.ok {
			t.Errorf("%s: ok = %v, want %v", c.name, ok, c.ok)
			continue
		}
		if ok && got != c.want {
			t.Errorf("%s: value = %v (%T), want %v", c.name, got, got, c.want)
		}
	}
}
