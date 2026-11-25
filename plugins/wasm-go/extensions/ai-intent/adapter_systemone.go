package main

import (
	"encoding/json"
	"fmt"
	"strings"
)

// SystemOneAdapter 实现 TypeSafe System One 协议（POST /v1/systemone）的意图识别。
// 通过 choice 类型问题让模型从预设类别中选择，回答类型化、受约束。
type SystemOneAdapter struct{}

// SystemOne 协议请求结构
type SystemOneRequest struct {
	Model     string                       `json:"model"`
	State     string                       `json:"state"`
	Questions map[string]SystemOneQuestion `json:"questions"`
}

type SystemOneQuestion struct {
	Type         string            `json:"type"`
	Instructions string            `json:"instructions"`
	Criteria     map[string]string `json:"criteria"`
}

// SystemOne 协议响应结构
type SystemOneResponse struct {
	Model   string                     `json:"model"`
	Answers map[string]SystemOneAnswer `json:"answers"`
}

type SystemOneAnswer struct {
	Type          string             `json:"type"`
	Choice        string             `json:"choice"`
	Confidence    float64            `json:"confidence"`
	Probabilities map[string]float64 `json:"probabilities"`
}

const (
	// SystemOneQuestionName 意图识别问题的名称
	SystemOneQuestionName = "intent"
	// SystemOneFallbackChoice 当问题不属于任何预设类别时模型返回的兜底选项
	SystemOneFallbackChoice = "其他"
)

// DefaultSystemOneInstructions systemone 协议下 choice 问题的默认 instructions
const DefaultSystemOneInstructions = "确定用户提出的问题属于哪个预设类别，直接返回类别名称"

func (a *SystemOneAdapter) BuildRequest(c *PluginConfig, question string) ([]byte, error) {
	// criteria 的 key 来源于 scene.category（按 | 分割），
	// value 来源于 scene.criteria 中配置的语义描述（缺省时使用类别名本身）
	criteria := make(map[string]string, len(c.SceneInfo.CategoryArr)+1)
	hasFallback := false
	for _, cat := range c.SceneInfo.CategoryArr {
		cat = strings.TrimSpace(cat)
		if cat == "" {
			continue
		}
		if cat == SystemOneFallbackChoice {
			hasFallback = true
		}
		if desc, ok := c.SceneInfo.Criteria[cat]; ok && desc != "" {
			criteria[cat] = desc
		} else {
			criteria[cat] = cat
		}
	}
	// 若 scene.category 中未配置兜底类别，则追加一个，
	// 避免模型被迫在不相关的类别中选择
	if !hasFallback {
		criteria[SystemOneFallbackChoice] = "用户提出的问题不属于任何预设类别"
	}

	data := SystemOneRequest{
		Model: c.LLMInfo.ProxyModel,
		State: question,
		Questions: map[string]SystemOneQuestion{
			SystemOneQuestionName: {
				Type:         "choice",
				Instructions: c.SceneInfo.Instructions,
				Criteria:     criteria,
			},
		},
	}
	return json.Marshal(data)
}

func (a *SystemOneAdapter) ParseResponse(c *PluginConfig, responseBody []byte) (*IntentResult, error) {
	var response SystemOneResponse
	if err := json.Unmarshal(responseBody, &response); err != nil {
		return nil, fmt.Errorf("unmarshal systemone response: %w", err)
	}
	answer, ok := response.Answers[SystemOneQuestionName]
	if !ok {
		return nil, fmt.Errorf("answer for question %q not found", SystemOneQuestionName)
	}
	if answer.Choice == "" {
		return nil, fmt.Errorf("empty choice in systemone response")
	}
	return &IntentResult{
		Category:   answer.Choice,
		Confidence: answer.Confidence,
	}, nil
}
