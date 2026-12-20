package llmclient

import (
	"context"
	"encoding/json"
	"strings"
)

// 只传计量需要的字段，避免在账本中保留密钥或题面。
type RequestInfo struct {
	Model, Protocol, ReasoningEffort string
	InputTokens, OutputLimit         int
}

type AfterRequest func(*Response, error)
type RequestMeter interface {
	BeforeRequest(RequestInfo) (AfterRequest, error)
}
type meterKey struct{}

func WithRequestMeter(ctx context.Context, meter RequestMeter) context.Context {
	return context.WithValue(ctx, meterKey{}, meter)
}

func PreviewRequest(req Request) (RequestInfo, error) {
	proto := normalizeProtocol(req.Protocol)
	_, body, err := buildRequestBody(proto, req)
	if err != nil {
		return RequestInfo{}, err
	}
	return requestInfo(req, proto, body), nil
}

func requestInfo(req Request, proto string, body []byte) RequestInfo {
	// 以最终请求为准，包含手动思考模式自动扩大的输出上限。
	var limits struct {
		MaxTokens     int `json:"max_tokens"`
		MaxOutput     int `json:"max_output_tokens"`
		MaxCompletion int `json:"max_completion_tokens"`
	}
	_ = json.Unmarshal(body, &limits)
	size := len(requestSystemText(req))
	if len(req.Turns) == 0 {
		size += len(req.Prompt)
	}
	for _, turn := range req.Turns {
		for _, block := range turn.Blocks {
			size += len(block.Text)
		}
	}
	effort := normalizeReasoningEffort(req.ReasoningEffort)
	if effort == "" {
		effort = "omit"
	}
	return RequestInfo{Model: strings.TrimSpace(req.Model), Protocol: proto, ReasoningEffort: effort,
		InputTokens: max(1, (size+3)/4), OutputLimit: max(limits.MaxTokens, limits.MaxOutput, limits.MaxCompletion)}
}
