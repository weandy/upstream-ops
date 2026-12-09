package notify

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/mail"
	"net/netip"
	"net/smtp"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/bejix/upstream-ops/backend/storage"
)

const (
	emailOverallTimeout = 45 * time.Second
	emailDialTimeout    = 15 * time.Second
	emailBannerTimeout  = 10 * time.Second
	emailBase64LineLen  = 76
)

func init() {
	Register(storage.NotifyEmail, func(raw string) (Notifier, error) { return newEmail(raw) })
}

type emailConfig struct {
	Host     string   `json:"host"`     // smtp.example.com
	Port     int      `json:"port"`     // 465 / 587
	Username string   `json:"username"` // SMTP 用户名
	Password string   `json:"password"` // SMTP 密码 / 授权码
	From     string   `json:"from"`     // 发件人（可与 Username 不同）
	To       []string `json:"to"`       // 收件人列表
	UseTLS   bool     `json:"use_tls"`  // 是否使用隐式 TLS（一般 465 / 2465 端口）
}

// EmailConfigPreview 是前端可安全回显的非敏感邮件通知配置摘要（永不暴露密码）。
type EmailConfigPreview struct {
	Host        string   `json:"host"`
	Port        int      `json:"port"`
	Username    string   `json:"username"`
	From        string   `json:"from"`
	To          []string `json:"to"`
	UseTLS      bool     `json:"use_tls"`
	HasPassword bool     `json:"has_password"`
}

type email struct {
	cfg          emailConfig
	fromEnvelope string
	fromHeader   string
	toEnvelopes  []string
	toHeaders    []string
	proxyURL     string
	rootCAs      *x509.CertPool // 仅包内单测注入自签根证书；生产恒为 nil
}

// ParseEmailConfigPreview 解析已保存的 Email JSON 配置，返回不含密码的安全预览。
func ParseEmailConfigPreview(raw string) (*EmailConfigPreview, error) {
	if strings.TrimSpace(raw) == "null" {
		return nil, errors.New("email config must be a JSON object")
	}
	var cfg emailConfig
	if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
		return nil, err
	}
	to := make([]string, 0, len(cfg.To))
	for _, item := range cfg.To {
		if t := strings.TrimSpace(item); t != "" {
			to = append(to, t)
		}
	}
	return &EmailConfigPreview{
		Host:        normalizeEmailHost(cfg.Host),
		Port:        cfg.Port,
		Username:    strings.TrimSpace(cfg.Username),
		From:        strings.TrimSpace(cfg.From),
		To:          to,
		UseTLS:      cfg.UseTLS,
		HasPassword: cfg.Password != "",
	}, nil
}

// MergeEmailConfig 在编辑通知渠道时规整新配置；仅当主机与用户名不变且新密码留空时保留已保存密码，
// 防止换主机或换账号时误把旧密码发往新目标。
func MergeEmailConfig(existingRaw, incomingRaw string) (string, error) {
	old, fields, err := configFields(existingRaw, incomingRaw, "password")
	if err != nil {
		return "", err
	}
	if len(fields["password"]) == 0 {
		var prevHost, nextHost string
		_ = json.Unmarshal(old["host"], &prevHost)
		_ = json.Unmarshal(fields["host"], &nextHost)
		if len(fields["host"]) != 0 && !strings.EqualFold(normalizeEmailHost(prevHost), normalizeEmailHost(nextHost)) ||
			configTargetChanged(old["username"], fields["username"], false) {
			delete(old, "password")
		}
	}
	for key, value := range fields {
		old[key] = value
	}
	merged, err := json.Marshal(old)
	if err != nil {
		return "", err
	}
	n, err := newEmail(string(merged))
	if err != nil {
		return "", err
	}
	normalized, err := json.Marshal(n.cfg)
	return string(normalized), err
}

func normalizeEmailHost(host string) string {
	host = strings.TrimSpace(host)
	if strings.HasPrefix(host, "[") && strings.HasSuffix(host, "]") {
		host = host[1 : len(host)-1]
		if ip, err := netip.ParseAddr(host); err != nil || !ip.Is6() {
			return ""
		}
	}
	if ip, err := netip.ParseAddr(host); err == nil && ip.Zone() == "" {
		return ip.String()
	}
	return strings.ToLower(host)
}

func validEmailHost(host string) bool {
	if ip, err := netip.ParseAddr(host); err == nil {
		return ip.Zone() == ""
	}
	host = strings.TrimSuffix(host, ".")
	if len(host) > 253 {
		return false
	}
	for _, label := range strings.Split(host, ".") {
		if !notifyHostLabel.MatchString(label) {
			return false
		}
	}
	return true
}

func newEmail(raw string) (*email, error) {
	var cfg emailConfig
	if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
		return nil, err
	}
	if containsControl(cfg.Host) || containsControl(cfg.Username) || hasControlChar(cfg.From) || strings.ContainsRune(cfg.Password, 0) {
		return nil, errors.New("email config contains invalid control characters")
	}
	cfg.Host = normalizeEmailHost(cfg.Host)
	cfg.Username = strings.TrimSpace(cfg.Username)
	cfg.From = strings.TrimSpace(cfg.From)

	if !validEmailHost(cfg.Host) || cfg.Port < 1 || cfg.Port > 65535 || cfg.From == "" || len(cfg.To) == 0 {
		return nil, errors.New("email config requires valid host/port/from/to")
	}
	if cfg.Password != "" && cfg.Username == "" {
		return nil, errors.New("email password requires a username")
	}

	fromEnv, fromHdr, err := parseEmailAddress(cfg.From)
	if err != nil {
		return nil, fmt.Errorf("invalid from address: %w", err)
	}

	toEnvs := make([]string, 0, len(cfg.To))
	toHdrs := make([]string, 0, len(cfg.To))
	cleanTo := make([]string, 0, len(cfg.To))
	for _, item := range cfg.To {
		if hasControlChar(item) {
			return nil, errors.New("email recipient contains invalid control characters")
		}
		trimmed := strings.TrimSpace(item)
		if trimmed == "" {
			continue
		}
		env, hdr, err := parseEmailAddress(trimmed)
		if err != nil {
			return nil, fmt.Errorf("invalid to address %q: %w", trimmed, err)
		}
		cleanTo = append(cleanTo, trimmed)
		toEnvs = append(toEnvs, env)
		toHdrs = append(toHdrs, hdr)
	}
	if len(toEnvs) == 0 {
		return nil, errors.New("email config requires at least one recipient")
	}
	cfg.To = cleanTo

	return &email{
		cfg:          cfg,
		fromEnvelope: fromEnv,
		fromHeader:   fromHdr,
		toEnvelopes:  toEnvs,
		toHeaders:    toHdrs,
	}, nil
}

func (e *email) Type() storage.NotificationChannelType { return storage.NotifyEmail }

func (e *email) SetProxy(proxyURL string) {
	e.proxyURL = strings.TrimSpace(proxyURL)
}

func (e *email) Send(ctx context.Context, msg Message) (sendErr error) {
	deadline := time.Now().Add(emailOverallTimeout)
	if ctxDeadline, ok := ctx.Deadline(); ok && ctxDeadline.Before(deadline) {
		deadline = ctxDeadline
	}
	sendCtx, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()
	defer func() {
		if sendErr != nil && sendCtx.Err() != nil {
			sendErr = fmt.Errorf("smtp send: %w", sendCtx.Err())
		}
	}()

	addr := net.JoinHostPort(e.cfg.Host, strconv.Itoa(e.cfg.Port))
	body := buildEmailBody(e.fromEnvelope, e.fromHeader, e.toHeaders, msg.Subject, msg.Body)

	dialDeadline := time.Now().Add(emailDialTimeout)
	if deadline.Before(dialDeadline) {
		dialDeadline = deadline
	}
	dialCtx, cancelDial := context.WithDeadline(sendCtx, dialDeadline)
	conn, err := e.dial(dialCtx, addr)
	cancelDial()
	if err != nil {
		return fmt.Errorf("smtp dial: %w", err)
	}
	defer conn.Close()

	stop := context.AfterFunc(sendCtx, func() { _ = conn.Close() })
	defer stop()

	tlsCfg := &tls.Config{
		MinVersion: tls.VersionTLS12,
		ServerName: e.cfg.Host,
		RootCAs:    e.rootCAs,
	}

	var client *smtp.Client
	if e.cfg.UseTLS {
		if err := conn.SetDeadline(deadline); err != nil {
			return fmt.Errorf("smtp set deadline: %w", err)
		}
		tc := tls.Client(conn, tlsCfg)
		if err := tc.HandshakeContext(sendCtx); err != nil {
			if strings.Contains(err.Error(), "first record does not look like a TLS handshake") {
				return fmt.Errorf("smtp tls handshake failed (server returned plaintext; if using STARTTLS port like 587/2587, disable UseTLS): %w", err)
			}
			return fmt.Errorf("smtp tls handshake: %w", err)
		}
		client, err = smtp.NewClient(tc, e.cfg.Host)
		if err != nil {
			return fmt.Errorf("smtp new client: %w", err)
		}
	} else {
		bannerDeadline := time.Now().Add(emailBannerTimeout)
		if deadline.Before(bannerDeadline) {
			bannerDeadline = deadline
		}
		if err := conn.SetDeadline(bannerDeadline); err != nil {
			return fmt.Errorf("smtp set deadline: %w", err)
		}
		client, err = smtp.NewClient(conn, e.cfg.Host)
		if err != nil {
			var netErr net.Error
			if (e.cfg.Port == 465 || e.cfg.Port == 2465) && (errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &netErr) && netErr.Timeout())) {
				return fmt.Errorf("smtp greeting timeout on port %d (port %d usually requires implicit TLS; please enable UseTLS): %w", e.cfg.Port, e.cfg.Port, err)
			}
			return fmt.Errorf("smtp greeting: %w", err)
		}
		if err := conn.SetDeadline(deadline); err != nil {
			_ = client.Close()
			return fmt.Errorf("smtp set deadline: %w", err)
		}
	}
	defer client.Close()

	if err := client.Hello("localhost"); err != nil {
		return fmt.Errorf("smtp ehlo: %w", err)
	}

	if !e.cfg.UseTLS {
		if ok, _ := client.Extension("STARTTLS"); ok {
			if err := client.StartTLS(tlsCfg); err != nil {
				return fmt.Errorf("smtp starttls: %w", err)
			}
		}
	}

	if e.cfg.Username != "" || e.cfg.Password != "" {
		if err := authenticateSMTP(client, e.cfg.Host, e.cfg.Username, e.cfg.Password, e.proxyURL != ""); err != nil {
			return fmt.Errorf("smtp auth: %s", notifyResponseDetail(err.Error(), e.cfg.Password,
				base64.StdEncoding.EncodeToString([]byte(e.cfg.Password)),
				base64.StdEncoding.EncodeToString([]byte("\x00"+e.cfg.Username+"\x00"+e.cfg.Password))))
		}
	}

	if err := client.Mail(e.fromEnvelope); err != nil {
		return fmt.Errorf("smtp mail from: %w", err)
	}
	for _, rcpt := range e.toEnvelopes {
		if err := client.Rcpt(rcpt); err != nil {
			return fmt.Errorf("smtp rcpt %s: %w", rcpt, err)
		}
	}

	w, err := client.Data()
	if err != nil {
		return fmt.Errorf("smtp data: %w", err)
	}
	if _, err := w.Write(body); err != nil {
		return fmt.Errorf("smtp write: %w", err)
	}
	if err := w.Close(); err != nil {
		return fmt.Errorf("smtp close data: %w", err)
	}

	// DATA 已收到服务端 250 确认，QUIT 阶段对端提前断连不影响已投递事实。
	_ = conn.SetDeadline(time.Now().Add(time.Second))
	_ = client.Quit()
	return nil
}

func authenticateSMTP(client *smtp.Client, host, username, password string, proxied bool) error {
	ok, ext := client.Extension("AUTH")
	if !ok {
		return errors.New("server does not advertise AUTH extension")
	}
	modes := strings.Fields(strings.ToUpper(ext))
	if _, secure := client.TLSConnectionState(); !secure && (proxied || !isLocalSMTPServer(host)) {
		if slices.Contains(modes, "CRAM-MD5") {
			return client.Auth(smtp.CRAMMD5Auth(username, password))
		}
		return errors.New("unencrypted connection")
	}
	switch {
	case slices.Contains(modes, "PLAIN"):
		return client.Auth(smtp.PlainAuth("", username, password, host))
	case slices.Contains(modes, "LOGIN"):
		return client.Auth(&smtpLoginAuth{host: host, username: username, password: password})
	case slices.Contains(modes, "CRAM-MD5"):
		return client.Auth(smtp.CRAMMD5Auth(username, password))
	default:
		return fmt.Errorf("unsupported server AUTH mechanisms: %s", ext)
	}
}

type smtpLoginAuth struct {
	host     string
	username string
	password string
	step     int
}

func (a *smtpLoginAuth) Start(server *smtp.ServerInfo) (string, []byte, error) {
	if !server.TLS && !isLocalSMTPServer(server.Name) {
		return "", nil, errors.New("unencrypted connection")
	}
	if server.Name != a.host {
		return "", nil, errors.New("wrong host name")
	}
	a.step = 0
	return "LOGIN", nil, nil
}

func (a *smtpLoginAuth) Next(challenge []byte, more bool) ([]byte, error) {
	if !more {
		return nil, nil
	}
	prompt := strings.ToLower(strings.TrimSpace(string(challenge)))
	switch {
	case a.step == 0 && (prompt == "" || strings.Contains(prompt, "user")):
		a.step = 1
		return []byte(a.username), nil
	case a.step == 1 && (prompt == "" || strings.Contains(prompt, "pass")):
		a.step = 2
		return []byte(a.password), nil
	default:
		return nil, errors.New("unexpected LOGIN challenge")
	}
}

func isLocalSMTPServer(name string) bool {
	return strings.EqualFold(name, "localhost") || name == "127.0.0.1" || name == "::1"
}

func hasControlChar(s string) bool {
	return strings.ContainsAny(s, "\r\n\x00")
}

func parseEmailAddress(raw string) (envelope string, header string, err error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || hasControlChar(trimmed) {
		return "", "", errors.New("empty or contains control characters")
	}
	addr, err := mail.ParseAddress(trimmed)
	if err != nil {
		return "", "", err
	}
	at := strings.LastIndexByte(addr.Address, '@')
	if at <= 0 || at >= len(addr.Address)-1 || hasControlChar(addr.Address) {
		return "", "", errors.New("missing local or domain part")
	}
	address := (&mail.Address{Address: addr.Address}).String()
	envelope = address[1 : len(address)-1]
	if addr.Name == "" {
		return envelope, envelope, nil
	}
	if len(addr.Name) <= 65 && isPrintableASCII(addr.Name) {
		return envelope, addr.String(), nil
	}
	return envelope, emailEncodedWords(addr.Name) + "\r\n " + address, nil
}

func emailEncodedWords(s string) string {
	if !isPrintableASCII(s) {
		return strings.ReplaceAll(mime.BEncoding.Encode("utf-8", s), "?= =?", "?=\r\n =?")
	}
	var words []string
	for len(s) > 0 {
		n := min(len(s), 42)
		words = append(words, "=?utf-8?B?"+base64.StdEncoding.EncodeToString([]byte(s[:n]))+"?=")
		s = s[n:]
	}
	return strings.Join(words, "\r\n ")
}

func isPrintableASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] > 0x7e {
			return false
		}
	}
	return true
}

func sanitizeHeaderLine(s string) string {
	return strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, s))
}

func newEmailMessageID(fromEnvelope string) string {
	domain := "localhost"
	if at := strings.LastIndexByte(fromEnvelope, '@'); at >= 0 && at < len(fromEnvelope)-1 {
		domain = fromEnvelope[at+1:]
	}
	var rnd [16]byte
	_, _ = rand.Read(rnd[:])
	return "<" + hex.EncodeToString(rnd[:]) + "@" + domain + ">"
}

func buildEmailBody(fromEnvelope, fromHeader string, toHeaders []string, subject, body string) []byte {
	cleanSubject := sanitizeHeaderLine(subject)
	encodedSubject := cleanSubject
	if len(cleanSubject) > 69 || !isPrintableASCII(cleanSubject) {
		encodedSubject = emailEncodedWords(cleanSubject)
	}

	normalizedBody := strings.NewReplacer("\r\n", "\r\n", "\r", "\r\n", "\n", "\r\n").Replace(body)
	encodedBody := base64.StdEncoding.EncodeToString([]byte(normalizedBody))

	var b strings.Builder
	b.WriteString("Date: " + time.Now().Format(time.RFC1123Z) + "\r\n")
	b.WriteString("Message-ID: " + newEmailMessageID(fromEnvelope) + "\r\n")
	b.WriteString("From: " + fromHeader + "\r\n")
	b.WriteString("To: " + strings.Join(toHeaders, ",\r\n ") + "\r\n")
	b.WriteString("Subject: " + encodedSubject + "\r\n")
	b.WriteString("MIME-Version: 1.0\r\n")
	b.WriteString("Content-Type: text/plain; charset=UTF-8\r\n")
	b.WriteString("Content-Transfer-Encoding: base64\r\n")
	b.WriteString("\r\n")
	for len(encodedBody) > emailBase64LineLen {
		b.WriteString(encodedBody[:emailBase64LineLen] + "\r\n")
		encodedBody = encodedBody[emailBase64LineLen:]
	}
	if len(encodedBody) > 0 {
		b.WriteString(encodedBody + "\r\n")
	}
	return []byte(b.String())
}

func (e *email) dial(ctx context.Context, addr string) (net.Conn, error) {
	dialer := &net.Dialer{Timeout: emailDialTimeout}
	if e.proxyURL == "" {
		return dialer.DialContext(ctx, "tcp", addr)
	}
	u, err := url.Parse(e.proxyURL)
	if err != nil || u.Hostname() == "" {
		return nil, errors.New("invalid proxy URL")
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https":
		return dialViaHTTPConnect(ctx, dialer, u, addr)
	case "socks5", "socks5h":
		return dialViaSOCKS5(ctx, dialer, u, addr)
	default:
		return nil, fmt.Errorf("unsupported proxy scheme %q", u.Scheme)
	}
}

type bufferedConn struct {
	net.Conn
	r *bufio.Reader
}

func (c *bufferedConn) Read(p []byte) (int, error) { return c.r.Read(p) }

func dialViaHTTPConnect(ctx context.Context, dialer *net.Dialer, proxyURL *url.URL, targetAddr string) (net.Conn, error) {
	var conn net.Conn
	var err error
	proxyAddr := proxyURL.Host
	if proxyURL.Port() == "" {
		port := "80"
		if strings.EqualFold(proxyURL.Scheme, "https") {
			port = "443"
		}
		proxyAddr = net.JoinHostPort(proxyURL.Hostname(), port)
	}
	if strings.EqualFold(proxyURL.Scheme, "https") {
		conn, err = (&tls.Dialer{NetDialer: dialer, Config: &tls.Config{MinVersion: tls.VersionTLS12}}).DialContext(ctx, "tcp", proxyAddr)
	} else {
		conn, err = dialer.DialContext(ctx, "tcp", proxyAddr)
	}
	if err != nil {
		return nil, err
	}
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	if dl, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(dl)
	}

	req := &http.Request{
		Method: http.MethodConnect,
		URL:    &url.URL{Opaque: targetAddr},
		Host:   targetAddr,
		Header: make(http.Header),
	}
	if proxyURL.User != nil {
		pw, _ := proxyURL.User.Password()
		creds := proxyURL.User.Username() + ":" + pw
		req.Header.Set("Proxy-Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte(creds)))
	}
	if err := req.Write(conn); err != nil {
		stop()
		_ = conn.Close()
		return nil, err
	}

	reader := bufio.NewReader(conn)
	resp, err := http.ReadResponse(reader, req)
	if err != nil {
		stop()
		_ = conn.Close()
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		stop()
		_ = conn.Close()
		return nil, fmt.Errorf("proxy CONNECT returned HTTP %d", resp.StatusCode)
	}
	if !stop() {
		_ = conn.Close()
		return nil, ctx.Err()
	}
	if reader.Buffered() > 0 {
		return &bufferedConn{Conn: conn, r: reader}, nil
	}
	return conn, nil
}

func dialViaSOCKS5(ctx context.Context, dialer *net.Dialer, proxyURL *url.URL, targetAddr string) (net.Conn, error) {
	host, portStr, err := net.SplitHostPort(targetAddr)
	if err != nil {
		return nil, err
	}
	port, err := strconv.Atoi(portStr)
	if err != nil || port < 1 || port > 65535 {
		return nil, fmt.Errorf("invalid target port %q", portStr)
	}

	conn, err := dialer.DialContext(ctx, "tcp", proxyURL.Host)
	if err != nil {
		return nil, err
	}
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	if dl, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(dl)
	}
	fail := func(e error) (net.Conn, error) {
		stop()
		_ = conn.Close()
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, e
	}

	hasAuth := proxyURL.User != nil
	if hasAuth {
		_, err = conn.Write([]byte{0x05, 0x02, 0x00, 0x02})
	} else {
		_, err = conn.Write([]byte{0x05, 0x01, 0x00})
	}
	if err != nil {
		return fail(err)
	}

	methodResp := make([]byte, 2)
	if _, err := io.ReadFull(conn, methodResp); err != nil {
		return fail(err)
	}
	if methodResp[0] != 0x05 {
		return fail(errors.New("socks5: invalid greeting version"))
	}
	switch methodResp[1] {
	case 0x00:
		// no auth
	case 0x02:
		if !hasAuth {
			return fail(errors.New("socks5: proxy requires authentication"))
		}
		user := proxyURL.User.Username()
		pass, _ := proxyURL.User.Password()
		if len(user) > 255 || len(pass) > 255 {
			return fail(errors.New("socks5: credentials too long"))
		}
		authReq := make([]byte, 0, 3+len(user)+len(pass))
		authReq = append(authReq, 0x01, byte(len(user)))
		authReq = append(authReq, user...)
		authReq = append(authReq, byte(len(pass)))
		authReq = append(authReq, pass...)
		if _, err := conn.Write(authReq); err != nil {
			return fail(err)
		}
		authResp := make([]byte, 2)
		if _, err := io.ReadFull(conn, authResp); err != nil {
			return fail(err)
		}
		if authResp[0] != 0x01 || authResp[1] != 0x00 {
			return fail(errors.New("socks5: authentication failed"))
		}
	default:
		return fail(fmt.Errorf("socks5: unsupported auth method 0x%02x", methodResp[1]))
	}

	req := []byte{0x05, 0x01, 0x00}
	if ip := net.ParseIP(host); ip != nil {
		if ip4 := ip.To4(); ip4 != nil {
			req = append(req, 0x01)
			req = append(req, ip4...)
		} else {
			req = append(req, 0x04)
			req = append(req, ip.To16()...)
		}
	} else {
		if len(host) > 255 {
			return fail(errors.New("socks5: target host too long"))
		}
		req = append(req, 0x03, byte(len(host)))
		req = append(req, host...)
	}
	portBytes := make([]byte, 2)
	binary.BigEndian.PutUint16(portBytes, uint16(port))
	req = append(req, portBytes...)
	if _, err := conn.Write(req); err != nil {
		return fail(err)
	}

	replyHdr := make([]byte, 4)
	if _, err := io.ReadFull(conn, replyHdr); err != nil {
		return fail(err)
	}
	if replyHdr[0] != 0x05 || replyHdr[1] != 0x00 || replyHdr[2] != 0x00 {
		return fail(fmt.Errorf("socks5: connect rejected (code 0x%02x)", replyHdr[1]))
	}
	var skip int
	switch replyHdr[3] {
	case 0x01:
		skip = 4 + 2
	case 0x04:
		skip = 16 + 2
	case 0x03:
		l := make([]byte, 1)
		if _, err := io.ReadFull(conn, l); err != nil {
			return fail(err)
		}
		skip = int(l[0]) + 2
	default:
		return fail(fmt.Errorf("socks5: invalid reply address type 0x%02x", replyHdr[3]))
	}
	if _, err := io.ReadFull(conn, make([]byte, skip)); err != nil {
		return fail(err)
	}

	if !stop() {
		_ = conn.Close()
		return nil, ctx.Err()
	}
	return conn, nil
}
