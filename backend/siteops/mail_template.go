package siteops

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	ht "html/template"
	"mime/multipart"
	"net/textproto"
	"reflect"
	"regexp"
	"slices"
	"strings"
	tt "text/template"
	"text/template/parse"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/bejix/upstream-ops/backend/storage"
)

type RenderedMailTemplate struct {
	MailTemplatePreview
	HTML string
}

var mailAction = regexp.MustCompile(`^\s*(\.[A-Za-z]+|if\s+\.[A-Za-z]+|else|end)\s*$`)

func validateMailActions(src string, used map[MailTemplateVar]bool) error {
	for tail := src; ; {
		_, after, ok := strings.Cut(tail, "{{")
		if !ok {
			break
		}
		action, rest, ok := strings.Cut(after, "}}")
		if !ok || !mailAction.MatchString(action) {
			return ErrMailTemplateInvalid
		}
		tail = rest
	}
	t, err := tt.New("mail").Parse(src)
	if err != nil {
		return ErrMailTemplateInvalid
	}
	return walkMailAST(t.Tree.Root, used)
}
func walkMailAST(list *parse.ListNode, used map[MailTemplateVar]bool) error {
	if list == nil {
		return nil
	}
	for _, n := range list.Nodes {
		var pipe *parse.PipeNode
		switch v := n.(type) {
		case *parse.TextNode:
			continue
		case *parse.ActionNode:
			pipe = v.Pipe
		case *parse.IfNode:
			pipe = v.Pipe
			if err := walkMailAST(v.List, used); err != nil {
				return err
			}
			if err := walkMailAST(v.ElseList, used); err != nil {
				return err
			}
		default:
			return ErrMailTemplateInvalid
		}
		if len(pipe.Decl) != 0 || len(pipe.Cmds) != 1 || len(pipe.Cmds[0].Args) != 1 {
			return ErrMailTemplateInvalid
		}
		field, ok := pipe.Cmds[0].Args[0].(*parse.FieldNode)
		if !ok || len(field.Ident) != 1 {
			return ErrMailTemplateInvalid
		}
		if _, ok := reflect.TypeOf(MailTemplateVars{}).FieldByName(field.Ident[0]); !ok {
			return ErrMailTemplateInvalid
		}
		used[MailTemplateVar(field.Ident[0])] = true
	}
	return nil
}

type mailRenderBuffer struct{ bytes.Buffer }

func (b *mailRenderBuffer) Write(p []byte) (int, error) {
	if len(p) > MailMaxMIMEBytes-b.Len() {
		return 0, ErrMailTemplateInvalid
	}
	return b.Buffer.Write(p)
}
func mailHeaderSafe(s string) bool {
	return utf8.ValidString(s) && strings.IndexFunc(s, unicode.IsControl) < 0
}
func ValidateMailTemplate(in MailTemplatePreviewInput) (MailTemplatePreviewInput, []MailTemplateVar, error) {
	if strings.TrimSpace(in.Subject) == "" || len(in.Subject) > 255 || !mailHeaderSafe(in.Subject) || len(in.HTMLBody) > MailMaxHTMLBytes || len(in.TextBody) > MailMaxTextBytes || !utf8.ValidString(in.HTMLBody) || !utf8.ValidString(in.TextBody) {
		return in, nil, ErrMailTemplateInvalid
	}
	used := map[MailTemplateVar]bool{}
	if err := validateMailActions(in.HTMLBody, used); err != nil {
		return in, nil, err
	}
	clear(used)
	root, err := parseCard(in.HTMLBody)
	if err != nil {
		return in, nil, err
	}
	in.HTMLBody = root.render(cardHTML)
	if len(in.HTMLBody) > MailMaxHTMLBytes || strings.TrimSpace(root.render(cardText)) == "" {
		return in, nil, ErrMailTemplateInvalid
	}
	for _, src := range []string{in.Subject, in.TextBody, in.HTMLBody} {
		if err := validateMailActions(src, used); err != nil {
			return in, nil, err
		}
	}
	t, err := ht.New("card").Parse(in.HTMLBody)
	if err != nil {
		return in, nil, ErrMailTemplateInvalid
	}
	// Execution also checks html/template's context transitions across conditional branches.
	if err = t.Execute(&mailRenderBuffer{}, MailTemplateVars{}); err != nil {
		return in, nil, ErrMailTemplateInvalid
	}
	vars := make([]MailTemplateVar, 0, len(used))
	for name := range used {
		vars = append(vars, name)
	}
	slices.Sort(vars)
	return in, vars, nil
}
func RenderMailTemplate(in MailTemplatePreviewInput, vars MailTemplateVars) (RenderedMailTemplate, error) {
	var out RenderedMailTemplate
	in, used, err := ValidateMailTemplate(in)
	if err != nil {
		return out, err
	}
	if slices.Contains(used, MailTemplateVarSiteURL) && vars.SiteURL != "" && !(validMailLink(vars.SiteURL) && strings.HasPrefix(vars.SiteURL, "https://")) {
		return out, ErrMailTemplateInvalid
	}
	renderText := func(src string) (string, error) {
		t, err := tt.New("text").Parse(src)
		if err != nil {
			return "", ErrMailTemplateInvalid
		}
		var b mailRenderBuffer
		if t.Execute(&b, vars) != nil {
			return "", ErrMailTemplateInvalid
		}
		return b.String(), nil
	}
	out.Subject, err = renderText(in.Subject)
	if err != nil || !mailHeaderSafe(out.Subject) || strings.TrimSpace(out.Subject) == "" {
		return out, ErrMailTemplateInvalid
	}
	t, err := ht.New("card").Parse(in.HTMLBody)
	var b mailRenderBuffer
	if err != nil || t.Execute(&b, vars) != nil {
		return out, ErrMailTemplateInvalid
	}
	root, err := parseCard(b.String())
	if err != nil {
		return out, err
	}
	out.HTML, out.PreviewHTML, out.Text = root.render(cardHTML), root.render(cardPreview), root.render(cardText)
	out.UsedVars = used
	if in.TextBody != "" {
		out.Text, err = renderText(in.TextBody)
	}
	return out, err
}
func builtinMailCardHTML(accentColor, badgeColor, badgeText, heading, intro, bodyHTML, ctaColor, ctaText, footerText string) string {
	return `<table role="presentation" width="100%" cellpadding="0" cellspacing="0" border="0" style="background-color: #f4f6f9; padding: 20px 12px">` +
		`<tr><td align="center">` +
		`<table role="presentation" width="100%" cellpadding="0" cellspacing="0" border="0" style="max-width: 560px; background-color: #ffffff; border: 1px solid #e2e8f0; border-top: 3px solid ` + accentColor + `; border-radius: 8px">` +
		`<tr><td style="padding: 24px 26px 20px 26px; font-family: sans-serif; color: #0f172a">` +
		`<p style="margin: 0 0 6px 0; font-size: 12px; font-weight: bold; color: ` + badgeColor + `">{{.SiteName}} · ` + badgeText + `</p>` +
		`<h2 style="margin: 0 0 12px 0; font-size: 19px; line-height: 1.4; color: #0f172a">` + heading + `</h2>` +
		`<p style="margin: 0 0 16px 0; font-size: 14px; line-height: 1.65; color: #334155">` + intro + `</p>` +
		bodyHTML +
		`<p style="margin: 0 0 16px 0"><a href="{{.SiteURL}}" style="display: inline-block; padding: 10px 20px; background-color: ` + ctaColor + `; color: #ffffff; font-size: 13px; font-weight: bold; text-decoration: none; border-radius: 6px">` + ctaText + `</a></p>` +
		`<p style="margin: 0; padding-top: 14px; border-top: 1px solid #f1f5f9; font-size: 12px; line-height: 1.6; color: #64748b">` + footerText + `</p>` +
		`</td></tr></table></td></tr></table>`
}

func BuiltinMailTemplates(scope storage.MailScopeKey) []storage.SiteOpsMailTemplate {
	defs := []struct{ key, name, category, subject, html string }{
		{
			key:      "marketing_promo",
			name:     "活动通知",
			category: "marketing",
			subject:  "{{.SiteName}} 限时活动已上线",
			html: builtinMailCardHTML(
				"#1d4ed8", "#1d4ed8", "限时活动",
				"新一期优惠活动已上线",
				"您好，感谢使用 {{.SiteName}}。本期活动现已开放，以下为核心亮点（发送前可按实际活动内容调整）：",
				`<table role="presentation" width="100%" cellpadding="0" cellspacing="0" border="0" style="background-color: #f8fafc; border: 1px solid #e2e8f0; border-radius: 6px; margin: 0 0 18px 0"><tr><td style="padding: 14px 16px"><ul style="margin: 0; padding-left: 18px; font-size: 13px; line-height: 1.75; color: #334155"><li><strong style="color: #0f172a">充值与续费优惠：</strong>填写具体折扣或赠送额度说明</li><li><strong style="color: #0f172a">模型与线路升级：</strong>填写新增模型或稳定性优化亮点</li><li><strong style="color: #0f172a">活动截止时间：</strong>填写活动结束日期</li></ul></td></tr></table>`,
				"#1d4ed8", "立即查看活动详情",
				"发送日期：{{.TodayDate}} · 账户：{{.EmailMasked}}<br/>如不希望再收到活动邮件，可联系站点管理员退订。",
			),
		},
		{
			key:      "renewal_reminder",
			name:     "订阅续费提醒",
			category: "renewal",
			subject:  "{{.SiteName}} 订阅将于 {{.ExpiresDate}} 到期",
			html: builtinMailCardHTML(
				"#d97706", "#b45309", "订阅续费提醒",
				"您的套餐将在 {{.ExpiresInDays}} 天后到期",
				`您好，账号 <strong style="color: #0f172a">{{.EmailMasked}}</strong> 的订阅套餐即将到期。为避免正在使用的 API Key 中断，建议提前完成续费。`,
				`<table role="presentation" width="100%" cellpadding="0" cellspacing="0" border="0" style="background-color: #fffbeb; border: 1px solid #fde68a; border-radius: 6px; margin: 0 0 18px 0">`+
					`<tr><td style="padding: 11px 14px; font-size: 13px; color: #78350f; border-bottom: 1px solid #fde68a">当前套餐</td><td align="right" style="padding: 11px 14px; font-size: 13px; font-weight: bold; color: #0f172a; border-bottom: 1px solid #fde68a">{{.PlanName}}</td></tr>`+
					`<tr><td style="padding: 11px 14px; font-size: 13px; color: #78350f">到期时间</td><td align="right" style="padding: 11px 14px; font-size: 13px; font-weight: bold; color: #b45309">{{.ExpiresDate}}（剩余 {{.ExpiresInDays}} 天）</td></tr>`+
					`</table>`,
				"#1d4ed8", "前往控制台续费",
				"发送日期：{{.TodayDate}} · 账号编号：{{.UserID}}<br/>如已完成续费请忽略本提醒。",
			),
		},
		{
			key:      "reactivation",
			name:     "余额提醒",
			category: "reactivation",
			subject:  "{{.SiteName}} 账户余额提醒（当前 {{.BalanceUSD}}）",
			html: builtinMailCardHTML(
				"#0284c7", "#0369a1", "账户余额提醒",
				"当前可用余额：{{.BalanceUSD}}",
				`您好，账号 <strong style="color: #0f172a">{{.EmailMasked}}</strong> 的当前余额如下。如需持续调用按量模型，请及时登录查看消费明细或补充额度。`,
				`<table role="presentation" width="100%" cellpadding="0" cellspacing="0" border="0" style="background-color: #f0f9ff; border: 1px solid #bae6fd; border-radius: 6px; margin: 0 0 18px 0">`+
					`<tr><td style="padding: 11px 14px; font-size: 13px; color: #0c4a6e; border-bottom: 1px solid #bae6fd">可用余额</td><td align="right" style="padding: 11px 14px; font-size: 15px; font-weight: bold; color: #0369a1; border-bottom: 1px solid #bae6fd">{{.BalanceUSD}}</td></tr>`+
					`<tr><td style="padding: 11px 14px; font-size: 13px; color: #0c4a6e">当前套餐/分组</td><td align="right" style="padding: 11px 14px; font-size: 13px; font-weight: bold; color: #0f172a">{{.PlanName}}</td></tr>`+
					`</table>`,
				"#1d4ed8", "查看余额与消费明细",
				"发送日期：{{.TodayDate}} · 账号编号：{{.UserID}}<br/>如有疑问可直接回复本邮件联系站点管理员。",
			),
		},
		{
			key:      "service_announcement",
			name:     "站内服务公告",
			category: "announcement",
			subject:  "{{.SiteName}} 服务更新与重要通知",
			html: builtinMailCardHTML(
				"#059669", "#047857", "站内公告",
				"服务更新与重要通知",
				"您好，为提升服务稳定性与调用体验，站点有以下重要变更请知悉：",
				`<table role="presentation" width="100%" cellpadding="0" cellspacing="0" border="0" style="background-color: #f0fdf4; border: 1px solid #bbf7d0; border-radius: 6px; margin: 0 0 18px 0"><tr><td style="padding: 14px 16px; font-size: 13px; line-height: 1.7; color: #1e293b"><p style="margin: 0 0 6px 0"><strong>变更时间：</strong>{{.TodayDate}}（可按实际填写维护窗口）</p><p style="margin: 0 0 6px 0"><strong>影响范围：</strong>填写涉及的模型分组或接口说明</p><p style="margin: 0"><strong>用户操作：</strong>现有 API Key 无需更换，正常调用即可</p></td></tr></table>`,
				"#047857", "进入站点控制台",
				"发送日期：{{.TodayDate}} · 账户：{{.EmailMasked}}<br/>此为站点运行重要通知，无需回复。",
			),
		},
	}
	rows := make([]storage.SiteOpsMailTemplate, 0, len(defs))
	for _, d := range defs {
		rows = append(rows, storage.SiteOpsMailTemplate{
			InstanceID:    scope.InstanceID,
			TargetBinding: scope.TargetBinding,
			TemplateKey:   "builtin:" + d.key,
			Revision:      1,
			Name:          d.name,
			Category:      d.category,
			Subject:       d.subject,
			IsBuiltIn:     true,
			HTMLBody:      d.html,
		})
	}
	return rows
}

// Forty-five bytes produce a 72-character encoded word, including its delimiters.
func mailEncodedWords(s string) string {
	var words []string
	for len(s) > 0 {
		n := min(45, len(s))
		for n < len(s) && !utf8.RuneStart(s[n]) {
			n--
		}
		words = append(words, "=?UTF-8?B?"+base64.StdEncoding.EncodeToString([]byte(s[:n]))+"?=")
		s = s[n:]
	}
	return strings.Join(words, "\r\n ")
}

type MailMessageHeaders struct {
	FromEmail, FromName, To, ReplyTo, UnsubscribeURL string
	Date                                             time.Time
}

func BuildMailMIME(h MailMessageHeaders, m RenderedMailTemplate) ([]byte, error) {
	return buildMailMIME(h, m, NormalizeBareEmail, true)
}

func buildMailMIME(h MailMessageHeaders, m RenderedMailTemplate, validate func(string) (string, error), bulk bool) ([]byte, error) {
	bareFrom, err := validate(h.FromEmail)
	if err != nil {
		return nil, err
	}
	from := bareFrom
	to, err := validate(h.To)
	if err != nil {
		return nil, err
	}
	if !mailHeaderSafe(h.FromName) || !mailHeaderSafe(m.Subject) || m.Subject == "" || len(h.FromName)+len(m.Subject)+len(m.HTML)+len(m.Text) > MailMaxMIMEBytes {
		return nil, ErrMailTemplateInvalid
	}
	if h.FromName != "" {
		from = mailEncodedWords(h.FromName) + " <" + bareFrom + ">"
	}
	if h.Date.IsZero() {
		h.Date = time.Now()
	}
	var id [16]byte
	if _, err = rand.Read(id[:]); err != nil {
		return nil, ErrMailCryptoUnavailable
	}
	var b bytes.Buffer
	w := multipart.NewWriter(&b)
	fmt.Fprintf(&b, "Date: %s\r\nMessage-ID: <%s@%s>\r\nFrom: %s\r\nTo: %s\r\nSubject: %s\r\n", h.Date.Format(time.RFC1123Z), hex.EncodeToString(id[:]), bareFrom[strings.LastIndexByte(bareFrom, '@')+1:], from, to, mailEncodedWords(m.Subject))
	if h.ReplyTo != "" {
		reply, err := validate(h.ReplyTo)
		if err != nil {
			return nil, err
		}
		fmt.Fprintf(&b, "Reply-To: %s\r\n", reply)
	}
	if h.UnsubscribeURL != "" {
		if len(h.UnsubscribeURL) > 512 || !validMailLink(h.UnsubscribeURL) {
			return nil, ErrMailInvalidInput
		}
		fmt.Fprintf(&b, "List-Unsubscribe: <%s>\r\n", h.UnsubscribeURL)
	}
	fmt.Fprint(&b, "MIME-Version: 1.0\r\nAuto-Submitted: auto-generated\r\n")
	if bulk {
		fmt.Fprint(&b, "Precedence: bulk\r\n")
	}
	fmt.Fprintf(&b, "Content-Type: multipart/alternative; boundary=\"%s\"\r\n\r\n", w.Boundary())
	for _, part := range []struct{ kind, src string }{{"plain", m.Text}, {"html", m.HTML}} {
		p, err := w.CreatePart(textproto.MIMEHeader{"Content-Type": {"text/" + part.kind + "; charset=utf-8"}, "Content-Transfer-Encoding": {"base64"}})
		if err != nil {
			return nil, ErrMailTemplateInvalid
		}
		enc := base64.StdEncoding.EncodeToString([]byte(part.src))
		for len(enc) > 0 {
			n := min(len(enc), 76)
			fmt.Fprintf(p, "%s\r\n", enc[:n])
			enc = enc[n:]
		}
	}
	if w.Close() != nil || b.Len() > MailMaxMIMEBytes {
		return nil, ErrMailTemplateInvalid
	}
	return b.Bytes(), nil
}
