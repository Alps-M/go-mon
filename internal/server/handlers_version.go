package server

// handlers_version.go：构建版本信息端点（整改 F-7 前置——版本统一基建）。
// GET /api/version（需登录）：hub/agent 构建版本 + 构建时间 + Go 版本。
// 版本源 internal/version 由 Makefile/Dockerfile ldflags 统一注入，
// agent 经 hello.Version 上报后与 hub 同源比对，是后续自升级（F-7）的基础。
import (
	"net/http"
	"runtime"

	"go-mon/internal/version"
)

func (s *Server) handleVersion(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{
		"version":    version.Version,
		"build_time": version.BuildTime,
		"go":         runtime.Version(),
	})
}
