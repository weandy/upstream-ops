package siteops

import (
	"net/netip"
	"regexp"
	"strings"
)

type usageAuditClientRule struct {
	family string
	match  *regexp.Regexp
}

func usageAuditRule(family, names string) usageAuditClientRule {
	return usageAuditClientRule{family, regexp.MustCompile(
		`(?i)\b(?:` + names + `)\b(?:[/ :_-]+v?([0-9]{1,6}(?:\.[0-9]{1,6}){0,3}))?`,
	)}
}

var usageAuditClientRules = []usageAuditClientRule{
	usageAuditRule("claude_code", `claude[-_ ](?:code|cli)`),
	usageAuditRule("codex_cli", `codex(?:[-_ ](?:cli(?:_rs)?|vscode|desktop))?`),
	usageAuditRule("cursor", `cursor(?:[-_ ]agent)?`),
	usageAuditRule("cherry_studio", `cherry[-_ ]?studio`),
	usageAuditRule("roo_code", `roo[-_ ]?code|roo[-_ ]cline`),
	usageAuditRule("cline", `cline`),
	usageAuditRule("opencode", `open[-_ ]?code`),
	usageAuditRule("aider", `aider`),
	usageAuditRule("lobechat", `lobe[-_ ]?chat`),
	usageAuditRule("chatbox", `chatbox(?:ai)?`),
	usageAuditRule("nextchat", `nextchat|chatgpt[-_ ]next[-_ ]web`),
	usageAuditRule("anthropic_sdk", `anthropic(?:[-_ ](?:python|typescript|node|sdk|go|java|ruby))?`),
	usageAuditRule("openai_sdk", `openai(?:[-_ ](?:python|typescript|node|sdk|go|java|ruby))?`),
	usageAuditRule("curl", `curl`),
	usageAuditRule("python_http", `python(?:[-_ ](?:requests|urllib|httpx|aiohttp))?|httpx|aiohttp|urllib3`),
	usageAuditRule("go_http", `go-http-client|fasthttp`),
	usageAuditRule("node_http", `node(?:-fetch|\.js)?|undici|axios`),
	usageAuditRule("browser", `edg(?:a|ios)?|opr|opera`),
	usageAuditRule("browser", `chrome|chromium|crios|firefox|fxios`),
	usageAuditRule("browser", `safari|mozilla`),
}

func knownUsageAuditClient(family string) bool {
	if family == "missing" || family == "other" {
		return true
	}
	for _, rule := range usageAuditClientRules {
		if rule.family == family {
			return true
		}
	}
	return false
}

func classifyUsageAuditClient(ua string) (family, version string) {
	if ua == "" {
		return "missing", ""
	}
	for _, rule := range usageAuditClientRules {
		if matched := rule.match.FindStringSubmatch(ua); matched != nil {
			return rule.family, matched[1]
		}
	}
	return "other", ""
}

func usageAuditIP(raw string) (netip.Addr, bool) {
	addr, err := netip.ParseAddr(strings.TrimSpace(raw))
	return addr.Unmap(), err == nil && addr.Zone() == ""
}

func parseUsageAuditPage(raw []byte, q UsageAuditPageQuery) (UsageAuditPage, error) {
	var wire struct {
		UsageAuditPage
		Page     *int `json:"page"`
		PageSize *int `json:"page_size"`
	}
	if err := decodeProjection(raw, &wire); err != nil {
		return UsageAuditPage{}, errInvalidPayload
	}
	page := wire.UsageAuditPage
	if page.Items == nil || len(page.Items) > q.PageSize ||
		(wire.Page != nil && *wire.Page != q.Page) || (wire.PageSize != nil && *wire.PageSize != q.PageSize) ||
		(page.Pages != nil && *page.Pages < 0) || (page.Total != nil && *page.Total < 0) ||
		(q.UserID != nil && page.Total == nil) {
		return UsageAuditPage{}, errInvalidPayload
	}
	for i := range page.Items {
		record := &page.Items[i]
		if !validAnalyticsID(record.ID) || record.CreatedAt.IsZero() ||
			(q.UserID != nil && record.UserID != *q.UserID) ||
			(q.APIKeyID != nil && record.APIKeyID != *q.APIKeyID) {
			return UsageAuditPage{}, errInvalidPayload
		}
		record.Model = strings.TrimSpace(record.Model)
		record.UpstreamModel = strings.TrimSpace(record.UpstreamModel)
		record.InboundEndpoint = strings.TrimSpace(record.InboundEndpoint)
		record.UserAgent = strings.TrimSpace(record.UserAgent)
		record.ClientFamily, record.ClientVersion = classifyUsageAuditClient(record.UserAgent)
		record.IPAmbiguous = false
		if record.IPAddress != "" {
			if addr, ok := usageAuditIP(record.IPAddress); ok {
				record.IPAddress = addr.String()
			} else {
				record.IPAmbiguous = true
			}
		}
		record.TotalTokens = record.InputTokens + record.OutputTokens + record.CacheCreationTokens + record.CacheReadTokens
	}
	return page, nil
}
