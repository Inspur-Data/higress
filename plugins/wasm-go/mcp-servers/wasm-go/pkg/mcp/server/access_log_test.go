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

package server

import (
	"errors"
	"strconv"
	"testing"

	"github.com/higress-group/proxy-wasm-go-sdk/proxywasm/proxytest"
	"github.com/higress-group/proxy-wasm-go-sdk/proxywasm/types"
	"github.com/stretchr/testify/require"

	"github.com/higress-group/wasm-go/pkg/mcp/utils"
	"github.com/higress-group/wasm-go/pkg/wrapper"
)

func requireSSELogField(t *testing.T, host proxytest.HostEmulator, key, expected string) {
	t.Helper()
	value, err := host.GetProperty([]string{key})
	require.NoError(t, err)
	decoded, err := strconv.Unquote(`"` + string(value) + `"`)
	require.NoError(t, err)
	require.Equal(t, expected, decoded)
}

func TestInjectSSEResponseAccessLog(t *testing.T) {
	tests := []struct {
		name              string
		inject            func(wrapper.HttpContext)
		expectedResponse  string
		expectedLogDetail string
	}{
		{
			name: "success",
			inject: func(ctx wrapper.HttpContext) {
				injectSSEResponseSuccess(ctx, map[string]any{
					"content": []map[string]any{{"type": "text", "text": "line1\nline2"}},
				})
			},
			expectedResponse:  `{"id":"sse-1","jsonrpc":"2.0","result":{"content":[{"text":"line1\nline2","type":"text"}]}}`,
			expectedLogDetail: "mcp-proxy:sse:success",
		},
		{
			name: "error",
			inject: func(ctx wrapper.HttpContext) {
				injectSSEResponseError(ctx, errors.New("upstream failed"), utils.ErrInternalError)
			},
			expectedResponse:  `{"error":{"code":-32603,"message":"upstream failed"},"id":"sse-1","jsonrpc":"2.0"}`,
			expectedLogDetail: "mcp-proxy:sse:error",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			vm := wrapper.NewCommonVmCtx[struct{}](
				"mcp-sse-access-log-test",
				wrapper.ProcessStreamingResponseBody(func(ctx wrapper.HttpContext, _ struct{}, _ []byte, _ bool) []byte {
					ctx.SetContext(CtxSSEProxyJsonRpcID, utils.JsonRpcID{StringValue: "sse-1", IsString: true})
					tt.inject(ctx)
					return []byte{}
				}),
			)
			host, reset := proxytest.NewHostEmulator(proxytest.NewEmulatorOption().WithVMContext(vm))
			defer reset()
			require.Equal(t, types.OnPluginStartStatusOK, host.StartPlugin())
			contextID := host.InitializeHttpContext()
			host.CallOnRequestHeaders(contextID, [][2]string{{":method", "POST"}, {":authority", "example.com"}}, false)
			host.CallOnResponseHeaders(contextID, [][2]string{{":status", "200"}, {"content-type", "text/event-stream"}}, false)
			host.CallOnResponseBody(contextID, []byte("event: message\n\n"), true)

			injectedBody := host.GetCurrentResponseBody(contextID)
			require.JSONEq(t, tt.expectedResponse, string(injectedBody))
			requireSSELogField(t, host, utils.MCPResponseLogKey, string(injectedBody))
			requireSSELogField(t, host, utils.MCPResponseCodeLogKey, "200")
			requireSSELogField(t, host, utils.MCPResponseDetailLogKey, tt.expectedLogDetail)
		})
	}
}
