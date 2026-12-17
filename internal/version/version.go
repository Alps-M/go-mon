// Package version：项目统一版本源（整改 F-7 前置——版本统一基建）。
//
// hub 与 agent 二进制共享本包：构建时由 Makefile/Dockerfile 通过 ldflags
// 注入同一 VERSION（git tag 描述）与 BUILD_TIME，保证两个二进制版本一致、
// 且与 agent 分发版本（hub 内嵌 dist/agent 同批构建）天然对齐。
//
// 开发直跑（go run / go build 不带 ldflags）时 Version="dev"。
// 查询端点：GET /api/version（需登录，防匿名版本探测）。
package version

var (
	// Version 版本号：构建时注入（git describe --tags --always 输出，
	// 如 v0.4.0 或 v0.4.0-3-g1a2b3c4）；dev 表示未注入的开发构建。
	Version = "dev"
	// BuildTime UTC 构建时间（RFC3339），每次打包自动更新。
	BuildTime = ""
)
