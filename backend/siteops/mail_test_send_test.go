package siteops

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestMailSMTPDraftSenderAndRecipientWithSavedCredentials(t *testing.T) {
	h := newMailHarness(t)
	saved, err := h.store.GetMailSMTP(h.ctx, h.key)
	if err != nil {
		t.Fatal(err)
	}
	in := MailTestInput{
		MailScopeInput: h.scope, ExpectedRevision: saved.Revision, RequestID: uuid.NewString(),
		Draft: &MailTestDraft{
			Host: saved.Host, Port: saved.Port, TLSMode: MailTLSMode(saved.TLSMode), AuthMode: MailAuthMode(saved.AuthMode),
			FromEmail: `"test sender"@EXAMPLE.COM`,
		},
	}
	cfg, headers, source, err := h.mailTestConfig(saved, in)
	if err != nil || !cfg.directTest || cfg.Password != testMailPassword ||
		headers.FromEmail != `"test sender"@example.com` || headers.To != headers.FromEmail || source != "from" {
		t.Fatalf("unexpected draft resolution: source=%q, err=%v", source, err)
	}
	in.RecipientEmail = "Changed@EXAMPLE.COM"
	cfg, headers, source, err = h.mailTestConfig(saved, in)
	if err != nil || cfg.Password != testMailPassword || headers.To != "Changed@example.com" ||
		headers.FromEmail != `"test sender"@example.com` || source != "custom" {
		t.Fatalf("unexpected custom recipient resolution: source=%q, err=%v", source, err)
	}
	in.Draft = nil
	_, headers, source, err = h.mailTestConfig(saved, in)
	if err != nil || headers.FromEmail != "sender@example.com" || headers.To != "Changed@example.com" || source != "custom" {
		t.Fatalf("unexpected saved config resolution: source=%q, err=%v", source, err)
	}
}

func TestMailSMTPDuplicateWaitTimeoutDoesNotStartAnotherSend(t *testing.T) {
	h := newMailHarness(t)
	entered := make(chan struct{})
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	h.smtp.envelope = func(ctx context.Context, _ string) error {
		select {
		case <-entered:
		default:
			close(entered)
		}
		select {
		case <-release:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	leaderCtx, stop := context.WithCancel(h.ctx)
	defer stop()
	leader, err := h.s.MailSite(leaderCtx, h.inst.ID)
	if err != nil {
		t.Fatal(err)
	}
	in := MailTestInput{MailScopeInput: h.scope, ExpectedRevision: 1, RequestID: uuid.NewString()}
	finished := make(chan error, 1)
	go func() {
		_, err := leader.TestSMTP(in)
		finished <- err
	}()
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("test SMTP send did not start")
	}
	wait, cancel := context.WithTimeout(h.ctx, 120*time.Millisecond)
	defer cancel()
	waiter, err := h.s.MailSite(wait, h.inst.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := waiter.TestSMTP(in); MailPublicErrorCode(err) != ErrCodeMailSMTPTestTimeout {
		t.Fatalf("duplicate wait error = %v", err)
	}
	stop()
	select {
	case err := <-finished:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("leader did not finish")
	}
	h.smtp.mu.Lock()
	defer h.smtp.mu.Unlock()
	if h.smtp.connections != 1 {
		t.Fatalf("SMTP connections = %d, want 1", h.smtp.connections)
	}
}

func TestMailSMTPRequestErrorCodesAreScopedToTest(t *testing.T) {
	if code := MailPublicErrorCode(context.DeadlineExceeded); code == ErrCodeMailSMTPTestTimeout {
		t.Fatal("a general mail timeout was treated as an SMTP test error")
	}
	h := newMailHarness(t)
	ctx, cancel := context.WithCancel(h.ctx)
	m, err := h.s.MailSite(ctx, h.inst.ID)
	cancel()
	if err != nil {
		t.Fatal(err)
	}
	_, err = m.TestSMTP(MailTestInput{MailScopeInput: h.scope, ExpectedRevision: 1, RequestID: uuid.NewString()})
	if !errors.Is(err, errMailTestCancelled) || MailPublicErrorCode(err) != ErrCodeMailSMTPTestCancelled {
		t.Fatalf("cancelled test error = %v", err)
	}
}
