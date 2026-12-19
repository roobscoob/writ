package server

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/coder/websocket"
	"github.com/roobscoob/writ/internal/store"
)

type relayEnv struct {
	t        *testing.T
	st       *store.Store
	srv      *Server
	url      string // ws:// of the public side
	http     string // http:// of the public side
	agent    int64
	token    string // the agent's bearer token
	approver int64
}

// relaySetup runs the public side of a server whose machine "box" is an
// echo server standing in for an outpost.
func relaySetup(t *testing.T) *relayEnv {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "writ.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })

	echo, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { echo.Close() })
	go func() {
		for {
			c, err := echo.Accept()
			if err != nil {
				return
			}
			go func() { io.Copy(c, c); c.Close() }()
		}
	}()

	for _, m := range []string{"box", "other"} {
		// The registered address is unreachable: the relay must dial what
		// the outpost reported.
		if err := st.PutMachine(ctx, store.Machine{Name: m, Address: "box.invalid", Port: 2222}); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.OutpostHello(ctx, "box", "box.invalid", 2222, "ssh-rsa AAAA", echo.Addr().String()); err != nil {
		t.Fatal(err)
	}
	agent, token, err := st.CreateAgent(ctx, "claude")
	if err != nil {
		t.Fatal(err)
	}
	code, _ := st.CreatePairingCode(ctx, "phone", time.Minute)
	approver, _, err := st.Pair(ctx, code, "ssh-rsa AAAA", "")
	if err != nil {
		t.Fatal(err)
	}

	srv := New(st, Options{
		Logger:    slog.New(slog.NewTextHandler(io.Discard, nil)),
		PublicURL: "https://writ.example",
	})
	ts := httptest.NewServer(srv.PublicHandler())
	t.Cleanup(ts.Close)
	return &relayEnv{t: t, st: st, srv: srv, url: "ws" + strings.TrimPrefix(ts.URL, "http"), http: ts.URL,
		agent: agent.ID, token: token, approver: approver.ID}
}

// grant makes a grant for machines, approved unless pending is set.
func (e *relayEnv) grant(pending bool, machines ...string) string {
	e.t.Helper()
	ctx := context.Background()
	g, err := e.st.CreateGrant(ctx, store.NewGrant{
		AgentID: e.agent, Name: "x", Reason: "y", PublicKey: "ssh-rsa AAAA",
		Machines: machines, ExpiresAt: time.Now().Add(time.Hour),
	})
	if err != nil {
		e.t.Fatal(err)
	}
	if !pending {
		err := e.st.ApproveGrant(ctx, g.ID, store.Approval{
			ApproverID: e.approver, Certificate: "cert", Machines: machines,
			ValidAfter: time.Now().Add(-time.Minute), ExpiresAt: time.Now().Add(time.Hour),
		})
		if err != nil {
			e.t.Fatal(err)
		}
	}
	return g.ID
}

func (e *relayEnv) ticket(grantID string) string {
	e.t.Helper()
	tk, err := e.srv.relayTicket(grantID)
	if err != nil {
		e.t.Fatal(err)
	}
	return tk
}

// dial opens the relay to machine with ticket; status is the HTTP status if
// it was refused.
func (e *relayEnv) dial(machine, ticket string) (*websocket.Conn, int) {
	e.t.Helper()
	h := http.Header{}
	if ticket != "" {
		h.Set("Authorization", "Bearer "+ticket)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, resp, err := websocket.Dial(ctx, e.url+"/ssh/"+machine, &websocket.DialOptions{HTTPHeader: h})
	if err != nil {
		if resp == nil {
			e.t.Fatal(err)
		}
		return nil, resp.StatusCode
	}
	return c, 0
}

func TestRelayRefuses(t *testing.T) {
	e := relaySetup(t)
	active := e.grant(false, "box")
	pending := e.grant(true, "box")
	revoked := e.grant(false, "box")
	if err := e.st.RevokeGrant(context.Background(), revoked, e.approver, "done"); err != nil {
		t.Fatal(err)
	}
	forged := e.ticket(active)
	forged = forged[:len(forged)-4] + "aaaa"
	if strings.HasSuffix(e.ticket(active), "aaaa") {
		forged = forged[:len(forged)-4] + "bbbb"
	}
	cases := []struct {
		name, machine, ticket string
		want                  int
	}{
		{"no ticket", "box", "", http.StatusUnauthorized},
		{"forged ticket", "box", forged, http.StatusUnauthorized},
		{"not a ticket", "box", "writ_agent_ABC", http.StatusUnauthorized},
		{"another grant's id", "box", strings.Replace(e.ticket(active), active, pending, 1), http.StatusUnauthorized},
		{"pending grant", "box", e.ticket(pending), http.StatusForbidden},
		{"revoked grant", "box", e.ticket(revoked), http.StatusForbidden},
		{"machine not covered", "other", e.ticket(active), http.StatusForbidden},
		{"unknown machine", "nope", e.ticket(active), http.StatusNotFound},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			conn, status := e.dial(c.machine, c.ticket)
			if conn != nil {
				conn.CloseNow()
				t.Fatalf("relay opened")
			}
			if status != c.want {
				t.Errorf("status %d, want %d", status, c.want)
			}
		})
	}
}

func TestRelayPipesAndClosesOnRevoke(t *testing.T) {
	e := relaySetup(t)
	id := e.grant(false, "box")
	conn, status := e.dial("box", e.ticket(id))
	if conn == nil {
		t.Fatalf("refused: %d", status)
	}
	defer conn.CloseNow()
	nc := websocket.NetConn(context.Background(), conn, websocket.MessageBinary)

	msg := []byte(strings.Repeat("ssh bytes ", 10000)) // spans many frames
	go nc.Write(msg)
	got := make([]byte, len(msg))
	nc.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, err := io.ReadFull(nc, got); err != nil || string(got) != string(msg) {
		t.Fatalf("echo through the relay: %v", err)
	}

	if err := e.st.RevokeGrant(context.Background(), id, e.approver, "enough"); err != nil {
		t.Fatal(err)
	}
	e.srv.hub.notify(id) // as the revoke handler does
	start := time.Now()
	nc.SetReadDeadline(time.Now().Add(5 * time.Second))
	_, err := nc.Read(make([]byte, 10))
	if err == nil || errors.Is(err, context.DeadlineExceeded) || time.Since(start) > 3*time.Second {
		t.Fatalf("relay still open after revocation (err %v after %s)", err, time.Since(start))
	}
}

func TestRelayTicket(t *testing.T) {
	e := relaySetup(t)
	tk := e.ticket("abc234")
	if !strings.HasPrefix(tk, "writ_relay_abc234_") {
		t.Errorf("ticket %q", tk)
	}
	if id, ok := e.srv.checkTicket(tk); !ok || id != "abc234" {
		t.Errorf("checkTicket(%q) = %q, %v", tk, id, ok)
	}
	if _, ok := e.srv.checkTicket(tk + "x"); ok {
		t.Error("altered ticket accepted")
	}
	// The key survives a restart: a new Server on the same store agrees.
	again := New(e.st, Options{Logger: e.srv.log})
	if tk2, _ := again.relayTicket("abc234"); tk2 != tk {
		t.Error("ticket changed across servers")
	}
}

func TestDownloads(t *testing.T) {
	e := relaySetup(t)
	resp, err := http.Get("http" + strings.TrimPrefix(e.url, "ws") + "/dl/writ-proxy.py")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 || !strings.Contains(string(body), `"https://writ.example"`) || strings.Contains(string(body), "{{PUBLIC_URL}}") {
		t.Errorf("writ-proxy.py: %d, templated: %v", resp.StatusCode, strings.Contains(string(body), "writ.example"))
	}
	for _, path := range []string{"/dl/ssh", "/dl/../writ.db", "/api/grants", "/api/outpost/machine"} {
		resp, err := http.Get("http" + strings.TrimPrefix(e.url, "ws") + path)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode == 200 {
			t.Errorf("%s is served publicly", path)
		}
	}
}

// mcpSession connects to an MCP endpoint as the env's agent.
func (e *relayEnv) mcpSession(url string) *mcp.ClientSession {
	e.t.Helper()
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "test"}, nil)
	session, err := client.Connect(context.Background(), &mcp.StreamableClientTransport{
		Endpoint:   url + "/mcp",
		HTTPClient: &http.Client{Transport: bearer{e.token}},
	}, nil)
	if err != nil {
		e.t.Fatal(err)
	}
	e.t.Cleanup(func() { session.Close() })
	return session
}

func TestPublicSessionWorkflow(t *testing.T) {
	e := relaySetup(t)
	ctx := context.Background()
	if err := e.st.SetMachineDescription(ctx, "box", "the test box, which the user calls \"the box\""); err != nil {
		t.Fatal(err)
	}
	tailnet := httptest.NewServer(e.srv.Handler())
	t.Cleanup(tailnet.Close)
	id := e.grant(false, "box")

	// Off the tailnet: the sandbox workflow, the machines with what they are,
	// and one setup block for the relay.
	pub := e.mcpSession(e.http)
	instr := pub.InitializeResult().Instructions
	for _, want := range []string{`- box: the test box, which the user calls "the box"`, "/dl/SHA256SUMS", "sha256sum -c", "/tmp/writ/ssh -F /tmp/writ/config <machine>"} {
		if !strings.Contains(instr, want) {
			t.Errorf("public instructions lack %q:\n%s", want, instr)
		}
	}
	out, _ := call(t, pub, "check_ssh_request", map[string]any{"id": id})
	for _, want := range []string{"cat > /tmp/writ/config <<'WRIT'", "Host box\n", "box ssh-rsa AAAA",
		"ProxyCommand env WRIT_RELAY_TICKET=" + e.ticket(id) + " python3 /tmp/writ/writ-proxy.py %n",
		"/tmp/writ/ssh -F /tmp/writ/config box '<command>'"} {
		if !strings.Contains(out, want) {
			t.Errorf("public report lacks %q:\n%s", want, out)
		}
	}

	// On the tailnet: direct ssh, no relay.
	tn := e.mcpSession(tailnet.URL)
	if instr := tn.InitializeResult().Instructions; strings.Contains(instr, "/tmp/writ") || !strings.Contains(instr, "~/.ssh/writ-") {
		t.Errorf("tailnet instructions:\n%s", instr)
	}
	if out, _ := call(t, tn, "check_ssh_request", map[string]any{"id": id}); strings.Contains(out, "WRIT_RELAY_TICKET") {
		t.Errorf("tailnet report mentions the relay:\n%s", out)
	}
}

func TestChecksums(t *testing.T) {
	e := relaySetup(t)
	get := func(path string) string {
		resp, err := http.Get(e.http + path)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		return string(body)
	}
	proxy := sha256.Sum256([]byte(get("/dl/writ-proxy.py")))
	if want := fmt.Sprintf("%x  writ-proxy.py\n", proxy); get("/dl/SHA256SUMS") != want {
		t.Errorf("SHA256SUMS = %q, want %q", get("/dl/SHA256SUMS"), want)
	}
}
