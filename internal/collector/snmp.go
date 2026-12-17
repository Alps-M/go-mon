// Package collector 是 SNMP 采集引擎：连接管理、列式遍历、
// 值类型解析与设备采集轮执行。运行于 agent 进程（M1 为 hub 内置 agent）。
package collector

import (
	"encoding/hex"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gosnmp/gosnmp"

	"go-mon/internal/domain"
	"go-mon/internal/proto"
)

// Client 封装一次 SNMP 会话（单个设备）。
type Client struct {
	handler *gosnmp.GoSNMP
}

// ClientConfig 是建立 SNMP 连接的参数。
type ClientConfig struct {
	Host           string
	Port           int
	Auth           domain.SNMPAuth
	Timeout        time.Duration
	Retries        int
	MaxRepetitions int
}

// Dial 建立 SNMP 会话（v2c 社区串或 v3 USM）。
func Dial(cfg ClientConfig) (*Client, error) {
	var handler *gosnmp.GoSNMP
	switch cfg.Auth.Version {
	case domain.SNMPVersion2c:
		if cfg.Auth.Community == "" {
			return nil, fmt.Errorf("collector: empty community for device %s", cfg.Host)
		}
		handler = &gosnmp.GoSNMP{
			Target:         cfg.Host,
			Port:           uint16(cfg.Port),
			Community:      cfg.Auth.Community,
			Version:        gosnmp.Version2c,
			Timeout:        cfg.Timeout,
			Retries:        cfg.Retries,
			MaxRepetitions: uint32(cfg.MaxRepetitions),
			Transport:      "udp",
		}
	case domain.SNMPVersion3:
		var err error
		handler, err = dialV3(cfg)
		if err != nil {
			return nil, err
		}
	default:
		return nil, fmt.Errorf("collector: unsupported SNMP version %q", cfg.Auth.Version)
	}
	if err := handler.Connect(); err != nil {
		return nil, fmt.Errorf("collector: connect %s:%d: %w", cfg.Host, cfg.Port, err)
	}
	return &Client{handler: handler}, nil
}

// dialV3 构造 v3 会话：校验安全级别与协议名，组装 USM 安全参数。
func dialV3(cfg ClientConfig) (*gosnmp.GoSNMP, error) {
	v3 := cfg.Auth.V3
	securityLevel := v3.SecurityLevel
	if securityLevel == "" {
		securityLevel = domain.V3SecurityAuthPriv
	}

	msgFlags := gosnmp.NoAuthNoPriv
	switch securityLevel {
	case domain.V3SecurityNoAuthNoPriv:
		msgFlags = gosnmp.NoAuthNoPriv
	case domain.V3SecurityAuthNoPriv:
		msgFlags = gosnmp.AuthNoPriv
	case domain.V3SecurityAuthPriv:
		msgFlags = gosnmp.AuthPriv
	default:
		return nil, fmt.Errorf("collector: unsupported v3 security level %q", securityLevel)
	}

	authProto, err := authProtoOf(v3.AuthProto)
	if err != nil {
		return nil, err
	}
	privProto, err := privProtoOf(v3.PrivProto)
	if err != nil {
		return nil, err
	}
	if v3.UserName == "" {
		return nil, fmt.Errorf("collector: v3 user is required")
	}
	if msgFlags&(gosnmp.AuthNoPriv|gosnmp.AuthPriv) != 0 && v3.AuthPass == "" {
		return nil, fmt.Errorf("collector: v3 auth passphrase is required for %s", securityLevel)
	}
	if msgFlags == gosnmp.AuthPriv && v3.PrivPass == "" {
		return nil, fmt.Errorf("collector: v3 privacy passphrase is required for authPriv")
	}

	sp := &gosnmp.UsmSecurityParameters{
		UserName:                 v3.UserName,
		AuthenticationProtocol:   authProto,
		AuthenticationPassphrase: v3.AuthPass,
		PrivacyProtocol:          privProto,
		PrivacyPassphrase:        v3.PrivPass,
	}
	if msgFlags == gosnmp.NoAuthNoPriv {
		sp = &gosnmp.UsmSecurityParameters{UserName: v3.UserName}
	}

	return &gosnmp.GoSNMP{
		Target:             cfg.Host,
		Port:               uint16(cfg.Port),
		Version:            gosnmp.Version3,
		SecurityModel:      gosnmp.UserSecurityModel,
		SecurityParameters: sp,
		MsgFlags:           msgFlags,
		ContextName:        v3.ContextName,
		Timeout:            cfg.Timeout,
		Retries:            cfg.Retries,
		MaxRepetitions:     uint32(cfg.MaxRepetitions),
		Transport:          "udp",
	}, nil
}

// authProtoOf 映射认证协议名（缺省 SHA256）。
func authProtoOf(name string) (gosnmp.SnmpV3AuthProtocol, error) {
	switch name {
	case "", "SHA", "SHA1":
		return gosnmp.SHA, nil
	case "SHA256":
		return gosnmp.SHA256, nil
	case "SHA512":
		return gosnmp.SHA512, nil
	case "MD5":
		return gosnmp.MD5, nil
	default:
		return 0, fmt.Errorf("collector: unsupported auth protocol %q", name)
	}
}

// privProtoOf 映射加密协议名（缺省 AES）。
func privProtoOf(name string) (gosnmp.SnmpV3PrivProtocol, error) {
	switch name {
	case "", "AES", "AES128":
		return gosnmp.AES, nil
	case "AES192":
		return gosnmp.AES192, nil
	case "AES256":
		return gosnmp.AES256, nil
	case "DES":
		return gosnmp.DES, nil
	default:
		return 0, fmt.Errorf("collector: unsupported privacy protocol %q", name)
	}
}

// Close 释放底层连接。
func (c *Client) Close() { _ = c.handler.Conn.Close() }

// ColumnEntry 是列式遍历中的一个单元格：完整 OID 除去列前缀的索引部分与取值。
type ColumnEntry struct {
	Index string         // 如 "2"；多级索引为 "1.2"
	Value any            // 解析后的数值（float64）或文本（string）
	Type  gosnmp.Asn1BER // 原始 PDU 类型，供计数器位宽判定
}

// WalkColumn 对列前缀做 GETBULK 遍历，返回按索引组织的单元格。
// 自适应策略：遍历失败且 MaxRepetitions > 5 时减半重试（最多两次），
// 应对老设备对大 PDU 的兼容问题。
func (c *Client) WalkColumn(prefix string) ([]ColumnEntry, error) {
	prefix = domain.NormalizeOID(prefix)
	maxRep := int(c.handler.MaxRepetitions)
	for attempt := 0; ; attempt++ {
		pdus, err := c.walkAll(prefix)
		if err == nil {
			return convertPdus(prefix, pdus), nil
		}
		if attempt >= 2 || maxRep <= 5 || !isRetryableBulkError(err) {
			return nil, err
		}
		maxRep /= 2
		c.handler.MaxRepetitions = uint32(maxRep)
	}
}

// isRetryableBulkError 判断批量遍历错误是否值得减半重试：
// 设备拒绝大 PDU（tooBig 类）或响应超时。
func isRetryableBulkError(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	return strings.Contains(msg, "too big") || strings.Contains(msg, "tooBig") ||
		strings.Contains(msg, "timeout") || strings.Contains(msg, "request timeout")
}

// WalkBrowse 对 root 子树做 GETBULK 遍历，返回原始行（F-14 Walk 浏览器）：
// 完整 OID（无前导点）、类型名与文本值。收满 limit 行即停止遍历，
// truncated 报告是否因达到上限提前结束。与 WalkColumn（面向采集编译的
// 列式遍历）不同，本方法不做值类型转换，保留调试视角的原始内容。
func (c *Client) WalkBrowse(root string, limit int) ([]proto.WalkRow, bool, error) {
	root = domain.NormalizeOID(root)
	var rows []proto.WalkRow
	truncated := false
	err := c.handler.BulkWalk(root, func(pdu gosnmp.SnmpPDU) error {
		rows = append(rows, proto.WalkRow{
			OID:   strings.TrimPrefix(pdu.Name, "."),
			Type:  pdu.Type.String(),
			Value: pduText(pdu),
		})
		if len(rows) >= limit {
			truncated = true
			return io.EOF // gosnmp 对回调错误终止遍历；io.EOF 视为正常停止
		}
		return nil
	})
	if err != nil && err != io.EOF {
		return nil, false, fmt.Errorf("collector: walk %s: %w", root, err)
	}
	return rows, truncated, nil
}

// pduText 将 PDU 值渲染为展示文本：数值类型保留原始位宽（Counter64 等不经过
// float64），文本类型输出 UTF-8 字符串，二进制内容输出 hex。
func pduText(pdu gosnmp.SnmpPDU) string {
	switch v := pdu.Value.(type) {
	case int:
		return strconv.Itoa(v)
	case uint:
		return strconv.FormatUint(uint64(v), 10)
	case uint32:
		return strconv.FormatUint(uint64(v), 10)
	case uint64:
		return strconv.FormatUint(v, 10)
	case string: // OID 类型值（sysObjectID 等）与 IPAddress 均解析为 string
		return v
	case []byte: // OctetString
		return octetStringText(v)
	case nil: // NoSuchObject / NoSuchInstance 等
		return ""
	default:
		return fmt.Sprintf("%v", v)
	}
}

// octetStringText 输出可读文本：含控制字符（除 \t \n \r）或非合法 UTF-8 的
// 内容改输 hex，避免调试页出现乱码。
func octetStringText(b []byte) string {
	if len(b) == 0 {
		return ""
	}
	for _, c := range b {
		if c < 0x20 && c != '\t' && c != '\n' && c != '\r' {
			return hex.EncodeToString(b)
		}
	}
	if !utf8.Valid(b) {
		return hex.EncodeToString(b)
	}
	return string(b)
}

// walkAll 遍历子树并过滤越界 OID（BulkWalk 可能越过列边界）。
func (c *Client) walkAll(prefix string) ([]gosnmp.SnmpPDU, error) {
	var out []gosnmp.SnmpPDU
	err := c.handler.BulkWalk(prefix, func(pdu gosnmp.SnmpPDU) error {
		if strings.HasPrefix(pdu.Name, prefix+".") {
			out = append(out, pdu)
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("collector: walk %s: %w", prefix, err)
	}
	return out, nil
}

// GetScalar 读取标量对象（自动补 ".0" 实例后缀）。
func (c *Client) GetScalar(oid string) (ColumnEntry, error) {
	full := domain.ScalarOID(oid)
	result, err := c.handler.Get([]string{full})
	if err != nil {
		return ColumnEntry{}, fmt.Errorf("collector: get %s: %w", full, err)
	}
	if len(result.Variables) == 0 || result.Variables[0].Type == gosnmp.NoSuchObject || result.Variables[0].Type == gosnmp.NoSuchInstance {
		return ColumnEntry{}, fmt.Errorf("collector: object %s not available", full)
	}
	pdu := result.Variables[0]
	if strings.HasPrefix(pdu.Name, full+".") {
		pdu.Name = pdu.Name[len(full)+1:]
	}
	entries := convertPdus("", []gosnmp.SnmpPDU{pdu})
	if len(entries) == 0 {
		return ColumnEntry{}, fmt.Errorf("collector: unsupported value type for %s", full)
	}
	return entries[0], nil
}

// convertPdus 将 PDU 列表转换为 ColumnEntry；不产出空值/不支持的类型。
func convertPdus(prefix string, pdus []gosnmp.SnmpPDU) []ColumnEntry {
	entries := make([]ColumnEntry, 0, len(pdus))
	for _, pdu := range pdus {
		index := indexSuffix(pdu.Name, prefix)
		value, ok := pduValue(pdu)
		if !ok {
			continue
		}
		entries = append(entries, ColumnEntry{Index: index, Value: value, Type: pdu.Type})
	}
	return entries
}

// indexSuffix 提取实例索引：完整 OID 除去列前缀与前导点。
func indexSuffix(fullOID, prefix string) string {
	if prefix != "" && strings.HasPrefix(fullOID, prefix+".") {
		fullOID = fullOID[len(prefix)+1:]
	}
	fullOID = strings.TrimPrefix(fullOID, ".")
	return fullOID
}

// pduValue 将 SNMP PDU 值转为 Go 值。数值型转 float64，文本型转 string。
func pduValue(pdu gosnmp.SnmpPDU) (any, bool) {
	switch pdu.Type {
	case gosnmp.Integer, gosnmp.Gauge32, gosnmp.Counter32, gosnmp.Counter64, gosnmp.Uinteger32:
		switch v := pdu.Value.(type) {
		case int:
			return float64(v), true
		case uint:
			return float64(v), true
		case uint32:
			return float64(v), true
		case uint64:
			return float64(v), true
		default:
			return nil, false
		}
	case gosnmp.TimeTicks:
		if v, ok := pdu.Value.(uint32); ok {
			return float64(v), true
		}
		return nil, false
	case gosnmp.OctetString:
		return string(pdu.Value.([]byte)), true
	case gosnmp.ObjectIdentifier: // OID 类型值（sysObjectID 等标量返回厂商企业 OID，gosnmp 解析为 string）
		if v, ok := pdu.Value.(string); ok {
			return v, true
		}
		return nil, false
	case gosnmp.IPAddress:
		return pdu.Value.(string), true
	default:
		return nil, false
	}
}

// CounterBits 从 PDU 类型推断计数器位宽（回绕检测用）。非计数器返回 0。
func (e ColumnEntry) CounterBits() int {
	switch e.Type {
	case gosnmp.Counter32:
		return 32
	case gosnmp.Counter64:
		return 64
	default:
		return 0
	}
}

// IsReachableError 判断错误是否属于网络不可达类（UDP 超时/连接失败）。
func IsReachableError(err error) bool {
	if err == nil {
		return false
	}
	if _, ok := err.(net.Error); ok {
		return true
	}
	msg := err.Error()
	return strings.Contains(msg, "timeout") || strings.Contains(msg, "connection refused") ||
		strings.Contains(msg, "unreachable") || strings.Contains(msg, "no route")
}

// QuoteInt 辅助：把索引字符串中的数字稳定化为十进制（M1 索引即整数）。
func QuoteInt(index string) string {
	if n, err := strconv.Atoi(index); err == nil {
		return strconv.Itoa(n)
	}
	return index
}
