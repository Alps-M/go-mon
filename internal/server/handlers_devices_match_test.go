package server

// matchTemplatesBySysObjectID 单测：sysObjectID 前缀自动挂载匹配（Zabbix LLD 式）。
//
// 语义：创建设备未手动选模板且非 host 设备时，按模板 YAML 声明的
// sysobjectid_match 前缀匹配；命中的模板全部返回（多挂组合语义），
// 无匹配字段 / 解析失败 / host 模板跳过，空 sysObjectID 不匹配。
// 前缀支持 {$宏} 引用：全局宏 + 模板宏合并展开（模板宏覆盖全局同名宏），
// 未知宏保持字面量不命中（引用未定义宏 → 不挂载）。
import (
	"testing"

	"go-mon/internal/domain"
)

func TestMatchTemplatesBySysObjectID(t *testing.T) {
	huawei := domain.Template{ID: 1, Yaml: "template: 华为接口模板\nname: ''\nsysobjectid_match: ['.1.3.6.1.4.1.2011']\n"}
	ruijieSys := domain.Template{ID: 2, Yaml: "template: ruijie-owrt-system\nname: 系统与主机资源\nsysobjectid_match: ['{$RUIJIE_ENTERPRISE_OID}']\n"}
	ruijieIf := domain.Template{ID: 3, Yaml: "template: ruijie-owrt-interfaces\nname: 接口监控\nsysobjectid_match: ['{$RUIJIE_ENTERPRISE_OID}']\n"}
	noMatch := domain.Template{ID: 4, Yaml: "template: if-table\nname: 通用接口\n"}
	hostTpl := domain.Template{ID: 5, Kind: "host", Yaml: "template: host-monitor\nkind: host\nsysobjectid_match: ['{$HUAWEI_ENTERPRISE_OID}']\n"}
	broken := domain.Template{ID: 6, Yaml: ":::: not a valid yaml"}
	// 全局宏引用（内置厂商企业 OID 宏）
	h3cGlobal := domain.Template{ID: 7, Yaml: "template: H3C接口模板\nname: ''\nsysobjectid_match: ['{$H3C_ENTERPRISE_OID}']\n"}
	// 仅模板级宏提供值（全局宏缺失也可命中）
	h3cTplMacro := domain.Template{ID: 8, Yaml: "template: H3C定制\nmacros:\n  H3C_ENTERPRISE_OID: '.1.3.6.1.4.1.25506'\nsysobjectid_match: ['{$H3C_ENTERPRISE_OID}']\n"}
	// 模板宏覆盖全局同名宏：全局正值、模板错值覆盖 → 不命中（证明模板宏优先）
	h3cOverride := domain.Template{ID: 9, Yaml: "template: H3C覆盖\nmacros:\n  H3C_ENTERPRISE_OID: '.1.3.6.1.4.1.25000'\nsysobjectid_match: ['{$H3C_ENTERPRISE_OID}']\n"}
	// 未知宏：展开保持字面量 → 不命中
	unknownMacro := domain.Template{ID: 10, Yaml: "template: 未知宏\nsysobjectid_match: ['{$NOT_DEFINED_OID}']\n"}

	// 内置全局宏（对齐 storage.builtinMacros 厂商企业 OID 段）
	builtin := map[string]string{
		"HUAWEI_ENTERPRISE_OID": ".1.3.6.1.4.1.2011",
		"H3C_ENTERPRISE_OID":    ".1.3.6.1.4.1.25506",
		"RUIJIE_ENTERPRISE_OID": ".1.3.6.1.4.1.4881",
	}

	tests := []struct {
		name        string
		templates   []domain.Template
		sysObjectID string
		want        []int64
	}{
		{"命中华为前缀", []domain.Template{huawei, noMatch}, ".1.3.6.1.4.1.2011.6.1", []int64{1}},
		{"锐捷前缀组合挂载（全局宏展开）", []domain.Template{huawei, ruijieSys, ruijieIf}, ".1.3.6.1.4.1.4881.5.1", []int64{2, 3}},
		{"全局宏引用命中 H3C", []domain.Template{h3cGlobal}, ".1.3.6.1.4.1.25506.1", []int64{7}},
		{"仅模板宏提供值命中", []domain.Template{h3cTplMacro}, ".1.3.6.1.4.1.25506.1", []int64{8}},
		{"模板宏覆盖全局宏（错值覆盖不命中）", []domain.Template{h3cOverride}, ".1.3.6.1.4.1.25506.1", nil},
		{"未知宏保持字面量不命中", []domain.Template{unknownMacro}, ".1.3.6.1.4.1.25506.1", nil},
		{"无匹配字段模板跳过", []domain.Template{noMatch}, ".1.3.6.1.4.1.2011.1", nil},
		{"前缀不命中", []domain.Template{huawei}, ".1.3.6.1.4.1.25506.1", nil},
		{"host 模板跳过", []domain.Template{hostTpl}, ".1.3.6.1.4.1.2011.6.1", nil},
		{"YAML 解析失败跳过", []domain.Template{broken, huawei}, ".1.3.6.1.4.1.2011.6.1", []int64{1}},
		{"空 sysObjectID 不匹配", []domain.Template{huawei, ruijieSys}, "", nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := matchTemplatesBySysObjectID(tt.templates, tt.sysObjectID, builtin)
			if len(got) != len(tt.want) {
				t.Fatalf("got %v, want %v", got, tt.want)
			}
			for i := range got {
				if got[i] != tt.want[i] {
					t.Fatalf("got %v, want %v", got, tt.want)
				}
			}
		})
	}
}
