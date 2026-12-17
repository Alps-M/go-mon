package server

// handlers_paging.go：列表接口分页（整改 C-4）。
// ?page=N&page_size=M（1 基页码）：截取对应窗口，响应头 X-Total-Count/X-Page/
// X-Page-Size 携带分页元数据；未传 page 时保持全量返回（既有前端零改动兼容）。
// page_size 上限 500，防一次性拉爆；前端列表 UI 后续按需接入。
import (
	"net/http"
	"strconv"
)

const maxPageSize = 500

// applyPageSlice 泛型截取：返回窗口切片与全量条数（未传 page 时原样返回）。
func applyPageSlice[T any](r *http.Request, items []T) ([]T, int) {
	total := len(items)
	q := r.URL.Query()
	if q.Get("page") == "" {
		return items, total
	}
	page, err1 := strconv.Atoi(q.Get("page"))
	size, err2 := strconv.Atoi(q.Get("page_size"))
	if err1 != nil || err2 != nil || page < 1 || size < 1 {
		return items, total // 参数非法：退回全量，不报错（宽容策略）
	}
	if size > maxPageSize {
		size = maxPageSize
	}
	start := (page - 1) * size
	if start >= total {
		return []T{}, total
	}
	end := start + size
	if end > total {
		end = total
	}
	return items[start:end], total
}

// setPageHeaders 写分页响应头（仅在分页请求时）。
func setPageHeaders(w http.ResponseWriter, r *http.Request, total int) {
	q := r.URL.Query()
	if q.Get("page") == "" {
		return
	}
	w.Header().Set("X-Total-Count", strconv.Itoa(total))
	w.Header().Set("X-Page", q.Get("page"))
	w.Header().Set("X-Page-Size", q.Get("page_size"))
}
