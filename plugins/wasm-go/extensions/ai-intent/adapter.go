package main

// 意图识别所调用模型服务的协议类型
const (
	// ProtocolOpenAI OpenAI 兼容协议（默认）
	ProtocolOpenAI = "openai"
	// ProtocolSystemOne TypeSafe System One 协议
	ProtocolSystemOne = "systemone"
)

// IntentResult 统一承载不同协议解析出的意图识别结果
type IntentResult struct {
	// Category 识别到的意图类别
	Category string
	// Confidence 识别置信度（0-1），System One 协议提供，OpenAI 协议恒为 0
	Confidence float64
}

// LLMAdapter 抽象意图识别所调用模型服务的协议差异。
// 新增协议时实现该接口，并在 parseConfig 的 switch 中注册即可。
type LLMAdapter interface {
	// BuildRequest 根据用户问题构造协议请求体
	BuildRequest(c *PluginConfig, question string) ([]byte, error)
	// ParseResponse 从协议响应体中解析意图识别结果
	ParseResponse(c *PluginConfig, responseBody []byte) (*IntentResult, error)
}
