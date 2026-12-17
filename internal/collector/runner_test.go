package collector

import (
	"testing"

	"go-mon/internal/domain"
)

// TestFormatMac 验证 OctetString 原始字节 → 冒号分隔 MAC 的转换语义。
func TestFormatMac(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{"标准 6 字节", string([]byte{0x1A, 0xAE, 0xEE, 0xFB, 0x3B, 0xA6}), "1A:AE:EE:FB:3B:A6"},
		{"全零字节", string([]byte{0, 0, 0, 0, 0, 0}), "00:00:00:00:00:00"},
		{"已是格式化文本（17 字符）", "1A:AE:EE:FB:3B:A6", "1A:AE:EE:FB:3B:A6"},
		{"非 6 字节原样", string([]byte{1, 2, 3, 4}), string([]byte{1, 2, 3, 4})},
		{"空串", "", ""},
		{"6 字符全可打印文本保持原样", "7F-AP3", "7F-AP3"},
		{"含高位字节的 6 字节转换", string([]byte{0x24, 0xFB, 0x65, 0x59, 0x82, 0xCE}), "24:FB:65:59:82:CE"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := formatMac(c.in); got != c.want {
				t.Fatalf("formatMac(%q) = %q, want %q", c.in, got, c.want)
			}
		})
	}
}

// TestFormatMacIdempotent 已格式化文本再次执行不变（重复应用安全）。
func TestFormatMacIdempotent(t *testing.T) {
	once := formatMac(string([]byte{0x24, 0xFB, 0x65, 0x59, 0x82, 0xCE}))
	if twice := formatMac(once); twice != once {
		t.Fatalf("formatMac not idempotent: %q → %q", once, twice)
	}
}

// TestApplyDiscoverySteps 验证发现列预处理：旧式 Processing 兼容、
// Transforms 引用分发（内置/自定义/未知）、执行顺序。
func TestApplyDiscoverySteps(t *testing.T) {
	raw := string([]byte{0x46, 0x53, 0x0F, 0x71, 0x02, 0xD2})

	// 无处理 → 原样
	if got := applyDiscoverySteps(raw, domain.DiscoveryDef{}, nil); got != raw {
		t.Fatalf("no steps: got %q, want raw", got)
	}
	// 旧式 Processing mac 步骤（存量模板兼容）仍生效
	if got := applyDiscoverySteps(raw, domain.DiscoveryDef{Processing: []domain.ProcessingStep{{Mac: &struct{}{}}}}, nil); got != "46:53:0F:71:02:D2" {
		t.Fatalf("legacy processing: got %q", got)
	}
	// Transforms 引用内置 mac
	if got := applyDiscoverySteps(raw, domain.DiscoveryDef{Transforms: []string{"mac"}}, nil); got != "46:53:0F:71:02:D2" {
		t.Fatalf("builtin transform: got %q", got)
	}
	// 未知引用跳过（编译期已校验，运行期兜底）
	if got := applyDiscoverySteps(raw, domain.DiscoveryDef{Transforms: []string{"nope"}}, nil); got != raw {
		t.Fatalf("unknown transform: got %q, want raw", got)
	}
	// 自定义定义覆盖内置同名：用名为 mac 的自定义项执行 mac（行为一致）+ 验证优先命中
	custom := []domain.TransformDef{{Name: "mac", Kind: "mac"}}
	if got := applyDiscoverySteps(raw, domain.DiscoveryDef{Transforms: []string{"mac"}}, custom); got != "46:53:0F:71:02:D2" {
		t.Fatalf("custom override: got %q", got)
	}
	// 空引用数组 → 原样
	if got := applyDiscoverySteps(raw, domain.DiscoveryDef{Transforms: []string{}}, nil); got != raw {
		t.Fatalf("empty refs: got %q, want raw", got)
	}
}

// TestApplyTransformKinds 验证各预处理种类的变换语义与参数回退。
func TestApplyTransformKinds(t *testing.T) {
	cases := []struct {
		name string
		in   string
		t    domain.TransformDef
		want string
	}{
		{"trim 默认空白", "  7F-AP3\t ", domain.TransformDef{Kind: "trim"}, "7F-AP3"},
		{"trim 自定义字符集", "xxAPxx", domain.TransformDef{Kind: "trim", Params: map[string]string{"chars": "x"}}, "AP"},
		{"lower", "GigabitEthernet1/0/1", domain.TransformDef{Kind: "lower"}, "gigabitethernet1/0/1"},
		{"upper", "ge1/0/1", domain.TransformDef{Kind: "upper"}, "GE1/0/1"},
		{"replace 全部替换", "GigabitEthernet1/0/1, GigabitEthernet1/0/2", domain.TransformDef{Kind: "replace", Params: map[string]string{"pattern": "GigabitEthernet", "replacement": "GE"}}, "GE1/0/1, GE1/0/2"},
		{"replace 删除（空 replacement）", "7F-AP3 (offline)", domain.TransformDef{Kind: "replace", Params: map[string]string{"pattern": ` \(\w+\)$`}}, "7F-AP3"},
		{"replace 缺 pattern 保留原值", "abc", domain.TransformDef{Kind: "replace"}, "abc"},
		{"replace pattern 非法保留原值", "abc", domain.TransformDef{Kind: "replace", Params: map[string]string{"pattern": "([bad"}}, "abc"},
		{"extract 取捕获组", "VLAN 100", domain.TransformDef{Kind: "extract", Params: map[string]string{"pattern": `VLAN (\d+)`}}, "100"},
		{"extract 无捕获组取整体", "VLAN100", domain.TransformDef{Kind: "extract", Params: map[string]string{"pattern": `\d+`}}, "100"},
		{"extract 不匹配保留原值", "trunk", domain.TransformDef{Kind: "extract", Params: map[string]string{"pattern": `VLAN (\d+)`}}, "trunk"},
		{"mac_text 纯 hex 文本", "72a6f1958b34", domain.TransformDef{Kind: "mac_text"}, "72:a6:f1:95:8b:34"},
		{"mac_text 大写 hex 转小写", "72A6F1958B34", domain.TransformDef{Kind: "mac_text"}, "72:a6:f1:95:8b:34"},
		{"mac_text 连字符格式归一化", "72-A6-F1-95-8B-34", domain.TransformDef{Kind: "mac_text"}, "72:a6:f1:95:8b:34"},
		{"mac_text Cisco 点分格式", "72a6.f195.8b34", domain.TransformDef{Kind: "mac_text"}, "72:a6:f1:95:8b:34"},
		{"mac_text 已冒号格式幂等", "72:A6:F1:95:8B:34", domain.TransformDef{Kind: "mac_text"}, "72:a6:f1:95:8b:34"},
		{"mac_text 含空白容忍", " 72a6 f195 8b34 ", domain.TransformDef{Kind: "mac_text"}, "72:a6:f1:95:8b:34"},
		{"mac_text 非 hex 文本原样", "7F-AP3", domain.TransformDef{Kind: "mac_text"}, "7F-AP3"},
		{"mac_text 长度不符原样", "72a6f1958b", domain.TransformDef{Kind: "mac_text"}, "72a6f1958b"},
		{"mac_text 空值原样", "", domain.TransformDef{Kind: "mac_text"}, ""},
		{"未知 kind 保留原值", "abc", domain.TransformDef{Kind: "nope"}, "abc"},
	}
	for _, c := range cases {
		if got := applyTransform(c.in, c.t); got != c.want {
			t.Errorf("%s: applyTransform(%q, kind=%s) = %q, want %q", c.name, c.in, c.t.Kind, got, c.want)
		}
	}
}

// TestValidateTransformDef 校验保存期 kind/params 拦截。
func TestValidateTransformDef(t *testing.T) {
	if err := domain.ValidateTransformDef("t", domain.TransformDef{Kind: "mac"}); err != nil {
		t.Fatalf("mac should pass: %v", err)
	}
	if err := domain.ValidateTransformDef("t", domain.TransformDef{Kind: "replace", Params: map[string]string{"pattern": "^x"}}); err != nil {
		t.Fatalf("replace with pattern should pass: %v", err)
	}
	if err := domain.ValidateTransformDef("t", domain.TransformDef{Kind: "replace"}); err == nil {
		t.Fatal("replace without pattern should fail")
	}
	if err := domain.ValidateTransformDef("t", domain.TransformDef{Kind: "extract", Params: map[string]string{"pattern": "([bad"}}); err == nil {
		t.Fatal("extract with invalid pattern should fail")
	}
	if err := domain.ValidateTransformDef("t", domain.TransformDef{Kind: "nope"}); err == nil {
		t.Fatal("unknown kind should fail")
	}
}
