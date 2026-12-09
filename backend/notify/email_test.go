package notify

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/http/httptest"
	"net/mail"
	"net/textproto"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

type testSMTPServer struct {
	addr       string
	host       string
	port       int
	roots      *x509.CertPool
	mu         sync.Mutex
	mailFrom   string
	rcptTo     []string
	data       []byte
	authUsed   string
	authCount  int
	startTLS   bool
	implicit   bool
	authModes  string
	dropOnQuit bool
	silent     bool
	ln         net.Listener
}

func startTestSMTPServer(t *testing.T, implicit bool, authModes string, dropOnQuit bool, silent bool) *testSMTPServer {
	t.Helper()
	certSrv := httptest.NewTLSServer(nil)
	cert := certSrv.TLS.Certificates[0]
	roots := x509.NewCertPool()
	roots.AddCert(certSrv.Certificate())
	certSrv.Close()

	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	host, portStr, _ := net.SplitHostPort(ln.Addr().String())
	port, _ := strconv.Atoi(portStr)
	s := &testSMTPServer{
		addr:       ln.Addr().String(),
		host:       host,
		port:       port,
		roots:      roots,
		implicit:   implicit,
		authModes:  authModes,
		dropOnQuit: dropOnQuit,
		silent:     silent,
		ln:         ln,
	}

	tlsCfg := &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go s.handle(conn, tlsCfg)
		}
	}()
	t.Cleanup(func() {
		_ = ln.Close()
		<-done
	})
	return s
}

func (s *testSMTPServer) handle(conn net.Conn, tlsCfg *tls.Config) {
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	if s.silent {
		buf := make([]byte, 1)
		_, _ = conn.Read(buf)
		return
	}
	secure := s.implicit
	if secure {
		tc := tls.Server(conn, tlsCfg)
		if err := tc.Handshake(); err != nil {
			return
		}
		conn = tc
	}
	r := bufio.NewReader(conn)
	_, _ = fmt.Fprint(conn, "220 test.smtp ESMTP\r\n")
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return
		}
		line = strings.TrimRight(line, "\r\n")
		upper := strings.ToUpper(line)
		switch {
		case strings.HasPrefix(upper, "EHLO "):
			var exts []string
			if !secure {
				exts = append(exts, "STARTTLS")
			}
			if s.authModes != "" && (secure || s.authModes == "PLAIN-CLEAR") {
				modes := s.authModes
				if modes == "PLAIN-CLEAR" {
					modes = "PLAIN"
				}
				exts = append(exts, "AUTH "+modes)
			}
			if len(exts) == 0 {
				_, _ = fmt.Fprint(conn, "250 test.smtp\r\n")
			} else {
				_, _ = fmt.Fprint(conn, "250-test.smtp\r\n")
				for i, ext := range exts {
					sep := "-"
					if i == len(exts)-1 {
						sep = " "
					}
					_, _ = fmt.Fprintf(conn, "250%s%s\r\n", sep, ext)
				}
			}
		case upper == "STARTTLS":
			_, _ = fmt.Fprint(conn, "220 Ready\r\n")
			tc := tls.Server(conn, tlsCfg)
			if err := tc.Handshake(); err != nil {
				return
			}
			conn = tc
			r = bufio.NewReader(conn)
			secure = true
			s.mu.Lock()
			s.startTLS = true
			s.mu.Unlock()
		case strings.HasPrefix(upper, "AUTH PLAIN"):
			if s.authModes == "" {
				_, _ = fmt.Fprint(conn, "503 AUTH not supported\r\n")
				continue
			}
			s.mu.Lock()
			s.authUsed = "PLAIN"
			s.authCount++
			s.mu.Unlock()
			_, _ = fmt.Fprint(conn, "235 OK\r\n")
		case upper == "AUTH LOGIN":
			if !strings.Contains(s.authModes, "LOGIN") {
				_, _ = fmt.Fprint(conn, "504 Unrecognized auth\r\n")
				continue
			}
			_, _ = fmt.Fprint(conn, "334 VXNlcm5hbWU6\r\n")
			uLine, err := r.ReadString('\n')
			if err != nil {
				return
			}
			_, _ = fmt.Fprint(conn, "334 UGFzc3dvcmQ6\r\n")
			pLine, err := r.ReadString('\n')
			if err != nil {
				return
			}
			uBytes, _ := base64.StdEncoding.DecodeString(strings.TrimSpace(uLine))
			pBytes, _ := base64.StdEncoding.DecodeString(strings.TrimSpace(pLine))
			if string(uBytes) != "resend" || string(pBytes) != "re_secret_key" {
				_, _ = fmt.Fprint(conn, "535 Bad credentials\r\n")
				continue
			}
			s.mu.Lock()
			s.authUsed = "LOGIN"
			s.authCount++
			s.mu.Unlock()
			_, _ = fmt.Fprint(conn, "235 OK\r\n")
		case strings.HasPrefix(upper, "MAIL FROM:"):
			addr := strings.TrimSpace(line[len("MAIL FROM:"):])
			if !strings.HasPrefix(addr, "<") || !strings.HasSuffix(addr, ">") || strings.Count(addr, "<") != 1 {
				_, _ = fmt.Fprint(conn, "501 Bad sender syntax\r\n")
				continue
			}
			s.mu.Lock()
			s.mailFrom = strings.TrimSuffix(strings.TrimPrefix(addr, "<"), ">")
			s.mu.Unlock()
			_, _ = fmt.Fprint(conn, "250 OK\r\n")
		case strings.HasPrefix(upper, "RCPT TO:"):
			addr := strings.TrimSpace(line[len("RCPT TO:"):])
			if !strings.HasPrefix(addr, "<") || !strings.HasSuffix(addr, ">") || strings.Count(addr, "<") != 1 {
				_, _ = fmt.Fprint(conn, "501 Bad recipient syntax\r\n")
				continue
			}
			s.mu.Lock()
			s.rcptTo = append(s.rcptTo, strings.TrimSuffix(strings.TrimPrefix(addr, "<"), ">"))
			s.mu.Unlock()
			_, _ = fmt.Fprint(conn, "250 OK\r\n")
		case upper == "DATA":
			_, _ = fmt.Fprint(conn, "354 End data with <CR><LF>.<CR><LF>\r\n")
			body, err := io.ReadAll(textproto.NewReader(r).DotReader())
			if err != nil {
				return
			}
			s.mu.Lock()
			s.data = body
			s.mu.Unlock()
			_, _ = fmt.Fprint(conn, "250 Queued\r\n")
			if s.dropOnQuit {
				return
			}
		case upper == "QUIT":
			_, _ = fmt.Fprint(conn, "221 Bye\r\n")
			return
		default:
			_, _ = fmt.Fprint(conn, "502 Unknown command\r\n")
		}
	}
}

func TestEmailSendImplicitTLSPlainAuthAndMIME(t *testing.T) {
	srv := startTestSMTPServer(t, true, "PLAIN LOGIN", false, false)
	raw, _ := json.Marshal(emailConfig{
		Host:     " " + srv.host + " ",
		Port:     srv.port,
		Username: " resend ",
		Password: "re_secret_key",
		From:     " 运维告警 <alert@example.com> ",
		To:       []string{" 管理员 <admin@example.com> ", "ops@example.com"},
		UseTLS:   true,
	})
	em, err := newEmail(string(raw))
	if err != nil {
		t.Fatalf("newEmail: %v", err)
	}
	em.rootCAs = srv.roots

	err = em.Send(context.Background(), Message{
		Subject: "[AI 聚合监控] 测试通知\r\nInjected: bad",
		Body:    "第一行\n第二行",
	})
	if err != nil {
		t.Fatalf("Send: %v", err)
	}

	srv.mu.Lock()
	defer srv.mu.Unlock()
	if srv.authUsed != "PLAIN" || srv.authCount != 1 {
		t.Fatalf("auth = %q (%d), want PLAIN (1)", srv.authUsed, srv.authCount)
	}
	if srv.mailFrom != "alert@example.com" {
		t.Fatalf("MAIL FROM = %q, want alert@example.com", srv.mailFrom)
	}
	if strings.Join(srv.rcptTo, ",") != "admin@example.com,ops@example.com" {
		t.Fatalf("RCPT TO = %v", srv.rcptTo)
	}

	msg, err := mail.ReadMessage(bytes.NewReader(srv.data))
	if err != nil {
		t.Fatalf("parse MIME: %v\nraw:\n%s", err, string(srv.data))
	}
	if msg.Header.Get("Injected") != "" {
		t.Fatal("CRLF injection succeeded in Subject")
	}
	if msg.Header.Get("Date") == "" {
		t.Fatal("missing Date header")
	}
	if !strings.HasPrefix(msg.Header.Get("Message-ID"), "<") || !strings.HasSuffix(msg.Header.Get("Message-ID"), "@example.com>") {
		t.Fatalf("invalid Message-ID: %q", msg.Header.Get("Message-ID"))
	}
	rawSubject := msg.Header.Get("Subject")
	for i := 0; i < len(rawSubject); i++ {
		if rawSubject[i] > 127 {
			t.Fatalf("Subject header contains raw non-ASCII byte: %q", rawSubject)
		}
	}
	dec := new(mime.WordDecoder)
	decodedSubject, err := dec.DecodeHeader(rawSubject)
	if err != nil {
		t.Fatalf("decode Subject: %v", err)
	}
	if !strings.HasPrefix(decodedSubject, "[AI 聚合监控] 测试通知") {
		t.Fatalf("decoded Subject = %q", decodedSubject)
	}
	if strings.ToLower(msg.Header.Get("Content-Transfer-Encoding")) != "base64" {
		t.Fatalf("Content-Transfer-Encoding = %q, want base64", msg.Header.Get("Content-Transfer-Encoding"))
	}
	encodedBody, _ := io.ReadAll(msg.Body)
	decodedBody, err := base64.StdEncoding.DecodeString(strings.ReplaceAll(strings.ReplaceAll(string(encodedBody), "\r", ""), "\n", ""))
	if err != nil {
		t.Fatalf("base64 decode body: %v", err)
	}
	if string(decodedBody) != "第一行\r\n第二行" {
		t.Fatalf("decoded body = %q", string(decodedBody))
	}
}

func TestEmailSendSTARTTLSAndLoginAuth(t *testing.T) {
	srv := startTestSMTPServer(t, false, "LOGIN", false, false)
	raw, _ := json.Marshal(emailConfig{
		Host:     srv.host,
		Port:     srv.port,
		Username: "resend",
		Password: "re_secret_key",
		From:     "alert@example.com",
		To:       []string{"ops@example.com"},
		UseTLS:   false,
	})
	em, err := newEmail(string(raw))
	if err != nil {
		t.Fatalf("newEmail: %v", err)
	}
	em.rootCAs = srv.roots

	if err := em.Send(context.Background(), Message{Subject: "STARTTLS Login", Body: "ok"}); err != nil {
		t.Fatalf("Send: %v", err)
	}
	srv.mu.Lock()
	defer srv.mu.Unlock()
	if !srv.startTLS {
		t.Fatal("expected STARTTLS upgrade")
	}
	if srv.authUsed != "LOGIN" {
		t.Fatalf("auth = %q, want LOGIN", srv.authUsed)
	}
}

func TestEmailSendNoAuthAndQuitEOF(t *testing.T) {
	srv := startTestSMTPServer(t, false, "", true, false)
	raw, _ := json.Marshal(emailConfig{
		Host:   srv.host,
		Port:   srv.port,
		From:   "alert@example.com",
		To:     []string{"ops@example.com"},
		UseTLS: false,
	})
	em, err := newEmail(string(raw))
	if err != nil {
		t.Fatalf("newEmail: %v", err)
	}
	em.rootCAs = srv.roots

	if err := em.Send(context.Background(), Message{Subject: "No Auth", Body: "ok"}); err != nil {
		t.Fatalf("Send failed (no-auth / drop-on-quit): %v", err)
	}
	srv.mu.Lock()
	defer srv.mu.Unlock()
	if srv.authCount != 0 {
		t.Fatalf("expected 0 AUTH attempts, got %d", srv.authCount)
	}
}

func TestEmailSendTLSModeMismatchDiagnostics(t *testing.T) {
	plainSrv := startTestSMTPServer(t, false, "PLAIN", false, false)
	raw, _ := json.Marshal(emailConfig{
		Host:   plainSrv.host,
		Port:   plainSrv.port,
		From:   "alert@example.com",
		To:     []string{"ops@example.com"},
		UseTLS: true,
	})
	em, err := newEmail(string(raw))
	if err != nil {
		t.Fatalf("newEmail: %v", err)
	}
	em.rootCAs = plainSrv.roots

	err = em.Send(context.Background(), Message{Subject: "mismatch", Body: "x"})
	if err == nil || !strings.Contains(err.Error(), "STARTTLS") {
		t.Fatalf("expected STARTTLS hint when UseTLS=true hits plaintext server, got: %v", err)
	}
}

func TestEmailSendViaHTTPConnectProxy(t *testing.T) {
	srv := startTestSMTPServer(t, false, "PLAIN", false, false)

	// Local HTTP CONNECT proxy verifying Basic auth and tunneling raw TCP.
	proxyLn, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("proxy listen: %v", err)
	}
	defer proxyLn.Close()

	var proxyAuthOK bool
	var mu sync.Mutex
	go func() {
		for {
			clientConn, err := proxyLn.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				r := bufio.NewReader(c)
				req, err := http.ReadRequest(r)
				if err != nil || req.Method != http.MethodConnect {
					return
				}
				if req.Header.Get("Proxy-Authorization") == "Basic "+base64.StdEncoding.EncodeToString([]byte("puser:ppass")) {
					mu.Lock()
					proxyAuthOK = true
					mu.Unlock()
				}
				target, err := net.Dial("tcp", req.Host)
				if err != nil {
					_, _ = io.WriteString(c, "HTTP/1.1 502 Bad Gateway\r\n\r\n")
					return
				}
				defer target.Close()
				_, _ = io.WriteString(c, "HTTP/1.1 200 Connection Established\r\n\r\n")
				var wg sync.WaitGroup
				wg.Add(2)
				go func() { defer wg.Done(); _, _ = io.Copy(target, r) }()
				go func() { defer wg.Done(); _, _ = io.Copy(c, target) }()
				wg.Wait()
			}(clientConn)
		}
	}()

	raw, _ := json.Marshal(emailConfig{
		Host:     srv.host,
		Port:     srv.port,
		Username: "resend",
		Password: "re_secret_key",
		From:     "alert@example.com",
		To:       []string{"ops@example.com"},
		UseTLS:   false,
	})
	em, err := newEmail(string(raw))
	if err != nil {
		t.Fatalf("newEmail: %v", err)
	}
	em.rootCAs = srv.roots
	em.SetProxy("http://puser:ppass@" + proxyLn.Addr().String())

	if err := em.Send(context.Background(), Message{Subject: "Proxy Test", Body: "via http connect"}); err != nil {
		t.Fatalf("Send via HTTP proxy: %v", err)
	}
	mu.Lock()
	ok := proxyAuthOK
	mu.Unlock()
	if !ok {
		t.Fatal("HTTP CONNECT proxy was not used or auth header missing")
	}
}

func TestEmailSendViaSOCKS5Proxy(t *testing.T) {
	srv := startTestSMTPServer(t, true, "PLAIN", false, false)

	proxyLn, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("socks5 listen: %v", err)
	}
	defer proxyLn.Close()

	var socksUsed bool
	var mu sync.Mutex
	go func() {
		for {
			c, err := proxyLn.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				hdr := make([]byte, 2)
				if _, err := io.ReadFull(conn, hdr); err != nil || hdr[0] != 0x05 {
					return
				}
				methods := make([]byte, hdr[1])
				if _, err := io.ReadFull(conn, methods); err != nil {
					return
				}
				_, _ = conn.Write([]byte{0x05, 0x02}) // username/password auth
				authVer := make([]byte, 2)
				if _, err := io.ReadFull(conn, authVer); err != nil {
					return
				}
				u := make([]byte, authVer[1])
				if _, err := io.ReadFull(conn, u); err != nil {
					return
				}
				pLen := make([]byte, 1)
				if _, err := io.ReadFull(conn, pLen); err != nil {
					return
				}
				p := make([]byte, pLen[0])
				if _, err := io.ReadFull(conn, p); err != nil {
					return
				}
				if string(u) != "suser" || string(p) != "spass" {
					_, _ = conn.Write([]byte{0x01, 0x01})
					return
				}
				_, _ = conn.Write([]byte{0x01, 0x00})
				req := make([]byte, 4)
				if _, err := io.ReadFull(conn, req); err != nil || req[1] != 0x01 {
					return
				}
				var dstHost string
				switch req[3] {
				case 0x01:
					ip := make([]byte, 4)
					if _, err := io.ReadFull(conn, ip); err != nil {
						return
					}
					dstHost = net.IP(ip).String()
				case 0x03:
					l := make([]byte, 1)
					if _, err := io.ReadFull(conn, l); err != nil {
						return
					}
					d := make([]byte, l[0])
					if _, err := io.ReadFull(conn, d); err != nil {
						return
					}
					dstHost = string(d)
				default:
					return
				}
				portBuf := make([]byte, 2)
				if _, err := io.ReadFull(conn, portBuf); err != nil {
					return
				}
				dstPort := binary.BigEndian.Uint16(portBuf)
				target, err := net.Dial("tcp", net.JoinHostPort(dstHost, strconv.Itoa(int(dstPort))))
				if err != nil {
					_, _ = conn.Write([]byte{0x05, 0x05, 0x00, 0x01, 0, 0, 0, 0, 0, 0})
					return
				}
				defer target.Close()
				mu.Lock()
				socksUsed = true
				mu.Unlock()
				_, _ = conn.Write([]byte{0x05, 0x00, 0x00, 0x01, 127, 0, 0, 1, 0, 0})
				var wg sync.WaitGroup
				wg.Add(2)
				go func() { defer wg.Done(); _, _ = io.Copy(target, conn) }()
				go func() { defer wg.Done(); _, _ = io.Copy(conn, target) }()
				wg.Wait()
			}(c)
		}
	}()

	raw, _ := json.Marshal(emailConfig{
		Host:     srv.host,
		Port:     srv.port,
		Username: "resend",
		Password: "re_secret_key",
		From:     "alert@example.com",
		To:       []string{"ops@example.com"},
		UseTLS:   true,
	})
	em, err := newEmail(string(raw))
	if err != nil {
		t.Fatalf("newEmail: %v", err)
	}
	em.rootCAs = srv.roots
	em.SetProxy("socks5://suser:spass@" + proxyLn.Addr().String())

	if err := em.Send(context.Background(), Message{Subject: "SOCKS5 Test", Body: "via socks5"}); err != nil {
		t.Fatalf("Send via SOCKS5 proxy: %v", err)
	}
	mu.Lock()
	used := socksUsed
	mu.Unlock()
	if !used {
		t.Fatal("SOCKS5 proxy was not used")
	}
}

func TestEmailConfigValidationPreviewAndMerge(t *testing.T) {
	if _, err := newEmail(`{"host":"smtp.example.com","port":70000,"from":"a@b.com","to":["c@d.com"]}`); err == nil {
		t.Fatal("expected invalid port error")
	}
	if _, err := newEmail(`{"host":"smtp.example.com\r\n","port":465,"from":"a@b.com","to":["c@d.com"]}`); err == nil {
		t.Fatal("expected CRLF host rejection")
	}
	if _, err := newEmail(`{"host":"smtp.example.com","port":465,"from":"not-an-email","to":["c@d.com"]}`); err == nil {
		t.Fatal("expected invalid from rejection")
	}

	existing := `{"host":"smtp.resend.com","port":465,"username":"resend","password":"re_old_password","from":"noreply@example.com","to":["a@example.com"],"use_tls":false}`
	preview, err := ParseEmailConfigPreview(existing)
	if err != nil {
		t.Fatalf("ParseEmailConfigPreview: %v", err)
	}
	if preview.Host != "smtp.resend.com" || preview.Port != 465 || preview.Username != "resend" || !preview.HasPassword || preview.UseTLS {
		t.Fatalf("unexpected preview: %+v", preview)
	}
	previewJSON, _ := json.Marshal(preview)
	if strings.Contains(string(previewJSON), "re_old_password") {
		t.Fatal("preview leaked password")
	}

	// Same host + same username, changing port & use_tls with empty password -> preserves password.
	merged, err := MergeEmailConfig(existing, `{"host":"smtp.resend.com","port":587,"username":"resend","password":"","from":"noreply@example.com","to":["b@example.com"],"use_tls":false}`)
	if err != nil {
		t.Fatalf("MergeEmailConfig same host: %v", err)
	}
	var got emailConfig
	_ = json.Unmarshal([]byte(merged), &got)
	if got.Password != "re_old_password" || got.Port != 587 {
		t.Fatalf("expected preserved password and updated port, got port=%d pw_len=%d", got.Port, len(got.Password))
	}

	// Changing host with empty password -> must NOT copy old password to new host.
	mergedOtherHost, err := MergeEmailConfig(existing, `{"host":"smtp.other.com","port":465,"username":"resend","password":"","from":"noreply@example.com","to":["b@example.com"],"use_tls":true}`)
	if err != nil {
		t.Fatalf("MergeEmailConfig other host: %v", err)
	}
	var gotOther emailConfig
	_ = json.Unmarshal([]byte(mergedOtherHost), &gotOther)
	if gotOther.Password != "" {
		t.Fatal("must not carry old password across host change")
	}
}

func TestEmailIPv6AndQuotedEnvelope(t *testing.T) {
	cfg := emailConfig{
		Host: " [2001:0db8::1] ", Port: 465, UseTLS: true,
		From: `告警 <"sender name"@example.com>`,
		To:   []string{`"receiver name"@example.com`, "ops@example.com"},
	}
	raw, _ := json.Marshal(cfg)
	n, err := newEmail(string(raw))
	if err != nil {
		t.Fatal(err)
	}
	if n.cfg.Host != "2001:db8::1" ||
		n.fromEnvelope != `"sender name"@example.com` || n.toEnvelopes[0] != `"receiver name"@example.com` {
		t.Fatal("invalid IPv6 or envelope normalization")
	}
	for _, subject := range []string{strings.Repeat("重要通知", 120), strings.Repeat("incident", 200)} {
		message := buildEmailBody(n.fromEnvelope, n.fromHeader, n.toHeaders, subject, "one\rtwo\nthree")
		for _, line := range bytes.Split(message, []byte("\r\n")) {
			if len(line) > 998 {
				t.Fatal("generated an overlong SMTP line")
			}
		}
		parsed, err := mail.ReadMessage(bytes.NewReader(message))
		if err != nil {
			t.Fatal(err)
		}
		got, err := (&mime.WordDecoder{}).DecodeHeader(parsed.Header.Get("Subject"))
		if err != nil || got != subject {
			t.Fatal("folded subject failed to round-trip", err)
		}
	}
	if _, err := newEmail(`{"host":"smtp.example.com:465","port":465,"from":"a@example.com","to":["b@example.com"]}`); err == nil {
		t.Fatal("SMTP host accepted an embedded port")
	}
}
