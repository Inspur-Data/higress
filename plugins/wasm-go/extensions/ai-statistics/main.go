package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/higress-group/proxy-wasm-go-sdk/proxywasm"
	"github.com/higress-group/proxy-wasm-go-sdk/proxywasm/types"
	"github.com/higress-group/wasm-go/pkg/log"
	"github.com/higress-group/wasm-go/pkg/tokenusage"
	"github.com/higress-group/wasm-go/pkg/wrapper"
	"github.com/tidwall/gjson"
)

const (
	// Envoy log levels
	LogLevelTrace = iota
	LogLevelDebug
	LogLevelInfo
	LogLevelWarn
	LogLevelError
	LogLevelCritical
)

func main() {}

func init() {
	fmt.Print("ai-statistics start")
	wrapper.SetCtx(
		"ai-statistics",
		wrapper.ParseConfig(parseConfig),
		wrapper.ProcessRequestHeaders(onHttpRequestHeaders),
		wrapper.ProcessRequestBody(onHttpRequestBody),
		wrapper.ProcessResponseHeaders(onHttpResponseHeaders),
		wrapper.ProcessStreamingResponseBody(onHttpStreamingBody),
		wrapper.ProcessResponseBody(onHttpResponseBody),
		wrapper.WithRebuildMaxMemBytes[AIStatisticsConfig](vmRebuildMaxMemBytes),
	)
}

const (
	defaultMaxBodyBytes uint32 = 100 * 1024 * 1024
	// VM 仅在达到内存阈值时重建，不再按请求次数重建。
	vmRebuildMaxMemBytes = 200 * 1024 * 1024
	// 请求体缓冲上限不能超过 VM 重建内存阈值。
	maxRequestBodyBytesCeiling = vmRebuildMaxMemBytes
	ctxKeySseFramer            = "sseFramer"
	// Context consts
	StatisticsRequestStartTime = "ai-statistics-request-start-time"
	StatisticsFirstTokenTime   = "ai-statistics-first-token-time"
	CtxGeneralAtrribute        = "attributes"
	CtxLogAtrribute            = "logAttributes"
	CtxStreamingBodyBuffer     = "streamingBodyBuffer"
	CtxStreamingReasoning      = "streamingReasoning"
	CtxStreamingToolCallsData  = "streamingToolCallsData"
	CtxStreamingFuncCallData   = "streamingFuncCallData"
	RouteName                  = "route"
	ClusterName                = "cluster"
	APIName                    = "api"
	// LogicalRouteName 是 ai-statistics 缓存的路由名，以原始字符串写入
	// wasm.logical_route_name，供本地响应等 %ROUTE_NAME% 不可用的场景记录日志。
	LogicalRouteName           = "logical_route_name"
	ConsumerKey                = "x-mse-consumer"
	CtxConsumerValue           = "ai_statistics_consumer_value"
	RequestPath                = "request_path"
	SkipProcessing             = "skip_processing"

	// Session ID related
	SessionID = "session_id"

	// AI API Paths
	PathOpenAIChatCompletions       = "/v1/chat/completions"
	PathOpenAICompletions           = "/v1/completions"
	PathOpenAIEmbeddings            = "/v1/embeddings"
	PathOpenAIModels                = "/v1/models"
	PathGeminiGenerateContent       = "/generateContent"
	PathGeminiStreamGenerateContent = "/streamGenerateContent"

	// Source Type
	FixedValue            = "fixed_value"
	RequestHeader         = "request_header"
	RequestBody           = "request_body"
	ResponseHeader        = "response_header"
	ResponseStreamingBody = "response_streaming_body"
	ResponseBody          = "response_body"
	SourceIP              = "source_ip"

	// Inner metric & log attributes
	LLMFirstTokenDuration  = "llm_first_token_duration"
	LLMServiceDuration     = "llm_service_duration"
	LLMDurationCount       = "llm_duration_count"
	LLMStreamDurationCount = "llm_stream_duration_count"
	ResponseType           = "response_type"
	ChatID                 = "chat_id"
	ChatRound              = "chat_round"
	LLMFailureCount        = "llm_failure_count"

	// Inner span attributes
	ArmsSpanKind     = "gen_ai.span.kind"
	ArmsModelName    = "gen_ai.model_name"
	ArmsRequestModel = "gen_ai.request.model"
	ArmsInputToken   = "gen_ai.usage.input_tokens"
	ArmsOutputToken  = "gen_ai.usage.output_tokens"
	ArmsTotalToken   = "gen_ai.usage.total_tokens"

	// Extract Rule
	RuleFirst   = "first"
	RuleReplace = "replace"
	RuleAppend  = "append"

	// Built-in attributes
	BuiltinQuestionKey = "question"
	BuiltinAnswerKey   = "answer"
	// 独立 access log 字段别名。配置这两个 key 时，question/answer 不再写入 ai_log，
	// 但其余内置属性仍按默认配置写入 ai_log。
	SeparateQuestionKey       = "ai-question"
	SeparateAnswerKey         = "ai-answer"
	BuiltinToolCallsKey       = "tool_calls"
	BuiltinReasoningKey       = "reasoning"
	BuiltinFunctionCallKey    = "function_call"
	BuiltinSystemKey          = "system"
	BuiltinReasoningTokens    = "reasoning_tokens"
	BuiltinCachedTokens       = "cached_tokens"
	BuiltinInputTokenDetails  = "input_token_details"
	BuiltinOutputTokenDetails = "output_token_details"

	// Built-in attribute paths
	QuestionPathOpenAI = "messages.@reverse.0.content"
	QuestionPathClaude = "messages.@reverse.0.content"

	SystemPathClaude = "system"

	AnswerPathOpenAINonStreaming = "choices.0.message.content"
	AnswerPathClaudeNonStreaming = "content.0.text"

	AnswerPathOpenAIStreaming = "choices.0.delta.content"
	AnswerPathClaudeStreaming = "delta.text"

	// 完整 message 路径，用于工具调用场景提取 content + tool_calls + reasoning
	AnswerPathOpenAIMessage      = "choices.0.message"
	AnswerPathOpenAIMessageRole  = "choices.0.message.role"
	AnswerPathOpenAIMessageDelta = "choices.0.delta"

	ToolCallsPathNonStreaming = "choices.0.message.tool_calls"
	ToolCallsPathStreaming    = "choices.0.delta.tool_calls"

	ClaudeEventType         = "type"
	ClaudeContentBlockType  = "content_block.type"
	ClaudeContentBlockID    = "content_block.id"
	ClaudeContentBlockName  = "content_block.name"
	ClaudeContentBlockInput = "content_block.input"
	ClaudeDeltaPartialJSON  = "delta.partial_json"
	ClaudeIndex             = "index"

	ReasoningPathNonStreaming    = "choices.0.message.reasoning"
	ReasoningPathNonStreamingAlt = "choices.0.message.reasoning_content"
	ReasoningPathStreaming       = "choices.0.delta.reasoning"
	ReasoningPathStreamingAlt    = "choices.0.delta.reasoning_content"

	FunctionCallPathNonStreaming  = "choices.0.message.function_call"
	FunctionCallPathStreamingName = "choices.0.delta.function_call.name"
	FunctionCallPathStreamingArgs = "choices.0.delta.function_call.arguments"

	CtxStreamingToolCallsBuffer = "streamingToolCallsBuffer"

	CtxAILogOutput           = "ai_log_already_output"
	CtxRequestStartTimeSaved = "ai_statistics_request_start_time_saved"

	ResponseStatusCode          = "ai_statistics_response_status_code"
	CtxFailureCodeDetails       = "ai_statistics_failure_code_details"
	CtxUpstreamTransportFailure = "ai_statistics_upstream_transport_failure"
	CtxBackendUpstreamAddress   = "ai_statistics_backend_upstream_address"
	CtxFailureReason            = "ai_statistics_failure_reason"
	CtxIsFallbackRoute          = "ai_statistics_is_fallback_route"

	// Embedding & Rerank paths
	QuestionPathEmbedding = "input"
	QuestionPathRerank    = "query"
	RerankDocumentsPath   = "documents"

	AnswerPathEmbeddingData = "data"
	AnswerPathRerank        = "results"
)

func getDefaultAttributes() []Attribute {
	return []Attribute{
		{
			Key:         "messages",
			ValueSource: RequestBody,
			Value:       "messages",
			ApplyToLog:  true,
		},
		{
			Key:        BuiltinQuestionKey,
			ApplyToLog: true,
		},
		{
			Key:        BuiltinSystemKey,
			ApplyToLog: true,
		},
		{
			Key:        BuiltinAnswerKey,
			ApplyToLog: true,
			Rule:       RuleAppend,
		},
		{
			Key:        BuiltinReasoningKey,
			ApplyToLog: true,
			Rule:       RuleAppend,
		},
		{
			Key:        BuiltinToolCallsKey,
			ApplyToLog: true,
		},
		{
			Key:        BuiltinFunctionCallKey,
			ApplyToLog: true,
			Rule:       RuleAppend,
		},
		{
			Key:        BuiltinReasoningTokens,
			ApplyToLog: true,
		},
		{
			Key:        BuiltinCachedTokens,
			ApplyToLog: true,
		},
		{
			Key:        BuiltinInputTokenDetails,
			ApplyToLog: true,
		},
		{
			Key:        BuiltinOutputTokenDetails,
			ApplyToLog: true,
		},
	}
}

func getDefaultResponseAttributes() []Attribute {
	return []Attribute{
		{
			Key:        BuiltinReasoningTokens,
			ApplyToLog: true,
		},
		{
			Key:        BuiltinCachedTokens,
			ApplyToLog: true,
		},
		{
			Key:        BuiltinInputTokenDetails,
			ApplyToLog: true,
		},
		{
			Key:        BuiltinOutputTokenDetails,
			ApplyToLog: true,
		},
	}
}

var defaultSessionHeaders = []string{
	"x-openclaw-session-key",
	"x-clawdbot-session-key",
	"x-moltbot-session-key",
	"x-agent-session",
}

func extractSessionId(customHeader string) string {
	if customHeader != "" {
		if sessionId, _ := proxywasm.GetHttpRequestHeader(customHeader); sessionId != "" {
			return sessionId
		}
	}
	for _, header := range defaultSessionHeaders {
		if sessionId, _ := proxywasm.GetHttpRequestHeader(header); sessionId != "" {
			return sessionId
		}
	}
	return ""
}

type ToolCall struct {
	Index    int              `json:"index,omitempty"`
	ID       string           `json:"id,omitempty"`
	Type     string           `json:"type,omitempty"`
	Function ToolCallFunction `json:"function,omitempty"`
}

type ToolCallFunction struct {
	Name      string `json:"name,omitempty"`
	Arguments string `json:"arguments,omitempty"`
}

type StreamingToolCallsBuffer struct {
	ToolCalls       map[int]*ToolCall
	InToolBlock     map[int]bool
	ArgumentsBuffer map[int]string
}

func extractStreamingToolCalls(data []byte, buffer *StreamingToolCallsBuffer) *StreamingToolCallsBuffer {
	if buffer == nil {
		buffer = &StreamingToolCallsBuffer{
			ToolCalls:       make(map[int]*ToolCall),
			InToolBlock:     make(map[int]bool),
			ArgumentsBuffer: make(map[int]string),
		}
	}

	chunks := bytes.Split(bytes.TrimSpace(wrapper.UnifySSEChunk(data)), []byte("\n\n"))
	for _, chunk := range chunks {
		toolCallsResult := gjson.GetBytes(chunk, ToolCallsPathStreaming)
		if !toolCallsResult.Exists() || !toolCallsResult.IsArray() {
			continue
		}

		for _, tcResult := range toolCallsResult.Array() {
			index := int(tcResult.Get("index").Int())

			tc, exists := buffer.ToolCalls[index]
			if !exists {
				tc = &ToolCall{Index: index}
				buffer.ToolCalls[index] = tc
			}

			if id := tcResult.Get("id").String(); id != "" {
				tc.ID = id
			}
			if tcType := tcResult.Get("type").String(); tcType != "" {
				tc.Type = tcType
			}
			if funcName := tcResult.Get("function.name").String(); funcName != "" {
				tc.Function.Name = funcName
			}
			if args := tcResult.Get("function.arguments").String(); args != "" {
				tc.Function.Arguments += args
			}
		}
	}

	return buffer
}

func extractClaudeStreamingToolCalls(data []byte, buffer *StreamingToolCallsBuffer) *StreamingToolCallsBuffer {
	if buffer == nil {
		buffer = &StreamingToolCallsBuffer{
			ToolCalls:       make(map[int]*ToolCall),
			InToolBlock:     make(map[int]bool),
			ArgumentsBuffer: make(map[int]string),
		}
	}

	chunks := bytes.Split(bytes.TrimSpace(wrapper.UnifySSEChunk(data)), []byte("\n\n"))
	for _, chunk := range chunks {
		eventType := gjson.GetBytes(chunk, ClaudeEventType)
		if !eventType.Exists() {
			continue
		}

		switch eventType.String() {
		case "content_block_start":
			contentBlockType := gjson.GetBytes(chunk, ClaudeContentBlockType)
			if contentBlockType.Exists() && contentBlockType.String() == "tool_use" {
				index := int(gjson.GetBytes(chunk, ClaudeIndex).Int())

				tc := &ToolCall{Index: index}

				if id := gjson.GetBytes(chunk, ClaudeContentBlockID).String(); id != "" {
					tc.ID = id
				}
				if name := gjson.GetBytes(chunk, ClaudeContentBlockName).String(); name != "" {
					tc.Function.Name = name
				}
				tc.Type = "tool_use"

				buffer.ToolCalls[index] = tc
				buffer.InToolBlock[index] = true
				buffer.ArgumentsBuffer[index] = ""

				if input := gjson.GetBytes(chunk, ClaudeContentBlockInput); input.Exists() {
					if inputMap, ok := input.Value().(map[string]interface{}); ok && len(inputMap) > 0 {
						// content_block_start 通常携带空 input:{}，真正的参数由后续
						// input_json_delta 分片发送。空对象不能写入参数缓存，否则会
						// 拼成 {}{"key":"value"} 这样的无效 JSON。
						if jsonBytes, err := json.Marshal(inputMap); err == nil {
							buffer.ArgumentsBuffer[index] = string(jsonBytes)
						}
					}
				}
			}

		case "content_block_delta":
			index := int(gjson.GetBytes(chunk, ClaudeIndex).Int())
			if buffer.InToolBlock[index] {
				partialJSON := gjson.GetBytes(chunk, ClaudeDeltaPartialJSON)
				if partialJSON.Exists() {
					buffer.ArgumentsBuffer[index] += partialJSON.String()
				}
			}

		case "content_block_stop":
			index := int(gjson.GetBytes(chunk, ClaudeIndex).Int())
			if buffer.InToolBlock[index] {
				buffer.InToolBlock[index] = false

				if tc, exists := buffer.ToolCalls[index]; exists {
					arguments := buffer.ArgumentsBuffer[index]
					if arguments == "" {
						arguments = "{}"
					}
					tc.Function.Arguments = arguments
				}
			}
		}
	}

	return buffer
}

// getToolCallsFromBuffer converts the buffer to a sorted slice of tool calls
func getToolCallsFromBuffer(buffer *StreamingToolCallsBuffer) []ToolCall {
	if buffer == nil || len(buffer.ToolCalls) == 0 {
		return nil
	}

	if len(buffer.ToolCalls) == 1 {
		for index, tc := range buffer.ToolCalls {
			if index >= 0 {
				return []ToolCall{*tc}
			}
		}
		return []ToolCall{}
	}

	result := make([]ToolCall, 0, len(buffer.ToolCalls))
	// Probe only the entry count, never the maximum index. Contiguous indexes
	// need no sorting or extra allocation.
	for index := 0; index < len(buffer.ToolCalls); index++ {
		tc, exists := buffer.ToolCalls[index]
		if !exists {
			break
		}
		result = append(result, *tc)
	}
	if len(result) == len(buffer.ToolCalls) {
		return result
	}
	result = result[:0]
	indexes := make([]int, 0, len(buffer.ToolCalls))
	for index := range buffer.ToolCalls {
		if index >= 0 {
			indexes = append(indexes, index)
		}
	}
	slices.Sort(indexes)
	for _, index := range indexes {
		result = append(result, *buffer.ToolCalls[index])
	}
	return result
}

type AILogRecord struct {
	Timestamp              string                 `json:"@timestamp"`
	RequestID              string                 `json:"request_id,omitempty"`
	RequestSuccess         bool                   `json:"request_success"`
	StatusCode             int                    `json:"status_code"`
	Route                  string                 `json:"route"`
	Cluster                string                 `json:"cluster"`
	Model                  string                 `json:"model"`
	Consumer               string                 `json:"consumer"`
	SourceIP               string                 `json:"source_ip"`
	SessionID              string                 `json:"session_id,omitempty"`
	ResponseType           string                 `json:"response_type,omitempty"`
	LLMServiceDuration     int64                  `json:"llm_service_duration,omitempty"`
	LLMFirstTokenDuration  int64                  `json:"llm_first_token_duration,omitempty"`
	RequestMethod          string                 `json:"request_method,omitempty"`
	RequestPath            string                 `json:"request_path,omitempty"`
	AILog                  map[string]interface{} `json:"ai_log,omitempty"`
	PodName                string                 `json:"gateway_pod_name"`
	BackendModelCluster    string                 `json:"backend_model_cluster"`
	BackendUpstreamAddress string                 `json:"backend_upstream_address,omitempty"`
	FailureReason          string                 `json:"failure_reason,omitempty"`
}

type Attribute struct {
	Key                string `json:"key"`
	ValueSource        string `json:"value_source"`
	Value              string `json:"value"`
	TraceSpanKey       string `json:"trace_span_key,omitempty"`
	DefaultValue       string `json:"default_value,omitempty"`
	Rule               string `json:"rule,omitempty"`
	ApplyToLog         bool   `json:"apply_to_log,omitempty"`
	ApplyToSpan        bool   `json:"apply_to_span,omitempty"`
	AsSeparateLogField bool   `json:"as_separate_log_field,omitempty"`
}

type AIStatisticsConfig struct {
	counterMetrics            map[string]proxywasm.MetricCounter
	attributes                []Attribute
	shouldBufferStreamingBody bool
	shouldBufferRequestBody   bool
	disableOpenaiUsage        bool
	enablePathSuffixes        []string
	enableContentTypes        []string
	sessionIdHeader           string
	RedisClient               wrapper.RedisClient
	// Maximum request body buffer size in bytes. Configurable via
	// max_request_body_bytes; defaults to defaultMaxBodyBytes.
	maxRequestBodyBytes uint32
}

func isQuestionAttributeKey(key string) bool {
	return key == BuiltinQuestionKey || key == SeparateQuestionKey
}

func isAnswerAttributeKey(key string) bool {
	return key == BuiltinAnswerKey || key == SeparateAnswerKey
}

func hasAttributeKey(attributes []Attribute, key string) bool {
	for _, attribute := range attributes {
		if attribute.Key == key {
			return true
		}
	}
	return false
}

func (config AIStatisticsConfig) hasSeparateQuestion() bool {
	return hasAttributeKey(config.attributes, SeparateQuestionKey)
}

func (config AIStatisticsConfig) hasSeparateAnswer() bool {
	return hasAttributeKey(config.attributes, SeparateAnswerKey)
}

// mergeAttributesWithDefaults 保留显式 attributes，同时补齐未显式配置的默认属性。
// 使用 ai-question/ai-answer 时，只 suppress 对应的内置 question/answer，避免重复提取和写入 ai_log。
func mergeAttributesWithDefaults(defaults, custom []Attribute, suppressQuestion, suppressAnswer bool) []Attribute {
	customKeys := make(map[string]struct{}, len(custom))
	for _, attribute := range custom {
		customKeys[attribute.Key] = struct{}{}
	}

	merged := append([]Attribute(nil), custom...)
	for _, attribute := range defaults {
		if suppressQuestion && attribute.Key == BuiltinQuestionKey {
			continue
		}
		if suppressAnswer && attribute.Key == BuiltinAnswerKey {
			continue
		}
		if _, exists := customKeys[attribute.Key]; exists {
			continue
		}
		merged = append(merged, attribute)
	}
	return merged
}

func generateMetricName(route, cluster, model, consumer, sourceIP, metricName string) string {
	return fmt.Sprintf("route.%s.upstream.%s.model.%s.consumer.%s.srcip.%s.metric.%s", route, cluster, model, consumer, sourceIP, metricName)
}

func getRouteName() (string, error) {
	if raw, err := proxywasm.GetProperty([]string{"route_name"}); err != nil {
		return "-", err
	} else {
		return string(raw), nil
	}
}

func getAPIName() (string, error) {
	if raw, err := proxywasm.GetProperty([]string{"route_name"}); err != nil {
		return "-", err
	} else {
		parts := strings.Split(string(raw), "@")
		if len(parts) != 5 {
			return "-", errors.New("not api type")
		} else {
			return strings.Join(parts[:3], "@"), nil
		}
	}
}

// refreshRoute 在路由尚未就绪时保留已有上下文，不用空字符串或 "-" 覆盖有效值。
// 路由就绪后同步更新请求上下文和 ai_log，并将原始路由名单独写入
// wasm.logical_route_name，供 accessLogFormat 通过
// %FILTER_STATE(wasm.logical_route_name:PLAIN)% 读取。
func refreshRoute(ctx wrapper.HttpContext) {
	route, err := getRouteName()
	if err != nil {
		log.Debugf("ai-statistics: route_name is not ready: %v", err)
		return
	}
	route = strings.TrimSpace(route)
	if route == "" || route == "-" {
		return
	}

	api, apiErr := getAPIName()
	if apiErr == nil {
		route = api
	} else {
		api = "-"
	}

	ctx.SetContext(RouteName, route)
	ctx.SetUserAttribute(APIName, api)
	appendToAILogFilterState(map[string]interface{}{"route_name": route})

	// 这里必须写原始字符串，不能复用 writeStringToFilterState；后者会写入
	// {"logical_route_name":"..."} 形式的 JSON 对象，不适合直接输出路由名。
	// Go SDK 的自定义属性路径不要包含 wasm 段；数据面会自动添加 wasm. 前缀，
	// Access Log 仍通过 %FILTER_STATE(wasm.logical_route_name:PLAIN)% 读取。
	if err := proxywasm.SetProperty(
		[]string{LogicalRouteName},
		[]byte(route),
	); err != nil {
		log.Warnf("failed to set wasm.%s filter state: %v", LogicalRouteName, err)
		return
	}

	// 立即回读，避免仅凭 SetProperty 返回成功就误判 Access Log 已能读取该字段。
	raw, err := proxywasm.GetProperty([]string{LogicalRouteName})
	if err != nil {
		log.Warnf("failed to read back wasm.%s filter state: %v", LogicalRouteName, err)
		return
	}
	if string(raw) != route {
		log.Warnf("wasm.%s readback mismatch: write=%q readback=%q", LogicalRouteName, route, string(raw))
		return
	}
	log.Infof("ai-statistics: wasm.%s write/readback succeeded: %s", LogicalRouteName, string(raw))
}

// extractModelFromURLPath 从 URL path 中尝试提取 model 名称。
// 支持 Gemini API 格式: /v1/models/{model}:generateContent
// 对于 OpenAI 格式 /v1/chat/completions，model 在 body 中，返回空字符串。
func extractModelFromURLPath(requestPath string) string {
	if requestPath == "" {
		return ""
	}
	if queryPos := strings.IndexByte(requestPath, '?'); queryPos >= 0 {
		requestPath = requestPath[:queryPos]
	}
	// Gemini API: /v1/models/{model}:generateContent 或 /v1/models/{model}:streamGenerateContent
	if strings.Contains(requestPath, "/models/") {
		reg := regexp.MustCompile(`^.*/models/([^:]+):\w+Content$`)
		matches := reg.FindStringSubmatch(requestPath)
		if len(matches) == 2 {
			return matches[1]
		}
	}
	return ""
}

func getClusterName() (string, error) {
	if raw, err := proxywasm.GetProperty([]string{"cluster_name"}); err != nil {
		return "-", err
	} else {
		return string(raw), nil
	}
}

// getConsumerFromRequest 尝试从请求中获取consumer标识。
// 优先从 x-mse-consumer 请求头获取（由consumer-auth插件设置），
// 如果不存在则尝试从 Authorization 头的 Bearer token 或 Anthropic 常用的
// x-api-key 请求头中提取；x-api-key 仅保留 SHA-256 哈希。生产环境仍建议由
// consumer-auth 插件统一设置消费者标识，避免将原始凭据直接用作指标标签。
func getConsumerFromRequest() string {
	// 1. 优先读取 x-mse-consumer 头（consumer-auth插件认证后设置）
	if consumer, _ := proxywasm.GetHttpRequestHeader(ConsumerKey); consumer != "" {
		log.Infof("[AI-STATISTICS-DEBUG] getConsumerFromRequest: found from %s header: %s", ConsumerKey, consumer)
		return consumer
	}

	// 2. Fallback: 从 Authorization 头解析 Bearer token（尝试多种大小写变体）
	// Envoy WASM SDK中header查找不区分大小写，需尝试所有可能的形式
	authHeaders := []string{"authorization", "Authorization", "AUTHORIZATION"}
	for _, headerName := range authHeaders {
		auth, err := proxywasm.GetHttpRequestHeader(headerName)
		if err != nil {
			log.Debugf("[AI-STATISTICS-DEBUG] getConsumerFromRequest: reading %s header failed: %v", headerName, err)
			continue
		}
		if auth == "" {
			continue
		}
		auth = strings.TrimSpace(auth)
		log.Infof("[AI-STATISTICS-DEBUG] getConsumerFromRequest: found %s header, value length=%d", headerName, len(auth))
		// 支持 "Bearer <token>" 或 "bearer <token>" 格式
		lowerAuth := strings.ToLower(auth)
		if idx := strings.Index(lowerAuth, "bearer "); idx != -1 {
			token := strings.TrimSpace(auth[idx+7:])
			if token != "" {
				log.Debugf("[AI-STATISTICS-DEBUG] getConsumerFromRequest: extracted consumer from %s Bearer token", headerName)
				return token
			}
		}
		// 尝试直接作为consumer值返回（如果auth头不是Bearer格式但整体有值）
		log.Debugf("[AI-STATISTICS-DEBUG] getConsumerFromRequest: %s header is not Bearer format: %s", headerName, auth)
	}

	// 3. Anthropic Messages API 通常通过 x-api-key 认证。只有 consumer-auth
	// 未设置 x-mse-consumer 且 Authorization 也不可用时才使用该值。
	if apiKey, _ := proxywasm.GetHttpRequestHeader("x-api-key"); strings.TrimSpace(apiKey) != "" {
		// API Key 是凭据而不是明文消费者名称。使用稳定哈希避免将密钥写入
		// access log、filter state 或指标标签，同时保证同一 Key 可关联统计。
		digest := sha256.Sum256([]byte(strings.TrimSpace(apiKey)))
		log.Debugf("[AI-STATISTICS-DEBUG] getConsumerFromRequest: extracted hashed consumer from x-api-key")
		return fmt.Sprintf("x-api-key:%x", digest)
	}

	// 4. 最后尝试：列出所有请求头来调试（仅取前几个字符避免敏感信息泄露）
	if shouldLogDebug() {
		if headers, err := proxywasm.GetHttpRequestHeaders(); err == nil {
			log.Debugf("[AI-STATISTICS-DEBUG] getConsumerFromRequest: total headers=%d", len(headers))
			for _, h := range headers {
				key := strings.ToLower(h[0])
				if key == "authorization" || key == "x-api-key" || key == "x-auth-token" || strings.Contains(key, "auth") {
					valPreview := h[1]
					if len(valPreview) > 20 {
						valPreview = valPreview[:20] + "..."
					}
					log.Debugf("[AI-STATISTICS-DEBUG] getConsumerFromRequest: found auth-related header %s=%s", h[0], valPreview)
				}
			}
		} else {
			log.Debugf("[AI-STATISTICS-DEBUG] getConsumerFromRequest: failed to list headers: %v", err)
		}
	}

	log.Infof("[AI-STATISTICS-DEBUG] getConsumerFromRequest: no consumer found in %s, Authorization or x-api-key header", ConsumerKey)
	return ""
}

func (config *AIStatisticsConfig) incrementCounter(metricName string, inc uint64) {
	if inc == 0 {
		return
	}
	counter, ok := config.counterMetrics[metricName]
	if !ok {
		counter = proxywasm.DefineCounterMetric(metricName)
		config.counterMetrics[metricName] = counter
	}
	counter.Increment(inc)
	if config.RedisClient != nil && config.RedisClient.Ready() {
		redisKeyPrefix := "modelcount." + os.Getenv("POD_NAME") + "."
		err := config.RedisClient.Set(redisKeyPrefix+metricName, counter.Value(), nil)
		if err != nil {
			log.Errorf("failed to execute redis set command: %v", err)
		}
	}
}

func isPathEnabled(requestPath string, enabledSuffixes []string) bool {
	if len(enabledSuffixes) == 0 {
		return true
	}

	pathWithoutQuery := requestPath
	if queryPos := strings.Index(requestPath, "?"); queryPos != -1 {
		pathWithoutQuery = requestPath[:queryPos]
	}

	for _, suffix := range enabledSuffixes {
		if strings.HasSuffix(pathWithoutQuery, suffix) {
			return true
		}
	}
	return false
}

func isContentTypeEnabled(contentType string, enabledContentTypes []string) bool {
	if len(enabledContentTypes) == 0 {
		return true
	}

	for _, enabledType := range enabledContentTypes {
		if strings.Contains(contentType, enabledType) {
			return true
		}
	}
	return false
}

func parseConfig(configJson gjson.Result, config *AIStatisticsConfig) error {
	useDefaultAttributes := configJson.Get("use_default_attributes").Bool()
	useDefaultResponseAttributes := configJson.Get("use_default_response_attributes").Bool()

	attributeConfigs := configJson.Get("attributes").Array()

	// Maximum request body buffer size. This is a request buffering safeguard,
	// not a log truncation setting.
	config.maxRequestBodyBytes = defaultMaxBodyBytes
	if limitJson := configJson.Get("max_request_body_bytes"); limitJson.Exists() {
		if limitJson.Type != gjson.Number {
			return fmt.Errorf("max_request_body_bytes must be a number, got %s", limitJson.Raw)
		}
		limit := limitJson.Int()
		if limit <= 0 || limit > maxRequestBodyBytesCeiling {
			return fmt.Errorf("max_request_body_bytes must be in the range (0, %d], got %s", maxRequestBodyBytesCeiling, limitJson.Raw)
		}
		config.maxRequestBodyBytes = uint32(limit)
	}
	log.Infof("request body buffer limit: %d bytes", config.maxRequestBodyBytes)

	// 先解析显式 attributes。原实现仅在未启用默认属性时解析它们，且自定义列表会
	// 整体替换默认列表，导致只配置 ai-question/ai-answer 时其余默认属性全部丢失。
	customAttributes := make([]Attribute, 0, len(attributeConfigs))
	for _, attributeConfig := range attributeConfigs {
		attribute := Attribute{}
		if err := json.Unmarshal([]byte(attributeConfig.Raw), &attribute); err != nil {
			log.Errorf("parse config failed, %v", err)
			return err
		}
		if attribute.Rule != "" && attribute.Rule != RuleFirst && attribute.Rule != RuleReplace && attribute.Rule != RuleAppend {
			return errors.New("value of rule must be one of [nil, first, replace, append]")
		}
		// 这两个字段专供 accessLogFormat 独立引用，无需额外配置 as_separate_log_field。
		if attribute.Key == SeparateQuestionKey || attribute.Key == SeparateAnswerKey {
			attribute.AsSeparateLogField = true
		}
		customAttributes = append(customAttributes, attribute)
	}

	suppressQuestion := hasAttributeKey(customAttributes, SeparateQuestionKey)
	suppressAnswer := hasAttributeKey(customAttributes, SeparateAnswerKey)
	switch {
	case useDefaultAttributes:
		config.attributes = mergeAttributesWithDefaults(getDefaultAttributes(), customAttributes, suppressQuestion, suppressAnswer)
		log.Infof("Using default attributes configuration merged with custom attributes")
	case useDefaultResponseAttributes:
		config.attributes = mergeAttributesWithDefaults(getDefaultResponseAttributes(), customAttributes, suppressQuestion, suppressAnswer)
		log.Infof("Using default response attributes configuration merged with custom attributes (lightweight mode)")
	default:
		config.attributes = customAttributes
		// 独立问答字段是默认属性模式的扩展：仅将 question/answer 移出 ai_log，
		// 其余默认属性（reasoning、tool_calls、token 详情等）仍必须保留。
		if suppressQuestion || suppressAnswer {
			config.attributes = mergeAttributesWithDefaults(getDefaultAttributes(), customAttributes, suppressQuestion, suppressAnswer)
			log.Infof("Using default attributes with separate question/answer log fields")
		}
	}

	for _, attribute := range config.attributes {
		if attribute.ValueSource == RequestBody {
			config.shouldBufferRequestBody = true
		}
		if attribute.ValueSource == ResponseStreamingBody {
			config.shouldBufferStreamingBody = true
		}
		if attribute.ValueSource == "" && isBuiltinAttribute(attribute.Key) {
			defaultSources := getBuiltinAttributeDefaultSources(attribute.Key)
			for _, src := range defaultSources {
				if src == RequestBody {
					config.shouldBufferRequestBody = true
				}
				if src == ResponseStreamingBody && needsBodyBuffering(attribute.Key) {
					config.shouldBufferStreamingBody = true
				}
			}
		}
	}

	config.counterMetrics = make(map[string]proxywasm.MetricCounter)
	config.disableOpenaiUsage = configJson.Get("disable_openai_usage").Bool()

	pathSuffixes := configJson.Get("enable_path_suffixes").Array()
	config.enablePathSuffixes = make([]string, 0, len(pathSuffixes))

	if (useDefaultAttributes || useDefaultResponseAttributes) && !configJson.Get("enable_path_suffixes").Exists() {
		config.enablePathSuffixes = []string{"/completions", "/messages"}
		log.Infof("Using default path suffixes: /completions, /messages")
	} else {
		for _, suffix := range pathSuffixes {
			suffixStr := suffix.String()
			if suffixStr == "*" {
				config.enablePathSuffixes = make([]string, 0)
				break
			}
			config.enablePathSuffixes = append(config.enablePathSuffixes, suffixStr)
		}
	}

	contentTypes := configJson.Get("enable_content_types").Array()
	config.enableContentTypes = make([]string, 0, len(contentTypes))

	for _, contentType := range contentTypes {
		contentTypeStr := contentType.String()
		if contentTypeStr == "*" {
			config.enableContentTypes = make([]string, 0)
			break
		}
		config.enableContentTypes = append(config.enableContentTypes, contentTypeStr)
	}

	if sessionIdHeader := configJson.Get("session_id_header"); sessionIdHeader.Exists() {
		config.sessionIdHeader = sessionIdHeader.String()
	}

	counter1 := proxywasm.DefineCounterMetric("gateway_model_metrics")
	if config.counterMetrics == nil {
		config.counterMetrics = make(map[string]proxywasm.MetricCounter)
	}
	config.counterMetrics["gateway_model_metrics"] = counter1

	config.disableOpenaiUsage = configJson.Get("disable_openai_usage").Bool()

	redisConfig := configJson.Get("redis")
	if !redisConfig.Exists() {
		log.Errorf("redis config not exists error")
		return errors.New("redis config not exists error")
	}
	err := InitRedisClusterClient(redisConfig, config)
	if err != nil {
		log.Errorf("Failed to initialize Redis: %v", err)
		return err
	}
	if config.RedisClient == nil || !config.RedisClient.Ready() {
		log.Errorf("redisClient is not ready")
		return errors.New("redisClient is not ready")
	}

	return nil
}

func InitRedisClusterClient(redisConfig gjson.Result, config *AIStatisticsConfig) error {
	serviceName := redisConfig.Get("service_name").String()
	if serviceName == "" {
		return errors.New("redis service name must not be empty")
	}

	servicePort := int(redisConfig.Get("service_port").Int())
	if servicePort == 0 {
		if strings.HasSuffix(serviceName, ".static") {
			servicePort = 80
		} else {
			servicePort = 6379
		}
	}

	username := redisConfig.Get("username").String()
	password := redisConfig.Get("password").String()
	timeout := int(redisConfig.Get("timeout").Int())
	if timeout == 0 {
		timeout = 1000
	}

	config.RedisClient = wrapper.NewRedisClusterClient(wrapper.FQDNCluster{
		FQDN: serviceName,
		Port: int64(servicePort),
	})
	database := int(redisConfig.Get("database").Int())
	err := config.RedisClient.Init(username, password, int64(timeout), wrapper.WithDataBase(database))
	if err != nil {
		log.Errorf("redis init failed")
	}

	return err
}

func onHttpRequestHeaders(ctx wrapper.HttpContext, config AIStatisticsConfig) types.Action {
	requestPath, _ := proxywasm.GetHttpRequestHeader(":path")
	if !isPathEnabled(requestPath, config.enablePathSuffixes) {
		log.Debugf("ai-statistics: skipping request for path %s (not in enabled suffixes)", requestPath)
		ctx.SetContext(SkipProcessing, true)
		ctx.DontReadRequestBody()
		ctx.DontReadResponseBody()
		return types.ActionContinue
	}

	log.Infof("[AI-STATISTICS-DEBUG] onHttpRequestHeaders: path=%s suffixes=%v", requestPath, config.enablePathSuffixes)

	// ai-statistics 不修改路由请求头，不要在这里禁用 model-router
	// 修改 x-higress-llm-model 后所需要的重新路由。
	ctx.SetContext(RouteName, "-")
	ctx.SetUserAttribute(APIName, "-")
	refreshRoute(ctx)

	cluster, _ := getClusterName()
	ctx.SetContext(ClusterName, cluster)
	ctx.SetContext(StatisticsRequestStartTime, time.Now().UnixMilli())

	// Detect fallback route: cluster name contains "fallback" indicates this is a catch-all route
	if strings.Contains(strings.ToLower(cluster), "fallback") {
		ctx.SetContext(CtxIsFallbackRoute, true)
		log.Infof("[AI-STATISTICS-DEBUG] fallback route detected: cluster=%s", cluster)
	} else {
		ctx.SetContext(CtxIsFallbackRoute, false)
	}

	if requestMethod, _ := proxywasm.GetHttpRequestHeader(":method"); requestMethod != "" {
		ctx.SetUserAttribute("request_method", requestMethod)
		log.Debugf("[AI-LOG] request method recorded: %s", requestMethod)
	}
	if requestPath, _ := proxywasm.GetHttpRequestHeader(":path"); requestPath != "" {
		ctx.SetUserAttribute("request_path", requestPath)
		log.Debugf("[AI-LOG] request path recorded: %s", requestPath)
	}
	if requestPath, _ := proxywasm.GetHttpRequestHeader(":path"); requestPath != "" {
		ctx.SetContext(RequestPath, requestPath)
	}
	consumer := getConsumerFromRequest()
	if consumer == "" {
		consumer = "none"
		log.Infof("[AI-STATISTICS-DEBUG] consumer not found in %s or Authorization header, using none", ConsumerKey)
	}

	// Keep all consumer output channels synchronized from the request phase:
	// request context, user attributes (used by WriteUserAttributeToLogWithKey),
	// Envoy property, and the incrementally built wasm.ai_log filter state.
	ctx.SetContext(CtxConsumerValue, consumer)
	ctx.SetUserAttribute("consumer", consumer)
	log.Infof("[AI-STATISTICS-DEBUG] consumer backed up to context and user attributes: %s", consumer)

	// Store consumer in Envoy property (filter state) for reliable cross-phase access.
	if err := proxywasm.SetProperty([]string{"ai_statistics_consumer"}, []byte(consumer)); err != nil {
		log.Warnf("[AI-STATISTICS-DEBUG] failed to set consumer property: %v", err)
	} else {
		log.Infof("[AI-STATISTICS-DEBUG] consumer stored in property: %s", consumer)
	}

	// Pre-build ai_log with consumer in request phase so 500/error scenarios
	// still have ai_log data even if response-phase GetProperty fails.
	appendToAILogFilterState(map[string]interface{}{"consumer": consumer})
	log.Infof("[AI-STATISTICS-DEBUG] consumer pre-written to ai_log filter state")

	// Extract model from URL path in request phase (for APIs where model is in path).
	// This ensures model is available even if onHttpRequestBody is not executed
	// (e.g., 500 direct_response scenarios where upstream cluster doesn't exist).
	// Body-phase model extraction will override this if body is available.
	requestPath = ctx.GetStringContext(RequestPath, "")
	urlModel := extractModelFromURLPath(requestPath)
	if urlModel != "" {
		ctx.SetContext(tokenusage.CtxKeyRequestModel, urlModel)
		ctx.SetUserAttribute("model", urlModel)
		ctx.SetUserAttribute(tokenusage.CtxKeyModel, urlModel)
		// Store in property for reliable cross-phase access (same as consumer)
		if err := proxywasm.SetProperty([]string{"ai_statistics_model"}, []byte(urlModel)); err != nil {
			log.Warnf("[AI-STATISTICS-DEBUG] failed to set model property: %v", err)
		}
		appendToAILogFilterState(map[string]interface{}{"model": urlModel})
		log.Infof("[AI-STATISTICS-DEBUG] model extracted from URL path: %s", urlModel)
	} else {
		log.Debugf("[AI-STATISTICS-DEBUG] model not found in URL path: %s", requestPath)
	}

	ctx.SetRequestBodyBufferLimit(config.maxRequestBodyBytes)

	sessionId := extractSessionId(config.sessionIdHeader)
	if sessionId != "" {
		ctx.SetUserAttribute(SessionID, sessionId)
	}

	setSpanAttribute(ArmsSpanKind, "LLM")
	log.Debugf("ai-statistics start onHttpRequestHeaders/setAttributeBySource/SOURCEIP")
	setAttributeBySource(ctx, config, SourceIP, nil)
	log.Debugf("ai-statistics end onHttpRequestHeaders/setAttributeBySource/SOURCEIP")
	setAttributeBySource(ctx, config, FixedValue, nil)
	setAttributeBySource(ctx, config, RequestHeader, nil)

	return types.ActionContinue
}

func onHttpRequestBody(ctx wrapper.HttpContext, config AIStatisticsConfig, body []byte) types.Action {
	if ctx.GetBoolContext(SkipProcessing, false) {
		log.Infof("[AI-STATISTICS-DEBUG] onHttpRequestBody: skipped due to SkipProcessing=true")
		return types.ActionContinue
	}

	// model-router 在请求体阶段写入模型路由请求头，因此在这里再次解析路由。
	// 若 ai-quota 随后本地拒绝，logical_route_name 已在拒绝前写入。
	refreshRoute(ctx)

	log.Infof("[AI-STATISTICS-DEBUG] onHttpRequestBody: bodySize=%d shouldBuffer=%v", len(body), config.shouldBufferRequestBody)

	if config.shouldBufferRequestBody && len(body) > 0 {
		setAttributeBySource(ctx, config, RequestBody, body)
	}

	requestModel := "UNKNOWN"
	if len(body) > 0 {
		if model := gjson.GetBytes(body, "model"); model.Exists() {
			if model.Type == gjson.String {
				requestModel = model.String()
			}
		}
	}
	if requestModel == "UNKNOWN" {
		requestPath := ctx.GetStringContext(RequestPath, "")
		if strings.Contains(requestPath, "generateContent") || strings.Contains(requestPath, "streamGenerateContent") {
			if model := extractModelFromURLPath(requestPath); model != "" {
				requestModel = model
			}
		}
	}
	ctx.SetContext(tokenusage.CtxKeyRequestModel, requestModel)
	ctx.SetUserAttribute("model", requestModel)
	ctx.SetUserAttribute(tokenusage.CtxKeyModel, requestModel)
	log.Debugf("[AI-STATISTICS-DEBUG] model parsed and set to user attribute: %s", requestModel)
	setSpanAttribute(ArmsRequestModel, requestModel)

	// Update property and ai_log filter state with body-extracted model (overrides URL path model)
	if requestModel != "UNKNOWN" {
		if err := proxywasm.SetProperty([]string{"ai_statistics_model"}, []byte(requestModel)); err != nil {
			log.Warnf("[AI-STATISTICS-DEBUG] failed to update model property from body: %v", err)
		}
		appendToAILogFilterState(map[string]interface{}{"model": requestModel})
		log.Infof("[AI-STATISTICS-DEBUG] model updated in property and ai_log from body: %s", requestModel)
	}

	userPromptCount := 0
	if len(body) > 0 {
		if messages := gjson.GetBytes(body, "messages"); messages.Exists() && messages.IsArray() {
			for _, msg := range messages.Array() {
				if msg.Get("role").String() == "user" {
					userPromptCount += 1
				}
			}
		} else if contents := gjson.GetBytes(body, "contents"); contents.Exists() && contents.IsArray() {
			for _, content := range contents.Array() {
				if !content.Get("role").Exists() || content.Get("role").String() == "user" {
					userPromptCount += 1
				}
			}
		}
	}
	ctx.SetUserAttribute(ChatRound, userPromptCount)

	if q := ctx.GetUserAttribute("question"); q != nil {
		log.Infof("[AI-STATISTICS-DEBUG] question parsed: %v", q)
	} else {
		log.Infof("[AI-STATISTICS-DEBUG] question NOT parsed")
	}

	debugLogAiLog(ctx)
	_ = ctx.WriteUserAttributeToLogWithKey(wrapper.AILogKey)

	// Pre-build ai_log with request-phase data (model, question) so 500/error
	// scenarios still have ai_log data. Response-phase data (answer, tokens)
	// will be added later if response processing succeeds.
	requestPhaseAILog := make(map[string]interface{})
	if requestModel != "UNKNOWN" {
		requestPhaseAILog["model"] = requestModel
	}
	if q := ctx.GetUserAttribute("question"); q != nil {
		requestPhaseAILog["question"] = q
	}
	if len(requestPhaseAILog) > 0 {
		appendToAILogFilterState(requestPhaseAILog)
		log.Infof("[AI-STATISTICS-DEBUG] request-phase data pre-written to ai_log filter state: %v", requestPhaseAILog)
	}

	return types.ActionContinue
}

func onHttpResponseHeaders(ctx wrapper.HttpContext, config AIStatisticsConfig) types.Action {
	statusCode, _ := proxywasm.GetHttpResponseHeader(":status")
	if statusCode != "" {
		ctx.SetContext(ResponseStatusCode, statusCode)
	}

	log.Infof("[AI-STATISTICS-DEBUG] onHttpResponseHeaders: status=%s", statusCode)

	// 正常上游响应可能直到此阶段才具有最终路由；本地拒绝时若路由仍未解析，
	// refreshRoute 会保留请求阶段已经缓存的有效值，不会写入空值。
	refreshRoute(ctx)

	if statusCode != "" {
		code, _ := strconv.Atoi(statusCode)
		if code >= 400 {
			log.Infof("[AI-STATISTICS-DEBUG] FAILED request detected: status=%d, collecting failure info", code)

			var codeDetails, transportFailure string
			if cd, err := proxywasm.GetProperty([]string{"response", "code_details"}); err == nil && len(cd) > 0 {
				codeDetails = string(cd)
				ctx.SetContext(CtxFailureCodeDetails, codeDetails)
				log.Debugf("response code_details: %s", codeDetails)
			}
			if tf, err := proxywasm.GetProperty([]string{"upstream", "transport_failure_reason"}); err == nil && len(tf) > 0 {
				transportFailure = string(tf)
				ctx.SetContext(CtxUpstreamTransportFailure, transportFailure)
				log.Debugf("upstream transport_failure_reason: %s", transportFailure)
			}

			var upstreamAddress string
			if ua, err := proxywasm.GetProperty([]string{"upstream", "address"}); err == nil && len(ua) > 0 {
				upstreamAddress = string(ua)
			}
			if upstreamAddress == "" {
				upstreamAddress, _ = proxywasm.GetHttpResponseHeader("x-envoy-upstream-remote-address")
			}
			if upstreamAddress != "" {
				ctx.SetContext(CtxBackendUpstreamAddress, upstreamAddress)
				ctx.SetUserAttribute("backend_upstream_address", upstreamAddress)
				log.Debugf("backend upstream address: %s", upstreamAddress)
			}

			isFallbackRoute := ctx.GetBoolContext(CtxIsFallbackRoute, false)
			failureReason := classifyFailure(statusCode, codeDetails, transportFailure, isFallbackRoute)
			if failureReason != "" {
				ctx.SetContext(CtxFailureReason, failureReason)
				ctx.SetUserAttribute("failure_reason", failureReason)
				log.Infof("request failure classified: status=%s, reason=%s, isFallback=%v", statusCode, failureReason, isFallbackRoute)
			}

			// Set x-mse-consumer response header so access log can read it via %RESP(X-MSE-CONSUMER)%
			// This is needed because in fallback route scenarios, consumer-auth plugin doesn't run
			// and the x-mse-consumer request header is never set.
			if raw, err := proxywasm.GetProperty([]string{"ai_statistics_consumer"}); err == nil && len(raw) > 0 {
				consumerVal := string(raw)
				if err := proxywasm.ReplaceHttpResponseHeader("x-mse-consumer", consumerVal); err != nil {
					log.Warnf("[AI-STATISTICS-DEBUG] failed to set x-mse-consumer response header: %v", err)
				} else {
					log.Infof("[AI-STATISTICS-DEBUG] set x-mse-consumer response header: %s", consumerVal)
				}
			}

			outputAILogFailure(ctx, config)
			ctx.SetContext(CtxAILogOutput, true)
			log.Infof("[AI-STATISTICS-DEBUG] failure log output complete, CtxAILogOutput=true")
		}
	}

	contentType, _ := proxywasm.GetHttpResponseHeader("content-type")

	if !isContentTypeEnabled(contentType, config.enableContentTypes) {
		log.Debugf("ai-statistics: skipping response for content type %s (not in enabled content types)", contentType)
		ctx.SetContext(SkipProcessing, true)
		ctx.DontReadResponseBody()
		return types.ActionContinue
	}

	if !strings.Contains(contentType, "text/event-stream") {
		ctx.BufferResponseBody()
	}

	setAttributeBySource(ctx, config, ResponseHeader, nil)

	return types.ActionContinue
}

func isAnthropicMessagesPath(requestPath string) bool {
	if queryPos := strings.IndexByte(requestPath, '?'); queryPos >= 0 {
		requestPath = requestPath[:queryPos]
	}
	return strings.HasSuffix(requestPath, "/messages")
}

// hasOutputTokenEvent 判断完整 SSE 事件中是否包含实际模型输出。
// 非 Anthropic 事件保持原行为：首个完整事件即视为首个输出事件。
func hasOutputTokenEvent(events [][]byte) bool {
	for _, event := range events {
		jsonBody := bytes.TrimSpace(wrapper.UnifySSEChunk(event))
		eventType := gjson.GetBytes(jsonBody, "type").String()
		switch eventType {
		case "message_start", "content_block_stop", "message_delta", "message_stop", "ping", "error":
			continue
		case "content_block_start":
			block := gjson.GetBytes(jsonBody, "content_block")
			switch block.Get("type").String() {
			case "tool_use":
				return true
			case "text":
				if block.Get("text").String() != "" {
					return true
				}
			case "thinking":
				if block.Get("thinking").String() != "" {
					return true
				}
			}
			continue
		case "content_block_delta":
			delta := gjson.GetBytes(jsonBody, "delta")
			for _, path := range []string{"text", "thinking", "partial_json"} {
				if value := delta.Get(path); value.Exists() && value.String() != "" {
					return true
				}
			}
			continue
		default:
			return true
		}
	}
	return false
}

func onHttpStreamingBody(ctx wrapper.HttpContext, config AIStatisticsConfig, data []byte, endOfStream bool) (ret []byte) {
	// 可观测性异常不阻塞响应；发生 panic 时原样返回当前 chunk。
	ret = data
	defer func() {
		if r := recover(); r != nil {
			log.Errorf("ai-statistics: streaming observability panic recovered, passing response through unchanged: %v", r)
		}
	}()

	if ctx.GetBoolContext(SkipProcessing, false) {
		return ret
	}

	if config.shouldBufferStreamingBody {
		streamingBodyBuffer, ok := ctx.GetContext(CtxStreamingBodyBuffer).([]byte)
		if !ok {
			streamingBodyBuffer = data
		} else {
			streamingBodyBuffer = append(streamingBodyBuffer, data...)
		}
		ctx.SetContext(CtxStreamingBodyBuffer, streamingBodyBuffer)
	}

	ctx.SetUserAttribute(ResponseType, "stream")
	if chatID := wrapper.GetValueFromBody(data, []string{
		"id",
		"response.id",
		"responseId",
		"message.id",
	}); chatID != nil {
		ctx.SetUserAttribute(ChatID, chatID.String())
	}

	requestStartTime, ok := ctx.GetContext(StatisticsRequestStartTime).(int64)
	if !ok {
		log.Error("failed to get requestStartTime from http context")
		return ret
	}

	// 仅 Anthropic Messages 请求启用内容事件级首 Token 判断。OpenAI 及其他
	// 协议保留原行为：收到首个响应 chunk 即记录，避免分片 SSE 改变计时口径。
	isAnthropicRequest := isAnthropicMessagesPath(ctx.GetStringContext(RequestPath, ""))
	recordFirstToken := func() {
		firstTokenTime := time.Now().UnixMilli()
		ctx.SetContext(StatisticsFirstTokenTime, firstTokenTime)
		ctx.SetUserAttribute(LLMFirstTokenDuration, firstTokenTime-requestStartTime)
	}
	if !isAnthropicRequest && ctx.GetContext(StatisticsFirstTokenTime) == nil {
		recordFirstToken()
	}

	// 一个回调可能只包含 SSE 事件的一部分；token usage 和错误检测只消费完整事件。
	framer, ok := ctx.GetContext(ctxKeySseFramer).(*sseFramer)
	if !ok || framer == nil {
		framer = &sseFramer{}
		ctx.SetContext(ctxKeySseFramer, framer)
	}
	streamEvents := framer.frameCallback(data)
	if isAnthropicRequest && ctx.GetContext(StatisticsFirstTokenTime) == nil && hasOutputTokenEvent(streamEvents) {
		recordFirstToken()
	}
	for _, event := range streamEvents {
		if !config.disableOpenaiUsage {
			processTokenUsageEvent(ctx, event)
		}
		if !ctx.GetBoolContext("hasStreamError", false) && isErrorResponse(event) {
			ctx.SetContext("hasStreamError", true)
		}
	}

	// 从每个 chunk 中提取 reasoning / tool_calls / function_call，
	// 缓存到 ctx 中（不写 ai_log filter state），endOfStream 时写入 SetUserAttribute，
	// buildAILogRecord 通过 collectAIAttr 从 user attribute 读取。
	if reasoning := extractStreamingReasoning(data); reasoning != nil {
		buf, _ := ctx.GetContext(CtxStreamingReasoning).(string)
		ctx.SetContext(CtxStreamingReasoning, buf+fmt.Sprint(reasoning))
		log.Infof("[AI-STAT-DEBUG] streaming reasoning chunk: +%d bytes", len(fmt.Sprint(reasoning)))
	}
	if toolCalls := extractStreamingToolCallsSimple(data); toolCalls != nil {
		buf, _ := ctx.GetContext(CtxStreamingToolCallsData).(string)
		ctx.SetContext(CtxStreamingToolCallsData, buf+fmt.Sprint(toolCalls))
		log.Infof("[AI-STAT-DEBUG] streaming tool_calls chunk: +%d bytes", len(fmt.Sprint(toolCalls)))
	}
	if funcCall := extractStreamingFunctionCall(data); funcCall != nil {
		buf, _ := ctx.GetContext(CtxStreamingFuncCallData).(string)
		ctx.SetContext(CtxStreamingFuncCallData, buf+fmt.Sprint(funcCall))
		log.Infof("[AI-STAT-DEBUG] streaming function_call chunk: +%d bytes", len(fmt.Sprint(funcCall)))
	}

	// 维护结构化 tool_calls buffer，供 extractStreamingMessage 在 endOfStream 时读取完整数据
	var toolCallsBuffer *StreamingToolCallsBuffer
	if existingBuffer, ok := ctx.GetContext(CtxStreamingToolCallsBuffer).(*StreamingToolCallsBuffer); ok {
		toolCallsBuffer = existingBuffer
	}
	toolCallsBuffer = extractStreamingToolCalls(data, toolCallsBuffer)
	toolCallsBuffer = extractClaudeStreamingToolCalls(data, toolCallsBuffer)
	ctx.SetContext(CtxStreamingToolCallsBuffer, toolCallsBuffer)

	if endOfStream {
		if overflowCount := framer.drain(); overflowCount > 0 {
			log.Debugf("ai-statistics: sse framer discarded %d oversized incomplete event(s)", overflowCount)
		}
		responseEndTime := time.Now().UnixMilli()
		ctx.SetUserAttribute(LLMServiceDuration, responseEndTime-requestStartTime)

		// 修复：不再单独把 reasoning / tool_calls / function_call 写入 user attribute，
		// 这些字段将由 extractStreamingMessage 在 setAttributeBySource 处理 answer 时
		// 从 context 缓存中读取并合并到 answer 的聚合 JSON 中，
		// 这样可以确保 ai_log 中的 answer 包含这些字段，不会出现平级重复。
		log.Infof("[AI-STAT-DEBUG] endOfStream: reasoning/tool_calls/function_call will be merged into answer by extractStreamingMessage")

		var streamingBodyBuffer []byte
		if config.shouldBufferStreamingBody {
			streamingBodyBuffer, _ = ctx.GetContext(CtxStreamingBodyBuffer).([]byte)
		}
		setAttributeBySource(ctx, config, ResponseStreamingBody, streamingBodyBuffer)

		debugLogAiLog(ctx)
		_ = ctx.WriteUserAttributeToLogWithKey(wrapper.AILogKey)

		bodyForMetric := data
		if len(streamingBodyBuffer) > 0 {
			bodyForMetric = streamingBodyBuffer
		}
		writeMetric(ctx, config, bodyForMetric)
		if !ctx.GetBoolContext(CtxAILogOutput, false) {
			log.Debugf("[AI-LOG] streaming body end, outputting success log")
			outputAILog(ctx, config)
		} else {
			log.Debugf("[AI-LOG] streaming body end, skipping duplicate log")
		}
	}
	return ret
}

// getTokenUsage is an indirection over tokenusage.GetTokenUsage so integration
// tests can inject an observability-side panic and pin the fail-open contract
// (Design #4249 T-19). It is never reassigned in production.
var getTokenUsage = tokenusage.GetTokenUsage

// inputTokenDetailsProbePaths and outputTokenDetailsProbePaths mirror exactly
// the paths tokenusage.ExtractInputTokenDetails / ExtractOutputTokenDetails
// read (github.com/higress-group/wasm-go/pkg/tokenusage). They are used to
// detect field PRESENCE in a framed event so the token-details policy can
// distinguish "absent" (retain the previously recorded map) from "present"
// (replace the whole map with the event's value). Keep in sync with
// tokenusage: a details-path addition there must be mirrored here, which fails
// loudly in review (Design #4249).
var inputTokenDetailsProbePaths = []string{
	tokenusage.UsageInputTokensDetailsPathOpenAIChatCompletions,
	tokenusage.UsageInputTokensDetailsPathOpenAIResponses,
	tokenusage.UsageInputTokensDetailsPathDoubao,
	tokenusage.UsageInputTokensDetailsPathGemini,
	tokenusage.UsageMetadataCachedContentTokenCountPathGemini,
	tokenusage.UsageMetadataToolUsePromptTokenCountPathGemini,
	tokenusage.UsageCacheCreationInputTokensPathAnthropicMessages,
	tokenusage.UsageCacheReadInputTokensPathAnthropicMessages,
}

var outputTokenDetailsProbePaths = []string{
	tokenusage.UsageOutputTokensDetailsPathOpenAIChatCompletions,
	tokenusage.UsageOutputTokensDetailsPathOpenAIResponses,
	tokenusage.UsageOutputTokensDetailsPathDoubao,
	tokenusage.UsageOutputTokensDetailsPathGemini,
	tokenusage.UsageMetadataThoughtsTokenCountPathGemini,
	tokenusage.UsageGeneratedImagesPathDoubao,
}

// processTokenUsageEvent records token usage from one complete framed SSE
// event. Scalar merge semantics stay entirely inside tokenusage.GetTokenUsage
// (an event's explicit value wins; otherwise the stored attribute is reused;
// values are never summed across events). The token-details policy of Design
// #4249 is applied around the call: replace the details map when the event
// carries the corresponding details field, retain the previously recorded map
// when it does not, never sum, and keep the context layer and the
// user-attribute layer synchronized. tokenusage creates fresh details maps per
// call and writes them to the user-attribute layer unconditionally, so without
// this policy a usage-bearing event that omits details would wipe previously
// recorded details with an empty map.
func processTokenUsageEvent(ctx wrapper.HttpContext, event []byte) {
	// Snapshot the previously recorded details maps BEFORE the call. The
	// context layer is the source of truth: ai-statistics only ever writes it
	// with effective (non-nil) maps.
	prevInputDetails, _ := ctx.GetContext(tokenusage.CtxKeyInputTokenDetails).(map[string]int64)
	prevOutputDetails, _ := ctx.GetContext(tokenusage.CtxKeyOutputTokenDetails).(map[string]int64)

	usage := getTokenUsage(ctx, event)

	inputDetails := prevInputDetails
	if wrapper.GetValueFromBody(event, inputTokenDetailsProbePaths) != nil {
		inputDetails = usage.InputTokenDetails
	}
	outputDetails := prevOutputDetails
	if wrapper.GetValueFromBody(event, outputTokenDetailsProbePaths) != nil {
		outputDetails = usage.OutputTokenDetails
	}
	// Write the effective maps to BOTH layers, undoing tokenusage's
	// unconditional empty-map user-attribute write when the event omitted the
	// details. A nil effective map (no details ever seen) skips both writes so
	// intact-event behavior stays byte-equivalent to before: tokenusage's empty
	// map remains in the user-attribute layer and the context layer stays
	// unset.
	if inputDetails != nil {
		ctx.SetContext(tokenusage.CtxKeyInputTokenDetails, inputDetails)
		ctx.SetUserAttribute(tokenusage.CtxKeyInputTokenDetails, inputDetails)
	}
	if outputDetails != nil {
		ctx.SetContext(tokenusage.CtxKeyOutputTokenDetails, outputDetails)
		ctx.SetUserAttribute(tokenusage.CtxKeyOutputTokenDetails, outputDetails)
	}

	if usage.TotalToken > 0 {
		// Set span attributes for ARMS. Repeated writes across multiple usage
		// events are per-key last-write-wins, so the final complete usage event
		// determines the span (Design #4249 output consistency).
		setSpanAttribute(ArmsTotalToken, usage.TotalToken)
		setSpanAttribute(ArmsModelName, usage.Model)
		setSpanAttribute(ArmsInputToken, usage.InputToken)
		setSpanAttribute(ArmsOutputToken, usage.OutputToken)

		// Write once
		_ = ctx.WriteUserAttributeToLogWithKey(wrapper.AILogKey)
	}
}

func onHttpResponseBody(ctx wrapper.HttpContext, config AIStatisticsConfig, body []byte) types.Action {
	if ctx.GetBoolContext(SkipProcessing, false) {
		return types.ActionContinue
	}

	requestStartTime, _ := ctx.GetContext(StatisticsRequestStartTime).(int64)

	responseEndTime := time.Now().UnixMilli()
	ctx.SetUserAttribute(LLMServiceDuration, responseEndTime-requestStartTime)

	ctx.SetUserAttribute(ResponseType, "normal")
	if chatID := wrapper.GetValueFromBody(body, []string{
		"id",
		"response.id",
		"responseId",
		"message.id",
	}); chatID != nil {
		ctx.SetUserAttribute(ChatID, chatID.String())
	}

	if !config.disableOpenaiUsage {
		if usage := tokenusage.GetTokenUsage(ctx, body); usage.TotalToken > 0 {
			setSpanAttribute(ArmsModelName, usage.Model)
			setSpanAttribute(ArmsInputToken, usage.InputToken)
			setSpanAttribute(ArmsOutputToken, usage.OutputToken)
			setSpanAttribute(ArmsTotalToken, usage.TotalToken)

			if len(usage.InputTokenDetails) > 0 {
				ctx.SetContext(tokenusage.CtxKeyInputTokenDetails, usage.InputTokenDetails)
			}
			if len(usage.OutputTokenDetails) > 0 {
				ctx.SetContext(tokenusage.CtxKeyOutputTokenDetails, usage.OutputTokenDetails)
			}
		}
	}

	setAttributeBySource(ctx, config, ResponseBody, body)

	debugLogAiLog(ctx)
	_ = ctx.WriteUserAttributeToLogWithKey(wrapper.AILogKey)

	writeMetric(ctx, config, body)
	if !ctx.GetBoolContext(CtxAILogOutput, false) {
		log.Debugf("[AI-LOG] response body processed, outputting success log")
		outputAILog(ctx, config)
	} else {
		log.Debugf("[AI-LOG] response body processed, skipping duplicate log")
	}

	return types.ActionContinue
}

func setAttributeBySource(ctx wrapper.HttpContext, config AIStatisticsConfig, source string, body []byte) {
	for _, attribute := range config.attributes {
		var key string
		var value interface{}
		key = attribute.Key

		if !shouldProcessBuiltinAttribute(key, attribute.ValueSource, source) {
			continue
		}

		if attribute.Value != "" {
			switch source {
			case FixedValue:
				value = attribute.Value
			case RequestHeader:
				value, _ = proxywasm.GetHttpRequestHeader(attribute.Value)
			case RequestBody:
				value = gjson.GetBytes(body, attribute.Value).Value()
			case ResponseHeader:
				value, _ = proxywasm.GetHttpResponseHeader(attribute.Value)
			case ResponseStreamingBody:
				// answer 和独立 ai-answer 都承载完整响应详情。
				if isAnswerAttributeKey(key) && attribute.Value == AnswerPathOpenAIStreaming {
					log.Infof("[AI-STAT-DEBUG] setAttr answer using extractStreamingMessage")
					value = extractStreamingMessage(ctx, body, attribute.Rule)
				} else {
					value = extractStreamingBodyByJsonPath(body, attribute.Value, attribute.Rule)
				}
			case ResponseBody:
				// answer 和独立 ai-answer 都承载完整响应详情。
				if isAnswerAttributeKey(key) && attribute.Value == AnswerPathOpenAINonStreaming {
					log.Infof("[AI-STAT-DEBUG] setAttr answer using extractOpenAIMessage")
					value = extractOpenAIMessage(body)
				} else {
					value = gjson.GetBytes(body, attribute.Value).Value()
				}
			case SourceIP:
				value = "unknown"
				if bs, err := proxywasm.GetProperty([]string{"source", "address"}); err == nil {
					rawSource := string(bs)
					sourceIP := parseIP(rawSource)
					if isValidIP(sourceIP) {
						value = sourceIP
						log.Infof("[Check-eBPF] Got Source IP from connection: %s (Raw: %s)", value, rawSource)
					}
				}

				if value == "unknown" {
					if xff, err := proxywasm.GetHttpRequestHeader("X-Forwarded-For"); err == nil && xff != "" {
						ips := strings.Split(xff, ",")
						for _, ip := range ips {
							cleanIP := strings.TrimSpace(ip)
							if isValidIP(cleanIP) {
								value = cleanIP
								log.Debugf("Got IP from XFF: %s", value)
								break
							}
						}
					}
				}

				if value == "" {
					value = "unknown"
				}
			default:
			}
		}

		// The consumer request-header attribute is commonly configured as
		// x-mse-consumer. When key-auth is bypassed, that header is absent even
		// though getConsumerFromRequest may already have recovered a Bearer token.
		// Reuse the request-phase value instead of overwriting it with an empty
		// string when the generic RequestHeader attributes are processed below.
		if key == "consumer" && source == RequestHeader && (value == nil || value == "") {
			value = ctx.GetStringContext(CtxConsumerValue, "none")
			log.Debugf("[AI-STATISTICS-DEBUG] consumer request header is empty, using request-phase value: %s", value)
		}

		if (value == nil || value == "") && isBuiltinAttribute(key) {
			value = getBuiltinAttributeFallback(ctx, config, key, source, body, attribute.Rule)
			if value != nil && value != "" {
				log.Debugf("[attribute] Used built-in extraction for %s: %+v", key, value)
			}
		}

		if (value == nil || value == "") && attribute.DefaultValue != "" {
			value = attribute.DefaultValue
		}

		var formattedValue interface{}
		switch v := value.(type) {
		case map[string]int64:
			jsonBytes, err := json.Marshal(v)
			if err != nil {
				log.Warnf("failed to marshal token details: %v", err)
				formattedValue = fmt.Sprint(v)
			} else {
				formattedValue = string(jsonBytes)
			}
		default:
			if value == nil {
				// value 为 nil 时 fmt.Sprint(nil) 返回 "<nil>" 字符串，
				// 会被错误地写入 ai_log。直接跳过 nil 值。
				log.Infof("[AI-STAT-DEBUG] setAttr SKIP nil: key=%s", key)
				formattedValue = nil
			} else {
				// 日志属性始终保留完整值，不再替换多媒体内容或按长度截断。
				formattedValue = fmt.Sprint(value)
				log.Infof("[AI-STAT-DEBUG] setAttr FINAL: key=%s len=%d type=%T", key, len(fmt.Sprint(formattedValue)), formattedValue)
			}
		}

		log.Debugf("[attribute] source type: %s, key: %s, value: %+v", source, key, formattedValue)
		if attribute.ApplyToLog && formattedValue != nil {
			if attribute.AsSeparateLogField {
				var marshalledJsonStr string
				if _, ok := value.(map[string]int64); ok {
					marshalledJsonStr = fmt.Sprint(formattedValue)
				} else {
					marshalledJsonStr = wrapper.MarshalStr(fmt.Sprint(formattedValue))
				}
				if err := proxywasm.SetProperty([]string{key}, []byte(marshalledJsonStr)); err != nil {
					log.Warnf("failed to set %s in filter state, raw is %s, err is %v", key, marshalledJsonStr, err)
				}
			} else {
				ctx.SetUserAttribute(key, formattedValue)
			}
		}
		if key == tokenusage.CtxKeyModel || key == tokenusage.CtxKeyInputToken || key == tokenusage.CtxKeyOutputToken || key == tokenusage.CtxKeyTotalToken || key == SourceIP {
			ctx.SetContext(key, value)
		}
		if attribute.ApplyToSpan {
			if attribute.TraceSpanKey != "" {
				key = attribute.TraceSpanKey
			}
			setSpanAttribute(key, value)
		}
	}
}

func isBuiltinAttribute(key string) bool {
	return isQuestionAttributeKey(key) || isAnswerAttributeKey(key) || key == BuiltinToolCallsKey || key == BuiltinReasoningKey || key == BuiltinFunctionCallKey || key == BuiltinSystemKey ||
		key == BuiltinReasoningTokens || key == BuiltinCachedTokens ||
		key == BuiltinInputTokenDetails || key == BuiltinOutputTokenDetails
}

func needsBodyBuffering(key string) bool {
	return isAnswerAttributeKey(key) || key == BuiltinToolCallsKey || key == BuiltinReasoningKey || key == BuiltinFunctionCallKey
}

func getBuiltinAttributeDefaultSources(key string) []string {
	switch key {
	case BuiltinQuestionKey, SeparateQuestionKey, BuiltinSystemKey:
		return []string{RequestBody}
	case BuiltinAnswerKey, SeparateAnswerKey, BuiltinToolCallsKey, BuiltinReasoningKey, BuiltinFunctionCallKey:
		return []string{ResponseStreamingBody, ResponseBody}
	case BuiltinReasoningTokens, BuiltinCachedTokens, BuiltinInputTokenDetails, BuiltinOutputTokenDetails:
		return []string{ResponseStreamingBody, ResponseBody}
	default:
		return nil
	}
}

func shouldProcessBuiltinAttribute(key, configuredSource, currentSource string) bool {
	if configuredSource != "" {
		return configuredSource == currentSource
	}
	defaultSources := getBuiltinAttributeDefaultSources(key)
	for _, src := range defaultSources {
		if src == currentSource {
			return true
		}
	}
	return false
}

// extractTextFromMultimodalContent 从多模态 content 数组中提取所有 text 类型内容。
// 如果最后一条 message 的 content 是数组（OpenAI 多模态格式），则只保留 text 元素，
// 避免 image/audio 等 base64 数据占用过多空间。
func extractTextFromMultimodalContent(body []byte) string {
	content := gjson.GetBytes(body, "messages.@reverse.0.content")
	if !content.Exists() || !content.IsArray() {
		return ""
	}
	var texts []string
	for _, item := range content.Array() {
		if item.Get("type").String() == "text" {
			if text := item.Get("text").String(); text != "" {
				texts = append(texts, text)
			}
		}
	}
	if len(texts) > 0 {
		return strings.Join(texts, "\n")
	}

	// 在 return "" 之前添加：
	// Gemini 格式: contents.parts
	contents := gjson.GetBytes(body, "contents")
	if contents.Exists() && contents.IsArray() {
		var texts []string
		for _, content := range contents.Array() {
			parts := content.Get("parts")
			if parts.Exists() && parts.IsArray() {
				for _, part := range parts.Array() {
					if text := part.Get("text").String(); text != "" {
						texts = append(texts, text)
					}
				}
			}
		}
		if len(texts) > 0 {
			return strings.Join(texts, "\n")
		}
	}

	return ""
}

// extractEmbeddingAnswer 从 Embedding 模型响应中提取摘要信息。
// 返回格式: "N embedding(s) of dimension D, tokens: prompt=X total=Y"
func extractEmbeddingAnswer(body []byte) interface{} {
	data := gjson.GetBytes(body, AnswerPathEmbeddingData)
	if !data.Exists() || !data.IsArray() {
		return nil
	}
	arr := data.Array()
	arrLen := len(arr)
	if arrLen == 0 {
		return nil
	}

	// 获取 embedding 维度
	dim := 0
	if emb := arr[0].Get("embedding"); emb.Exists() && emb.IsArray() {
		dim = len(emb.Array())
	}

	// 获取 usage
	promptTokens := gjson.GetBytes(body, "usage.prompt_tokens").Int()
	totalTokens := gjson.GetBytes(body, "usage.total_tokens").Int()

	return fmt.Sprintf("%d embedding(s) of dimension %d, tokens: prompt=%d total=%d",
		arrLen, dim, promptTokens, totalTokens)
}

// extractRerankQuestion 从 Rerank 请求中提取完整 query 和 documents。
func extractRerankQuestion(body []byte) interface{} {
	query := gjson.GetBytes(body, QuestionPathRerank)
	if !query.Exists() || query.String() == "" {
		return nil
	}

	var buf bytes.Buffer
	buf.WriteString("query: ")
	buf.WriteString(query.String())

	docCount := 0
	docs := gjson.GetBytes(body, RerankDocumentsPath)
	if docs.Exists() && docs.IsArray() {
		arr := docs.Array()
		docCount = len(arr)
		buf.WriteString(fmt.Sprintf("\ndocuments: %d items", docCount))
		for i, doc := range arr {
			buf.WriteString(fmt.Sprintf("\n[%d] ", i))
			buf.WriteString(doc.String())
		}
	}

	return buf.String()
}

// StreamingMessageBuffer 用于流式响应中聚合 content 和 tool_calls。
// 因为 extractStreamingBodyByJsonPath 是按单个 jsonPath 提取的，
// 工具调用需要同时聚合 content 和 tool_calls 两个字段。
type StreamingMessageBuffer struct {
	Content   string
	ToolCalls []ToolCall
}

// marshalClaudeMessage 将 Anthropic 内容块转换为插件统一的 answer JSON。
// tool_calls 使用与流式 Anthropic 工具调用一致的结构，便于下游统一消费。
func marshalClaudeMessage(content, reasoning string, toolCalls []ToolCall) interface{} {
	if toolCalls == nil {
		toolCalls = []ToolCall{}
	}
	result := map[string]interface{}{
		"content":       content,
		"reasoning":     reasoning,
		"tool_calls":    toolCalls,
		"function_call": "",
	}
	jsonBytes, err := json.Marshal(result)
	if err != nil {
		log.Warnf("[marshalClaudeMessage] marshal failed: %v", err)
		return nil
	}
	return string(jsonBytes)
}

// extractClaudeMessage 提取 Anthropic Messages 非流式响应。
// content 是内容块数组，text、thinking 和 tool_use 可以以任意顺序出现，
// 不能假定 content.0 一定是文本。附图中的响应就是 thinking 在前、text 在后。
func extractClaudeMessage(body []byte) interface{} {
	contentBlocks := gjson.GetBytes(body, "content")
	if !contentBlocks.Exists() || !contentBlocks.IsArray() {
		return nil
	}

	var contentBuilder strings.Builder
	var reasoningBuilder strings.Builder
	toolCalls := make([]ToolCall, 0)
	for index, block := range contentBlocks.Array() {
		switch block.Get("type").String() {
		case "text":
			contentBuilder.WriteString(block.Get("text").String())
		case "thinking":
			reasoningBuilder.WriteString(block.Get("thinking").String())
		case "tool_use":
			toolCall := ToolCall{
				Index: index,
				ID:    block.Get("id").String(),
				Type:  "tool_use",
			}
			toolCall.Function.Name = block.Get("name").String()
			toolCall.Function.Arguments = "{}"
			if input := block.Get("input"); input.Exists() && input.Raw != "null" {
				if input.Type == gjson.String {
					toolCall.Function.Arguments = input.String()
				} else if jsonBytes, err := json.Marshal(input.Value()); err == nil {
					toolCall.Function.Arguments = string(jsonBytes)
				}
			}
			toolCalls = append(toolCalls, toolCall)
		}
	}

	if contentBuilder.Len() == 0 && reasoningBuilder.Len() == 0 && len(toolCalls) == 0 {
		return nil
	}
	return marshalClaudeMessage(contentBuilder.String(), reasoningBuilder.String(), toolCalls)
}

// extractClaudeStreamingText 按 SSE 事件顺序聚合 Anthropic 文本与思考内容。
// 同时兼容 content_block_start 中非空的初始文本；signature_delta 仅包含签名，
// 不属于可读的 reasoning，因而不会写入日志。
func extractClaudeStreamingText(data []byte) (string, string) {
	chunks := bytes.Split(bytes.TrimSpace(wrapper.UnifySSEChunk(data)), []byte("\n\n"))
	var contentBuilder strings.Builder
	var reasoningBuilder strings.Builder
	for _, chunk := range chunks {
		switch gjson.GetBytes(chunk, ClaudeEventType).String() {
		case "content_block_start":
			block := gjson.GetBytes(chunk, "content_block")
			switch block.Get("type").String() {
			case "text":
				contentBuilder.WriteString(block.Get("text").String())
			case "thinking":
				reasoningBuilder.WriteString(block.Get("thinking").String())
			}
		case "content_block_delta":
			delta := gjson.GetBytes(chunk, "delta")
			switch delta.Get("type").String() {
			case "text_delta":
				contentBuilder.WriteString(delta.Get("text").String())
			case "thinking_delta":
				reasoningBuilder.WriteString(delta.Get("thinking").String())
			default:
				// 某些协议转换实现可能省略 delta.type，保留字段级兜底。
				if !delta.Get("type").Exists() {
					if text := delta.Get("text"); text.Exists() {
						contentBuilder.WriteString(text.String())
					}
					if thinking := delta.Get("thinking"); thinking.Exists() {
						reasoningBuilder.WriteString(thinking.String())
					}
				}
			}
		}
	}
	return contentBuilder.String(), reasoningBuilder.String()
}

// extractOpenAIMessage 从非流式响应的 choices.0.message 中提取完整内容，
// 始终返回固定格式 JSON 字符串，包含 content / function_call / tool_calls / reasoning。
func extractOpenAIMessage(body []byte) interface{} {
	message := gjson.GetBytes(body, AnswerPathOpenAIMessage)
	if !message.Exists() {
		return nil
	}

	content := message.Get("content").String()
	reasoning := message.Get("reasoning").String()
	log.Infof("[AI-STAT-DEBUG] extractOpenAIMessage: raw content len=%d, reasoning len=%d", len(content), len(reasoning))

	toolCalls := message.Get("tool_calls")
	funcCall := message.Get("function_call")

	result := map[string]interface{}{
		"content":       content,
		"reasoning":     reasoning,
		"tool_calls":    []interface{}{},
		"function_call": "",
	}

	if toolCalls.Exists() && toolCalls.IsArray() && len(toolCalls.Array()) > 0 {
		result["tool_calls"] = toolCalls.Value()
	}

	if funcCall.Exists() && funcCall.Raw != "" && funcCall.Raw != "null" {
		if fcVal := funcCall.Value(); fcVal != nil {
			result["function_call"] = fcVal
		}
	}

	jsonBytes, err := json.Marshal(result)
	if err != nil {
		log.Warnf("[extractOpenAIMessage] marshal failed: %v", err)
		return nil
	}
	log.Infof("[AI-STAT-DEBUG] extractOpenAIMessage: final JSON len=%d", len(jsonBytes))
	return string(jsonBytes)
}

// extractStreamingMessage 从流式响应的聚合 buffer 中提取 content + tool_calls + reasoning + function_call，
// 始终返回固定格式 JSON 字符串，空值给默认值。
func extractStreamingMessage(ctx wrapper.HttpContext, data []byte, rule string) interface{} {
	// 1. 分别提取 OpenAI delta.content 与 Anthropic content_block_delta。
	// 原实现只读 OpenAI 路径，并且即使内容为空也会返回一个非空 JSON，
	// 导致后面的 Claude 兜底分支永远执行不到。
	content := extractStreamingBodyByJsonPath(data, AnswerPathOpenAIStreaming, rule)
	contentStr := ""
	if content != nil {
		contentStr = fmt.Sprint(content)
	}
	claudeContent, claudeReasoning := "", ""
	isAnthropicRequest := isAnthropicMessagesPath(ctx.GetStringContext(RequestPath, ""))
	if isAnthropicRequest {
		claudeContent, claudeReasoning = extractClaudeStreamingText(data)
		contentStr += claudeContent
	}
	log.Infof("[AI-STAT-DEBUG] extractStreamingMessage: raw content len=%d (claude=%d)", len(contentStr), len(claudeContent))

	// 2. OpenAI reasoning 从逐 chunk 缓存读取；Anthropic thinking_delta
	// 直接从完整流式 buffer 聚合，避免 SSE 跨 chunk 截断造成遗漏。
	reasoningStr := claudeReasoning
	if reasoningBuf, ok := ctx.GetContext(CtxStreamingReasoning).(string); ok && reasoningBuf != "" {
		reasoningStr += reasoningBuf
		log.Infof("[AI-STAT-DEBUG] extractStreamingMessage: reasoning from context cache, len=%d", len(reasoningBuf))
	}

	// 3. 从 context 缓存中读取 function_call
	funcCallObj := map[string]string{}
	if funcCallBuf, ok := ctx.GetContext(CtxStreamingFuncCallData).(string); ok && funcCallBuf != "" {
		var fc map[string]interface{}
		if err := json.Unmarshal([]byte(funcCallBuf), &fc); err == nil {
			if name, ok := fc["name"].(string); ok {
				funcCallObj["name"] = name
			}
			if args, ok := fc["arguments"].(string); ok {
				funcCallObj["arguments"] = args
			}
		} else {
			funcCallObj["name"] = funcCallBuf
		}
		log.Infof("[AI-STAT-DEBUG] extractStreamingMessage: function_call from context cache")
	}

	// 4. 从 context 缓存中读取 OpenAI 结构化 tool_calls。Anthropic 工具调用
	// 优先从完整流式 buffer 重新聚合，避免增量回调遇到半个 SSE 事件时漏数据，
	// 同时避免在已有缓存上重复追加 partial_json。
	var toolCalls []ToolCall
	if buffer, ok := ctx.GetContext(CtxStreamingToolCallsBuffer).(*StreamingToolCallsBuffer); ok {
		toolCalls = getToolCallsFromBuffer(buffer)
		log.Infof("[AI-STAT-DEBUG] extractStreamingMessage: tool_calls from context buffer, count=%d", len(toolCalls))
	}
	if isAnthropicRequest {
		claudeToolCallsBuffer := extractClaudeStreamingToolCalls(data, nil)
		if claudeToolCalls := getToolCallsFromBuffer(claudeToolCallsBuffer); len(claudeToolCalls) > 0 {
			toolCalls = claudeToolCalls
			log.Infof("[AI-STAT-DEBUG] extractStreamingMessage: Claude tool_calls rebuilt from full stream, count=%d", len(toolCalls))
		}
	}

	log.Infof("[AI-STAT-DEBUG] extractStreamingMessage: final content=%d reasoning=%d",
		len(contentStr), len(reasoningStr))

	result := map[string]interface{}{
		"content":       contentStr,
		"reasoning":     reasoningStr,
		"tool_calls":    toolCalls,
		"function_call": "",
	}
	if len(funcCallObj) > 0 {
		result["function_call"] = funcCallObj
	}

	jsonBytes, err := json.Marshal(result)
	if err != nil {
		log.Warnf("[extractStreamingMessage] marshal failed: %v", err)
		return contentStr
	}
	log.Infof("[AI-STAT-DEBUG] extractStreamingMessage: final JSON len=%d", len(jsonBytes))
	return string(jsonBytes)
}

// extractStreamingReasoning 从流式 chunk 中提取 reasoning。
// 尝试多个路径：delta.reasoning / delta.reasoning_content / message.reasoning
// 某些模型（如 DeepSeek）在流式响应中将 reasoning 放在 message 中而非 delta 中。
func extractStreamingReasoning(data []byte) interface{} {
	paths := []string{
		"choices.0.delta.reasoning",
		"choices.0.delta.reasoning_content",
		"choices.0.message.reasoning",
		"choices.0.message.reasoning_content",
	}
	for _, path := range paths {
		if value := extractStreamingBodyByJsonPath(data, path, RuleAppend); value != nil && fmt.Sprint(value) != "" {
			return value
		}
	}
	return nil
}

// extractStreamingToolCallsSimple 从流式 chunk 中提取 tool_calls。
// 尝试 delta.tool_calls 和 message.tool_calls 两个路径。
func extractStreamingToolCallsSimple(data []byte) interface{} {
	paths := []string{
		"choices.0.delta.tool_calls",
		"choices.0.message.tool_calls",
	}
	for _, path := range paths {
		if value := extractStreamingBodyByJsonPath(data, path, RuleAppend); value != nil && fmt.Sprint(value) != "" {
			return value
		}
	}
	return nil
}

// extractStreamingFunctionCall 从流式 chunk 中提取 function_call。
// 尝试 delta.function_call 和 message.function_call 两个路径。
func extractStreamingFunctionCall(data []byte) interface{} {
	paths := []string{
		"choices.0.delta.function_call",
		"choices.0.message.function_call",
	}
	for _, path := range paths {
		if value := extractStreamingBodyByJsonPath(data, path, RuleAppend); value != nil && fmt.Sprint(value) != "" {
			return value
		}
	}
	return nil
}

func getBuiltinAttributeFallback(ctx wrapper.HttpContext, config AIStatisticsConfig, key, source string, body []byte, rule string) interface{} {
	log.Infof("[AI-STAT-DEBUG] getBuiltinFallback START: key=%s source=%s bodyLen=%d", key, source, len(body))
	switch key {
	case BuiltinQuestionKey, SeparateQuestionKey:
		if source == RequestBody {
			// 优先尝试通用 chat/completions 格式
			// 如果是多模态数组，提取所有 text 类型内容，避免 image base64 占用空间
			if texts := extractTextFromMultimodalContent(body); texts != "" {
				log.Infof("[AI-STAT-DEBUG] question extracted from multimodal text, len=%d", len(texts))
				return texts
			}
			if value := gjson.GetBytes(body, QuestionPathOpenAI).Value(); value != nil && value != "" {
				log.Infof("[AI-STAT-DEBUG] question extracted from QuestionPathOpenAI, type=%T len=%d", value, len(fmt.Sprint(value)))
				return value
			}

			// Embedding 模型: input 字段（string 或 string array）
			if value := gjson.GetBytes(body, QuestionPathEmbedding).Value(); value != nil && value != "" {
				strValue := fmt.Sprint(value)
				log.Infof("[AI-STAT-DEBUG] question extracted from QuestionPathEmbedding, type=%T raw len=%d", value, len(strValue))
				return strValue
			}
			// Rerank 模型: 组合 query + documents
			if value := extractRerankQuestion(body); value != nil && value != "" {
				log.Infof("[AI-STAT-DEBUG] question extracted from extractRerankQuestion, type=%T len=%d", value, len(fmt.Sprint(value)))
				return value
			}
			log.Infof("[AI-STAT-DEBUG] question: all extraction paths failed")
		}
	case BuiltinSystemKey:
		if source == RequestBody {
			systemValue := gjson.GetBytes(body, SystemPathClaude)
			if systemValue.Exists() && systemValue.IsArray() {
				// Anthropic 也允许 system 为 text 内容块数组（可带 cache_control）。
				var systemTexts []string
				for _, block := range systemValue.Array() {
					if block.Get("type").String() == "text" {
						if text := block.Get("text").String(); text != "" {
							systemTexts = append(systemTexts, text)
						}
					}
				}
				if len(systemTexts) > 0 {
					return strings.Join(systemTexts, "\n")
				}
			}
			if value := systemValue.Value(); value != nil && value != "" {
				return fmt.Sprint(value)
			}
		}
	case BuiltinAnswerKey, SeparateAnswerKey:
		if source == ResponseStreamingBody {
			// 优先提取 content + tool_calls 合并（工具调用场景）
			if value := extractStreamingMessage(ctx, body, rule); value != nil && value != "" {
				log.Infof("[AI-STAT-DEBUG] answer extracted from streaming message, type=%T len=%d", value, len(fmt.Sprint(value)))
				return value
			}
			// 兜底：只提取 content
			if value := extractStreamingBodyByJsonPath(body, AnswerPathOpenAIStreaming, rule); value != nil && value != "" {
				contentStr := fmt.Sprint(value)
				log.Infof("[AI-STAT-DEBUG] answer extracted from OpenAI streaming content, raw len=%d", len(contentStr))
				answerMap := map[string]interface{}{
					"content":       contentStr,
					"reasoning":     "",
					"tool_calls":    []interface{}{},
					"function_call": "",
				}
				jsonBytes, _ := json.Marshal(answerMap)
				return string(jsonBytes)
			}
			if value := extractStreamingBodyByJsonPath(body, AnswerPathClaudeStreaming, rule); value != nil && value != "" {
				contentStr := fmt.Sprint(value)
				log.Infof("[AI-STAT-DEBUG] answer extracted from Claude streaming, raw len=%d", len(contentStr))
				answerMap := map[string]interface{}{
					"content":       contentStr,
					"reasoning":     "",
					"tool_calls":    []interface{}{},
					"function_call": "",
				}
				jsonBytes, _ := json.Marshal(answerMap)
				return string(jsonBytes)
			}
		} else if source == ResponseBody {
			// 优先从完整 message 中提取（工具调用场景：content + tool_calls + reasoning）
			if value := extractOpenAIMessage(body); value != nil && value != "" {
				log.Infof("[AI-STAT-DEBUG] answer extracted from OpenAI message, type=%T len=%d", value, len(fmt.Sprint(value)))
				return value
			}
			// Anthropic content 是数组，必须按 type 聚合所有内容块，不能只读
			// content.0.text；否则 thinking 在第一个块时会丢失真实 answer。
			if value := extractClaudeMessage(body); value != nil && value != "" {
				log.Infof("[AI-STAT-DEBUG] answer extracted from Claude content blocks, type=%T len=%d", value, len(fmt.Sprint(value)))
				return value
			}
			// 兜底：只提取完整 content。
			if value := gjson.GetBytes(body, AnswerPathOpenAINonStreaming).Value(); value != nil && value != "" {
				contentStr := fmt.Sprint(value)
				log.Infof("[AI-STAT-DEBUG] answer extracted from OpenAI content fallback, raw len=%d", len(contentStr))
				// 对超长 content 截断并包装为固定格式 JSON
				answerMap := map[string]interface{}{
					"content":       contentStr,
					"reasoning":     "",
					"tool_calls":    []interface{}{},
					"function_call": "",
				}
				jsonBytes, _ := json.Marshal(answerMap)
				return string(jsonBytes)
			}
			if value := gjson.GetBytes(body, AnswerPathClaudeNonStreaming).Value(); value != nil && value != "" {
				contentStr := fmt.Sprint(value)
				log.Infof("[AI-STAT-DEBUG] answer extracted from Claude non-streaming, raw len=%d", len(contentStr))
				answerMap := map[string]interface{}{
					"content":       contentStr,
					"reasoning":     "",
					"tool_calls":    []interface{}{},
					"function_call": "",
				}
				jsonBytes, _ := json.Marshal(answerMap)
				return string(jsonBytes)
			}
			// Embedding 模型: 提取 data 摘要和 usage
			if value := extractEmbeddingAnswer(body); value != nil && value != "" {
				log.Infof("[AI-STAT-DEBUG] answer extracted from Embedding, type=%T len=%d", value, len(fmt.Sprint(value)))
				return value
			}

			// Rerank 模型：保留完整 results 字段。
			if value := gjson.GetBytes(body, AnswerPathRerank).Value(); value != nil && value != "" {
				resultStr := fmt.Sprint(value)
				log.Infof("[AI-STAT-DEBUG] answer extracted from Rerank, type=%T raw len=%d", value, len(resultStr))
				return resultStr
			}
			log.Infof("[AI-STAT-DEBUG] answer: all extraction paths failed for source=%s", source)
		}
	case BuiltinToolCallsKey:
		if config.hasSeparateAnswer() {
			// tool_calls 已由独立 ai-answer 承载，不再生成平级属性。
			return nil
		}
		if source == ResponseStreamingBody {
			// 默认模式维持原行为：tool_calls 合并到 answer，避免重复。
			return nil
		} else if source == ResponseBody {
			if value := gjson.GetBytes(body, ToolCallsPathNonStreaming).Value(); value != nil {
				return value
			}
		}
	case BuiltinReasoningKey:
		if config.hasSeparateAnswer() {
			// reasoning 已由独立 ai-answer 承载，不再生成平级属性。
			return nil
		}
		if source == ResponseStreamingBody {
			// 默认模式维持原行为：reasoning 合并到 answer，避免重复。
			return nil
		} else if source == ResponseBody {
			// 非 JSON 格式
			if value := gjson.GetBytes(body, ReasoningPathNonStreaming).Value(); value != nil && value != "" {
				return value
			}
			if value := gjson.GetBytes(body, ReasoningPathNonStreamingAlt).Value(); value != nil && value != "" {
				return value
			}
			// SSE 格式 fallback（body 可能是 SSE 聚合结果）
			if value := extractStreamingBodyByJsonPath(body, ReasoningPathNonStreaming, RuleAppend); value != nil && value != "" {
				return value
			}
			if value := extractStreamingBodyByJsonPath(body, ReasoningPathNonStreamingAlt, RuleAppend); value != nil && value != "" {
				return value
			}
		}
	case BuiltinFunctionCallKey:
		if config.hasSeparateAnswer() {
			// function_call 已由独立 ai-answer 承载，不再生成平级属性。
			return nil
		}
		if source == ResponseStreamingBody {
			// 默认模式维持原行为：function_call 合并到 answer，避免重复。
			return nil
		} else if source == ResponseBody {
			// 非 JSON 格式
			if value := gjson.GetBytes(body, FunctionCallPathNonStreaming).Value(); value != nil {
				return value
			}
			// SSE 格式 fallback
			if value := extractStreamingBodyByJsonPath(body, "choices.0.message.function_call", RuleAppend); value != nil && fmt.Sprint(value) != "" {
				return value
			}
		}
	case BuiltinReasoningTokens:
		if source == ResponseBody || source == ResponseStreamingBody {
			if outputTokenDetails, ok := ctx.GetContext(tokenusage.CtxKeyOutputTokenDetails).(map[string]int64); ok {
				if reasoningTokens, exists := outputTokenDetails["reasoning_tokens"]; exists {
					return reasoningTokens
				}
			}
		}
	case BuiltinCachedTokens:
		if source == ResponseBody || source == ResponseStreamingBody {
			if inputTokenDetails, ok := ctx.GetContext(tokenusage.CtxKeyInputTokenDetails).(map[string]int64); ok {
				if cachedTokens, exists := inputTokenDetails["cached_tokens"]; exists {
					return cachedTokens
				}
			}
		}
	case BuiltinInputTokenDetails:
		if source == ResponseBody || source == ResponseStreamingBody {
			if inputTokenDetails, ok := ctx.GetContext(tokenusage.CtxKeyInputTokenDetails).(map[string]int64); ok {
				return inputTokenDetails
			}
		}
	case BuiltinOutputTokenDetails:
		if source == ResponseBody || source == ResponseStreamingBody {
			if outputTokenDetails, ok := ctx.GetContext(tokenusage.CtxKeyOutputTokenDetails).(map[string]int64); ok {
				return outputTokenDetails
			}
		}
	}
	return nil
}

func extractStreamingBodyByJsonPath(data []byte, jsonPath string, rule string) interface{} {
	chunks := bytes.Split(bytes.TrimSpace(wrapper.UnifySSEChunk(data)), []byte("\n\n"))
	var value interface{}
	if rule == RuleFirst {
		for _, chunk := range chunks {
			jsonObj := gjson.GetBytes(chunk, jsonPath)
			if isNonEmptyJSONValue(jsonObj) {
				value = jsonObj.Value()
				break
			}
		}
	} else if rule == RuleReplace {
		for _, chunk := range chunks {
			jsonObj := gjson.GetBytes(chunk, jsonPath)
			if isNonEmptyJSONValue(jsonObj) {
				value = jsonObj.Value()
			}
		}
	} else if rule == RuleAppend {
		var strValue string
		for _, chunk := range chunks {
			jsonObj := gjson.GetBytes(chunk, jsonPath)
			if jsonObj.Exists() {
				strValue += jsonObj.String()
			}
		}
		value = strValue
	} else {
		log.Errorf("unsupported rule type: %s", rule)
	}
	return value
}

func isNonEmptyJSONValue(result gjson.Result) bool {
	if !result.Exists() {
		return false
	}
	value := result.Value()
	if value == nil || value == "" {
		return false
	}
	return true
}

func shouldLogDebug() bool {
	value, err := proxywasm.CallForeignFunction("get_log_level", nil)
	if err != nil {
		return false
	}
	if len(value) < 4 {
		return false
	}
	envoyLogLevel := binary.LittleEndian.Uint32(value[:4])
	return envoyLogLevel == LogLevelTrace || envoyLogLevel == LogLevelDebug
}

func debugLogAiLog(ctx wrapper.HttpContext) {
	if !shouldLogDebug() {
		return
	}

	userAttrs := make(map[string]interface{})

	if question := ctx.GetUserAttribute("question"); question != nil {
		userAttrs["question"] = question
	}
	if system := ctx.GetUserAttribute("system"); system != nil {
		userAttrs["system"] = system
	}
	if answer := ctx.GetUserAttribute("answer"); answer != nil {
		userAttrs["answer"] = answer
	}
	if reasoning := ctx.GetUserAttribute("reasoning"); reasoning != nil {
		userAttrs["reasoning"] = reasoning
	}
	if toolCalls := ctx.GetUserAttribute("tool_calls"); toolCalls != nil {
		userAttrs["tool_calls"] = toolCalls
	}
	if funcCall := ctx.GetUserAttribute("function_call"); funcCall != nil {
		userAttrs["function_call"] = funcCall
	}
	if messages := ctx.GetUserAttribute("messages"); messages != nil {
		userAttrs["messages"] = messages
	}
	if sessionId := ctx.GetUserAttribute("session_id"); sessionId != nil {
		userAttrs["session_id"] = sessionId
	}
	if model := ctx.GetUserAttribute("model"); model != nil {
		userAttrs["model"] = model
	}
	if consumer := ctx.GetUserAttribute("consumer"); consumer != nil {
		userAttrs["consumer"] = consumer
	}
	if inputToken := ctx.GetUserAttribute("input_token"); inputToken != nil {
		userAttrs["input_token"] = inputToken
	}
	if outputToken := ctx.GetUserAttribute("output_token"); outputToken != nil {
		userAttrs["output_token"] = outputToken
	}
	if totalToken := ctx.GetUserAttribute("total_token"); totalToken != nil {
		userAttrs["total_token"] = totalToken
	}
	if chatId := ctx.GetUserAttribute("chat_id"); chatId != nil {
		userAttrs["chat_id"] = chatId
	}
	if responseType := ctx.GetUserAttribute("response_type"); responseType != nil {
		userAttrs["response_type"] = responseType
	}
	if llmFirstTokenDuration := ctx.GetUserAttribute("llm_first_token_duration"); llmFirstTokenDuration != nil {
		userAttrs["llm_first_token_duration"] = llmFirstTokenDuration
	}
	if llmServiceDuration := ctx.GetUserAttribute("llm_service_duration"); llmServiceDuration != nil {
		userAttrs["llm_service_duration"] = llmServiceDuration
	}
	if reasoningTokens := ctx.GetUserAttribute("reasoning_tokens"); reasoningTokens != nil {
		userAttrs["reasoning_tokens"] = reasoningTokens
	}
	if cachedTokens := ctx.GetUserAttribute("cached_tokens"); cachedTokens != nil {
		userAttrs["cached_tokens"] = cachedTokens
	}
	if inputTokenDetails := ctx.GetUserAttribute("input_token_details"); inputTokenDetails != nil {
		userAttrs["input_token_details"] = inputTokenDetails
	}
	if outputTokenDetails := ctx.GetUserAttribute("output_token_details"); outputTokenDetails != nil {
		userAttrs["output_token_details"] = outputTokenDetails
	}

	logJson, _ := json.Marshal(userAttrs)
	log.Debugf("[ai_log] attributes to be written: %s", string(logJson))
}

func setSpanAttribute(key string, value interface{}) {
	if value != "" {
		traceSpanTag := wrapper.TraceSpanTagPrefix + key
		if e := proxywasm.SetProperty([]string{traceSpanTag}, []byte(fmt.Sprint(value))); e != nil {
			log.Warnf("failed to set %s in filter state: %v", traceSpanTag, e)
		}
	} else {
		log.Debugf("failed to write span attribute [%s], because it's value is empty", key)
	}
}

// isErrorResponse checks whether the LLM response indicates an error.
// Detects errors by:
//  1. Response body contains non-null "error" field at root level (OpenAI/Anthropic format).
//     Handles both raw JSON and SSE "data: " prefixed chunks, including multi-event
//     streaming buffers.
//  2. HTTP status code >= 400 as fallback when body is empty.
//
// Note: some providers (e.g. Anthropic streaming responses) emit {"error":""}
// even on success; an empty-string error is treated as not-an-error to avoid
// false positives.
func isErrorResponse(body []byte) bool {
	if len(body) > 0 {
		// SSE chunks are prefixed with "data: "; accumulated buffers contain
		// multiple SSE events separated by \n\n. Split and check each event.
		trimmed := bytes.TrimSpace(body)
		if bytes.HasPrefix(trimmed, []byte("data: ")) {
			for _, event := range bytes.Split(trimmed, []byte("\n\n")) {
				jsonBody := bytes.TrimSpace(event)
				if bytes.HasPrefix(jsonBody, []byte("data: ")) {
					jsonBody = jsonBody[len("data: "):]
				}
				if hasErrorField(jsonBody) {
					return true
				}
			}
			return false
		}
		return hasErrorField(body)
	}
	// Fallback: check HTTP status code for errors with empty body (connection reset, timeout, etc.)
	if len(body) == 0 {
		if statusCode, err := proxywasm.GetHttpResponseHeader(":status"); err == nil {
			if code, err := strconv.Atoi(statusCode); err == nil && code >= 400 {
				return true
			}
		}
	}
	return false
}

// hasErrorField checks whether a JSON body contains a non-null, non-empty-string "error" field.
func hasErrorField(jsonBody []byte) bool {
	errorVal := gjson.GetBytes(jsonBody, "error")
	if errorVal.Exists() && errorVal.Value() != nil {
		if errorVal.Type == gjson.String && errorVal.String() == "" {
			return false
		}
		return true
	}
	return false
}

func writeMetric(ctx wrapper.HttpContext, config AIStatisticsConfig, body []byte) {
	var ok bool
	var route, cluster, model string
	// Read consumer from context (backed up in request phase).
	// Fallback to property if context value is missing.
	consumer := ctx.GetStringContext(CtxConsumerValue, "")
	if consumer == "" {
		if raw, err := proxywasm.GetProperty([]string{"ai_statistics_consumer"}); err == nil && len(raw) > 0 {
			consumer = string(raw)
		}
	}
	if consumer == "" {
		consumer = "none"
	}
	route, ok = ctx.GetContext(RouteName).(string)
	if !ok {
		log.Info("RouteName type assert failed, skip metric record")
		return
	}
	cluster, ok = ctx.GetContext(ClusterName).(string)
	if !ok {
		log.Info("ClusterName type assert failed, skip metric record")
		return
	}

	modelStr := "-"
	if m := ctx.GetUserAttribute(tokenusage.CtxKeyModel); m != nil {
		if ms, ok := m.(string); ok && ms != "" {
			modelStr = ms
		}
	}
	if modelStr == "-" {
		if rm, ok := ctx.GetContext(tokenusage.CtxKeyRequestModel).(string); ok && rm != "" {
			modelStr = rm
		}
	}
	sourceIP := "unknown"
	sourceIPByAttribute, ok := ctx.GetUserAttribute(SourceIP).(string)
	if !ok {
		log.Warnf("attribute 'sourceIP' does not exist or is not a string")
	} else {
		sourceIP = sourceIPByAttribute
		log.Debugf("sourceIP is %v", sourceIP)
	}

	// 失败计数不依赖 usage；即使 disable_openai_usage=true 也必须记录。
	// 保留当前定制的 Source IP 标签和 Redis 写入路径。
	if isErrorResponse(body) || ctx.GetBoolContext("hasStreamError", false) {
		config.incrementCounter(generateMetricName(route, cluster, modelStr, consumer, sourceIP, LLMFailureCount), 1)
	}

	if config.disableOpenaiUsage {
		return
	}

	if ctx.GetUserAttribute(tokenusage.CtxKeyModel) == nil || ctx.GetUserAttribute(tokenusage.CtxKeyInputToken) == nil || ctx.GetUserAttribute(tokenusage.CtxKeyOutputToken) == nil || ctx.GetUserAttribute(tokenusage.CtxKeyTotalToken) == nil {
		log.Info("get usage information failed, skip metric record")
		return
	}
	model, ok = ctx.GetUserAttribute(tokenusage.CtxKeyModel).(string)
	if !ok {
		log.Info("Model type assert failed, skip metric record")
		return
	}

	if inputToken, ok := convertToUInt(ctx.GetUserAttribute(tokenusage.CtxKeyInputToken)); ok {
		config.incrementCounter(generateMetricName(route, cluster, model, consumer, sourceIP, tokenusage.CtxKeyInputToken), inputToken)
	} else {
		log.Info("InputToken type assert failed, skip metric record")
	}
	if outputToken, ok := convertToUInt(ctx.GetUserAttribute(tokenusage.CtxKeyOutputToken)); ok {
		config.incrementCounter(generateMetricName(route, cluster, model, consumer, sourceIP, tokenusage.CtxKeyOutputToken), outputToken)
	} else {
		log.Info("OutputToken type assert failed, skip metric record")
	}
	if totalToken, ok := convertToUInt(ctx.GetUserAttribute(tokenusage.CtxKeyTotalToken)); ok {
		config.incrementCounter(generateMetricName(route, cluster, model, consumer, sourceIP, tokenusage.CtxKeyTotalToken), totalToken)
	} else {
		log.Info("TotalToken type assert failed, skip metric record")
	}

	var llmFirstTokenDuration, llmServiceDuration uint64
	if ctx.GetUserAttribute(LLMFirstTokenDuration) != nil {
		llmFirstTokenDuration, ok = convertToUInt(ctx.GetUserAttribute(LLMFirstTokenDuration))
		if !ok {
			log.Info("LLMFirstTokenDuration type assert failed")
			return
		}
		config.incrementCounter(generateMetricName(route, cluster, model, consumer, sourceIP, LLMFirstTokenDuration), llmFirstTokenDuration)
		config.incrementCounter(generateMetricName(route, cluster, model, consumer, sourceIP, LLMStreamDurationCount), 1)
	}
	if ctx.GetUserAttribute(LLMServiceDuration) != nil {
		llmServiceDuration, ok = convertToUInt(ctx.GetUserAttribute(LLMServiceDuration))
		if !ok {
			log.Warnf("LLMServiceDuration type assert failed")
			return
		}
		config.incrementCounter(generateMetricName(route, cluster, model, consumer, sourceIP, LLMServiceDuration), llmServiceDuration)
		config.incrementCounter(generateMetricName(route, cluster, model, consumer, sourceIP, LLMDurationCount), 1)
	}
}

func classifyFailure(statusCode, codeDetails, transportFailure string, isFallbackRoute bool) string {
	code, _ := strconv.Atoi(statusCode)

	if code >= 200 && code < 400 {
		return ""
	}

	lowerDetails := strings.ToLower(codeDetails)
	lowerTransport := strings.ToLower(transportFailure)

	if transportFailure != "" {
		switch {
		case strings.Contains(lowerTransport, "connection refused"):
			return "upstream_connection_refused"
		case strings.Contains(lowerTransport, "no healthy host"):
			return "upstream_no_healthy_host"
		case strings.Contains(lowerTransport, "timeout") || strings.Contains(lowerTransport, "timed out"):
			if strings.Contains(lowerTransport, "connect") {
				return "upstream_connect_timeout"
			}
			return "upstream_response_timeout"
		case strings.Contains(lowerTransport, "tls") || strings.Contains(lowerTransport, "certificate") || strings.Contains(lowerTransport, "ssl"):
			return "upstream_tls_failure"
		default:
			return "upstream_transport_failure: " + transportFailure
		}
	}

	switch {
	case code == 401:
		if strings.Contains(lowerDetails, "jwt") {
			return "auth_jwt_invalid"
		}
		if strings.Contains(lowerDetails, "ext_authz") || strings.Contains(lowerDetails, "auth") {
			return "auth_api_key_invalid"
		}
		return "auth_unauthorized"
	case code == 403:
		if strings.Contains(lowerDetails, "ext_authz") || strings.Contains(lowerDetails, "auth") {
			return "auth_forbidden"
		}
		if strings.Contains(lowerDetails, "ratelimit") || strings.Contains(lowerDetails, "rate_limit") {
			return "rate_limited"
		}
		if strings.Contains(lowerDetails, "rbac") {
			return "rbac_denied"
		}
		return "forbidden"
	case code == 429:
		return "rate_limited"
	}

	if code == 404 {
		// In fallback route scenario, 404 means the request didn't match any real route
		// (the catch-all route forwarded to a dummy upstream which returns 404)
		if isFallbackRoute {
			return "route_not_found"
		}
		if strings.Contains(lowerDetails, "no_route") || strings.Contains(lowerDetails, "no cluster") {
			return "route_not_found"
		}
		return "route_not_found"
	}

	if code == 408 {
		return "request_timeout"
	}

	if code >= 500 && code < 600 {
		if strings.Contains(lowerDetails, "via_upstream") {
			return "upstream_service_error"
		}
		if strings.Contains(lowerDetails, "connect_timeout") || strings.Contains(lowerDetails, "connect timeout") {
			return "upstream_connect_timeout"
		}
		if strings.Contains(lowerDetails, "connection_failure") || strings.Contains(lowerDetails, "connection failure") {
			return "upstream_connection_failure"
		}
		if strings.Contains(lowerDetails, "upstream_reset") || strings.Contains(lowerDetails, "upstream reset") {
			return "upstream_reset"
		}
		if strings.Contains(lowerDetails, "remote_disconnect") || strings.Contains(lowerDetails, "remote disconnect") {
			return "upstream_remote_disconnect"
		}
		if strings.Contains(lowerDetails, "no_route") || strings.Contains(lowerDetails, "no cluster") {
			return "gateway_no_route"
		}
		if strings.Contains(lowerDetails, "overload") {
			return "gateway_overload"
		}
		if strings.Contains(lowerDetails, "local_reply") || strings.Contains(lowerDetails, "local reply") {
			return "gateway_local_error"
		}
		return fmt.Sprintf("server_error_%d", code)
	}

	if code >= 400 && code < 500 {
		return fmt.Sprintf("client_error_%d", code)
	}

	if code == 0 {
		return "unknown"
	}
	return fmt.Sprintf("error_status_%d", code)
}

func getSourceIP(ctx wrapper.HttpContext) string {
	if v := ctx.GetUserAttribute(SourceIP); v != nil {
		if s, ok := v.(string); ok && s != "" && s != "unknown" {
			return s
		}
	}
	if bs, err := proxywasm.GetProperty([]string{"source", "address"}); err == nil && len(bs) > 0 {
		if ip := parseIP(string(bs)); isValidIP(ip) {
			return ip
		}
	}
	if xff, err := proxywasm.GetHttpRequestHeader("X-Forwarded-For"); err == nil && xff != "" {
		ips := strings.Split(xff, ",")
		for _, ip := range ips {
			if clean := strings.TrimSpace(ip); isValidIP(clean) {
				return clean
			}
		}
	}
	return "unknown"
}

// unmarshalAILogFilterState 同时兼容原始 JSON 对象和
// WriteUserAttributeToLogWithKey 使用的 JSON 转义字符串。
func unmarshalAILogFilterState(raw []byte, aiLog *map[string]interface{}) error {
	if err := json.Unmarshal(raw, aiLog); err == nil {
		return nil
	}

	// SDK 写入的是不带最外层引号的转义内容，例如 {\"model\":\"deepseek\"}。
	unescaped := wrapper.UnmarshalStr(fmt.Sprintf(`"%s"`, string(raw)))
	if unescaped == "" && len(raw) > 0 {
		return errors.New("failed to unescape ai_log filter state")
	}
	return json.Unmarshal([]byte(unescaped), aiLog)
}

func writeRawAILogToFilterState(aiLog map[string]interface{}) {
	if aiLog == nil {
		aiLog = make(map[string]interface{})
	}
	rawJSON, err := json.Marshal(aiLog)
	if err != nil {
		log.Warnf("failed to marshal ai_log for filter state: %v", err)
		return
	}

	// 与 WriteUserAttributeToLogWithKey 保持一致：FilterState 中保存转义后的
	// JSON 内容，Access Log 才能安全地放入带引号的 ai_log 字符串字段。
	marshalledJSON := wrapper.MarshalStr(string(rawJSON))
	if marshalledJSON == "" && len(rawJSON) > 0 {
		log.Warn("failed to escape ai_log for filter state")
		return
	}
	if err := proxywasm.SetProperty([]string{"ai_log"}, []byte(marshalledJSON)); err != nil {
		log.Warnf("failed to set wasm.ai_log filter state: %v", err)
	}
}

// appendToAILogFilterState 增量更新 wasm.ai_log filter state。
// 先读取已有的 ai_log，合并新字段后再写回。用于在 request 阶段逐步构建 ai_log，
// 确保 500/error 场景下 ai_log 至少有 request 阶段能获取的数据。
func appendToAILogFilterState(updates map[string]interface{}) {
	merged := make(map[string]interface{})
	// 先读取已有的 ai_log（如果存在）
	if raw, err := proxywasm.GetProperty([]string{"ai_log"}); err == nil && len(raw) > 0 {
		if err := unmarshalAILogFilterState(raw, &merged); err != nil {
			log.Debugf("appendToAILogFilterState: failed to unmarshal existing ai_log: %v", err)
		}
	}
	// 合并新字段
	for k, v := range updates {
		merged[k] = v
	}
	writeRawAILogToFilterState(merged)
}

// writeStringToFilterState 将字段包装为单键 JSON 对象写入 Envoy filter state。
// 例如: key="model", value="DeepSeek" 会存储为 {"model":"DeepSeek"}。
// 配合 accessLogFormat 中 "model": %FILTER_STATE(wasm.model:PLAIN)% 使用（不加引号），
// Envoy 会直接将 JSON 对象嵌入外层日志，避免字符串转义问题。
func writeStringToFilterState(key, value string) {
	if value == "" {
		value = "-"
	}
	// 包装为单键 JSON 对象，例如 {"model":"DeepSeek-R1"}
	obj := map[string]string{key: value}
	rawJSON, err := json.Marshal(obj)
	if err != nil {
		log.Warnf("failed to marshal JSON object for key %s: %v", key, err)
		return
	}
	if err := proxywasm.SetProperty([]string{key}, rawJSON); err != nil {
		log.Warnf("failed to set filter state wasm.%s: %v", key, err)
	} else {
		log.Infof("successfully set filter state wasm.%s = %s", key, string(rawJSON))
	}
}

// writeTopLevelFields 把 record 中的核心字段以及 ai_log 中的关键业务字段，
// 作为独立的 filter state 项写入，供 accessLogFormat 直接平级引用。
// 本函数仅做"额外的冗余输出"，不影响原有的 ai_log 整体 stdout 日志链路。
func writeTopLevelFields(record *AILogRecord) {
	if record == nil {
		return
	}

	// === 从 record 提取的元数据（请求级）===
	writeStringToFilterState("model", record.Model)
	writeStringToFilterState("consumer", record.Consumer)
	writeStringToFilterState("source_ip", record.SourceIP)
	writeStringToFilterState("route_name", record.Route)
	writeStringToFilterState("request_path", record.RequestPath)
	writeStringToFilterState("request_method", record.RequestMethod)
	writeStringToFilterState("status_code", strconv.Itoa(record.StatusCode))
	if record.RequestSuccess {
		writeStringToFilterState("request_success", "true")
	} else {
		writeStringToFilterState("request_success", "false")
	}
	writeStringToFilterState("failure_reason", record.FailureReason)
	writeStringToFilterState("backend_upstream_address", record.BackendUpstreamAddress)
	writeStringToFilterState("response_type", record.ResponseType)
	writeStringToFilterState("session_id", record.SessionID)

	// === 从 ai_log 提取的 AI 业务字段 ===
	if record.AILog != nil {
		if v, ok := record.AILog["question"]; ok {
			writeStringToFilterState("question", fmt.Sprint(v))
		}
		if v, ok := record.AILog["answer"]; ok {
			writeStringToFilterState("answer", fmt.Sprint(v))
		}
		if v, ok := record.AILog["system"]; ok {
			writeStringToFilterState("system", fmt.Sprint(v))
		}
		if v, ok := record.AILog["reasoning"]; ok {
			writeStringToFilterState("reasoning", fmt.Sprint(v))
		}
		if v, ok := record.AILog["tool_calls"]; ok {
			writeStringToFilterState("tool_calls", fmt.Sprint(v))
		}
		if v, ok := record.AILog["chat_id"]; ok {
			writeStringToFilterState("chat_id", fmt.Sprint(v))
		}
		if v, ok := record.AILog["chat_round"]; ok {
			writeStringToFilterState("chat_round", fmt.Sprint(v))
		}
		if v, ok := record.AILog["input_token"]; ok {
			writeStringToFilterState("input_token", fmt.Sprint(v))
		}
		if v, ok := record.AILog["output_token"]; ok {
			writeStringToFilterState("output_token", fmt.Sprint(v))
		}
		if v, ok := record.AILog["total_token"]; ok {
			writeStringToFilterState("total_token", fmt.Sprint(v))
		}
		if v, ok := record.AILog["llm_service_duration"]; ok {
			writeStringToFilterState("llm_service_duration", fmt.Sprint(v))
		}
		if v, ok := record.AILog["llm_first_token_duration"]; ok {
			writeStringToFilterState("llm_first_token_duration", fmt.Sprint(v))
		}
	}
}

func outputAILog(ctx wrapper.HttpContext, config AIStatisticsConfig) {
	log.Debugf("[AI-LOG] building success log record...")
	record := buildAILogRecord(ctx, config)
	log.Debugf("[AI-LOG] record built: status=%d model=%s consumer=%s success=%v", record.StatusCode, record.Model, record.Consumer, record.RequestSuccess)

	// buildAILogRecord 内部已统一调用 writeRawAILogToFilterState 和 writeTopLevelFields，
	// 这里直接序列化输出即可，无需重复写入 filter state。
	recordBytes, err := json.Marshal(record)
	if err != nil {
		log.Errorf("[AI-LOG] failed to marshal AI log: %v", err)
		return
	}
	log.Infof("[AILOG] %s", string(recordBytes))
	log.Debugf("[AI-LOG] success log output complete, size=%d bytes", len(recordBytes))
}

func outputAILogFailure(ctx wrapper.HttpContext, config AIStatisticsConfig) {
	log.Debugf("[AI-LOG] building failure log record...")
	record := buildAILogRecord(ctx, config)
	record.RequestSuccess = false
	if record.FailureReason == "" {
		record.FailureReason = ctx.GetStringContext(CtxFailureReason, "")
	}
	if record.StatusCode == 0 {
		if sc := ctx.GetStringContext(ResponseStatusCode, "0"); sc != "" {
			record.StatusCode, _ = strconv.Atoi(sc)
		}
	}
	log.Debugf("[AI-STATISTICS-DEBUG] outputAILogFailure: model=%s consumer=%s status=%d", record.Model, record.Consumer, record.StatusCode)
	if recordBytes, err := json.Marshal(record); err == nil {
		log.Infof("[AILOG] %s", string(recordBytes))
		log.Debugf("[AI-LOG] failure log output complete: status=%d reason=%s size=%d bytes", record.StatusCode, record.FailureReason, len(recordBytes))
	} else {
		log.Errorf("[AI-LOG] failed to marshal failure log: %v", err)
	}
}

func buildAILogRecord(ctx wrapper.HttpContext, config AIStatisticsConfig) *AILogRecord {
	// Prefer the request-phase context value, then override it with the Envoy
	// property when available. getConsumerFromRequest() cannot be called here
	// because request headers are not available in the response phase.
	consumer := ctx.GetStringContext(CtxConsumerValue, "none")
	if consumer == "" {
		consumer = "none"
	}
	if raw, err := proxywasm.GetProperty([]string{"ai_statistics_consumer"}); err == nil && len(raw) > 0 {
		consumer = string(raw)
		log.Infof("[AI-STATISTICS-DEBUG] buildAILogRecord: consumer from property: %s", consumer)
	} else {
		log.Infof("[AI-STATISTICS-DEBUG] buildAILogRecord: consumer property not found, using context value %s, err=%v", consumer, err)
	}

	record := &AILogRecord{
		Timestamp:           time.Now().Format(time.RFC3339Nano),
		PodName:             os.Getenv("POD_NAME"),
		Route:               ctx.GetStringContext(RouteName, "-"),
		Cluster:             ctx.GetStringContext(ClusterName, "-"),
		BackendModelCluster: ctx.GetStringContext(ClusterName, "-"),
		Consumer:            consumer,
	}
	if record.PodName == "" {
		record.PodName = "unknown"
	}

	statusCodeStr := ctx.GetStringContext(ResponseStatusCode, "0")
	record.StatusCode, _ = strconv.Atoi(statusCodeStr)
	record.RequestSuccess = record.StatusCode >= 200 && record.StatusCode < 400

	if model := ctx.GetUserAttribute("model"); model != nil {
		record.Model = fmt.Sprint(model)
		log.Debugf("[AI-STATISTICS-DEBUG] buildAILogRecord: model from user attribute: %s", record.Model)
	} else if requestModel := ctx.GetContext(tokenusage.CtxKeyRequestModel); requestModel != nil {
		record.Model = fmt.Sprint(requestModel)
		log.Debugf("[AI-STATISTICS-DEBUG] buildAILogRecord: model from context fallback: %s", record.Model)
	} else {
		// Final fallback: read from property (set in onHttpRequestHeaders from URL path)
		if raw, err := proxywasm.GetProperty([]string{"ai_statistics_model"}); err == nil && len(raw) > 0 {
			record.Model = string(raw)
			log.Infof("[AI-STATISTICS-DEBUG] buildAILogRecord: model from property fallback: %s", record.Model)
		} else {
			record.Model = "UNKNOWN"
			log.Debugf("[AI-STATISTICS-DEBUG] buildAILogRecord: model not found anywhere, using UNKNOWN")
		}
	}

	record.SourceIP = getSourceIP(ctx)

	if sessionId := ctx.GetUserAttribute(SessionID); sessionId != nil {
		record.SessionID = fmt.Sprint(sessionId)
	}

	if respType := ctx.GetUserAttribute(ResponseType); respType != nil {
		record.ResponseType = fmt.Sprint(respType)
	}
	if duration := ctx.GetUserAttribute(LLMServiceDuration); duration != nil {
		if d, ok := convertToUInt(duration); ok {
			record.LLMServiceDuration = int64(d)
		}
	}
	if ftd := ctx.GetUserAttribute(LLMFirstTokenDuration); ftd != nil {
		if d, ok := convertToUInt(ftd); ok {
			record.LLMFirstTokenDuration = int64(d)
		}
	}

	record.BackendUpstreamAddress = ctx.GetStringContext(CtxBackendUpstreamAddress, "")

	record.FailureReason = ctx.GetStringContext(CtxFailureReason, "")

	record.RequestMethod = ""
	if rm := ctx.GetUserAttribute("request_method"); rm != nil {
		record.RequestMethod = fmt.Sprint(rm)
	}
	record.RequestPath = ""
	if rp := ctx.GetUserAttribute("request_path"); rp != nil {
		record.RequestPath = fmt.Sprint(rp)
	}

	// Start with request-phase ai_log data pre-built in onHttpRequestHeaders/onHttpRequestBody.
	// This ensures 500/error scenarios still have consumer, model, question even if
	// response-phase GetProperty calls fail.
	aiLog := make(map[string]interface{})
	if raw, err := proxywasm.GetProperty([]string{"ai_log"}); err == nil && len(raw) > 0 {
		if err := unmarshalAILogFilterState(raw, &aiLog); err == nil {
			log.Infof("[AI-STATISTICS-DEBUG] buildAILogRecord: loaded request-phase ai_log with %d fields", len(aiLog))
		} else {
			log.Warnf("[AI-STATISTICS-DEBUG] buildAILogRecord: failed to unmarshal request-phase ai_log: %v", err)
		}
	} else {
		log.Infof("[AI-STATISTICS-DEBUG] buildAILogRecord: no request-phase ai_log found, err=%v", err)
	}

	collectBasicAILogInfo(ctx, aiLog, record.Consumer)

	collectAIAttr := func(key string) {
		if v := ctx.GetUserAttribute(key); v != nil {
			vLen := len(fmt.Sprint(v))
			log.Infof("[AI-STAT-DEBUG] collectAIAttr: key=%s type=%T len=%d", key, v, vLen)
			aiLog[key] = v
		} else {
			log.Infof("[AI-STAT-DEBUG] collectAIAttr: key=%s NOT FOUND", key)
		}
	}
	separateQuestion := config.hasSeparateQuestion()
	separateAnswer := config.hasSeparateAnswer()
	if separateQuestion {
		// filter state 中可能残留请求阶段写入的字段，最终输出前再次确保删除。
		delete(aiLog, BuiltinQuestionKey)
		delete(aiLog, SeparateQuestionKey)
	} else {
		collectAIAttr(BuiltinQuestionKey)
	}
	collectAIAttr("system")
	if separateAnswer {
		// 响应详情统一放入独立 ai-answer，ai_log 仅保留统计及其他轻量属性。
		delete(aiLog, BuiltinAnswerKey)
		delete(aiLog, SeparateAnswerKey)
	}
	collectAIAttr("messages")
	collectAIAttr("session_id")
	collectAIAttr("chat_id")
	collectAIAttr("chat_round")
	collectAIAttr("input_token")
	collectAIAttr("output_token")
	collectAIAttr("total_token")
	collectAIAttr("reasoning_tokens")
	collectAIAttr("cached_tokens")
	collectAIAttr("input_token_details")
	collectAIAttr("output_token_details")
	if !separateAnswer {
		log.Infof("[AI-STAT-DEBUG] collectAIAttr: skipping reasoning/tool_calls/function_call (merged into answer)")
	}

	// 默认模式构建完整复合 answer 对象；独立 ai-answer 模式下禁止再向 ai_log 写入 answer。
	if !separateAnswer {
		if v := ctx.GetUserAttribute("answer"); v != nil {
			if jsonStr, ok := v.(string); ok && strings.HasPrefix(jsonStr, "{") {
				var answerMap map[string]interface{}
				if err := json.Unmarshal([]byte(jsonStr), &answerMap); err == nil {
					if newJSON, err := json.Marshal(answerMap); err == nil {
						aiLog["answer"] = string(newJSON)
						log.Infof("[AI-STAT-DEBUG] buildAILogRecord answer JSON: len=%d", len(newJSON))
					} else {
						aiLog["answer"] = jsonStr
					}
				} else {
					aiLog["answer"] = jsonStr
				}
			} else {
				// 非 JSON 字符串，包装为固定格式，保留完整内容。
				answerMap := map[string]interface{}{
					"content":       fmt.Sprint(v),
					"function_call": "",
					"tool_calls":    []interface{}{},
					"reasoning":     "",
				}
				newJSON, _ := json.Marshal(answerMap)
				aiLog["answer"] = string(newJSON)
				log.Infof("[AI-STAT-DEBUG] buildAILogRecord answer non-JSON: len=%d", len(newJSON))
			}
		} else {
			// 无 answer，生成空对象。
			emptyAnswer := map[string]interface{}{
				"content":       "",
				"function_call": "",
				"tool_calls":    []interface{}{},
				"reasoning":     "",
			}
			emptyJSON, _ := json.Marshal(emptyAnswer)
			aiLog["answer"] = string(emptyJSON)
		}
	}

	// 无论 answer 是否独立输出，响应详情都只保留在 answer／ai-answer 中，
	// 避免 reasoning、tool_calls、function_call 在 ai_log 中重复占用空间。
	delete(aiLog, BuiltinReasoningKey)
	delete(aiLog, BuiltinToolCallsKey)
	delete(aiLog, BuiltinFunctionCallKey)
	log.Infof("[AI-STAT-DEBUG] removed response details from aiLog: reasoning, tool_calls, function_call")

	record.AILog = aiLog

	writeRawAILogToFilterState(record.AILog)
	writeTopLevelFields(record)

	return record
}

func convertToUInt(val interface{}) (uint64, bool) {
	switch v := val.(type) {
	case float32:
		return uint64(v), true
	case float64:
		return uint64(v), true
	case int32:
		return uint64(v), true
	case int64:
		return uint64(v), true
	case uint32:
		return uint64(v), true
	case uint64:
		return v, true
	default:
		return 0, false
	}
}

func parseIP(source string) string {
	if source == "" {
		return "unknown"
	}

	if strings.Contains(source, ".") {
		if idx := strings.LastIndex(source, ":"); idx != -1 {
			return source[:idx]
		}
		return source
	}

	if strings.Contains(source, "[") && strings.Contains(source, "]") {
		if start := strings.Index(source, "["); start != -1 {
			if end := strings.Index(source, "]"); end != -1 {
				return source[start+1 : end]
			}
		}
	}

	if strings.Count(source, ":") >= 2 {
		if idx := strings.LastIndex(source, ":"); idx != -1 {
			return source[:idx]
		}
	}
	return source
}

func isValidIP(ip string) bool {
	return ip != "" && ip != "unknown" && net.ParseIP(ip) != nil
}

func collectBasicAILogInfo(ctx wrapper.HttpContext, aiLog map[string]interface{}, consumer string) {
	if aiLog == nil {
		return
	}
	// Use the consumer value already extracted in buildAILogRecord.
	// Do NOT call proxywasm.GetProperty here - repeated GetProperty calls
	// for the same key within the same function call chain may return empty
	// values due to Envoy WASM SDK internal caching/lifecycle.
	aiLog["consumer"] = consumer
	log.Infof("[AI-STATISTICS-DEBUG] collectBasicAILogInfo: consumer set to: %v", consumer)
	aiLog["route_name"] = ctx.GetStringContext(RouteName, "-")
	aiLog["cluster_name"] = ctx.GetStringContext(ClusterName, "-")
	if model := ctx.GetUserAttribute("model"); model != nil {
		aiLog["model"] = model
		log.Debugf("[AI-STATISTICS-DEBUG] collectBasicAILogInfo: model from user attribute: %v", model)
	} else if requestModel := ctx.GetContext(tokenusage.CtxKeyRequestModel); requestModel != nil {
		aiLog["model"] = requestModel
		log.Debugf("[AI-STATISTICS-DEBUG] collectBasicAILogInfo: model from context fallback: %v", requestModel)
	} else {
		log.Debugf("[AI-STATISTICS-DEBUG] collectBasicAILogInfo: model not found in user attribute or context")
	}
	if rm := ctx.GetUserAttribute("request_method"); rm != nil {
		aiLog["request_method"] = rm
	}
	if rp := ctx.GetUserAttribute("request_path"); rp != nil {
		aiLog["request_path"] = rp
	}
	if sessionId := ctx.GetUserAttribute(SessionID); sessionId != nil {
		aiLog["session_id"] = sessionId
	}
	statusCodeStr := ctx.GetStringContext(ResponseStatusCode, "0")
	if sc, _ := strconv.Atoi(statusCodeStr); sc > 0 {
		aiLog["status_code"] = sc
	}
	if failureReason := ctx.GetStringContext(CtxFailureReason, ""); failureReason != "" {
		aiLog["failure_reason"] = failureReason
	}
	// Mark fallback route scenario in ai_log for easier identification
	if isFallback := ctx.GetBoolContext(CtxIsFallbackRoute, false); isFallback {
		aiLog["is_fallback_route"] = true
	}
}
