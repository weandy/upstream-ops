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

const auditAPIKeyNameMaxBytes = 1024

func usageAuditAPIKeyName(name, credential string) string {
	if len(name) > auditAPIKeyNameMaxBytes || auditCredentialEcho(credential, name) {
		return ""
	}
	return name
}

func parseUsageAuditPage(raw []byte, q UsageAuditPageQuery) (UsageAuditPage, error) {
	var wire struct {
		Items []struct {
			UsageAuditRecord
			APIKey struct {
				Name string `json:"name"`
			} `json:"api_key"`
		} `json:"items"`
		Total    *int64 `json:"total"`
		Pages    *int   `json:"pages"`
		Page     *int   `json:"page"`
		PageSize *int   `json:"page_size"`
	}
	if err := decodeProjection(raw, &wire); err != nil {
		return UsageAuditPage{}, errInvalidPayload
	}
	if wire.Items == nil || len(wire.Items) > q.PageSize ||
		(wire.Page != nil && *wire.Page != q.Page) || (wire.PageSize != nil && *wire.PageSize != q.PageSize) ||
		(wire.Pages != nil && *wire.Pages < 0) || (wire.Total != nil && *wire.Total < 0) {
		return UsageAuditPage{}, errInvalidPayload
	}
	page := UsageAuditPage{Items: make([]UsageAuditRecord, 0, len(wire.Items)), Total: wire.Total, Pages: wire.Pages}
	for i, item := range wire.Items {
		row := item.UsageAuditRecord
		if row.ID <= 0 || !auditTimestampValid(row.CreatedAt) || row.UserID < 0 || row.APIKeyID < 0 || row.AccountID < 0 ||
			(row.GroupID != nil && *row.GroupID < 0) {
			return UsageAuditPage{}, errInvalidPayload
		}
		if i > 0 && ((!q.Descending && row.ID <= page.Items[i-1].ID) || (q.Descending && row.ID >= page.Items[i-1].ID)) {
			return UsageAuditPage{}, errAuditPageDrift
		}
		if name := usageAuditAPIKeyName(item.APIKey.Name, ""); name != "" {
			row.APIKeyName = name
		} else {
			row.APIKeyName = usageAuditAPIKeyName(row.APIKeyName, "")
		}
		page.Items = append(page.Items, row)
	}
	return page, nil
}
