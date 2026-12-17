// Package builtin 内置采集模板。模板以 embed 方式随二进制发布，
// hub 首次启动（或版本升级时按名称对齐）写入 templates 表。
package builtin

import "embed"

//go:embed *.yaml
var FS embed.FS
