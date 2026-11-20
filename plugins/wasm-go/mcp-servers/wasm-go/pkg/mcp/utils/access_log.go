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
	"strconv"

	"github.com/higress-group/proxy-wasm-go-sdk/proxywasm"
	"github.com/tidwall/gjson"

	"github.com/higress-group/wasm-go/pkg/wrapper"
)

// These properties are consumed by Envoy access log FILTER_STATE expressions.
// Keep them separate from wasm.ai_log so MCP logging cannot overwrite LLM logs.
const (
	MCPRequestLogKey        = "mcp_request"
	MCPResponseLogKey       = "mcp_response"
	MCPResponseCodeLogKey   = "mcp_response_code"
	MCPResponseDetailLogKey = "mcp_response_detail"
	MCPMethodLogKey         = "mcp_method"
	MCPJSONRPCIDLogKey      = "mcp_jsonrpc_id"
)

func setMCPAccessLogField(key, value string) {
	// proxywasm.SetProperty rejects empty values. Leaving an empty field unset
	// avoids warnings; Envoy renders the missing FILTER_STATE value as "-".
	if value == "" {
		return
	}
	// MarshalStr escapes quotes, backslashes, newlines, etc. The surrounding
	// quotes are supplied by accessLogFormat, for example:
	// "mcp_request":"%FILTER_STATE(wasm.mcp_request:PLAIN)%".
	if err := proxywasm.SetProperty([]string{key}, []byte(wrapper.MarshalStr(value))); err != nil {
		proxywasm.LogWarnf("failed to set MCP access log field %s: %v", key, err)
	}
}

// RecordMCPRequest records the original downstream JSON-RPC request without
// changing the request body or its processing result.
func RecordMCPRequest(body []byte) {
	setMCPAccessLogField(MCPRequestLogKey, string(body))
	setMCPAccessLogField(MCPMethodLogKey, gjson.GetBytes(body, "method").String())

	id := gjson.GetBytes(body, "id")
	if id.Exists() {
		setMCPAccessLogField(MCPJSONRPCIDLogKey, id.String())
	} else {
		setMCPAccessLogField(MCPJSONRPCIDLogKey, "")
	}
}

// RecordMCPResponse records the final response sent or injected by this MCP
// plugin. An empty body is intentional for notifications acknowledged by 202.
func RecordMCPResponse(code uint32, debugInfo string, body []byte) {
	setMCPAccessLogField(MCPResponseLogKey, string(body))
	setMCPAccessLogField(MCPResponseCodeLogKey, strconv.FormatUint(uint64(code), 10))
	setMCPAccessLogField(MCPResponseDetailLogKey, debugInfo)
}
