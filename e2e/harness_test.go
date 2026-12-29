// Package e2e runs the app against a real Meadowboard server: it installs
// the app from its manifest, lets the server deliver signed webhooks and
// render UI, and checks what the app did through the public API.
//
// The tests need a server binary and two empty PostgreSQL databases, and
// skip without them. scripts/e2e.sh sets everything up:
//
//	MEADOWBOARD_SERVER_BIN       the meadowboard binary
//	MEADOWBOARD_E2E_CONTROL_URL  database for the server's control plane
//	MEADOWBOARD_E2E_WORKSPACE_URL database for the test workspace
//	MEADOWBOARD_E2E_APP_URL      database for the app, if it keeps state
package e2e

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/meadowboard/sdk-go/oauth"
)

// ownerEmail is the first owner of the test workspace.
const ownerEmail = "owner@example.com"

// Stack is a running Meadowboard server with one workspace, signed in as
// its owner.
type Stack struct {
	// URL is the server's base URL, such as http://127.0.0.1:41234.
	URL string
	// Owner calls the API as the workspace owner, with a session.
	Owner *Session

	tls   *tls.Config    // the certificate that the server trusts
	roots *x509.CertPool // the CA behind it
	logs  *bytes.Buffer
	mail  *mailServer
}

// Start starts the server, or skips the test when the environment doesn't
// provide one.
func Start(t *testing.T, extraEnv ...string) *Stack {
	t.Helper()
	bin := os.Getenv("MEADOWBOARD_SERVER_BIN")
	control := os.Getenv("MEADOWBOARD_E2E_CONTROL_URL")
	workspace := os.Getenv("MEADOWBOARD_E2E_WORKSPACE_URL")
	if bin == "" || control == "" || workspace == "" {
		t.Skip("set MEADOWBOARD_SERVER_BIN, MEADOWBOARD_E2E_CONTROL_URL and MEADOWBOARD_E2E_WORKSPACE_URL, or run scripts/e2e.sh")
	}
	dir := t.TempDir()
	cert, ca, caFile := testCertificate(t, dir)
	roots := x509.NewCertPool()
	roots.AddCert(ca)
	s := &Stack{tls: &tls.Config{Certificates: []tls.Certificate{cert}}, roots: roots, logs: &bytes.Buffer{}}
	mail := startMailServer(t, s.tls)

	port := freePort(t)
	s.URL = "http://127.0.0.1:" + port
	env := append(os.Environ(),
		"MB_LISTEN_ADDR=127.0.0.1:"+port,
		"MB_CONTROL_PLANE_URL="+control,
		"MB_WS_E2E="+workspace,
		"MB_DEFAULT_WORKSPACE=e2e",
		"MB_PUBLIC_URL="+s.URL+"/",
		"MB_SECRET_KEY="+secretKey(),
		"MB_SMTP_URL=smtps://"+mail.addr,
		"MB_MAIL_FROM=Meadowboard <no-reply@example.com>",
		// Apps, the mail server and fakes listen on this host with a
		// certificate from the test CA.
		"MB_TRUSTED_APP_HOSTS=127.0.0.1",
		"MB_MODEL_PROVIDER_ALLOW_HTTP=true",
		"MB_RATE_LIMIT_REQUESTS=0",
		"MB_RATE_LIMIT_MUTATIONS=0",
		"MB_ANONYMOUS_RATE_LIMIT=0",
		"MB_LOG_LEVEL=debug",
		"SSL_CERT_FILE="+caFile,
	)
	env = append(env, extraEnv...)

	create := exec.Command(bin, //nolint:gosec // runs the server binary the environment names
		"workspace", "create", "--slug=e2e", "--name=E2E", "--db=env:MB_WS_E2E", "--owner="+ownerEmail)
	create.Env = env
	if out, err := create.CombinedOutput(); err != nil {
		t.Fatalf("workspace create: %v\n%s", err, out)
	}

	ctx, cancel := context.WithCancel(context.Background())
	serve := exec.CommandContext(ctx, bin, "serve") //nolint:gosec // as above
	serve.Env = env
	serve.Stdout, serve.Stderr = s.logs, s.logs
	serve.Cancel = func() error { return serve.Process.Signal(os.Interrupt) }
	serve.WaitDelay = 10 * time.Second
	if err := serve.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cancel()
		_ = serve.Wait()
		if t.Failed() || os.Getenv("MEADOWBOARD_E2E_LOGS") != "" {
			t.Logf("server log:\n%s", s.logs.String())
		}
	})
	waitFor(t, 30*time.Second, "the server to be ready", func() bool {
		resp, err := http.Get(s.URL + "/readyz")
		if err != nil {
			return false
		}
		_ = resp.Body.Close()
		return resp.StatusCode == http.StatusOK
	})
	s.mail = mail
	s.Owner = s.signIn(t, mail, ownerEmail)
	return s
}

// signIn signs in with an emailed code.
func (s *Stack) signIn(t *testing.T, mail *mailServer, email string) *Session {
	t.Helper()
	anon := &Session{base: s.URL}
	anon.Do(t, "POST", "/v1/auth/email-code", map[string]string{"email": email}, nil, http.StatusAccepted)
	code := mail.code(t, email)
	resp := anon.request(t, "POST", "/v1/auth/email-code/verify", map[string]string{"email": email, "code": code})
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("verify email code: %s %s", resp.Status, body)
	}
	for _, c := range resp.Cookies() {
		if c.Name == "mb_session" {
			return &Session{base: s.URL, cookie: c.Value}
		}
	}
	t.Fatal("verify email code: no mb_session cookie")
	return nil
}

// Expose serves the target (an app's own http address) over https at a
// new address with a certificate the server trusts, and returns that
// address. Apps must be reached over https.
func (s *Stack) Expose(t *testing.T, target string) string {
	t.Helper()
	u, err := url.Parse(target)
	if err != nil {
		t.Fatal(err)
	}
	ln, err := tls.Listen("tcp", "127.0.0.1:0", s.tls)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: httputil.NewSingleHostReverseProxy(u), ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	return "https://" + ln.Addr().String()
}

// ServeTLS serves h over https with a certificate the server trusts.
func (s *Stack) ServeTLS(t *testing.T, h http.Handler) string {
	t.Helper()
	ln, err := tls.Listen("tcp", "127.0.0.1:0", s.tls)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: h, ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	return "https://" + ln.Addr().String()
}

// HTTPClient trusts the addresses that Expose and ServeTLS return.
func (s *Stack) HTTPClient() *http.Client {
	return &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: s.roots}}}
}

// Installation is what installing an app returned.
type Installation struct {
	AppID         string `json:"app_id"`
	WebhookSecret struct {
		Secret string `json:"secret"`
	} `json:"webhook_secret"`
	OAuthClient struct {
		ClientID     string `json:"client_id"`
		ClientSecret string `json:"client_secret"`
	} `json:"oauth_client"`
}

// Install installs the app from its manifest as the owner, granting the
// scopes.
func (s *Stack) Install(t *testing.T, manifestURL string, scopes []string) Installation {
	t.Helper()
	var inst Installation
	s.Owner.Do(t, "POST", "/v1/apps", map[string]any{"manifest_url": manifestURL, "granted_scopes": scopes}, &inst, http.StatusCreated)
	return inst
}

// Invite adds a person as an admin and signs them in.
func (s *Stack) Invite(t *testing.T, email string) *Session {
	t.Helper()
	s.Owner.Mutate(t, "inviteMember", map[string]any{"invitation_id": newUUID(), "email": email, "role": "admin"})
	return s.signIn(t, s.mail, email)
}

// Agent creates an agent of the owner whose changes need a review, and signs
// it in.
func (s *Stack) Agent(t *testing.T, name string, scopes []string) *Session {
	t.Helper()
	id := newUUID()
	s.Owner.Mutate(t, "createAgent", map[string]any{"agent_id": id, "display_name": name, "autonomy_level": "propose", "granted_scopes": scopes})
	var creds struct {
		ClientID     string `json:"client_id"`
		ClientSecret string `json:"client_secret"`
	}
	s.Owner.Do(t, "POST", "/v1/agents/"+id+"/client-secret", nil, &creds, http.StatusCreated)
	cc, err := oauth.ClientCredentials(s.URL+"/v1", creds.ClientID, creds.ClientSecret, scopes...)
	if err != nil {
		t.Fatal(err)
	}
	tok, err := cc.Token(context.Background())
	if err != nil {
		t.Fatalf("sign the agent in: %v", err)
	}
	return &Session{base: s.URL, token: tok.AccessToken}
}

// Session calls the API with a session cookie or an access token, or
// without credentials.
type Session struct {
	base   string
	cookie string
	token  string
}

func (c *Session) request(t *testing.T, method, path string, body any) *http.Response {
	t.Helper()
	var r io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		r = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, c.base+path, r)
	if err != nil {
		t.Fatal(err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	// Writes with a session cookie must come from the workspace's origin.
	req.Header.Set("Origin", c.base)
	if c.cookie != "" {
		req.Header.Set("Cookie", "mb_session="+c.cookie)
	}
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

// Do sends the request and decodes the answer into out, failing the test
// unless the status is want.
func (c *Session) Do(t *testing.T, method, path string, body, out any, want int) {
	t.Helper()
	if status, raw := c.Try(t, method, path, body, out); status != want {
		t.Fatalf("%s %s: status %d, want %d: %s", method, path, status, want, raw)
	}
}

// Try sends the request and returns the status and the raw answer,
// decoding a 2xx answer into out.
func (c *Session) Try(t *testing.T, method, path string, body, out any) (int, []byte) {
	t.Helper()
	resp := c.request(t, method, path, body)
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	if out != nil && resp.StatusCode/100 == 2 && len(raw) > 0 {
		if err := json.Unmarshal(raw, out); err != nil {
			t.Fatalf("%s %s: decode %s: %v", method, path, raw, err)
		}
	}
	return resp.StatusCode, raw
}

// Mutate submits a mutation and returns its result. It fails the test
// unless the mutation was applied.
func (c *Session) Mutate(t *testing.T, name string, args any) map[string]any {
	t.Helper()
	var res map[string]any
	c.Do(t, "POST", "/v1/mutations", map[string]any{
		"client_mutation_id": newUUID(),
		"name":               name,
		"version":            1,
		"args":               args,
	}, &res, http.StatusOK)
	if res["status"] != "applied" {
		t.Fatalf("mutation %s: %v", name, res)
	}
	return res
}

// waitFor polls cond until it holds or the timeout passes.
func waitFor(t *testing.T, timeout time.Duration, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out after %s waiting for %s", timeout, what)
		}
		time.Sleep(250 * time.Millisecond)
	}
}

func freePort(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()
	_, port, _ := net.SplitHostPort(ln.Addr().String())
	return port
}

func secretKey() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

// newUUID returns a UUIDv7, as the API wants for new ids.
func newUUID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	var ms [8]byte
	binary.BigEndian.PutUint64(ms[:], uint64(time.Now().UnixMilli()))
	copy(b[:6], ms[2:])
	b[6] = b[6]&0x0f | 0x70
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
}

// testCertificate makes a CA and a certificate for 127.0.0.1 and
// localhost signed by it, and writes the CA to a file for SSL_CERT_FILE.
func testCertificate(t *testing.T, dir string) (tls.Certificate, *x509.Certificate, string) {
	t.Helper()
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	caTmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "Meadowboard e2e CA"},
		NotBefore: now.Add(-time.Hour), NotAfter: now.Add(24 * time.Hour),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTmpl, caTmpl, &caKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	ca, _ := x509.ParseCertificate(caDER)
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	leafTmpl := &x509.Certificate{
		SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: "127.0.0.1"},
		NotBefore: now.Add(-time.Hour), NotAfter: now.Add(24 * time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		IPAddresses: []net.IP{net.IPv4(127, 0, 0, 1)}, DNSNames: []string{"localhost"},
	}
	leafDER, err := x509.CreateCertificate(rand.Reader, leafTmpl, ca, &key.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	caFile := filepath.Join(dir, "ca.pem")
	if err := os.WriteFile(caFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER}), 0o600); err != nil {
		t.Fatal(err)
	}
	return tls.Certificate{Certificate: [][]byte{leafDER}, PrivateKey: key}, ca, caFile
}

// mailServer is an SMTP server with implicit TLS that keeps the sign-in
// codes it receives.
type mailServer struct {
	addr string
	mu   sync.Mutex
	got  map[string]string // recipient -> last code
}

var codePattern = regexp.MustCompile(`sign-in code: ([A-Za-z0-9-]+)`)

func startMailServer(t *testing.T, cfg *tls.Config) *mailServer {
	t.Helper()
	ln, err := tls.Listen("tcp", "127.0.0.1:0", cfg)
	if err != nil {
		t.Fatal(err)
	}
	m := &mailServer{addr: ln.Addr().String(), got: map[string]string{}}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go m.serve(conn)
		}
	}()
	return m
}

func (m *mailServer) serve(conn net.Conn) {
	defer func() { _ = conn.Close() }()
	_ = conn.SetDeadline(time.Now().Add(30 * time.Second))
	r := bufio.NewReader(conn)
	reply := func(s string) { _, _ = io.WriteString(conn, s+"\r\n") }
	reply("220 e2e ESMTP")
	var rcpt []string
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return
		}
		cmd := strings.ToUpper(strings.TrimSpace(line))
		switch {
		case strings.HasPrefix(cmd, "EHLO"), strings.HasPrefix(cmd, "HELO"):
			reply("250 e2e")
		case strings.HasPrefix(cmd, "RCPT TO:"):
			addr := strings.Trim(strings.TrimSpace(line[len("RCPT TO:"):]), "<>")
			rcpt = append(rcpt, strings.ToLower(addr))
			reply("250 ok")
		case cmd == "DATA":
			reply("354 go ahead")
			var body strings.Builder
			for {
				l, err := r.ReadString('\n')
				if err != nil {
					return
				}
				if l == ".\r\n" {
					break
				}
				body.WriteString(l)
			}
			if mm := codePattern.FindStringSubmatch(body.String()); mm != nil {
				m.mu.Lock()
				for _, to := range rcpt {
					m.got[to] = mm[1]
				}
				m.mu.Unlock()
			}
			rcpt = nil
			reply("250 queued")
		case cmd == "QUIT":
			reply("221 bye")
			return
		default:
			reply("250 ok")
		}
	}
}

func (m *mailServer) code(t *testing.T, to string) string {
	t.Helper()
	var code string
	waitFor(t, 15*time.Second, "the sign-in email", func() bool {
		m.mu.Lock()
		defer m.mu.Unlock()
		code = m.got[strings.ToLower(to)]
		return code != ""
	})
	return code
}
