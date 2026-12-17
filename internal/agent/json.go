package agent

// hublink.go 的 JSON 辅助（独立小文件避免 agent.go 拥抱多余依赖说明）。
import (
	"encoding/json"
	"log"
)

// jsonUnmarshal 解析 JSON 载荷。
func jsonUnmarshal(data []byte, v any) error {
	return json.Unmarshal(data, v)
}

// mustJSON 序列化载荷。载荷字段均为基础类型，marshal 失败概率趋近于零；
// agent 进程无 recover 兜底，此处降级为日志 + 返回 nil（调用方据 nil 丢弃该消息），
// 而非 panic——避免单条异常载荷拖垮整个采集进程。
func mustJSON(v any) []byte {
	data, err := json.Marshal(v)
	if err != nil {
		log.Printf("[agent] marshal payload %T failed (message dropped): %v", v, err)
		return nil
	}
	return data
}
