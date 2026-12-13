package siteops

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bejix/upstream-ops/backend/storage"
	"github.com/google/uuid"
)

func TestMailBatchCanonicalReplayAndConflict(t *testing.T) {
	h := newMailHarness(t)
	in := h.input(4, 1, 1)
	b, replay, e := h.CreateBatch(in)
	if e != nil || replay {
		t.Fatal(b, e)
	}
	in.Audience.UserIDs = []int64{1, 4}
	again, replay, e := h.CreateBatch(in)
	if e != nil || !replay || again.ID != b.ID {
		t.Fatal("canonical replay", again, e)
	}
	in.Audience.UserIDs = []int64{4}
	if _, _, e = h.CreateBatch(in); !errors.Is(e, ErrMailIdempotencyConflict) {
		t.Fatal(e)
	}
	in.RequestID = uuid.NewString()
	_, _, e = h.CreateBatch(in)
	var detail *MailBatchError
	if !errors.As(e, &detail) || detail.ActiveBatchID != b.ID {
		t.Fatal("active slot", e)
	}
	in.Generation++
	if _, _, e = h.CreateBatch(in); !errors.Is(e, ErrMailGenerationMismatch) {
		t.Fatal(e)
	}
}
func TestMailCopyCASAndResealing(t *testing.T) {
	h := newMailHarness(t)
	target, e := h.s.CreateInstance(h.ctx, CreateInstanceInput{Name: "Other", APIKey: "fixture", BaseURL: h.inst.BaseURL + "/other"})
	if e != nil {
		t.Fatal(e)
	}
	m, e := h.s.MailSite(h.ctx, target.ID)
	if e != nil {
		t.Fatal(e)
	}
	in := MailCopyInput{MailScopeInput: MailScopeInput{target.Generation, target.CredGen}, SourceInstanceID: h.inst.ID, SourceRevision: 1, SourceGeneration: h.scope.Generation, SourceCredGen: h.scope.CredGen}
	out, e := m.CopySMTP(in)
	if e != nil || out.Revision != 1 || !out.HasPassword {
		t.Fatal(out, e)
	}
	a, e := h.store.GetMailSMTP(h.ctx, h.key)
	if e != nil {
		t.Fatal(e)
	}
	b, e := h.store.GetMailSMTP(h.ctx, m.key)
	if e != nil {
		t.Fatal(e)
	}
	if a.IdentityCipher == b.IdentityCipher || a.PasswordCipher == b.PasswordCipher {
		t.Fatal("cipher copied across scope")
	}
	ident, password, e := m.smtpSecrets(b)
	if e != nil || password != testMailPassword || ident.FromEmail != "sender@example.com" {
		t.Fatal("secret binding")
	}
	if _, e = m.CopySMTP(in); !errors.Is(e, ErrMailRevisionMismatch) {
		t.Fatal(e)
	}
	in.SourceTemplateID = h.template.ID
	tpl, e := m.CopyTemplate(in)
	if e != nil || tpl.ID == h.template.ID || tpl.HTMLBody != h.template.HTMLBody {
		t.Fatal(tpl, e)
	}
	in.SourceCredGen++
	if _, e = m.CopyTemplate(in); !errors.Is(e, ErrMailGenerationMismatch) {
		t.Fatal(e)
	}
	change := SaveMailSMTPInput{MailScopeInput: h.scope, ExpectedRevision: 1, Host: "another.example.com", Port: 465, TLSMode: MailTLSModeImplicit, AuthMode: MailAuthModePlain}
	if _, e = h.SaveSMTP(change); !errors.Is(e, ErrMailInvalidInput) {
		t.Fatal("changed endpoint retained password", e)
	}
	var rows int64
	if e = h.db.Model(&storage.SiteOpsMailSMTP{}).Count(&rows).Error; e != nil || rows != 2 {
		t.Fatal(e)
	}
}

func TestMailCopySMTPClearsCrossSiteUnsubscribeAndGuardBlocksSubLocalhost(t *testing.T) {
	guard := NewOutboundGuard(false, nil, nil)
	if err := guard.ValidateSMTPHostPort("sub.localhost", 465); !errors.Is(err, ErrMailSMTPConfigBlocked) {
		t.Fatalf("expected sub.localhost blocked when allowLoopback=false, got %v", err)
	}
	h := newMailHarness(t)
	// Source has HTTPS unsubscribe URL on source host; target has different host.
	_, err := h.SaveSMTP(SaveMailSMTPInput{
		MailScopeInput: h.scope, ExpectedRevision: 1, Host: "smtp.example.com", Port: 465,
		TLSMode: MailTLSModeImplicit, AuthMode: MailAuthModePlain,
		UnsubscribeURL: "mailto:unsub@example.com",
	})
	if err != nil {
		t.Fatal(err)
	}
	target, err := h.s.CreateInstance(h.ctx, CreateInstanceInput{Name: "Target", APIKey: "fixture", BaseURL: "https://target.example.com"})
	if err != nil {
		t.Fatal(err)
	}
	tm, err := h.s.MailSite(h.ctx, target.ID)
	if err != nil {
		t.Fatal(err)
	}
	copied, err := tm.CopySMTP(MailCopyInput{
		MailScopeInput:   MailScopeInput{target.Generation, target.CredGen},
		SourceInstanceID: h.inst.ID, SourceGeneration: h.scope.Generation, SourceCredGen: h.scope.CredGen, SourceRevision: 2,
	})
	if err != nil || copied.UnsubscribeURL != "mailto:unsub@example.com" {
		t.Fatalf("expected mailto preserved on copy, got %+v err=%v", copied, err)
	}
	httpsSrc, err := h.s.CreateInstance(h.ctx, CreateInstanceInput{Name: "HTTPSSource", APIKey: "fixture", BaseURL: "https://source.example.com"})
	if err != nil {
		t.Fatal(err)
	}
	sm, err := h.s.MailSite(h.ctx, httpsSrc.ID)
	if err != nil {
		t.Fatal(err)
	}
	_, err = sm.SaveSMTP(SaveMailSMTPInput{
		MailScopeInput: MailScopeInput{httpsSrc.Generation, httpsSrc.CredGen},
		Host:           "smtp.example.com", Port: 465, TLSMode: MailTLSModeImplicit, AuthMode: MailAuthModePlain,
		Username: ptr("u"), Password: ptr("p"), FromEmail: ptr("from@source.example.com"),
		UnsubscribeURL: "https://source.example.com/unsub",
	})
	if err != nil {
		t.Fatal(err)
	}
	copied2, err := tm.CopySMTP(MailCopyInput{
		MailScopeInput:   MailScopeInput{target.Generation, target.CredGen},
		ExpectedRevision: copied.Revision,
		SourceInstanceID: httpsSrc.ID, SourceGeneration: httpsSrc.Generation, SourceCredGen: httpsSrc.CredGen, SourceRevision: 1,
	})
	if err != nil || copied2.UnsubscribeURL != "" {
		t.Fatalf("expected cross-host https unsubscribe cleared on copy, got %+v err=%v", copied2, err)
	}
}

func TestMailSMTPDirectReplayRecipientAndActiveBatch(t *testing.T) {
	h := newMailHarness(t)
	batch, _, err := h.CreateBatch(h.input(1))
	if err != nil {
		t.Fatal(err)
	}
	entered := make(chan struct{})
	release := make(chan struct{})
	defer close(release)
	h.smtp.envelope = func(ctx context.Context, to string) error {
		if to == testMailAddress {
			close(entered)
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-release:
				return context.Canceled
			}
		}
		return nil
	}
	h.startWorker(t)
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("marketing delivery did not start")
	}
	in := MailTestInput{MailScopeInput: h.scope, ExpectedRevision: 1, RequestID: uuid.NewString(), RecipientEmail: `"a,b@c"@EXAMPLE.COM`}
	wantTo := `"a,b@c"@example.com`
	out, err := h.TestSMTP(in)
	if err != nil || out.Status != "accepted" || out.RecipientSource != "custom" || out.SMTPCode != 250 {
		t.Fatal(out, err)
	}
	replay, err := h.TestSMTP(in)
	if err != nil || replay != out || h.smtp.data.Load() != 1 {
		t.Fatal(replay, err)
	}
	in.RecipientEmail = "different@example.com"
	if _, err = h.TestSMTP(in); !errors.Is(err, ErrMailIdempotencyConflict) {
		t.Fatal(err)
	}
	var group sync.WaitGroup
	for i := 0; i < 4; i++ {
		group.Add(1)
		go func() {
			defer group.Done()
			reply, err := h.TestSMTP(MailTestInput{MailScopeInput: h.scope, ExpectedRevision: 1, RequestID: uuid.NewString()})
			if err != nil || reply.Status != "accepted" || reply.RecipientSource != "from" {
				t.Errorf("direct send: %+v %v", reply, err)
			}
		}()
	}
	group.Wait()
	h.smtp.mu.Lock()
	if len(h.smtp.recipients) != 6 || h.smtp.recipients[1] != wantTo || h.smtp.recipients[5] != "sender@example.com" {
		t.Errorf("unexpected recipients %q", h.smtp.recipients)
	}
	h.smtp.mu.Unlock()
	var count int64
	if err = h.db.Model(&storage.SiteOpsMailBatch{}).Count(&count).Error; err != nil || count != 1 {
		t.Fatal(count, err)
	}
	active, err := h.Batch(batch.ID)
	if err != nil || active.Status != MailBatchStatusRunning {
		t.Fatal(active, err)
	}
	_, _ = h.CancelBatch(batch.ID, h.scope)
}

func TestMailSMTPDirectDraftAndCredentialBinding(t *testing.T) {
	h := newMailHarness(t)
	site, err := h.s.CreateInstance(h.ctx, CreateInstanceInput{Name: "Draft", APIKey: "fixture", BaseURL: "https://draft.example.com"})
	if err != nil {
		t.Fatal(err)
	}
	m, err := h.s.MailSite(h.ctx, site.ID)
	if err != nil {
		t.Fatal(err)
	}
	draft := MailTestDraft{Host: "SMTP.EXAMPLE.COM", Port: 465, TLSMode: MailTLSModeImplicit, AuthMode: MailAuthModePlain, Username: "draft-user", Password: "draft-fixture-value", FromEmail: "first+sender@example.com"}
	in := MailTestInput{MailScopeInput: MailScopeInput{site.Generation, site.CredGen}, RequestID: uuid.NewString(), Draft: &draft, RecipientEmail: "test+tag@EXAMPLE.COM"}
	out, err := m.TestSMTP(in)
	if err != nil || out.Status != "accepted" || out.RecipientSource != "custom" {
		t.Fatal(out, err)
	}
	if saved, err := m.SMTP(); err != nil || saved.Revision != 0 || saved.HasPassword {
		t.Fatal(saved, err)
	}

	old, err := h.store.GetMailSMTP(h.ctx, h.key)
	if err != nil {
		t.Fatal(err)
	}
	base := MailTestDraft{Host: " SMTP.EXAMPLE.COM ", Port: 465, TLSMode: MailTLSModeImplicit, AuthMode: MailAuthModePlain}
	in = MailTestInput{MailScopeInput: h.scope, ExpectedRevision: 1, RequestID: uuid.NewString(), Draft: &base}
	cfg, _, _, err := h.mailTestConfig(old, in)
	if err != nil || cfg.Password != testMailPassword || cfg.Username != "synthetic-account" {
		t.Fatal("same-server credential fallback failed", err)
	}
	for _, change := range []func(*MailTestDraft){
		func(d *MailTestDraft) { d.Host = "other.example.com" },
		func(d *MailTestDraft) { d.Port = 587 },
		func(d *MailTestDraft) { d.TLSMode = MailTLSModeStarttls },
		func(d *MailTestDraft) { d.AuthMode = MailAuthModeLogin },
		func(d *MailTestDraft) { d.Username = "new-user" },
	} {
		d := base
		change(&d)
		in.Draft = &d
		if _, err = h.TestSMTP(in); !errors.Is(err, ErrMailSMTPCredentialsRequired) {
			t.Fatal(err)
		}
	}
	in.Draft = &base
	base.AuthMode = MailAuthModeNone
	base.Username = "nonempty"
	if _, err = h.TestSMTP(in); !errors.Is(err, ErrMailSMTPConfigBlocked) {
		t.Fatal(err)
	}
	base.Username = ""
	for _, bad := range []string{"x@example.com,y@example.com", "Name <x@example.com>", "x@example.com\r\nBcc: y@example.com", `"broken@x@example.com`} {
		in.RecipientEmail = bad
		if _, err = h.TestSMTP(in); !errors.Is(err, ErrMailInvalidInput) {
			t.Fatal("invalid mailbox accepted", err)
		}
	}
	in.RecipientEmail = ""
	in.ExpectedRevision++
	if _, err = h.TestSMTP(in); !errors.Is(err, ErrMailRevisionMismatch) {
		t.Fatal(err)
	}
}

func TestMailSMTPDirectCancellationAndIdempotency(t *testing.T) {
	for _, scenario := range []string{"save", "generation", "delete", "request", "timeout", "data"} {
		t.Run(scenario, func(t *testing.T) {
			h := newMailHarness(t)
			entered := make(chan struct{})
			block := func(ctx context.Context, _ string) error {
				select {
				case <-entered:
				default:
					close(entered)
				}
				<-ctx.Done()
				stage := MailSMTPStageRCPTTo
				if scenario == "data" {
					stage = MailSMTPStageDataCommit
				}
				return smtpFailure(stage, ctx.Err())
			}
			if scenario == "data" {
				h.smtp.send = block
			} else {
				h.smtp.envelope = block
			}
			var ctx context.Context
			var cancel context.CancelFunc
			if scenario == "timeout" {
				ctx, cancel = context.WithTimeout(h.ctx, 250*time.Millisecond)
			} else {
				ctx, cancel = context.WithCancel(h.ctx)
			}
			defer cancel()
			m, err := h.s.MailSite(ctx, h.inst.ID)
			if err != nil {
				t.Fatal(err)
			}
			in := MailTestInput{MailScopeInput: h.scope, ExpectedRevision: 1, RequestID: uuid.NewString()}
			type response struct {
				out MailTestResult
				err error
			}
			results := make(chan response, 2)
			call := func(m *MailSite) { out, err := m.TestSMTP(in); results <- response{out, err} }
			go call(m)
			select {
			case <-entered:
			case <-time.After(time.Second):
				t.Fatal("SMTP stage did not start")
			}
			if scenario == "save" {
				go call(h.MailSite)
			}
			switch scenario {
			case "save", "data":
				_, err = h.SaveSMTP(SaveMailSMTPInput{MailScopeInput: h.scope, ExpectedRevision: 1, Host: "smtp.example.com", Port: 465, TLSMode: MailTLSModeImplicit, AuthMode: MailAuthModePlain})
			case "generation":
				_, err = h.s.UpdateInstance(h.ctx, h.inst.ID, UpdateInstanceInput{Name: ptr("Renamed")})
			case "delete":
				err = h.s.DeleteInstance(h.ctx, h.inst.ID)
			case "request":
				cancel()
			}
			if err != nil {
				t.Fatal(err)
			}
			select {
			case result := <-results:
				if scenario == "save" && errors.Is(result.err, ErrMailRevisionMismatch) {
					result = <-results
				}
				wantStatus, wantCode := "failed", ErrCodeMailSMTPTestCancelled
				if scenario == "timeout" {
					wantCode = ErrCodeMailSMTPTestTimeout
				}
				if scenario == "data" {
					wantStatus, wantCode = "uncertain", ErrCodeMailDeliveryUncertain
				}
				if result.err != nil || result.out.Status != wantStatus || result.out.ErrorCode != wantCode || strings.Contains(string(result.out.ErrorCode), testMailPassword) {
					t.Fatal(result)
				}
			case <-time.After(time.Second):
				t.Fatal("SMTP test did not stop")
			}
			h.smtp.mu.Lock()
			if h.smtp.connections != 1 {
				t.Error("duplicate smtp connection")
			}
			h.smtp.mu.Unlock()
		})
	}
}

func TestMailOverviewOnlyIncludesConfiguredSMTPSources(t *testing.T) {
	h := newMailHarness(t)
	for _, name := range []string{"Target", "Unconfigured", "Disabled"} {
		inst, err := h.s.CreateInstance(h.ctx, CreateInstanceInput{Name: name, BaseURL: h.inst.BaseURL + "/" + name, APIKey: "fixture"})
		if err != nil {
			t.Fatal(err)
		}
		m, err := h.s.MailSite(h.ctx, inst.ID)
		if err != nil {
			t.Fatal(err)
		}
		switch name {
		case "Target":
			defer func() {
				overview, err := m.Overview(MailSecurityModeLocalLoopbackOnly)
				if err != nil || len(overview.CopyableSources) != 1 {
					t.Fatalf("unexpected sources: %+v %v", overview.CopyableSources, err)
				}
				source := overview.CopyableSources[0]
				if source.InstanceID != h.inst.ID || source.SMTPRevision != 1 || source.Generation != h.scope.Generation || source.CredGen != h.scope.CredGen {
					t.Fatalf("unexpected source: %+v", source)
				}
			}()
		case "Disabled":
			if _, err = h.store.SaveMailSMTP(h.ctx, m.key, 0, storage.SiteOpsMailSMTP{}); err != nil {
				t.Fatal(err)
			}
			if _, err = h.s.UpdateInstance(h.ctx, inst.ID, UpdateInstanceInput{Enabled: ptr(false)}); err != nil {
				t.Fatal(err)
			}
		}
	}
}

func TestMailGroupsExposeSubscriptionTypeAndExclusive(t *testing.T) {
	h := newMailHarness(t)
	h.s.deps.MailClient = &audienceFixture{
		groups: []SanitizedGroupInfo{
			{ID: 4, Name: "OpenAI(走余额)", SubscriptionType: ptr("standard"), IsExclusive: ptr(true), Status: "active"},
			{ID: 10, Name: "CHATGPT(走订阅)", SubscriptionType: ptr("subscription"), IsExclusive: ptr(true), Status: "active"},
			{ID: 21, Name: "DeepSeek分组", SubscriptionType: ptr("standard"), IsExclusive: ptr(false), Status: "active"},
		},
	}
	got, err := h.Groups()
	if err != nil || len(got) != 3 {
		t.Fatalf("Groups: err=%v got=%+v", err, got)
	}
	if got[0].SubscriptionType != "standard" || !got[0].IsExclusive {
		t.Fatalf("group 4 metadata mismatch: %+v", got[0])
	}
	if got[1].SubscriptionType != "subscription" || !got[1].IsExclusive {
		t.Fatalf("group 10 metadata mismatch: %+v", got[1])
	}
	if got[2].SubscriptionType != "standard" || got[2].IsExclusive {
		t.Fatalf("group 21 metadata mismatch: %+v", got[2])
	}
}

func TestMailCreateBatchWithCustomContentAndExclusions(t *testing.T) {
	h := newMailHarness(t)
	h.startWorker(t)
	in := CreateMailBatchInput{
		MailScopeInput: h.scope,
		RequestID:      uuid.NewString(),
		SMTPRevision:   1,
		Audience: MailAudienceSpec{
			Mode:           MailAudienceModeAll,
			ExcludeUserIDs: []int64{2, 4},
		},
		CustomContent: &MailCustomContent{
			Name:     "临时维护通知",
			Subject:  "{{.SiteName}} 维护通知",
			HTMLBody: `<p>您好，账号 {{.EmailMasked}}，我们将于 {{.TodayDate}} 维护。</p><a href="{{.SiteURL}}">查看站点</a>`,
		},
	}
	batch, replay, err := h.CreateBatch(in)
	if err != nil || replay || batch.TemplateID != 0 || batch.TemplateName != "临时维护通知" {
		t.Fatalf("CreateBatch custom: batch=%+v replay=%v err=%v", batch, replay, err)
	}
	done := h.wait(t, batch.ID)
	if done.Status != MailBatchStatusCompleted || done.RecipientCount != 2 || done.SentCount != 2 || done.ExcludedCount != 2 {
		t.Fatalf("custom batch completion: %+v", done)
	}
	if len(h.smtp.recipients) != 2 {
		t.Fatalf("expected 2 individual recipients, got %v", h.smtp.recipients)
	}
	for _, r := range h.smtp.recipients {
		if r == "two@example.com" || r == "four@example.com" {
			t.Fatalf("excluded recipient received mail: %s", r)
		}
	}

	// 非法自定义模板变量必须拒绝
	bad := in
	bad.RequestID = uuid.NewString()
	bad.CustomContent = &MailCustomContent{
		Subject:  "坏模板",
		HTMLBody: "<p>{{.NotAllowed}}</p>",
	}
	if _, _, err := h.CreateBatch(bad); !errors.Is(err, ErrMailTemplateInvalid) {
		t.Fatalf("expected ErrMailTemplateInvalid, got %v", err)
	}
}

func TestEnsureMailBuiltinTemplatesUpgradesUntouchedLegacyOnly(t *testing.T) {
	h := newMailHarness(t)
	// 清空当前内置模板并手动写入模拟的旧版占位模板（1 条已改过，1 条未改过）
	if err := h.db.Where("instance_id = ?", h.inst.ID).Delete(&storage.SiteOpsMailTemplate{}).Error; err != nil {
		t.Fatal(err)
	}
	legacyUntouched := storage.SiteOpsMailTemplate{
		InstanceID:    h.inst.ID,
		TargetBinding: h.key.TargetBinding,
		TemplateKey:   "builtin:reactivation",
		Revision:      1,
		Name:          "余额提醒",
		Category:      "reactivation",
		Subject:       "{{.SiteName}} 账户余额提醒",
		HTMLBody:      `<table role="presentation" width="100%"><tr><td style="padding: 24px; background-color: #f3f6fa"><h2>{{.SiteName}}</h2><p>您的账户余额为 {{.BalanceUSD}}。欢迎回来查看服务。</p><a href="{{.SiteURL}}" style="color: #245abc">访问站点</a></td></tr></table>`,
		IsBuiltIn:     true,
	}
	legacyEdited := storage.SiteOpsMailTemplate{
		InstanceID:    h.inst.ID,
		TargetBinding: h.key.TargetBinding,
		TemplateKey:   "builtin:marketing_promo",
		Revision:      2,
		Name:          "自定义活动通知",
		Category:      "marketing",
		Subject:       "我的自定义标题",
		HTMLBody:      `<p>我的自定义正文</p>`,
		IsBuiltIn:     true,
	}
	if err := h.db.Create(&legacyUntouched).Error; err != nil {
		t.Fatal(err)
	}
	if err := h.db.Create(&legacyEdited).Error; err != nil {
		t.Fatal(err)
	}

	if err := h.store.EnsureMailBuiltinTemplates(h.ctx, h.key, BuiltinMailTemplates(h.key)); err != nil {
		t.Fatal(err)
	}

	var rows []storage.SiteOpsMailTemplate
	if err := h.db.Where("instance_id = ?", h.inst.ID).Find(&rows).Error; err != nil {
		t.Fatal(err)
	}
	byKey := map[string]storage.SiteOpsMailTemplate{}
	for _, r := range rows {
		byKey[r.TemplateKey] = r
	}
	if len(byKey) != 4 {
		t.Fatalf("expected 4 builtin templates after ensure, got %d", len(byKey))
	}
	if !strings.Contains(byKey["builtin:reactivation"].HTMLBody, "max-width: 560px") {
		t.Fatalf("untouched legacy template should be upgraded: %s", byKey["builtin:reactivation"].HTMLBody)
	}
	if byKey["builtin:marketing_promo"].Subject != "我的自定义标题" || byKey["builtin:marketing_promo"].HTMLBody != "<p>我的自定义正文</p>" {
		t.Fatalf("edited builtin template must not be overwritten: %+v", byKey["builtin:marketing_promo"])
	}
	if _, ok := byKey["builtin:service_announcement"]; !ok {
		t.Fatalf("new announcement builtin template missing")
	}
}
