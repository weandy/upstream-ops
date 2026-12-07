package gateway

import (
	"bufio"
	"bytes"
	"encoding/json"
	"math"
	"strconv"
	"strings"

	"github.com/bejix/upstream-ops/backend/gateway/protocol"
)

// 本文件 usage 解析对齐 sub2api：
//   - openAIUsageFromGJSON / openAICacheReadTokensFromUsage / openAICacheCreationTokensFromUsage
//     (tmp/sub2api/backend/internal/service/openai_gateway_response_handling.go)
//   - stream_options.include_usage 强制打开
//     (tmp/sub2api/backend/internal/service/openai_gateway_chat_completions_raw.go)
//   - SSE 按「空行分事件」拼 data: 行，再抽 usage
//     (extractCCStreamUsage：末帧 usage 覆盖)

// ParseOpenAIUsage 从 OpenAI 兼容 JSON（含 stream chunk）解析 usage。
func ParseOpenAIUsage(body []byte) UsageTokens {
	body = bytes.TrimSpace(body)
	if len(body) == 0 {
		return UsageTokens{}
	}
	var raw map[string]any
	if err := json.Unmarshal(body, &raw); err != nil {
		return UsageTokens{}
	}
	out, _ := ParseOpenAIUsageObject(raw)
	return out
}

// ParseOpenAIUsageObject decodes an already parsed response or event. Reported
// is true even for an explicitly empty usage object or zero token counts.
func ParseOpenAIUsageObject(raw map[string]any) (out UsageTokens, reported bool) {
	usageObj, toolUsage := openAIUsageObjects(raw)
	if usageObj == nil {
		if !hasAnyTokenField(raw) {
			return UsageTokens{}, false
		}
		usageObj = raw
	}
	out = parseUsageMapSub2API(usageObj)
	mergeOpenAIImageToolUsage(&out, toolUsage)
	return out, true
}

// openAIUsageObjects 兼容 Chat 顶层 usage 与 Responses 终态的 response.usage。
func openAIUsageObjects(raw map[string]any) (usage, imageToolUsage map[string]any) {
	usage, _ = raw["usage"].(map[string]any)
	toolUsage, _ := raw["tool_usage"].(map[string]any)
	if toolUsage != nil {
		imageToolUsage, _ = toolUsage["image_gen"].(map[string]any)
	}
	if usage != nil {
		return usage, imageToolUsage
	}
	if response, ok := raw["response"].(map[string]any); ok {
		usage, _ = response["usage"].(map[string]any)
		if usage != nil {
			if toolUsage, _ := response["tool_usage"].(map[string]any); toolUsage != nil {
				imageToolUsage, _ = toolUsage["image_gen"].(map[string]any)
			}
			return usage, imageToolUsage
		}
	}
	if data, ok := raw["data"].(map[string]any); ok {
		usage, _ = data["usage"].(map[string]any)
		if usage != nil {
			return usage, imageToolUsage
		}
		if response, ok := data["response"].(map[string]any); ok {
			usage, _ = response["usage"].(map[string]any)
			if toolUsage, _ := response["tool_usage"].(map[string]any); toolUsage != nil {
				imageToolUsage, _ = toolUsage["image_gen"].(map[string]any)
			}
		}
	}
	return usage, imageToolUsage
}

func mergeOpenAIImageToolUsage(out *UsageTokens, imageToolUsage map[string]any) {
	if out == nil || imageToolUsage == nil || out.ImageOutputTokens > 0 {
		return
	}
	if details, ok := imageToolUsage["output_tokens_details"].(map[string]any); ok {
		out.ImageOutputTokens = max0(mapInt(details, "image_tokens"))
	}
}

func hasAnyTokenField(m map[string]any) bool {
	for _, k := range []string{
		"prompt_tokens", "completion_tokens", "input_tokens", "output_tokens",
		"cache_read_input_tokens", "cached_tokens", "cache_read_tokens",
		"prompt_tokens_details", "input_tokens_details", "output_tokens_details", "completion_tokens_details",
		"prompt_cache_hit_tokens", "cache_hit_tokens",
		"cache_write_tokens", "cache_creation_input_tokens", "cache_write_input_tokens", "cache_creation_tokens", "cached_creation_tokens",
		"cache_creation", "cache_creation_5m_input_tokens", "cache_creation_1h_input_tokens",
		"cache_creation_5m_tokens", "cache_creation_1h_tokens",
		"cache_write_5m_input_tokens", "cache_write_1h_input_tokens", "cache_write_5m_tokens", "cache_write_1h_tokens",
	} {
		if _, ok := m[k]; ok {
			return true
		}
	}
	return false
}

// parseUsageMapSub2API 对齐 sub2api openAIUsageFromGJSON。
func parseUsageMapSub2API(u map[string]any) UsageTokens {
	out := UsageTokens{}

	// input: 优先 input_tokens，否则 prompt_tokens
	if v := mapInt(u, "input_tokens"); v != 0 {
		out.InputTokens = max0(v)
	} else {
		out.InputTokens = max0(mapInt(u, "prompt_tokens"))
	}
	// output: 优先 output_tokens，否则 completion_tokens
	if v := mapInt(u, "output_tokens"); v != 0 {
		out.OutputTokens = max0(v)
	} else {
		out.OutputTokens = max0(mapInt(u, "completion_tokens"))
	}

	out.CacheReadTokens, out.CacheReadFieldPresent = openAICacheReadTokensFromUsage(u)
	out.CacheCreationTokens, out.CacheWriteFieldPresent = openAICacheCreationTokensFromUsage(u)

	// 图像输出 + 推理 token（展示用，费用含在 output 内，不与 output 互斥拆分）
	if d, ok := u["output_tokens_details"].(map[string]any); ok {
		out.ImageOutputTokens = max0(mapInt(d, "image_tokens"))
		out.ReasoningTokens = max0(mapInt(d, "reasoning_tokens"))
	}
	if d, ok := u["completion_tokens_details"].(map[string]any); ok {
		if out.ImageOutputTokens == 0 {
			out.ImageOutputTokens = max0(mapInt(d, "image_tokens"))
		}
		if out.ReasoningTokens == 0 {
			out.ReasoningTokens = max0(mapInt(d, "reasoning_tokens"))
		}
	}

	c5, has5m := cacheCreationBucket(u, "5m")
	c1h, has1h := cacheCreationBucket(u, "1h")
	out.CacheWriteFieldPresent = out.CacheWriteFieldPresent || has5m || has1h
	out.CacheCreation5mTokens = c5
	out.CacheCreation1hTokens = c1h
	if out.CacheCreationTokens == 0 && (c5 > 0 || c1h > 0) {
		out.CacheCreationTokens = c5 + c1h
	}
	return out
}

// openAICacheReadTokensFromUsage 对齐 sub2api：
// 优先采用标准嵌套字段（含 0），兼容字段之间优先采用正数。
func openAICacheReadTokensFromUsage(u map[string]any) (int, bool) {
	for _, key := range []string{"input_tokens_details", "prompt_tokens_details"} {
		if d, ok := u[key].(map[string]any); ok {
			if n, present := cacheTokenCount(d, "cached_tokens"); present {
				return n, true
			}
		}
	}
	return firstPositiveCacheCounter(u,
		"cache_read_input_tokens",
		"cache_read_tokens",
		"cached_tokens",
		"prompt_cache_hit_tokens",
		"cache_hit_tokens",
	)
}

func openAICacheCreationTokensFromUsage(u map[string]any) (int, bool) {
	var nestedPresent bool
	for _, key := range []string{"input_tokens_details", "prompt_tokens_details"} {
		if d, ok := u[key].(map[string]any); ok {
			if n, present := cacheTokenCount(d, "cache_write_tokens"); present {
				return n, true
			}
			if n, present := cacheTokenCount(d, "cache_creation_tokens"); present {
				return n, true
			}
			n, present := firstPositiveCacheCounter(d, "cached_creation_tokens", "cache_creation_input_tokens", "cache_write_input_tokens")
			if n > 0 {
				return n, true
			}
			nestedPresent = nestedPresent || present
		}
	}
	n, present := firstPositiveCacheCounter(u,
		"cache_write_tokens",
		"cache_creation_input_tokens",
		"cache_write_input_tokens",
		"cache_creation_tokens",
		"cached_creation_tokens",
	)
	return n, present || nestedPresent
}

func cacheCreationBucket(usage map[string]any, ttl string) (int, bool) {
	flatKeys := []string{"cache_creation_" + ttl + "_input_tokens", "cache_creation_" + ttl + "_tokens",
		"cache_write_" + ttl + "_input_tokens", "cache_write_" + ttl + "_tokens"}
	for _, key := range flatKeys {
		if n, present := cacheTokenCount(usage, key); present {
			return n, true
		}
	}
	for _, field := range []string{"input_tokens_details", "prompt_tokens_details"} {
		if details, ok := usage[field].(map[string]any); ok {
			for _, key := range flatKeys {
				if n, present := cacheTokenCount(details, key); present {
					return n, true
				}
			}
		}
	}
	creation, _ := usage["cache_creation"].(map[string]any)
	return cacheTokenCount(creation, "ephemeral_"+ttl+"_input_tokens")
}

func max0(n int) int {
	if n < 0 {
		return 0
	}
	return n
}

func mapInt(m map[string]any, keys ...string) int {
	for _, k := range keys {
		if v, ok := m[k]; ok {
			switch n := v.(type) {
			case float64:
				return int(n)
			case int:
				return n
			case int64:
				return int(n)
			case json.Number:
				if i, err := n.Int64(); err == nil {
					return int(i)
				}
			case string:
				// 少数上游把数字当字符串
				var f float64
				if err := json.Unmarshal([]byte(n), &f); err == nil {
					return int(f)
				}
			}
		}
	}
	return 0
}

// Null, malformed values and empty detail objects carry no cache counter.
func cacheTokenCount(m map[string]any, key string) (int, bool) {
	var n float64
	var err error
	switch value := m[key].(type) {
	case int:
		return max0(value), value >= 0
	case int64:
		if value < 0 || value > int64(math.MaxInt) {
			return 0, false
		}
		return int(value), true
	case float64:
		n = value
	case json.Number:
		n, err = value.Float64()
	case string:
		n, err = strconv.ParseFloat(strings.TrimSpace(value), 64)
	default:
		return 0, false
	}
	if err != nil || n < 0 || n >= -float64(math.MinInt) || n != math.Trunc(n) {
		return 0, false
	}
	return int(n), true
}

func firstPositiveCacheCounter(m map[string]any, keys ...string) (int, bool) {
	var present bool
	for _, k := range keys {
		n, found := cacheTokenCount(m, k)
		if n > 0 {
			return n, true
		}
		present = present || found
	}
	return 0, present
}

// ParseAnthropicUsage 从 Anthropic messages JSON 解析 usage。
func ParseAnthropicUsage(body []byte) UsageTokens {
	var raw map[string]any
	if err := json.Unmarshal(body, &raw); err != nil {
		return UsageTokens{}
	}
	u, _ := ParseAnthropicUsageObject(raw)
	return u
}

// ParseAnthropicUsageObject handles both message_start and top-level usage.
func ParseAnthropicUsageObject(raw map[string]any) (UsageTokens, bool) {
	var u UsageTokens
	message, _ := raw["message"].(map[string]any)
	initial, _ := message["usage"].(map[string]any)
	if initial != nil {
		u = parseAnthropicUsageMap(initial)
	}
	usage, _ := raw["usage"].(map[string]any)
	if usage == nil && hasAnyTokenField(raw) {
		usage = raw
	}
	if usage != nil {
		u = MergeCumulativeUsage(u, parseAnthropicUsageMap(usage))
	}
	return u, initial != nil || usage != nil
}

func parseAnthropicUsageMap(usageObj map[string]any) UsageTokens {
	u := parseUsageMapSub2API(usageObj)
	if u.InputTokens == 0 {
		u.InputTokens = max0(mapInt(usageObj, "input_tokens"))
	}
	if u.OutputTokens == 0 {
		u.OutputTokens = max0(mapInt(usageObj, "output_tokens"))
	}
	if u.CacheReadTokens == 0 {
		read, present := cacheTokenCount(usageObj, "cache_read_input_tokens")
		u.CacheReadTokens = read
		u.CacheReadFieldPresent = u.CacheReadFieldPresent || present
	}
	if u.CacheCreationTokens == 0 {
		write, present := cacheTokenCount(usageObj, "cache_creation_input_tokens")
		u.CacheCreationTokens = write
		u.CacheWriteFieldPresent = u.CacheWriteFieldPresent || present
	}
	return u
}

// ParseOpenAISSEUsage 从 OpenAI SSE 提取 usage（按事件块解析，末次 usage 覆盖）。
func ParseOpenAISSEUsage(stream []byte) UsageTokens {
	var last UsageTokens
	var has bool

	// 先按标准 SSE 事件（空行分隔）解析
	for _, eventData := range splitSSEDataPayloads(stream) {
		if eventData == "[DONE]" {
			continue
		}
		u := ParseOpenAIUsage([]byte(eventData))
		// OpenAI 用最后一份 usage 更新计量，前面的缓存字段可补齐省略项。
		if chunkHasUsage([]byte(eventData)) {
			if !u.CacheReadFieldPresent {
				u.CacheReadTokens, u.CacheReadFieldPresent = last.CacheReadTokens, last.CacheReadFieldPresent
			}
			if !u.CacheWriteFieldPresent {
				u.CacheCreationTokens, u.CacheWriteFieldPresent = last.CacheCreationTokens, last.CacheWriteFieldPresent
				u.CacheCreation5mTokens, u.CacheCreation1hTokens = last.CacheCreation5mTokens, last.CacheCreation1hTokens
			}
			last = u
			has = true
			continue
		}
		if usageNonEmpty(u) {
			last = MergeCumulativeUsage(last, u)
			has = true
		}
	}

	// 兜底：整包当 JSON（上游误返回非 SSE）
	if !has {
		u := ParseOpenAIUsage(stream)
		if usageNonEmpty(u) {
			return u
		}
	}
	// 再兜底：全文扫 "usage":{...} 最后一个对象
	if !has || (!last.CacheReadFieldPresent && last.InputTokens > 0) {
		if u := extractLastUsageObject(stream); usageNonEmpty(u) {
			if !has {
				return u
			}
			// 已有主字段时只补 cache
			if !last.CacheReadFieldPresent && u.CacheReadFieldPresent {
				last.CacheReadTokens, last.CacheReadFieldPresent = u.CacheReadTokens, true
			}
			if !last.CacheWriteFieldPresent && u.CacheWriteFieldPresent {
				last.CacheCreationTokens, last.CacheWriteFieldPresent = u.CacheCreationTokens, true
				last.CacheCreation5mTokens, last.CacheCreation1hTokens = u.CacheCreation5mTokens, u.CacheCreation1hTokens
			}
			if last.InputTokens == 0 && u.InputTokens > 0 {
				last.InputTokens = u.InputTokens
			}
			if last.OutputTokens == 0 && u.OutputTokens > 0 {
				last.OutputTokens = u.OutputTokens
			}
		}
	}
	return last
}

func usageNonEmpty(u UsageTokens) bool {
	return u.InputTokens > 0 || u.OutputTokens > 0 || u.CacheReadTokens > 0 ||
		u.CacheCreationTokens > 0 || u.ImageOutputTokens > 0 || u.ReasoningTokens > 0 ||
		u.CacheReadFieldPresent || u.CacheWriteFieldPresent
}

// splitSSEDataPayloads 按 SSE 事件拆分，合并同一事件多行 data:。
func splitSSEDataPayloads(stream []byte) []string {
	var out []string
	var dataLines []string
	flush := func() {
		if len(dataLines) == 0 {
			return
		}
		out = append(out, strings.Join(dataLines, "\n"))
		dataLines = dataLines[:0]
	}
	sc := bufio.NewScanner(bytes.NewReader(stream))
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for sc.Scan() {
		line := strings.TrimRight(sc.Text(), "\r")
		if line == "" {
			flush()
			continue
		}
		if strings.HasPrefix(line, "data:") {
			dataLines = append(dataLines, strings.TrimSpace(strings.TrimPrefix(line, "data:")))
		}
		// 忽略 event:/id:/retry: 等
	}
	flush()
	// 若完全不像 SSE，尝试按行 data:
	if len(out) == 0 {
		sc = bufio.NewScanner(bytes.NewReader(stream))
		sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
		for sc.Scan() {
			line := sc.Text()
			if strings.HasPrefix(line, "data:") {
				p := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
				if p != "" {
					out = append(out, p)
				}
			}
		}
	}
	return out
}

func chunkHasUsage(payload []byte) bool {
	var raw map[string]any
	if err := json.Unmarshal(payload, &raw); err != nil {
		return false
	}
	usage, toolUsage := openAIUsageObjects(raw)
	return usage != nil || toolUsage != nil
}

// extractLastUsageObject 从原始流里找最后一个 "usage":{...} 并解析（容错异常 SSE）。
func extractLastUsageObject(stream []byte) UsageTokens {
	key := []byte(`"usage"`)
	idx := bytes.LastIndex(stream, key)
	if idx < 0 {
		return UsageTokens{}
	}
	// Only recover an object directly assigned to usage, including in a malformed SSE frame.
	rest, found := bytes.CutPrefix(bytes.TrimSpace(stream[idx+len(key):]), []byte{':'})
	if !found {
		return UsageTokens{}
	}
	obj, ok := extractJSONObject(bytes.TrimSpace(rest))
	if !ok {
		return UsageTokens{}
	}
	var usage map[string]any
	if err := json.Unmarshal(obj, &usage); err != nil {
		return UsageTokens{}
	}
	return parseUsageMapSub2API(usage)
}

func extractJSONObject(b []byte) ([]byte, bool) {
	if len(b) == 0 || b[0] != '{' {
		return nil, false
	}
	depth := 0
	inStr := false
	esc := false
	for i := 0; i < len(b); i++ {
		c := b[i]
		if inStr {
			if esc {
				esc = false
				continue
			}
			if c == '\\' {
				esc = true
				continue
			}
			if c == '"' {
				inStr = false
			}
			continue
		}
		switch c {
		case '"':
			inStr = true
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return b[:i+1], true
			}
		}
	}
	return nil, false
}

// MergeCumulativeUsage retains earlier counters when a later event omits them
// or serializes them as zero. Positive counters are cumulative snapshots.
func MergeCumulativeUsage(prev, next UsageTokens) UsageTokens {
	out := prev
	out.CacheReadFieldPresent = prev.CacheReadFieldPresent || next.CacheReadFieldPresent
	out.CacheWriteFieldPresent = prev.CacheWriteFieldPresent || next.CacheWriteFieldPresent
	if next.InputTokens > 0 {
		out.InputTokens = next.InputTokens
	}
	if next.OutputTokens > 0 {
		out.OutputTokens = next.OutputTokens
	}
	if next.CacheReadTokens > 0 {
		out.CacheReadTokens = next.CacheReadTokens
	}
	if next.CacheCreationTokens > 0 {
		out.CacheCreationTokens = next.CacheCreationTokens
	}
	if next.CacheCreation5mTokens > 0 {
		out.CacheCreation5mTokens = next.CacheCreation5mTokens
	}
	if next.CacheCreation1hTokens > 0 {
		out.CacheCreation1hTokens = next.CacheCreation1hTokens
	}
	if next.ImageOutputTokens > 0 {
		out.ImageOutputTokens = next.ImageOutputTokens
	}
	if next.ReasoningTokens > 0 {
		out.ReasoningTokens = next.ReasoningTokens
	}
	return out
}

// ParseAnthropicSSEUsage 从 Anthropic SSE 解析 usage。
func ParseAnthropicSSEUsage(stream []byte) UsageTokens {
	var out UsageTokens
	for _, payload := range splitSSEDataPayloads(stream) {
		if payload == "" {
			continue
		}
		var raw map[string]any
		if err := json.Unmarshal([]byte(payload), &raw); err != nil {
			continue
		}
		u, _ := ParseAnthropicUsageObject(raw)
		out = MergeCumulativeUsage(out, u)
	}
	return out
}

// ParseUsage 按协议与是否 SSE 统一解析 usage（gateway 转发落库入口）。
func ParseUsage(body []byte, stream bool, kind protocol.Kind) UsageTokens {
	k := protocol.NormalizeKind(kind)
	if stream {
		if k == protocol.KindAnthropic {
			return ParseAnthropicSSEUsage(body)
		}
		// OpenAI Chat / Responses / 其它：按 SSE 抽 usage（sub2api 同款）
		return ParseOpenAISSEUsage(body)
	}
	if k == protocol.KindAnthropic {
		return ParseAnthropicUsage(body)
	}
	return ParseOpenAIUsage(body)
}

// EnsureStreamUsageOption 对齐 sub2api ensureOpenAIChatStreamUsage：
// 强制 stream_options.include_usage=true（覆盖 false），保证末帧带完整 usage。
func EnsureStreamUsageOption(body []byte, stream bool) []byte {
	if !stream || len(body) == 0 {
		return body
	}
	var m map[string]any
	if err := json.Unmarshal(body, &m); err != nil {
		return body
	}
	if s, ok := m["stream"].(bool); ok && !s {
		return body
	}
	m["stream"] = true
	so, _ := m["stream_options"].(map[string]any)
	if so == nil {
		so = map[string]any{}
	}
	so["include_usage"] = true
	m["stream_options"] = so
	out, err := json.Marshal(m)
	if err != nil {
		return body
	}
	return out
}
