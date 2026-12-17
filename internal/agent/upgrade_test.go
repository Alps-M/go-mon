package agent

import "testing"

// TestValidateBinary 校验下载内容的 ELF magic 防呆（F-8）：空体与非 ELF 内容
// （反代 200+HTML 错误页）必须拒绝，防错误体落盘替换真实二进制。
func TestValidateBinary(t *testing.T) {
	elf := append([]byte{0x7f, 'E', 'L', 'F'}, make([]byte, 64)...)
	cases := []struct {
		name    string
		data    []byte
		wantErr bool
	}{
		{"合法 ELF", elf, false},
		{"空内容", nil, true},
		{"HTML 错误页", []byte("<html><body>502 Bad Gateway</body></html>"), true},
		{"ELF magic 但过短", []byte{0x7f, 'E', 'L'}, true},
		{"纯文本", []byte("hello world"), true},
	}
	for _, tc := range cases {
		err := validateBinary(tc.data)
		if (err != nil) != tc.wantErr {
			t.Errorf("%s: validateBinary 期望错误=%v 实际=%v", tc.name, tc.wantErr, err)
		}
	}
}
