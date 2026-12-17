package pipeline

import (
	"strings"
	"sync"
)

// Registry 按 series 缓存步骤链。counter 处理需要跨采样点的状态，
// 因此链必须在同一 series 的多次采集间复用；Registry 保证并发安全。
type Registry struct {
	mu     sync.Mutex
	chains map[string]*Chain
}

// NewRegistry 创建空缓存。
func NewRegistry() *Registry {
	return &Registry{chains: map[string]*Chain{}}
}

// Get 返回 series 对应的链，不存在时用 build 构造并缓存。
func (r *Registry) Get(seriesKey string, build func() (*Chain, error)) (*Chain, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if c, ok := r.chains[seriesKey]; ok {
		return c, nil
	}
	c, err := build()
	if err != nil {
		return nil, err
	}
	r.chains[seriesKey] = c
	return c, nil
}

// Drop 移除 series 的缓存链（实例消失、模板变更时调用）。
func (r *Registry) Drop(seriesKeys ...string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, k := range seriesKeys {
		delete(r.chains, k)
	}
}

// DropPrefix 移除指定前缀的所有缓存链（设备重建/移除时清理其全部 series 状态，
// 防止增量重载后复用旧的处理链配置）。
func (r *Registry) DropPrefix(prefix string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for k := range r.chains {
		if strings.HasPrefix(k, prefix) {
			delete(r.chains, k)
		}
	}
}
