package intelligence

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/bejix/upstream-ops/backend/intelligence/llmclient"
)

// formatProbeFailure 将上游响应与底层传输错误转换为直观、精准、带量化指标和排查建议的中文摘要与详情。
// 仅改变人类可读文本，不修改任何 ErrorClass / RetryAfterSec 等退避分类字段。
func formatProbeFailure(resp *llmclient.Response, execErr error, req llmclient.Request) (summary, detail string) {
	var (
		httpStatus      int
		errClass        string
		finishReason    string
		latencyMS       int64
		firstTokenMS    int64
		outputTokens    int
		reasoningTokens int
		hasReasoning    bool
		retryAfterSec   int
		complete        bool
		rawMsg          string
	)
	if resp != nil {
		httpStatus = resp.HTTPStatus
		errClass = resp.ErrorClass
		finishReason = strings.ToLower(strings.TrimSpace(resp.FinishReason))
		latencyMS = resp.LatencyMS
		firstTokenMS = resp.FirstTokenMS
		outputTokens = resp.OutputTokens
		reasoningTokens = resp.ReasoningTokens
		hasReasoning = strings.TrimSpace(resp.Reasoning) != ""
		retryAfterSec = resp.RetryAfterSec
		complete = resp.Complete
		rawMsg = strings.TrimSpace(resp.ErrorMessage)
	}
	if rawMsg == "" && execErr != nil {
		rawMsg = strings.TrimSpace(execErr.Error())
	}

	rawCleaned := cleanRawProbeError(rawMsg, httpStatus)
	if errClass == llmclient.ErrorClassLocalLimit {
		return "探测端读取超限", rawCleaned
	}
	lowerRaw := strings.ToLower(rawMsg)
	latencyStr := formatProbeDuration(latencyMS)
	ttftStr := formatProbeDuration(firstTokenMS)
	timeoutSec := int(req.Timeout.Seconds())
	effort := normalizeVisibleReasoningEffort(req.ReasoningEffort)

	// 1. 输出达到 max_tokens 预算上限被截断（排除 HTTP 4xx/5xx 参数或服务端错误）。
	if (httpStatus == 0 || (httpStatus >= 200 && httpStatus < 300)) && isMaxTokensTruncated(finishReason, lowerRaw) {
		var parts []string
		switch {
		case outputTokens > 0 && req.MaxTokens > 0:
			parts = append(parts, fmt.Sprintf("总输出 %d / 请求上限 %d tokens", outputTokens, req.MaxTokens))
		case req.MaxTokens > 0:
			parts = append(parts, fmt.Sprintf("请求上限 %d tokens", req.MaxTokens))
		case outputTokens > 0:
			parts = append(parts, fmt.Sprintf("总输出 %d tokens", outputTokens))
		}
		if reasoningTokens > 0 {
			parts = append(parts, fmt.Sprintf("思考 %d tokens", reasoningTokens))
			if outputTokens >= reasoningTokens {
				parts = append(parts, fmt.Sprintf("非思考 %d tokens", outputTokens-reasoningTokens))
			}
		} else if hasReasoning {
			parts = append(parts, "含思考链")
		}
		if latencyStr != "" {
			parts = append(parts, "耗时 "+latencyStr)
		}
		if effort != "" {
			parts = append(parts, "思考档位 "+effort)
		}
		base := strings.Join(parts, "，")
		hint := "可提高输出总预算，或降低思考档位以留出正文空间"
		if base == "" {
			return "输出达上限被截断", hint
		}
		return "输出达上限被截断", base + "；" + hint
	}

	// 2. 请求被调用方中途取消（区分于超时）。
	if (errors.Is(execErr, context.Canceled) || strings.Contains(lowerRaw, "context canceled")) &&
		!errors.Is(execErr, context.DeadlineExceeded) {
		if latencyStr != "" {
			return "请求被中途取消", fmt.Sprintf("等待 %s 后中断（调用方取消请求或服务重启）", latencyStr)
		}
		return "请求被中途取消", "调用方取消请求或服务重启导致中断"
	}

	// 3. 单次请求超时。
	if errClass == llmclient.ErrorClassTimeout ||
		errors.Is(execErr, context.DeadlineExceeded) ||
		strings.Contains(lowerRaw, "context deadline exceeded") ||
		strings.Contains(lowerRaw, "client.timeout") ||
		strings.Contains(lowerRaw, "i/o timeout") {
		var parts []string
		switch {
		case latencyStr != "" && timeoutSec > 0:
			parts = append(parts, fmt.Sprintf("已等待 %s（超时上限 %ds）", latencyStr, timeoutSec))
		case timeoutSec > 0:
			parts = append(parts, fmt.Sprintf("超过设定上限 %ds", timeoutSec))
		case latencyStr != "" :
			parts = append(parts, "已等待 "+latencyStr)
		}
		if ttftStr != "" {
			parts = append(parts, "首字 "+ttftStr)
		} else if outputTokens == 0 {
			parts = append(parts, "未收到首字")
		}
		if outputTokens > 0 {
			parts = append(parts, fmt.Sprintf("已输出 %d tokens", outputTokens))
		}
		if effort != "" {
			parts = append(parts, "思考档位 "+effort)
		}
		base := strings.Join(parts, "，")
		hint := "建议放宽超时或降低思考档位"
		if base == "" {
			return "请求超时", hint
		}
		return "请求超时", base + "；" + hint
	}

	// 4. 上游限流 HTTP 429。
	if httpStatus == 429 || errClass == llmclient.ErrorClassRateLimit {
		var parts []string
		if retryAfterSec > 0 {
			parts = append(parts, fmt.Sprintf("建议 %ds 后重试", retryAfterSec))
		}
		if latencyStr != "" {
			parts = append(parts, "耗时 "+latencyStr)
		}
		if rawCleaned != "" {
			parts = append(parts, rawCleaned)
		}
		return "上游触发限流 (HTTP 429)", strings.Join(parts, "，")
	}

	// 5. 鉴权失败 HTTP 401/403。
	if httpStatus == 401 || httpStatus == 403 || errClass == llmclient.ErrorClassAuth {
		sum := "鉴权失败"
		if httpStatus > 0 {
			sum = fmt.Sprintf("鉴权失败 (HTTP %d)", httpStatus)
		}
		parts := []string{"请检查 API Key 或分组权限"}
		if rawCleaned != "" {
			parts = append(parts, rawCleaned)
		}
		return sum, strings.Join(parts, "：")
	}

	// 6. 上游服务异常 HTTP 5xx。
	if httpStatus >= 500 || errClass == llmclient.ErrorClassUpstream {
		sum := formatUpstreamHTTP5xxSummary(httpStatus)
		var parts []string
		if latencyStr != "" {
			parts = append(parts, "耗时 "+latencyStr)
		}
		if retryAfterSec > 0 {
			parts = append(parts, fmt.Sprintf("建议 %ds 后重试", retryAfterSec))
		}
		if rawCleaned != "" {
			parts = append(parts, rawCleaned)
		}
		return sum, strings.Join(parts, "，")
	}

	// 7. HTTP 4xx 参数/路由拒绝 或 本地配置异常。
	if (httpStatus >= 400 && httpStatus < 500) || errClass == llmclient.ErrorClassConfig {
		sum := "探测配置异常"
		if httpStatus == 404 {
			sum = "上游模型或接口不存在 (HTTP 404)"
		} else if httpStatus >= 400 && httpStatus < 500 {
			sum = fmt.Sprintf("请求参数被上游拒绝 (HTTP %d)", httpStatus)
		}
		if rawCleaned != "" {
			return sum, rawCleaned
		}
		return sum, "请检查目标地址、模型名与请求参数"
	}

	// 8. 上游流中途断开 / 未完整结束。
	if errClass == llmclient.ErrorClassTruncated ||
		(resp != nil && !complete && execErr == nil) ||
		strings.Contains(lowerRaw, "stream ended") ||
		strings.Contains(lowerRaw, "stream closed") ||
		strings.Contains(lowerRaw, "unexpected eof") ||
		lowerRaw == "eof" {
		var parts []string
		if latencyStr != "" {
			parts = append(parts, "耗时 "+latencyStr)
		}
		if outputTokens > 0 {
			parts = append(parts, fmt.Sprintf("已输出 %d tokens", outputTokens))
		}
		parts = append(parts, "上游未发送结束标记")
		if rawCleaned != "" && !isGenericRawError(rawCleaned) {
			parts = append(parts, rawCleaned)
		}
		return "上游流中途断开", strings.Join(parts, "，")
	}

	// 9. 网络连接异常或其余未知错误。
	sum := "网络连接异常"
	if errClass == "" && execErr == nil {
		sum = "检测异常"
	}
	var parts []string
	if latencyStr != "" {
		parts = append(parts, "耗时 "+latencyStr)
	}
	if rawCleaned != "" {
		parts = append(parts, rawCleaned)
	}
	return sum, strings.Join(parts, "，")
}

// formatLivenessFailure 生成面向测活历史列表与测活告警的单行精准中文原因。
func formatLivenessFailure(resp *llmclient.Response, execErr error, req llmclient.Request) string {
	if execErr == nil && resp != nil && resp.Complete && strings.TrimSpace(resp.Content) == "" {
		if resp.ReasoningTokens > 0 || strings.TrimSpace(resp.Reasoning) != "" {
			if resp.OutputTokens > 0 {
				return fmt.Sprintf("上游返回空正文（仅输出了思考链，已耗 %d tokens，建议增大输出上限或关闭思考）", resp.OutputTokens)
			}
			return "上游返回空正文（仅输出了思考链，建议增大输出上限或关闭思考）"
		}
		return "上游返回空正文（HTTP 200 但无可见输出）"
	}
	summary, detail := formatProbeFailure(resp, execErr, req)
	if detail == "" {
		return summary
	}
	return summary + "：" + detail
}

// formatLMFPDRoundFailure 生成模型指纹单轮失败的精简中文原因。
func formatLMFPDRoundFailure(resp *llmclient.Response, execErr error, req llmclient.Request) string {
	summary, detail := formatProbeFailure(resp, execErr, req)
	if detail == "" {
		return summary
	}
	return truncateRunes(summary+"（"+detail+"）", 120)
}

func isMaxTokensTruncated(finishReason, lowerRaw string) bool {
	switch finishReason {
	case "length", "max_tokens", "incomplete":
		return true
	}
	return strings.Contains(lowerRaw, "response truncated:")
}

func formatUpstreamHTTP5xxSummary(status int) string {
	switch status {
	case 502:
		return "上游网关错误 (HTTP 502)"
	case 503:
		return "上游暂时过载 (HTTP 503)"
	case 504:
		return "上游网关超时 (HTTP 504)"
	case 524:
		return "上游响应超时 (HTTP 524)"
	default:
		if status >= 500 {
			return fmt.Sprintf("上游服务异常 (HTTP %d)", status)
		}
		return "上游服务异常"
	}
}

func formatProbeDuration(ms int64) string {
	if ms <= 0 {
		return ""
	}
	if ms < 1000 {
		return fmt.Sprintf("%dms", ms)
	}
	return fmt.Sprintf("%.1fs", float64(ms)/1000.0)
}

func normalizeVisibleReasoningEffort(effort string) string {
	trimmed := strings.TrimSpace(effort)
	if trimmed == "" || strings.EqualFold(trimmed, "omit") {
		return ""
	}
	return trimmed
}

func cleanRawProbeError(raw string, httpStatus int) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	s = strings.ReplaceAll(s, "\r\n", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.ReplaceAll(s, "\t", " ")
	s = strings.Join(strings.Fields(s), " ")
	if httpStatus > 0 {
		prefix := fmt.Sprintf("HTTP %d:", httpStatus)
		if strings.HasPrefix(s, prefix) {
			s = strings.TrimSpace(strings.TrimPrefix(s, prefix))
		}
	}
	return truncateRunes(s, 160)
}

func isGenericRawError(s string) bool {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "", "eof", "incomplete response", "incomplete pelican response", "empty response", "empty or incomplete liveness response":
		return true
	default:
		return false
	}
}
