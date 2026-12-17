// 发现列预处理模板注册表（前端展示层）：
// 内置模板与后端 domain.BuiltinTransforms 保持对应；自定义模板来自模板
// 顶层 transforms 定义，由编辑页传入。新增预处理种类时在此同步展示信息。
export const BUILTIN_TRANSFORMS = [
  {
    name: 'mac',
    kind: 'mac',
    label: 'MAC 格式化',
    builtin: true,
    desc: 'OctetString 二进制字节（MAC 地址、物理地址列）→ XX:XX:XX:XX:XX:XX；已是文本的值自动跳过',
  },
  {
    name: 'mac_text',
    kind: 'mac_text',
    label: 'MAC 文本归一化',
    builtin: true,
    desc: '十六进制文本 → 小写冒号格式（72a6f1958b34 / 72-A6-F1-95-8B-34 / 72a6.f195.8b34 均可）；非 12 位十六进制文本原样保留',
  },
]
