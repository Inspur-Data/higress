package main

import (
	"encoding/json"
	"fmt"
)

// OpenAIAdapter 实现 OpenAI 兼容协议（/v1/chat/completions）的意图识别
type OpenAIAdapter struct{}

// OpenAI 协议请求结构
type OpenAIRequest struct {
	Model    string                 `json:"model"`
	Messages []OpenAIRequestMessage `json:"messages"`
}

type OpenAIRequestMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// OpenAI 协议响应结构
type OpenAIResponse struct {
	Status  int                    `json:"code"`
	Id      string                 `json:"id"`
	Choices []OpenAIResponseChoice `json:"choices"`
}

type OpenAIResponseChoice struct {
	FinishReason string                      `json:"finish_reason"`
	Message      OpenAIResponseChoiceMessage `json:"message"`
}

type OpenAIResponseChoiceMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

func (a *OpenAIAdapter) BuildRequest(c *PluginConfig, question string) ([]byte, error) {
	// 使用 scene.prompt 模板拼接 prompt，%s 占位符依次替换为用户问题、预设类别
	promptStr := fmt.Sprintf(c.SceneInfo.Prompt, question, c.SceneInfo.Category)
	data := OpenAIRequest{
		Model: c.LLMInfo.ProxyModel,
		Messages: []OpenAIRequestMessage{
			{Role: "user", Content: promptStr},
		},
	}
	return json.Marshal(data)
}

func (a *OpenAIAdapter) ParseResponse(c *PluginConfig, responseBody []byte) (*IntentResult, error) {
	var response OpenAIResponse
	if err := json.Unmarshal(responseBody, &response); err != nil {
		return nil, fmt.Errorf("unmarshal openai response: %w", err)
	}
	if len(response.Choices) == 0 {
		return nil, fmt.Errorf("no choices in openai response")
	}
	content := response.Choices[0].Message.Content
	if content == "" {
		return nil, fmt.Errorf("empty content in openai response")
	}
	return &IntentResult{Category: content}, nil
}
