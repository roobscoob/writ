package server

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/roobscoob/writ/internal/api"
	"github.com/roobscoob/writ/internal/grantcert"
	"github.com/roobscoob/writ/internal/store"
	"golang.org/x/crypto/ssh"
)

type env struct {
	t        *testing.T
	st       *store.Store
	url      string
	ca       ssh.Signer
	approver string // bearer token
}

func setup(t *testing.T) *env { return setupWith(t, nil) }

// setupWith is setup with a notifier (nil for the log).
func setupWith(t *testing.T, notifier Notifier) *env {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "writ.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	hostKey := authorized(p384(t).PublicKey())
	if err := st.PutMachine(ctx, store.Machine{Name: "box", Address: "box.example", Port: 2222, HostKey: hostKey}); err != nil {
		t.Fatal(err)
	}
	if err := st.PutMachine(ctx, store.Machine{Name: "other", Address: "other.example", Port: 2222}); err != nil {
		t.Fatal(err)
	}
	srv := New(st, Options{Logger: slog.New(slog.NewTextHandler(io.Discard, nil)), Notifier: notifier})
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)

	e := &env{t: t, st: st, url: ts.URL, ca: p384(t)}
	code, err := st.CreatePairingCode(ctx, "phone", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	var pr api.PairResponse
	e.do("POST", "/api/pair", "", api.PairRequest{Code: code, CAKey: authorized(e.ca.PublicKey())}, http.StatusOK, &pr)
	e.approver = pr.Token
	return e
}

func p384(t *testing.T) ssh.Signer {
	t.Helper()
	k, err := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	s, err := ssh.NewSignerFromKey(k)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func authorized(k ssh.PublicKey) string {
	return strings.TrimSpace(string(ssh.MarshalAuthorizedKey(k)))
}

func (e *env) do(method, path, token string, body any, wantCode int, out any) {
	e.t.Helper()
	data, _ := json.Marshal(body)
	req, _ := http.NewRequest(method, e.url+path, bytes.NewReader(data))
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer resp.Body.Close()
	respBody, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != wantCode {
		e.t.Fatalf("%s %s: got %d, want %d: %s", method, path, resp.StatusCode, wantCode, respBody)
	}
	if out != nil {
		if err := json.Unmarshal(respBody, out); err != nil {
			e.t.Fatal(err)
		}
	}
}

type bearer struct{ token string }

func (b bearer) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+b.token)
	return http.DefaultTransport.RoundTrip(r)
}

// agent adds an agent and connects to the MCP endpoint as it.
func (e *env) agent(name string) *mcp.ClientSession {
	e.t.Helper()
	_, token, err := e.st.CreateAgent(context.Background(), name)
	if err != nil {
		e.t.Fatal(err)
	}
	client := mcp.NewClient(&mcp.Implementation{Name: name, Version: "test"}, nil)
	session, err := client.Connect(context.Background(), &mcp.StreamableClientTransport{
		Endpoint:   e.url + "/mcp",
		HTTPClient: &http.Client{Transport: bearer{token}},
	}, nil)
	if err != nil {
		e.t.Fatal(err)
	}
	e.t.Cleanup(func() { session.Close() })
	return session
}

// call calls a tool and returns its text and whether it was an error.
func call(t *testing.T, s *mcp.ClientSession, tool string, args map[string]any) (string, bool) {
	t.Helper()
	res, err := s.CallTool(context.Background(), &mcp.CallToolParams{Name: tool, Arguments: args})
	if err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			b.WriteString(tc.Text)
		}
	}
	return b.String(), res.IsError
}

var requestID = regexp.MustCompile(`Request ([a-z2-7]{12}) `)

// request asks for access to box for an hour and returns the grant ID.
func (e *env) request(s *mcp.ClientSession) string {
	e.t.Helper()
	out, isErr := call(e.t, s, "request_ssh_access", map[string]any{
		"name":         "Read the logs",
		"reason":       "To see why the service crashed.",
		"public_key":   authorized(p384(e.t).PublicKey()),
		"machines":     []string{"box"},
		"duration":     "1h",
		"wait_seconds": 1,
	})
	if isErr || !strings.Contains(out, "waiting for approval") {
		e.t.Fatalf("request: %s", out)
	}
	return requestID.FindStringSubmatch(out)[1]
}

// sign builds the certificate an approver would for grant id, letting
// mutate change the terms first.
func (e *env) sign(ca ssh.Signer, id string, mutate func(*grantcert.Terms)) string {
	e.t.Helper()
	var g api.Grant
	e.do("GET", "/api/grants/"+id, e.approver, nil, http.StatusOK, &g)
	key, _, _, _, err := ssh.ParseAuthorizedKey([]byte(g.PublicKey))
	if err != nil {
		e.t.Fatal(err)
	}
	terms := grantcert.Terms{
		GrantID:     g.ID,
		Serial:      uint64(g.Serial),
		Machines:    g.RequestedMachines,
		ValidAfter:  time.Now().Add(-grantcert.Backdate),
		ValidBefore: g.RequestedExpiresAt,
	}
	if mutate != nil {
		mutate(&terms)
	}
	cert := grantcert.New(key, terms)
	if err := grantcert.Sign(cert, ca); err != nil {
		e.t.Fatal(err)
	}
	return grantcert.Format(cert)
}

func TestApproveWhileWaiting(t *testing.T) {
	e := setup(t)
	agent := e.agent("claude")
	id := e.request(agent)

	var open []api.Grant
	e.do("GET", "/api/grants", e.approver, nil, http.StatusOK, &open)
	if len(open) != 1 || open[0].ID != id || open[0].State != "pending" || open[0].Agent != "claude" {
		t.Fatalf("open grants = %+v", open)
	}

	cert := e.sign(e.ca, id, nil)
	go func() {
		time.Sleep(200 * time.Millisecond)
		e.do("POST", "/api/grants/"+id+"/approve", e.approver, api.ApproveRequest{Certificate: cert}, http.StatusOK, nil)
	}()
	start := time.Now()
	out, isErr := call(t, agent, "check_ssh_request", map[string]any{"id": id, "wait_seconds": 10})
	if isErr {
		t.Fatal(out)
	}
	if time.Since(start) > 5*time.Second {
		t.Error("the wait didn't end at the approval")
	}
	for _, want := range []string{"approved by phone", cert, "[box.example]:2222 ecdsa-sha2-nistp384 ", "-p 2222 agent@box.example"} {
		if !strings.Contains(out, want) {
			t.Errorf("approval report lacks %q:\n%s", want, out)
		}
	}
}

func TestApproveRefusesBadCertificates(t *testing.T) {
	e := setup(t)
	agent := e.agent("claude")
	id := e.request(agent)

	cases := map[string]string{
		"other CA":        e.sign(p384(t), id, nil),
		"wrong serial":    e.sign(e.ca, id, func(t *grantcert.Terms) { t.Serial++ }),
		"wrong grant":     e.sign(e.ca, id, func(t *grantcert.Terms) { t.GrantID = "aaaaaaaaaaaa" }),
		"unknown machine": e.sign(e.ca, id, func(t *grantcert.Terms) { t.Machines = []string{"nope"} }),
		"too long": e.sign(e.ca, id, func(t *grantcert.Terms) {
			t.ValidBefore = time.Now().Add(MaxApprovedDuration + time.Hour)
		}),
	}
	for name, cert := range cases {
		t.Run(name, func(t *testing.T) {
			e.do("POST", "/api/grants/"+id+"/approve", e.approver, api.ApproveRequest{Certificate: cert}, http.StatusBadRequest, nil)
		})
	}

	// Narrowing is the approver's call, and the agent hears about it.
	e.do("POST", "/api/grants/"+id+"/approve", e.approver, api.ApproveRequest{
		Certificate: e.sign(e.ca, id, func(t *grantcert.Terms) { t.ValidBefore = time.Now().Add(10 * time.Minute) }),
	}, http.StatusOK, nil)
	out, _ := call(t, agent, "check_ssh_request", map[string]any{"id": id})
	if !strings.Contains(out, "the approver changed that") {
		t.Errorf("no note of the change:\n%s", out)
	}
	// And a decided grant can't be decided again.
	e.do("POST", "/api/grants/"+id+"/deny", e.approver, api.DenyRequest{Reason: "no"}, http.StatusConflict, nil)
}

func TestDenyAndRevoke(t *testing.T) {
	e := setup(t)
	agent := e.agent("claude")

	denied := e.request(agent)
	e.do("POST", "/api/grants/"+denied+"/deny", e.approver, api.DenyRequest{Reason: "only box's journal, not a shell"}, http.StatusOK, nil)
	out, _ := call(t, agent, "check_ssh_request", map[string]any{"id": denied})
	if !strings.Contains(out, "denied by phone") || !strings.Contains(out, "only box's journal") {
		t.Errorf("denial report:\n%s", out)
	}

	revoked := e.request(agent)
	e.do("POST", "/api/grants/"+revoked+"/approve", e.approver, api.ApproveRequest{Certificate: e.sign(e.ca, revoked, nil)}, http.StatusOK, nil)
	e.do("POST", "/api/grants/"+revoked+"/revoke", e.approver, api.RevokeRequest{Reason: "done"}, http.StatusOK, nil)
	out, _ = call(t, agent, "check_ssh_request", map[string]any{"id": revoked})
	if !strings.Contains(out, "revoked by phone") {
		t.Errorf("revocation report:\n%s", out)
	}
}

func TestRequestValidation(t *testing.T) {
	e := setup(t)
	agent := e.agent("claude")
	_, edPriv, _ := ed25519.GenerateKey(rand.Reader)
	ed, _ := ssh.NewSignerFromKey(edPriv)

	base := func() map[string]any {
		return map[string]any{
			"name": "x", "reason": "y", "public_key": authorized(p384(t).PublicKey()),
			"machines": []string{"box"}, "duration": "1h", "wait_seconds": 1,
		}
	}
	cases := map[string]func(map[string]any){
		"ed25519 key":     func(a map[string]any) { a["public_key"] = authorized(ed.PublicKey()) },
		"unknown machine": func(a map[string]any) { a["machines"] = []string{"nope"} },
		"star and more":   func(a map[string]any) { a["machines"] = []string{"*", "box"} },
		"too long":        func(a map[string]any) { a["duration"] = "1000h" },
		"no expiry":       func(a map[string]any) { delete(a, "duration") },
		"two-line name":   func(a map[string]any) { a["name"] = "a\nb" },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			args := base()
			mutate(args)
			if out, isErr := call(t, agent, "request_ssh_access", args); !isErr {
				t.Errorf("accepted: %s", out)
			}
		})
	}
}

func TestAgentsAreSeparate(t *testing.T) {
	e := setup(t)
	id := e.request(e.agent("claude"))
	if out, isErr := call(t, e.agent("intruder"), "check_ssh_request", map[string]any{"id": id}); !isErr {
		t.Errorf("another agent saw the grant: %s", out)
	}
}

func TestPendingLimit(t *testing.T) {
	e := setup(t)
	agent := e.agent("claude")
	for range 3 {
		e.request(agent)
	}
	out, isErr := call(t, agent, "request_ssh_access", map[string]any{
		"name": "x", "reason": "y", "public_key": authorized(p384(t).PublicKey()),
		"machines": []string{"box"}, "duration": "1h", "wait_seconds": 1,
	})
	if !isErr || !strings.Contains(out, "already have 3") {
		t.Errorf("fourth request: %s", out)
	}
}

func TestAuth(t *testing.T) {
	e := setup(t)
	e.do("POST", "/mcp", "", map[string]any{}, http.StatusUnauthorized, nil)
	e.do("POST", "/mcp", "writ_agent_bogus", map[string]any{}, http.StatusUnauthorized, nil)
	e.do("GET", "/api/grants", "", nil, http.StatusUnauthorized, nil)
	e.do("GET", "/api/grants", "writ_approver_bogus", nil, http.StatusUnauthorized, nil)
	// A pairing code works once.
	code, _ := e.st.CreatePairingCode(context.Background(), "laptop", time.Minute)
	req := api.PairRequest{Code: code, CAKey: authorized(p384(t).PublicKey())}
	e.do("POST", "/api/pair", "", req, http.StatusOK, nil)
	e.do("POST", "/api/pair", "", req, http.StatusForbidden, nil)
}
