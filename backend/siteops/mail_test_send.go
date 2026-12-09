package siteops

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/bejix/upstream-ops/backend/storage"
	"github.com/google/uuid"
)

const mailTestResultTTL = 5 * time.Minute

var (
	errMailTestInterrupted = errors.New("smtp test interrupted")
	errMailTestTimeout     = errors.New("smtp test timed out")
	errMailTestCancelled   = errors.New("smtp test cancelled")
)

type mailTestKey struct {
	instanceID uint
	requestID  string
}

type mailTestFlight struct {
	digest [sha256.Size]byte
	done   chan struct{}
	cancel context.CancelCauseFunc
	result MailTestResult
	expiry time.Time
}

type mailTestState struct {
	mu      sync.Mutex
	key     [sha256.Size]byte
	flights map[mailTestKey]*mailTestFlight
}

func (s *mailTestState) cancelLocked(id uint) {
	for key, flight := range s.flights {
		if id == 0 || key.instanceID == id {
			if flight.cancel != nil {
				flight.cancel(errMailTestInterrupted)
			}
		}
	}
}

func (s *mailTestState) pruneLocked(now time.Time) {
	for key, flight := range s.flights {
		if !flight.expiry.IsZero() && !now.Before(flight.expiry) {
			delete(s.flights, key)
		}
	}
}

func (m *MailSite) TestSMTP(in MailTestInput) (_ MailTestResult, retErr error) {
	if err := m.check(in.MailScopeInput); err != nil {
		return MailTestResult{}, err
	}
	requestID, err := uuid.Parse(in.RequestID)
	if err != nil || requestID.String() != in.RequestID || in.ExpectedRevision < 0 || in.ExpectedRevision > MailMaxSafeID {
		return MailTestResult{}, ErrMailInvalidInput
	}
	ctx, cancelBudget := context.WithTimeout(m.ctx, MailTestTimeout)
	defer cancelBudget()
	defer func() {
		if errors.Is(retErr, context.DeadlineExceeded) {
			retErr = errMailTestTimeout
		} else if errors.Is(retErr, context.Canceled) {
			retErr = errMailTestCancelled
		}
	}()
	key := mailTestKey{m.inst.ID, in.RequestID}
	state := &m.s.mailTests

	state.mu.Lock()
	saved, err := m.store.GetMailSMTP(ctx, m.key)
	if err != nil && !errors.Is(err, ErrMailResourceNotFound) {
		state.mu.Unlock()
		return MailTestResult{}, err
	}
	// A missing SMTP row also occurs on a new site. Revalidate the site under
	// the same lock used by configuration writes and instance changes.
	inst, err := m.s.deps.Store.GetInstance(ctx, m.inst.ID)
	if err != nil {
		state.mu.Unlock()
		return MailTestResult{}, err
	}
	switch {
	case inst.Generation != m.key.Generation || inst.CredGen != m.key.CredGen:
		err = ErrMailGenerationMismatch
	case !inst.Enabled:
		err = ErrMailInstanceDisabled
	case saved.Revision != in.ExpectedRevision:
		err = ErrMailRevisionMismatch
	}
	if err != nil {
		state.mu.Unlock()
		return MailTestResult{}, err
	}
	if state.flights == nil {
		state.flights = make(map[mailTestKey]*mailTestFlight)
		if _, err = rand.Read(state.key[:]); err != nil {
			state.mu.Unlock()
			return MailTestResult{}, ErrMailCryptoUnavailable
		}
	}
	state.pruneLocked(time.Now())
	encoded, err := json.Marshal(in)
	if err != nil {
		state.mu.Unlock()
		return MailTestResult{}, ErrMailInvalidInput
	}
	mac := hmac.New(sha256.New, state.key[:])
	mac.Write(encoded)
	clear(encoded)
	var digest [sha256.Size]byte
	copy(digest[:], mac.Sum(nil))
	if old := state.flights[key]; old != nil {
		state.mu.Unlock()
		if !hmac.Equal(old.digest[:], digest[:]) {
			return MailTestResult{}, ErrMailIdempotencyConflict
		}
		select {
		case <-old.done:
			return old.result, nil
		case <-ctx.Done():
			select {
			case <-old.done:
				return old.result, nil
			default:
				return MailTestResult{}, ctx.Err()
			}
		}
	}
	cfg, headers, source, err := m.mailTestConfig(saved, in)
	if err != nil {
		state.mu.Unlock()
		return MailTestResult{}, err
	}
	if err := ctx.Err(); err != nil {
		state.mu.Unlock()
		return MailTestResult{}, err
	}
	sendCtx, cancel := context.WithCancelCause(ctx)
	flight := &mailTestFlight{digest: digest, done: make(chan struct{}), cancel: cancel}
	state.flights[key] = flight
	state.mu.Unlock()
	defer cancel(nil)

	out := sendMailTest(sendCtx, m.s.deps.MailSender, cfg, headers)
	out.RecipientSource = source
	state.mu.Lock()
	flight.result, flight.expiry, flight.cancel = out, time.Now().Add(mailTestResultTTL), nil
	close(flight.done)
	state.mu.Unlock()
	return out, nil
}

func normalizeTestSMTPHost(host string) string {
	host = strings.ToLower(strings.TrimSpace(host))
	if addr, err := netip.ParseAddr(host); err == nil && addr.Zone() == "" {
		return addr.Unmap().String()
	}
	return host
}

func (m *MailSite) mailTestConfig(saved storage.SiteOpsMailSMTP, in MailTestInput) (MailSMTPConnectionConfig, MailMessageHeaders, string, error) {
	cfg := MailSMTPConnectionConfig{
		Host: normalizeTestSMTPHost(saved.Host), Port: saved.Port, TLSMode: MailTLSMode(saved.TLSMode),
		AuthMode: MailAuthMode(saved.AuthMode), directTest: true,
	}
	headers := MailMessageHeaders{FromName: saved.FromName, ReplyTo: saved.ReplyTo}
	draft := in.Draft
	if draft == nil && saved.Revision == 0 {
		return cfg, headers, "", ErrMailSMTPNotReady
	}
	sameServer := saved.Revision > 0
	if draft != nil {
		if !mailHeaderSafe(draft.Host) {
			return cfg, headers, "", ErrMailInvalidInput
		}
		host := normalizeTestSMTPHost(draft.Host)
		tls := MailTLSMode(strings.ToLower(strings.TrimSpace(string(draft.TLSMode))))
		auth := MailAuthMode(strings.ToLower(strings.TrimSpace(string(draft.AuthMode))))
		sameServer = sameServer && cfg.Host == host && cfg.Port == draft.Port && cfg.TLSMode == tls && cfg.AuthMode == auth
		cfg.Host, cfg.Port, cfg.TLSMode, cfg.AuthMode = host, draft.Port, tls, auth
		cfg.Username, cfg.Password = draft.Username, draft.Password
		headers.FromEmail = draft.FromEmail
		assignInput(&headers.FromName, draft.FromName)
		assignInput(&headers.ReplyTo, draft.ReplyTo)
	}
	if cfg.Host == "" || cfg.Port < 1 || cfg.Port > 65535 ||
		!slices.Contains([]MailTLSMode{MailTLSModeImplicit, MailTLSModeStarttls}, cfg.TLSMode) ||
		!slices.Contains([]MailAuthMode{MailAuthModeAuto, MailAuthModePlain, MailAuthModeLogin, MailAuthModeNone}, cfg.AuthMode) {
		return cfg, headers, "", ErrMailInvalidInput
	}
	needsAuth := cfg.AuthMode != MailAuthModeNone
	if !needsAuth && (cfg.Username != "" || cfg.Password != "") {
		return cfg, headers, "", ErrMailSMTPConfigBlocked
	}
	if needsAuth && !sameServer && (cfg.Username == "" || cfg.Password == "") {
		return cfg, headers, "", ErrMailSMTPCredentialsRequired
	}
	var savedIdentity MailSMTPIdentity
	if saved.Revision > 0 && (headers.FromEmail == "" || needsAuth && sameServer && (cfg.Username == "" || cfg.Password == "")) {
		var err error
		savedIdentity, err = OpenMailSMTPIdentity(m.s.deps.Cipher, saved)
		if err != nil {
			return cfg, headers, "", err
		}
		if headers.FromEmail == "" {
			headers.FromEmail = savedIdentity.FromEmail
		}
	}
	if needsAuth && sameServer {
		if cfg.Username == "" {
			cfg.Username = savedIdentity.Username
		}
		if cfg.Password == "" && cfg.Username != "" && cfg.Username == savedIdentity.Username && saved.HasPassword {
			var err error
			cfg.Password, err = OpenMailSMTPPassword(m.s.deps.Cipher, saved, savedIdentity.Username)
			if err != nil {
				return cfg, headers, "", err
			}
		}
	}
	if needsAuth && (cfg.Username == "" || cfg.Password == "") {
		return cfg, headers, "", ErrMailSMTPCredentialsRequired
	}
	if !mailHeaderSafe(cfg.Username) || strings.ContainsRune(cfg.Password, 0) ||
		!mailHeaderSafe(headers.FromName) || len(headers.FromName) > 120 || !mailHeaderSafe(in.RecipientEmail) {
		return cfg, headers, "", ErrMailInvalidInput
	}
	var err error
	headers.FromEmail, err = validateSMTPMailbox(headers.FromEmail)
	if err != nil {
		return cfg, headers, "", err
	}
	if headers.ReplyTo != "" {
		headers.ReplyTo, err = validateSMTPMailbox(headers.ReplyTo)
		if err != nil {
			return cfg, headers, "", err
		}
	}
	source := "custom"
	if strings.Trim(in.RecipientEmail, " \t") == "" {
		source, headers.To = "from", headers.FromEmail
	} else {
		headers.To, err = validateSMTPMailbox(in.RecipientEmail)
	}
	return cfg, headers, source, err
}

// SMTP accepts a single bare mailbox, including a quoted local part. Preserve
// its wire syntax for the envelope; header display names are separate fields.
func validateSMTPMailbox(raw string) (string, error) {
	if !mailHeaderSafe(raw) {
		return "", ErrMailInvalidInput
	}
	raw = strings.Trim(raw, " \t")
	at := strings.LastIndexByte(raw, '@')
	if at < 1 || at > 64 || len(raw) > 254 {
		return "", ErrMailInvalidInput
	}
	local, domain := raw[:at], raw[at+1:]
	if !validMailHostname(domain) {
		if !strings.HasPrefix(domain, "[") || !strings.HasSuffix(domain, "]") {
			return "", ErrMailInvalidInput
		}
		literal := domain[1 : len(domain)-1]
		ipv6 := strings.HasPrefix(strings.ToLower(literal), "ipv6:")
		if ipv6 {
			literal = literal[5:]
		}
		if ip, err := netip.ParseAddr(literal); err != nil || ip.Zone() != "" || ip.Is6() != ipv6 {
			return "", ErrMailInvalidInput
		}
	}
	if local[0] == '"' {
		if len(local) < 2 || local[len(local)-1] != '"' {
			return "", ErrMailInvalidInput
		}
		for i := 1; i < len(local)-1; i++ {
			ch := local[i]
			if ch == '\\' {
				i++
				if i == len(local)-1 {
					return "", ErrMailInvalidInput
				}
				ch = local[i]
			} else if ch == '"' {
				return "", ErrMailInvalidInput
			}
			if ch < 32 || ch > 126 {
				return "", ErrMailInvalidInput
			}
		}
	} else {
		if local[0] == '.' || local[len(local)-1] == '.' || strings.Contains(local, "..") {
			return "", ErrMailInvalidInput
		}
		for _, ch := range local {
			if !(ch >= 'A' && ch <= 'Z' || ch >= 'a' && ch <= 'z' || ch >= '0' && ch <= '9' ||
				strings.ContainsRune("!#$%&'*+-/=?^_\x60{|}~.", ch)) {
				return "", ErrMailInvalidInput
			}
		}
	}
	return local + "@" + strings.ToLower(domain), nil
}

func sendMailTest(ctx context.Context, sender MailSMTPSender, cfg MailSMTPConnectionConfig, header MailMessageHeaders) (out MailTestResult) {
	message, err := buildMailMIME(header, RenderedMailTemplate{
		MailTemplatePreview: MailTemplatePreview{Subject: "SMTP 测试", Text: "这是一封 SMTP 测试邮件。"},
		HTML:                "<p>这是一封 SMTP 测试邮件。</p>",
	}, validateSMTPMailbox, false)
	if err != nil {
		return mailTestFailure(ctx, smtpFailure(MailSMTPStageRender, err), false)
	}
	if sender == nil {
		return mailTestFailure(ctx, smtpFailure(MailSMTPStageGuard, ErrMailSMTPConfigBlocked), false)
	}
	session, err := sender.Connect(ctx, cfg)
	if err != nil {
		return mailTestFailure(ctx, err, false)
	}
	defer session.Close()
	stop := context.AfterFunc(ctx, func() { _ = session.Close() })
	defer stop()
	if err = session.Envelope(ctx, header.FromEmail, header.To); err != nil {
		return mailTestFailure(ctx, err, false)
	}
	if err = ctx.Err(); err != nil {
		return mailTestFailure(ctx, smtpFailure(MailSMTPStageDataCmd, err), false)
	}
	if err = session.SendData(ctx, message); err != nil {
		return mailTestFailure(ctx, err, true)
	}
	return MailTestResult{Status: "accepted", SMTPStage: MailSMTPStageDataCommit, SMTPCode: 250}
}

func mailTestFailure(ctx context.Context, err error, attemptedData bool) MailTestResult {
	status, failure := ClassifyMailSMTPFailure(err, attemptedData)
	out := MailTestResult{Status: "failed", SMTPStage: failure.Stage, SMTPCode: failure.SMTPCode, ErrorCode: failure.Code}
	if status == MailItemStatusUncertain {
		out.Status, out.ErrorCode = "uncertain", ErrCodeMailDeliveryUncertain
	} else if failure.SMTPCode == 0 {
		switch {
		case failure.Timeout || errors.Is(ctx.Err(), context.DeadlineExceeded):
			out.ErrorCode = ErrCodeMailSMTPTestTimeout
		case ctx.Err() != nil:
			out.ErrorCode = ErrCodeMailSMTPTestCancelled
		}
	}
	return out
}
