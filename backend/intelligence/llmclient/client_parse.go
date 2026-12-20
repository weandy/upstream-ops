package llmclient

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/bejix/upstream-ops/backend/gateway"
	"github.com/bejix/upstream-ops/backend/storage"
)

var thinkTagRe = regexp.MustCompile(`(?is)<think>(.*?)</think>`)

// 仅记录独立正文读取相对首批的时间与字节增量。
type visibleRead struct {
	relUS    int64
	visBytes int
}

// A burst may contain multiple SSE events in one read. Give them the same arrival time.
type timedSSEReader struct {
	io.Reader
	receivedAt time.Time
	batch      int
}

func (r *timedSSEReader) Read(buf []byte) (int, error) {
	n, err := r.Reader.Read(buf)
	if n > 0 {
		r.receivedAt = time.Now()
		r.batch++
	}
	return n, err
}

// 同一底层读取批次内的事件共享时间戳，只有不同正文批次之间才计入 ITL。
func (res *Response) summarizeGaps(gaps []int64) {
	if len(gaps) == 0 {
		return
	}
	res.VisibleSpanUS = res.LastVisibleAt.Sub(res.FirstVisibleAt).Microseconds()
	sort.Slice(gaps, func(i, j int) bool { return gaps[i] < gaps[j] })
	n := len(gaps)
	res.MaxGapUS = gaps[n-1]
	res.ITLP50MS = float64(gaps[(n-1)/2]+gaps[n/2]) / 2000
	bursts := sort.Search(n, func(i int) bool { return gaps[i] >= 5000 })
	res.Sub5msBurstRatio = float64(bursts) / float64(n)
}

func (res *Response) captureServiceTier(obj map[string]any) {
	tier := []rune(strings.TrimSpace(asString(obj["service_tier"])))
	if len(tier) > 0 {
		res.ServiceTier = string(tier[:min(len(tier), 32)])
	}
}

func readSSEStream(r io.Reader, proto string, started time.Time, buffered bool) (*Response, error) {
	reader := &timedSSEReader{Reader: r}
	sc := bufio.NewScanner(reader)
	sc.Buffer(make([]byte, 0, 64*1024), maxSSEEventBytes+2) // 留出 CRLF

	var (
		contentBuf                   strings.Builder
		reasoningBuf                 strings.Builder
		eventName                    string
		eventData                    strings.Builder
		eventBytes                   int
		readErr                      error
		usage                        gateway.UsageTokens
		usageReported                bool
		eventAt                      time.Time
		eventBatch, lastVisibleBatch int
		firstOutput                  time.Time
		firstOutputBatch             int
		lastOutputBatch              int
		res                          Response
		gaps                         []int64
		deltaCount                   int
		terminalOK                   bool
		finishReason                 string
		streamErrMsg                 string
		sawDeltaText                 bool
	)

	capture := func(dst *strings.Builder, text string) {
		if contentBuf.Len()+reasoningBuf.Len()+len(text) > MaxCaptureBytes {
			readErr = errCaptureLimit
			return
		}
		dst.WriteString(text)
	}

	markOutput := func() {
		if deltaCount == 0 {
			firstOutput = eventAt
			firstOutputBatch = eventBatch
		}
		lastOutputBatch = eventBatch
		deltaCount++
	}

	// 同一次 Read 中的多条正文事件只计一个到达批次。
	captureVisible := func(text string) {
		if text == "" {
			return
		}
		if lastVisibleBatch != eventBatch {
			if res.VisibleChunkCount == 0 {
				res.FirstVisibleAt = eventAt
			} else {
				gaps = append(gaps, eventAt.Sub(res.LastVisibleAt).Microseconds())
			}
			lastVisibleBatch = eventBatch
			res.visibleReads = append(res.visibleReads, visibleRead{relUS: eventAt.Sub(res.FirstVisibleAt).Microseconds()})
			res.VisibleChunkCount = len(res.visibleReads)
			res.LastVisibleAt = eventAt
		}
		batch := &res.visibleReads[res.VisibleChunkCount-1]
		batch.visBytes += len(text)
		res.VisibleBytes += len(text)
		res.FirstVisibleBytes = res.visibleReads[0].visBytes
		res.MaxVisibleChunkBytes = max(res.MaxVisibleChunkBytes, batch.visBytes)
		capture(&contentBuf, text)
	}

	flushEvent := func() {
		data := strings.TrimSpace(eventData.String())
		ev := strings.ToLower(strings.TrimSpace(eventName))
		eventName = ""
		eventData.Reset()
		eventBytes = 0
		if data == "" {
			return
		}
		if data == "[DONE]" {
			if finishReason == "" || finishReason == "stop" || finishReason == "end_turn" || finishReason == "completed" {
				terminalOK = true
			}
			return
		}

		var obj map[string]any
		if err := json.Unmarshal([]byte(data), &obj); err != nil {
			return
		}
		if t, _ := obj["type"].(string); t != "" {
			ev = strings.ToLower(strings.TrimSpace(t))
		}
		var counters gateway.UsageTokens
		var reported bool
		if proto == storage.ProbeProtocolAnthropic {
			counters, reported = gateway.ParseAnthropicUsageObject(obj)
		} else {
			counters, reported = gateway.ParseOpenAIUsageObject(obj)
		}
		usage = gateway.MergeCumulativeUsage(usage, counters)
		usageReported = usageReported || reported

		switch proto {
		case storage.ProbeProtocolOpenAIResponses:
			switch ev {
			case "response.created":
				respObj, _ := obj["response"].(map[string]any)
				res.captureServiceTier(respObj)
			case "response.output_text.delta":
				if delta, _ := obj["delta"].(string); delta != "" {
					markOutput()
					sawDeltaText = true
					captureVisible(delta)
				}
			case "response.reasoning_summary_text.delta", "response.reasoning_text.delta":
				if delta, _ := obj["delta"].(string); delta != "" {
					markOutput()
					capture(&reasoningBuf, delta)
				}
			case "response.completed", "response.done":
				respObj, _ := obj["response"].(map[string]any)
				res.captureServiceTier(respObj)
				status := ""
				if respObj != nil {
					status = strings.ToLower(strings.TrimSpace(asString(respObj["status"])))
					if !sawDeltaText {
						if txt := extractResponsesOutputText(respObj); txt != "" {
							capture(&contentBuf, txt)
						}
					}
				}
				switch status {
				case "failed", "cancelled", "canceled":
					finishReason = status
					streamErrMsg = extractNestedError(respObj, "response failed")
					terminalOK = false
				case "incomplete":
					finishReason = "incomplete"
					terminalOK = false
				default:
					finishReason = "completed"
					terminalOK = true
				}
			case "response.incomplete":
				finishReason = "incomplete"
				terminalOK = false
			case "response.failed", "response.cancelled", "response.canceled", "error":
				finishReason = ev
				streamErrMsg = extractNestedError(obj, "upstream response failed")
				terminalOK = false
			}

		case storage.ProbeProtocolAnthropic:
			switch ev {
			case "content_block_delta":
				deltaObj, _ := obj["delta"].(map[string]any)
				if deltaObj != nil {
					dt := strings.ToLower(asString(deltaObj["type"]))
					switch dt {
					case "text_delta":
						if txt := asString(deltaObj["text"]); txt != "" {
							markOutput()
							captureVisible(txt)
						}
					case "thinking_delta":
						if txt := asString(deltaObj["thinking"]); txt != "" {
							markOutput()
							capture(&reasoningBuf, txt)
						}
					}
				}
			case "message_delta":
				if deltaObj, _ := obj["delta"].(map[string]any); deltaObj != nil {
					if sr := strings.TrimSpace(asString(deltaObj["stop_reason"])); sr != "" {
						finishReason = sr
					}
				}
			case "message_stop":
				if finishReason != "max_tokens" {
					terminalOK = true
				}
			case "error":
				streamErrMsg = extractNestedError(obj, "anthropic stream error")
				terminalOK = false
			}

		default: // openai_chat
			res.captureServiceTier(obj)
			if errObj, _ := obj["error"].(map[string]any); errObj != nil {
				streamErrMsg = extractNestedError(obj, "upstream stream error")
				terminalOK = false
				return
			}
			choices, _ := obj["choices"].([]any)
			if len(choices) > 0 {
				c0, _ := choices[0].(map[string]any)
				if c0 != nil {
					if fr := strings.TrimSpace(asString(c0["finish_reason"])); fr != "" {
						finishReason = fr
						if fr == "stop" || fr == "end_turn" {
							terminalOK = true
						} else if fr == "length" {
							terminalOK = false
						}
					}
					if delta, _ := c0["delta"].(map[string]any); delta != nil {
						reasoningContent := asString(delta["reasoning_content"])
						reasoning := asString(delta["reasoning"])
						content := asString(delta["content"])
						if content != "" || reasoningContent != "" || reasoning != "" {
							markOutput()
							captureVisible(content)
							capture(&reasoningBuf, reasoningContent)
							capture(&reasoningBuf, reasoning)
						}
					}
				}
			}
		}
	}

	for readErr == nil && sc.Scan() {
		line := strings.TrimRight(sc.Text(), "\r")
		if line == "" {
			flushEvent()
			continue
		}
		if len(line) > maxSSEEventBytes {
			readErr = errSSELimit
			break
		}
		if strings.HasPrefix(line, ":") {
			continue
		}
		// 同一事件可以有多行 data，不能只依赖 Scanner 的单行上限。
		eventBytes += len(line)
		if eventBytes > maxSSEEventBytes {
			readErr = errSSELimit
			break
		}
		if strings.HasPrefix(line, "event:") {
			eventName = strings.TrimSpace(strings.TrimPrefix(line, "event:"))
			continue
		}
		if strings.HasPrefix(line, "data:") {
			if eventData.Len() > 0 {
				eventData.WriteByte('\n')
			}
			eventData.WriteString(strings.TrimSpace(strings.TrimPrefix(line, "data:")))
			eventAt = reader.receivedAt
			eventBatch = reader.batch
		}
	}
	if readErr == nil {
		readErr = sc.Err()
		if errors.Is(readErr, bufio.ErrTooLong) {
			readErr = errSSELimit
		}
	}
	if readErr == nil {
		flushEvent()
	}
	var firstTokenMS int64
	if !buffered && deltaCount > 0 {
		firstTokenMS = max(1, firstOutput.Sub(started).Milliseconds())
	}
	// 仅比较输出所在的读取批次，后续用量和结束事件不延长输出跨度。
	streamBuffered := buffered || (deltaCount > 0 && firstOutputBatch == lastOutputBatch)
	res.summarizeGaps(gaps)
	if readErr != nil {
		res.Content = contentBuf.String()
		res.Reasoning = reasoningBuf.String()
		res.LatencyMS = time.Since(started).Milliseconds()
		res.FirstTokenMS = firstTokenMS
		res.StreamBuffered = streamBuffered
		res.ErrorClass = classifyTransportError(readErr)
		res.ErrorMessage = truncateString(readErr.Error(), 500)
		res.setUsage(usage, usageReported)
		return &res, readErr
	}

	content, inlineReasoning := stripThinkTags(contentBuf.String())
	if inlineReasoning != "" {
		if reasoningBuf.Len() > 0 {
			reasoningBuf.WriteString("\n")
		}
		reasoningBuf.WriteString(inlineReasoning)
	}
	// 内联思考与正文混在同一流中，无法从到达时间还原可见正文跨度。
	if content != contentBuf.String() {
		res.TPSInvalidReason = "hidden_reasoning_unsplit"
	}

	latency := time.Since(started).Milliseconds()
	if latency <= 0 {
		latency = 1
	}
	var firstVisibleTextMS int64
	if !buffered && !res.FirstVisibleAt.IsZero() && inlineReasoning == "" {
		firstVisibleTextMS = max(1, res.FirstVisibleAt.Sub(started).Milliseconds())
	}

	res.Content = content
	res.Reasoning = reasoningBuf.String()
	res.Complete = terminalOK && streamErrMsg == ""
	res.FinishReason = finishReason
	res.FirstTokenMS = firstTokenMS
	res.FirstVisibleTextMS = firstVisibleTextMS
	res.LatencyMS = latency
	res.StreamBuffered = streamBuffered
	res.ErrorClass = ErrorClassOK
	res.setUsage(usage, usageReported)
	if streamErrMsg != "" {
		res.Complete = false
		res.ErrorClass = ErrorClassUpstream
		res.ErrorMessage = truncateString(streamErrMsg, 500)
	} else if !res.Complete {
		res.ErrorClass = ErrorClassTruncated
		if finishReason == "length" || finishReason == "max_tokens" || finishReason == "incomplete" {
			res.ErrorMessage = "response truncated: " + finishReason
		} else {
			res.ErrorMessage = "stream ended before terminal event"
		}
	}
	return &res, nil
}

func parseNonStreamJSON(raw []byte, proto string, started time.Time) *Response {
	latency := time.Since(started).Milliseconds()
	if latency <= 0 {
		latency = 1
	}
	res := &Response{
		LatencyMS:      latency,
		ErrorClass:     ErrorClassOK,
		StreamBuffered: true,
	}

	var obj map[string]any
	if err := json.Unmarshal(raw, &obj); err != nil {
		res.ErrorClass = ErrorClassUpstream
		res.ErrorMessage = "invalid JSON response"
		return res
	}
	if errObj, _ := obj["error"].(map[string]any); errObj != nil {
		res.ErrorClass = ErrorClassUpstream
		res.ErrorMessage = extractNestedError(obj, "upstream error")
		res.ErrorParam, res.ErrorCode = errorObjectFields(obj)
		return res
	}

	if proto != storage.ProbeProtocolAnthropic {
		res.captureServiceTier(obj)
	}
	var rawContent, rawReasoning string
	switch proto {
	case storage.ProbeProtocolOpenAIResponses:
		res.setUsage(gateway.ParseOpenAIUsageObject(obj))
		rawContent = extractResponsesOutputText(obj)
		status := strings.ToLower(strings.TrimSpace(asString(obj["status"])))
		res.FinishReason = status
		res.Complete = status == "" || status == "completed"
	case storage.ProbeProtocolAnthropic:
		res.setUsage(gateway.ParseAnthropicUsageObject(obj))
		res.FinishReason = strings.TrimSpace(asString(obj["stop_reason"]))
		if blocks, _ := obj["content"].([]any); len(blocks) > 0 {
			var cb, rb strings.Builder
			for _, b := range blocks {
				bm, _ := b.(map[string]any)
				if bm == nil {
					continue
				}
				switch strings.ToLower(asString(bm["type"])) {
				case "text":
					cb.WriteString(asString(bm["text"]))
				case "thinking":
					rb.WriteString(asString(bm["thinking"]))
				}
			}
			rawContent = cb.String()
			rawReasoning = rb.String()
		}
		res.Complete = res.FinishReason != "max_tokens" && rawContent != ""
	default:
		res.setUsage(gateway.ParseOpenAIUsageObject(obj))
		if choices, _ := obj["choices"].([]any); len(choices) > 0 {
			c0, _ := choices[0].(map[string]any)
			if c0 != nil {
				res.FinishReason = strings.TrimSpace(asString(c0["finish_reason"]))
				if msg, _ := c0["message"].(map[string]any); msg != nil {
					rawContent = asString(msg["content"])
					rawReasoning = asString(msg["reasoning_content"])
					if rawReasoning == "" {
						rawReasoning = asString(msg["reasoning"])
					}
				}
			}
		}
		res.Complete = res.FinishReason != "length" && (res.FinishReason == "stop" || res.FinishReason == "end_turn" || rawContent != "")
	}

	content, inlineReasoning := stripThinkTags(rawContent)
	res.Content = content
	if inlineReasoning != "" {
		if rawReasoning != "" {
			rawReasoning += "\n"
		}
		rawReasoning += inlineReasoning
	}
	res.Reasoning = rawReasoning
	if !res.Complete && res.ErrorClass == ErrorClassOK {
		res.ErrorClass = ErrorClassTruncated
		res.ErrorMessage = "incomplete response"
	}
	return res
}

// 滑动窗口统计集中度，累计字节首次达到 20% 和 85% 的批次界定回归区间。
func (res *Response) steadyThroughput() float64 {
	reads := res.visibleReads
	if len(reads) == 0 || res.VisibleBytes == 0 {
		return 0
	}
	var left, windowBytes, peakBytes, cumulative int
	var t20, t85 int64
	for i, read := range reads {
		if i == 0 || read.relUS-reads[i-1].relUS >= 20_000 {
			res.DeliveryGroupCount++
		}
		windowBytes += read.visBytes
		for read.relUS-reads[left].relUS > 200_000 {
			windowBytes -= reads[left].visBytes
			left++
		}
		peakBytes = max(peakBytes, windowBytes)
		if cumulative*100 < res.VisibleBytes*20 {
			t20 = read.relUS
		}
		if cumulative*100 < res.VisibleBytes*85 {
			t85 = read.relUS
		}
		cumulative += read.visBytes
	}
	res.Peak200Ratio = float64(peakBytes) / float64(res.VisibleBytes)
	res.SteadySpanUS = t85 - t20
	// 对累计 token 阶梯函数做连续时间最小二乘拟合，同一时刻拆成多批不改变斜率。
	lastBucket := int64(-1)
	var innerBytes int
	var weightedTokens float64
	for _, read := range reads {
		if read.relUS < t20 || read.relUS > t85 {
			continue
		}
		// 窗口两端的批次权重为零，单独检查内部是否有足够正文参与拟合。
		if read.relUS > t20 && read.relUS < t85 {
			innerBytes += read.visBytes
		}
		if bucket := read.relUS / 100_000; bucket != lastBucket {
			res.SteadyActiveBuckets++
			lastBucket = bucket
		}
		if res.SteadySpanUS > 0 {
			u := float64(read.relUS-t20) / float64(res.SteadySpanUS)
			delta := float64(res.VisibleTokens) * float64(read.visBytes) / float64(res.VisibleBytes)
			weightedTokens += delta * u * (1 - u)
		}
	}
	res.steadyInnerRatio = float64(innerBytes) / float64(res.VisibleBytes)
	if res.SteadySpanUS == 0 {
		return 0
	}
	return 6e6 * weightedTokens / float64(res.SteadySpanUS)
}

func finalizeResponseMetrics(res *Response) {
	if res == nil {
		return
	}
	if size := len(res.Content) + len(res.Reasoning); res.OutputTokens == 0 && size > 0 {
		// 上游未返回 usage 时保守估算输出 Token（按每 4 字节 ~1 token，至少 1）。
		res.OutputTokens = max(1, size/4)
		res.UsageEstimated = true
	}
	res.VisibleTokens = max(0, res.OutputTokens-res.ReasoningTokens)
	if !res.FirstVisibleAt.IsZero() && !res.LastVisibleAt.IsZero() {
		res.VisibleSpanUS = max(0, res.LastVisibleAt.Sub(res.FirstVisibleAt).Microseconds())
	}
	if res.VisibleBytes == 0 {
		res.VisibleBytes = len(res.Content)
	}
	fit := res.steadyThroughput()
	res.visibleReads = nil
	if !res.Complete {
		return
	}
	res.TPS, res.TPSQuality = 0, "low"
	span := res.VisibleSpanUS
	if res.StreamBuffered || res.VisibleChunkCount <= 1 || res.Content == "" {
		res.StreamVerdict = "buffered"
		res.TPSInvalidReason = "buffered"
		return
	}
	// 即使用量缺失，读取时序仍能识别集中倾泻。缺测原因优先保留用量问题。
	longOutput := res.VisibleTokens >= 100 || (res.UsageEstimated && res.VisibleBytes >= 400)
	if (longOutput && res.Peak200Ratio >= 0.80) || (res.VisibleTokens >= 60 && span < 250_000) || span < 25_000 ||
		(res.VisibleChunkCount >= 6 && res.FirstVisibleTextMS >= 800 && span < 80_000 && res.Sub5msBurstRatio >= 0.80) {
		res.StreamVerdict = "suspect_buffered"
	}
	switch {
	case res.UsageEstimated:
		res.TPSInvalidReason = "estimated_usage"
	case res.TPSInvalidReason != "" || res.VisibleTokens <= 0 || (res.Reasoning != "" && res.ReasoningTokens == 0):
		res.TPSInvalidReason = "hidden_reasoning_unsplit"
	case res.StreamVerdict == "suspect_buffered":
		res.TPSInvalidReason = "suspect_buffered"
	case res.VisibleTokens >= 100:
		if res.Peak200Ratio >= 0.50 || span < 550_000 || res.SteadySpanUS < 360_000 ||
			res.SteadyActiveBuckets < 4 || res.steadyInnerRatio < 0.20 {
			res.TPSInvalidReason = "insufficient_steady_window"
			return
		}
		res.TPS, res.TPSQuality = fit, "high"
	case res.VisibleChunkCount < 3:
		res.TPSInvalidReason = "too_few_chunks"
	default:
		// 首批正文在计时起点已经到达，按字节占比估算该批 token。
		first := max(1, int(math.Round(float64(res.VisibleTokens)*float64(res.FirstVisibleBytes)/float64(res.VisibleBytes))))
		measured := res.VisibleTokens - first
		fraction := float64(res.MaxVisibleChunkBytes) / float64(res.VisibleBytes)
		switch {
		case measured < 8:
			res.TPSInvalidReason = "too_few_tokens"
		case span < 30_000 || (span < 120_000 && (res.VisibleChunkCount < 5 || fraction > 0.45)):
			res.TPSInvalidReason = "span_too_short"
		default:
			res.TPS = float64(measured) * 1e6 / float64(span)
			res.TPSQuality = "normal"
		}
	}
	if res.TPS > 0 {
		res.StreamVerdict = "genuine_sse"
		res.GenerationMS = span / 1000
	}
}

func stripThinkTags(s string) (clean, thinking string) {
	if !strings.Contains(strings.ToLower(s), "<think>") {
		return s, ""
	}
	var thinkParts []string
	matches := thinkTagRe.FindAllStringSubmatch(s, -1)
	for _, m := range matches {
		if len(m) > 1 {
			if part := strings.TrimSpace(m[1]); part != "" {
				thinkParts = append(thinkParts, part)
			}
		}
	}
	clean = strings.TrimSpace(thinkTagRe.ReplaceAllString(s, ""))
	return clean, strings.Join(thinkParts, "\n")
}

func extractResponsesOutputText(obj map[string]any) string {
	if obj == nil {
		return ""
	}
	if direct := asString(obj["output_text"]); direct != "" {
		return direct
	}
	outputs, _ := obj["output"].([]any)
	var b strings.Builder
	for _, item := range outputs {
		m, _ := item.(map[string]any)
		if m == nil {
			continue
		}
		contents, _ := m["content"].([]any)
		for _, c := range contents {
			cm, _ := c.(map[string]any)
			if cm == nil {
				continue
			}
			typ := strings.ToLower(asString(cm["type"]))
			if typ == "output_text" || typ == "text" {
				b.WriteString(asString(cm["text"]))
			}
		}
	}
	return b.String()
}

func (r *Response) setUsage(u gateway.UsageTokens, reported bool) {
	r.UsageReported = reported
	r.CacheReadFieldPresent, r.CacheWriteFieldPresent = u.CacheReadFieldPresent, u.CacheWriteFieldPresent
	r.InputTokens = u.InputTokens
	r.OutputTokens = u.OutputTokens
	r.CacheReadTokens = u.CacheReadTokens
	r.CacheCreationTokens = u.CacheCreationTokens
	r.CacheCreation5mTokens = u.CacheCreation5mTokens
	r.CacheCreation1hTokens = u.CacheCreation1hTokens
	r.ReasoningTokens = u.ReasoningTokens
}

func looksLikeSSE(prefix []byte) bool {
	for _, field := range []string{"data:", "event:", ":", "id:", "retry:"} {
		if bytes.HasPrefix(prefix, []byte(field)) {
			return true
		}
	}
	return false
}

func classifyHTTPStatus(code int) string {
	switch {
	case code == 401 || code == 403:
		return ErrorClassAuth
	case code == 429:
		return ErrorClassRateLimit
	case code == 408 || code == 504:
		return ErrorClassTimeout
	case code == 400 || code == 404 || code == 405 || code == 413 || code == 415 || code == 422:
		return ErrorClassConfig
	case code >= 500:
		return ErrorClassUpstream
	default:
		return ErrorClassUpstream
	}
}

func classifyTransportError(err error) string {
	if err == nil {
		return ErrorClassOK
	}
	if errors.Is(err, errLocalLimit) {
		return ErrorClassLocalLimit
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return ErrorClassTimeout
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return ErrorClassTimeout
	}
	return ErrorClassNetwork
}

func extractErrorMessage(body []byte, fallback string) string {
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 {
		return fallback
	}
	var obj map[string]any
	if err := json.Unmarshal(trimmed, &obj); err == nil {
		if msg := extractNestedError(obj, ""); msg != "" {
			return truncateString(msg, 500)
		}
	}
	// 避免把大段 HTML 错误页直接入库展示。
	lower := strings.ToLower(string(trimmed[:min(len(trimmed), 128)]))
	if strings.Contains(lower, "<html") || strings.Contains(lower, "<!doctype") {
		return fallback
	}
	return truncateString(string(trimmed), 500)
}

func extractHTTPErrorFields(body []byte) (param, code string) {
	var obj map[string]any
	if err := json.Unmarshal(body, &obj); err != nil {
		return "", ""
	}
	param, code = errorObjectFields(obj)
	if param == "" {
		// Some OpenAI-compatible servers use a validation error with a field path.
		if issues, ok := obj["detail"].([]any); ok && len(issues) == 1 {
			issue, _ := issues[0].(map[string]any)
			path, _ := issue["loc"].([]any)
			if len(path) >= 2 && asString(path[0]) == "body" {
				return asString(path[1]), asString(issue["type"])
			}
		}
	}
	return param, code
}

func errorObjectFields(obj map[string]any) (param, code string) {
	if nested, ok := obj["error"].(map[string]any); ok {
		obj = nested
	}
	code = asString(obj["code"])
	if code == "" {
		code = asString(obj["type"])
	}
	return asString(obj["param"]), code
}

func extractNestedError(obj map[string]any, fallback string) string {
	if obj == nil {
		return fallback
	}
	if respObj, _ := obj["response"].(map[string]any); respObj != nil {
		if msg := extractNestedError(respObj, ""); msg != "" {
			return msg
		}
	}
	if errObj, _ := obj["error"].(map[string]any); errObj != nil {
		if msg := strings.TrimSpace(asString(errObj["message"])); msg != "" {
			return msg
		}
		if typ := strings.TrimSpace(asString(errObj["type"])); typ != "" {
			return typ
		}
	}
	if msg := strings.TrimSpace(asString(obj["message"])); msg != "" {
		return msg
	}
	// 兼容 RFC 7807 / Cloudflare 错误体（title + detail）。
	title := strings.TrimSpace(asString(obj["title"]))
	detail := strings.TrimSpace(asString(obj["detail"]))
	if title != "" && detail != "" {
		return title + " - " + detail
	}
	if title != "" {
		return title
	}
	if detail != "" {
		return detail
	}
	return fallback
}

func asString(v any) string {
	s, _ := v.(string)
	return s
}

func truncateString(s string, maxRunes int) string {
	runes := []rune(strings.TrimSpace(s))
	if len(runes) <= maxRunes {
		return string(runes)
	}
	return string(runes[:maxRunes]) + "..."
}
