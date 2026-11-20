// Copyright (c) 2022 Alibaba Group Holding Ltd.
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//      http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package utils

import (
	"errors"
	"strconv"
	"testing"

	"github.com/higress-group/proxy-wasm-go-sdk/proxywasm/proxytest"
	"github.com/higress-group/proxy-wasm-go-sdk/proxywasm/types"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"

	"github.com/higress-group/wasm-go/pkg/wrapper"
)

func requireMCPLogField(t *testing.T, host proxytest.HostEmulator, key, expected string) {
	t.Helper()
	value, err := host.GetProperty([]string{key})
	require.NoError(t, err)
	decoded, err := strconv.Unquote(`"` + string(value) + `"`)
	require.NoError(t, err)
	require.Equal(t, expected, decoded)
}

func requireNoMCPLogField(t *testing.T, host proxytest.HostEmulator, key string) {
	t.Helper()
	_, err := host.GetProperty([]string{key})
	require.Error(t, err)
}

func newAccessLogTestHost(t *testing.T, handlers MethodHandlers) (proxytest.HostEmulator, uint32, func()) {
	t.Helper()
	vm := wrapper.NewCommonVmCtx[struct{}](
		"mcp-access-log-test",
		wrapper.ProcessRequestBody(func(ctx wrapper.HttpContext, _ struct{}, body []byte) types.Action {
			return HandleJsonRpcMethod(ctx, body, handlers)
		}),
	)
	host, reset := proxytest.NewHostEmulator(proxytest.NewEmulatorOption().WithVMContext(vm))
	require.Equal(t, types.OnPluginStartStatusOK, host.StartPlugin())
	contextID := host.InitializeHttpContext()
	host.CallOnRequestHeaders(contextID, [][2]string{{":method", "POST"}, {":authority", "example.com"}}, false)
	return host, contextID, reset
}

func TestRecordMCPAccessLog(t *testing.T) {
	host, reset := proxytest.NewHostEmulator(
		proxytest.NewEmulatorOption().WithVMContext(&types.DefaultVMContext{}),
	)
	defer reset()

	originalAILog := []byte("openai-log-must-not-change")
	require.NoError(t, host.SetProperty([]string{"ai_log"}, originalAILog))

	requestBody := []byte("{\n  \"jsonrpc\": \"2.0\",\n  \"id\": \"req-\\\"7\",\n  \"method\": \"tools/call\",\n  \"params\": {\"arguments\": {\"path\": \"C:\\\\tmp\", \"text\": \"line1\\nline2\"}}\n}")
	originalRequestBody := append([]byte(nil), requestBody...)
	responseBody := []byte("{\n  \"jsonrpc\": \"2.0\",\n  \"id\": \"req-\\\"7\",\n  \"result\": {\"content\": [{\"type\": \"text\", \"text\": \"ok\\nDone\"}]}\n}")

	RecordMCPRequest(requestBody)
	RecordMCPResponse(200, "mcp:test:tools/call", responseBody)

	require.Equal(t, originalRequestBody, requestBody, "logging must not mutate the request buffer")
	requireMCPLogField(t, host, MCPRequestLogKey, string(requestBody))
	requireMCPLogField(t, host, MCPMethodLogKey, "tools/call")
	requireMCPLogField(t, host, MCPJSONRPCIDLogKey, `req-"7`)
	requireMCPLogField(t, host, MCPResponseLogKey, string(responseBody))
	requireMCPLogField(t, host, MCPResponseCodeLogKey, "200")
	requireMCPLogField(t, host, MCPResponseDetailLogKey, "mcp:test:tools/call")

	aiLog, err := host.GetProperty([]string{"ai_log"})
	require.NoError(t, err)
	require.Equal(t, originalAILog, aiLog)
	require.Empty(t, host.GetWarnLogs())
}

func TestRecordMCPAccessLogEmptyValues(t *testing.T) {
	host, reset := proxytest.NewHostEmulator(
		proxytest.NewEmulatorOption().WithVMContext(&types.DefaultVMContext{}),
	)
	defer reset()

	RecordMCPRequest([]byte(`{"jsonrpc":"2.0","method":"notifications/initialized"}`))
	RecordMCPResponse(202, "mcp:test:notifications/initialized", nil)

	requireMCPLogField(t, host, MCPMethodLogKey, "notifications/initialized")
	requireMCPLogField(t, host, MCPResponseCodeLogKey, "202")
	requireMCPLogField(t, host, MCPResponseDetailLogKey, "mcp:test:notifications/initialized")
	requireNoMCPLogField(t, host, MCPJSONRPCIDLogKey)
	requireNoMCPLogField(t, host, MCPResponseLogKey)
	require.Empty(t, host.GetWarnLogs(), "empty notification fields must not cause SetProperty warnings")
}

func TestHandleJsonRpcMethodAccessLog(t *testing.T) {
	tests := []struct {
		name             string
		requestBody      string
		handlers         MethodHandlers
		expectedStatus   uint32
		expectedResponse string
		expectedDetail   string
	}{
		{
			name:        "successful tool call",
			requestBody: `{"jsonrpc":"2.0","id":11,"method":"tools/call","params":{"name":"search"}}`,
			handlers: MethodHandlers{
				"tools/call": func(ctx wrapper.HttpContext, id JsonRpcID, params gjson.Result) error {
					OnMCPResponseSuccess(ctx, map[string]any{"content": []map[string]any{{"type": "text", "text": "done"}}}, "mcp:test:tools/call")
					return nil
				},
			},
			expectedStatus:   200,
			expectedResponse: `{"jsonrpc":"2.0","id":11,"result":{"content":[{"type":"text","text":"done"}]}}`,
			expectedDetail:   "mcp:test:tools/call",
		},
		{
			name:        "tool handler error",
			requestBody: `{"jsonrpc":"2.0","id":"call-1","method":"tools/call"}`,
			handlers: MethodHandlers{
				"tools/call": func(ctx wrapper.HttpContext, id JsonRpcID, params gjson.Result) error {
					return errors.New("tool failed")
				},
			},
			expectedStatus:   200,
			expectedResponse: `{"jsonrpc":"2.0","id":"call-1","error":{"code":-32600,"message":"tool failed"}}`,
			expectedDetail:   "json_rpc_error(tool failed)",
		},
		{
			name:             "unknown method",
			requestBody:      `{"jsonrpc":"2.0","id":12,"method":"resources/list"}`,
			handlers:         MethodHandlers{},
			expectedStatus:   200,
			expectedResponse: `{"jsonrpc":"2.0","id":12,"error":{"code":-32601,"message":"method not found:resources/list"}}`,
			expectedDetail:   "json_rpc_error(method not found:resources/list)",
		},
		{
			name:             "JSON-RPC acknowledgement without method",
			requestBody:      `{"jsonrpc":"2.0","id":13}`,
			handlers:         MethodHandlers{},
			expectedStatus:   202,
			expectedResponse: "",
			expectedDetail:   "json_rpc_ack",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			host, contextID, reset := newAccessLogTestHost(t, tt.handlers)
			defer reset()

			action := host.CallOnRequestBody(contextID, []byte(tt.requestBody), true)
			require.Equal(t, types.ActionContinue, action)

			response := host.GetSentLocalResponse(contextID)
			require.NotNil(t, response)
			require.Equal(t, tt.expectedStatus, response.StatusCode)
			require.Equal(t, tt.expectedDetail, response.StatusCodeDetail)
			requireMCPLogField(t, host, MCPRequestLogKey, tt.requestBody)
			requireMCPLogField(t, host, MCPResponseCodeLogKey, strconv.FormatUint(uint64(tt.expectedStatus), 10))
			requireMCPLogField(t, host, MCPResponseDetailLogKey, tt.expectedDetail)

			if tt.expectedResponse == "" {
				require.Empty(t, response.Data)
				requireNoMCPLogField(t, host, MCPResponseLogKey)
			} else {
				require.JSONEq(t, tt.expectedResponse, string(response.Data))
				requireMCPLogField(t, host, MCPResponseLogKey, string(response.Data))
			}
		})
	}
}

func TestHandleJsonRpcMethodPauseThenAsyncResponse(t *testing.T) {
	var asyncCtx wrapper.HttpContext
	handlers := MethodHandlers{
		"tools/call": func(ctx wrapper.HttpContext, id JsonRpcID, params gjson.Result) error {
			asyncCtx = ctx
			ctx.SetContext(CtxNeedPause, true)
			return nil
		},
	}
	host, contextID, reset := newAccessLogTestHost(t, handlers)
	defer reset()

	requestBody := `{"jsonrpc":"2.0","id":21,"method":"tools/call","params":{"name":"async"}}`
	action := host.CallOnRequestBody(contextID, []byte(requestBody), true)
	require.Equal(t, types.ActionPause, action, "the existing asynchronous pause contract must be preserved")
	require.Nil(t, host.GetSentLocalResponse(contextID))
	requireMCPLogField(t, host, MCPRequestLogKey, requestBody)
	requireNoMCPLogField(t, host, MCPResponseLogKey)

	require.NotNil(t, asyncCtx)
	OnMCPResponseSuccess(asyncCtx, map[string]any{"content": "async done"}, "mcp:test:async")
	response := host.GetSentLocalResponse(contextID)
	require.NotNil(t, response)
	require.Equal(t, uint32(200), response.StatusCode)
	require.JSONEq(t, `{"jsonrpc":"2.0","id":21,"result":{"content":"async done"}}`, string(response.Data))
	requireMCPLogField(t, host, MCPResponseLogKey, string(response.Data))
	requireMCPLogField(t, host, MCPResponseDetailLogKey, "mcp:test:async")
}

func TestSendMCPHTTPErrorAccessLog(t *testing.T) {
	for _, code := range []uint32{400, 405} {
		t.Run(strconv.FormatUint(uint64(code), 10), func(t *testing.T) {
			vm := wrapper.NewCommonVmCtx[struct{}](
				"mcp-http-error-test",
				wrapper.ProcessRequestBody(func(ctx wrapper.HttpContext, _ struct{}, body []byte) types.Action {
					SendMCPHTTPError(ctx, code, "mcp:http_error")
					return types.ActionContinue
				}),
			)
			host, reset := proxytest.NewHostEmulator(proxytest.NewEmulatorOption().WithVMContext(vm))
			defer reset()
			require.Equal(t, types.OnPluginStartStatusOK, host.StartPlugin())
			contextID := host.InitializeHttpContext()
			host.CallOnRequestHeaders(contextID, [][2]string{{":method", "POST"}, {":authority", "example.com"}}, false)
			host.CallOnRequestBody(contextID, []byte("{}"), true)

			response := host.GetSentLocalResponse(contextID)
			require.NotNil(t, response)
			require.Equal(t, code, response.StatusCode)
			requireMCPLogField(t, host, MCPResponseCodeLogKey, strconv.FormatUint(uint64(code), 10))
			requireMCPLogField(t, host, MCPResponseDetailLogKey, "mcp:http_error")
			requireNoMCPLogField(t, host, MCPResponseLogKey)
		})
	}
}
