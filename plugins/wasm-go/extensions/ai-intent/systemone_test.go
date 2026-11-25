package main

import (
	"encoding/json"
	"testing"

	"github.com/higress-group/proxy-wasm-go-sdk/proxywasm/types"
	"github.com/higress-group/wasm-go/pkg/test"
	"github.com/stretchr/testify/require"
)

// 测试配置：SystemOne 协议
var systemoneConfig = func() json.RawMessage {
	data, _ := json.Marshal(map[string]interface{}{
		"scene": map[string]interface{}{
			"category": "金融|电商|法律|Higress",
			"criteria": map[string]interface{}{
				"金融": "股票、基金、银行业务相关的问题",
				"电商": "订单、物流、退换货相关的问题",
			},
		},
		"llm": map[string]interface{}{
			"proxyServiceName": "ai-service",
			"proxyUrl":         "http://ai.example.com/v1/systemone",
			"proxyModel":       "jev-latest",
			"proxyPort":        80,
			"proxyDomain":      "ai.example.com",
			"proxyTimeout":     10000,
			"proxyApiKey":      "test-api-key",
			"protocol":         "systemone",
		},
		"keyFrom": map[string]interface{}{
			"requestBody":  "messages.@reverse.0.content",
			"responseBody": "choices.0.message.content",
		},
	})
	return data
}()

// 测试 SystemOne 协议的配置解析
func TestSystemOneParseConfig(t *testing.T) {
	test.RunGoTest(t, func(t *testing.T) {
		host, status := test.NewTestHost(systemoneConfig)
		defer host.Reset()
		require.Equal(t, types.OnPluginStartStatusOK, status)

		config, err := host.GetMatchConfig()
		require.NoError(t, err)
		require.NotNil(t, config)
	})
}

// 测试 SystemOne 适配器的请求构造与响应解析
func TestSystemOneAdapter(t *testing.T) {
	test.RunGoTest(t, func(t *testing.T) {
		host, status := test.NewTestHost(systemoneConfig)
		defer host.Reset()
		require.Equal(t, types.OnPluginStartStatusOK, status)

		config, err := host.GetMatchConfig()
		require.NoError(t, err)
		require.NotNil(t, config)
		pluginConfig, ok := config.(*PluginConfig)
		require.True(t, ok)

		adapter := &SystemOneAdapter{}

		// 测试 BuildRequest
		reqBody, err := adapter.BuildRequest(pluginConfig, "今天股市怎么样？")
		require.NoError(t, err)

		var reqMap map[string]interface{}
		err = json.Unmarshal(reqBody, &reqMap)
		require.NoError(t, err)
		require.Equal(t, "jev-latest", reqMap["model"])
		require.Equal(t, "今天股市怎么样？", reqMap["state"])

		questions, ok := reqMap["questions"].(map[string]interface{})
		require.True(t, ok)
		intent, ok := questions["intent"].(map[string]interface{})
		require.True(t, ok)
		require.Equal(t, "choice", intent["type"])
		require.NotEmpty(t, intent["instructions"])

		criteria, ok := intent["criteria"].(map[string]interface{})
		require.True(t, ok)
		// 4 个预设类别 + 1 个自动追加的兜底类别
		require.Len(t, criteria, 5)
		require.Equal(t, "股票、基金、银行业务相关的问题", criteria["金融"])
		require.Equal(t, "订单、物流、退换货相关的问题", criteria["电商"])
		require.Equal(t, "法律", criteria["法律"]) // 未配置描述时使用类别名本身
		require.Contains(t, criteria, "其他")

		// 测试 ParseResponse
		respBody := `{
			"model": "jev-latest",
			"answers": {
				"intent": {
					"type": "choice",
					"choice": "金融",
					"confidence": 0.85,
					"probabilities": {"金融": 0.85, "电商": 0.1, "法律": 0.05}
				}
			}
		}`
		result, err := adapter.ParseResponse(pluginConfig, []byte(respBody))
		require.NoError(t, err)
		require.Equal(t, "金融", result.Category)
		require.Equal(t, 0.85, result.Confidence)

		// 测试兜底类别：模型返回"其他"时应能正常解析，交由 matchCategory 判定为未命中
		fallbackResp := `{
			"model": "jev-latest",
			"answers": {
				"intent": {
					"type": "choice",
					"choice": "其他",
					"confidence": 0.6
				}
			}
		}`
		result, err = adapter.ParseResponse(pluginConfig, []byte(fallbackResp))
		require.NoError(t, err)
		require.Equal(t, "其他", result.Category)
		require.Equal(t, "金融", matchCategory(pluginConfig, "金融"))
		require.Equal(t, "金融", matchCategory(pluginConfig, "今日金融行情如何"))
		require.Equal(t, "", matchCategory(pluginConfig, "其他"))
	})
}

// 测试 SystemOne 协议下的完整请求处理流程
func TestSystemOneFlow(t *testing.T) {
	test.RunGoTest(t, func(t *testing.T) {
		host, status := test.NewTestHost(systemoneConfig)
		defer host.Reset()
		require.Equal(t, types.OnPluginStartStatusOK, status)

		// 1. 设置请求头
		host.CallOnHttpRequestHeaders([][2]string{
			{":authority", "example.com"},
			{":path", "/api/chat"},
			{":method", "POST"},
			{"content-type", "application/json"},
		})

		// 2. 构造请求体 - 金融类问题
		requestBody := `{
			"messages": [
				{"role": "user", "content": "今天股市怎么样？"}
			]
		}`
		action := host.CallOnHttpRequestBody([]byte(requestBody))
		require.Equal(t, types.ActionPause, action)

		// 3. 模拟 SystemOne 服务响应 - 返回"金融"类别
		systemoneResponse := `{
			"model": "jev-latest",
			"answers": {
				"intent": {
					"type": "choice",
					"choice": "金融",
					"confidence": 0.9,
					"probabilities": {"金融": 0.9, "电商": 0.05, "法律": 0.05}
				}
			}
		}`
		host.CallOnHttpCall([][2]string{
			{"content-type", "application/json"},
			{":status", "200"},
		}, []byte(systemoneResponse))

		// 4. 验证意图类别被正确设置
		intentCategory, err := host.GetProperty([]string{"intent_category"})
		require.NoError(t, err)
		require.Equal(t, "金融", string(intentCategory))

		// 5. 验证置信度被正确设置
		confidence, err := host.GetProperty([]string{"intent_category_confidence"})
		require.NoError(t, err)
		require.Equal(t, "0.9", string(confidence))

		host.CompleteHttp()
	})
}

// 测试 SystemOne 协议下返回兜底类别的场景（未命中任何预设类别）
func TestSystemOneFallbackFlow(t *testing.T) {
	test.RunGoTest(t, func(t *testing.T) {
		host, status := test.NewTestHost(systemoneConfig)
		defer host.Reset()
		require.Equal(t, types.OnPluginStartStatusOK, status)

		host.CallOnHttpRequestHeaders([][2]string{
			{":authority", "example.com"},
			{":path", "/api/chat"},
			{":method", "POST"},
			{"content-type", "application/json"},
		})

		// 构造请求体 - 不相关的问题
		requestBody := `{
			"messages": [
				{"role": "user", "content": "今天天气怎么样？"}
			]
		}`
		action := host.CallOnHttpRequestBody([]byte(requestBody))
		require.Equal(t, types.ActionPause, action)

		// 模拟 SystemOne 服务响应 - 返回兜底类别"其他"
		systemoneResponse := `{
			"model": "jev-latest",
			"answers": {
				"intent": {
					"type": "choice",
					"choice": "其他",
					"confidence": 0.7
				}
			}
		}`
		host.CallOnHttpCall([][2]string{
			{"content-type", "application/json"},
			{":status", "200"},
		}, []byte(systemoneResponse))

		// 验证：由于"其他"不在预设类别中，不应设置意图类别
		_, err := host.GetProperty([]string{"intent_category"})
		require.Error(t, err)

		host.CompleteHttp()
	})
}

// 测试不支持的协议
func TestUnsupportedProtocol(t *testing.T) {
	test.RunGoTest(t, func(t *testing.T) {
		invalidConfig := func() json.RawMessage {
			data, _ := json.Marshal(map[string]interface{}{
				"scene": map[string]interface{}{
					"category": "A|B|C",
				},
				"llm": map[string]interface{}{
					"proxyServiceName": "ai-service",
					"proxyUrl":         "http://ai.example.com/v1/chat/completions",
					"protocol":         "unsupported-protocol",
				},
				"keyFrom": map[string]interface{}{},
			})
			return data
		}()

		host, status := test.NewTestHost(invalidConfig)
		defer host.Reset()
		// 应该返回错误状态，因为协议不支持
		require.NotEqual(t, types.OnPluginStartStatusOK, status)
	})
}
