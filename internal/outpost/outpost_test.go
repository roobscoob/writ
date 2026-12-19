//go:build !windows

package outpost_test

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http/httptest"
	"os"
	"os/user"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/roobscoob/writ/internal/grantcert"
	"github.com/roobscoob/writ/internal/outpost"
	"github.com/roobscoob/writ/internal/server"
	"github.com/roobscoob/writ/internal/store"
	"golang.org/x/crypto/ssh"
)

type env struct {
	t        *testing.T
	st       *store.Store
	ca       ssh.Signer
	approver int64
	agent    int64
	addr     string
	hostKey  ssh.PublicKey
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

// setup runs a writ server and an outpost for machine "box" that runs
// commands as the current user.
func setup(t *testing.T) *env {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "writ.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	quiet := slog.New(slog.NewTextHandler(io.Discard, nil))
	ts := httptest.NewServer(server.New(st, server.Options{Logger: quiet}).Handler())
	t.Cleanup(ts.Close)

	for _, m := range []string{"box", "other"} {
		if err := st.PutMachine(ctx, store.Machine{Name: m, Address: "127.0.0.1", Port: 2222}); err != nil {
			t.Fatal(err)
		}
	}
	token, err := st.NewOutpostToken(ctx, "box")
	if err != nil {
		t.Fatal(err)
	}
	ca := p384(t)
	code, _ := st.CreatePairingCode(ctx, "phone", time.Minute)
	approver, _, err := st.Pair(ctx, code, authorized(ca.PublicKey()), "")
	if err != nil {
		t.Fatal(err)
	}
	agent, _, err := st.CreateAgent(ctx, "claude")
	if err != nil {
		t.Fatal(err)
	}

	me, err := user.Current()
	if err != nil {
		t.Fatal(err)
	}
	cfgData, _ := json.Marshal(map[string]any{
		"machine":       "box",
		"server":        ts.URL,
		"token":         token,
		"listen":        "127.0.0.1:0",
		"address":       "127.0.0.1",
		"host_key_file": filepath.Join(dir, "host_key"),
		"trusted_cas":   []string{authorized(ca.PublicKey())},
		"user":          me.Username,
		"shell":         []string{"/bin/sh", "-c"},
	})
	cfgPath := filepath.Join(dir, "outpost.json")
	os.WriteFile(cfgPath, cfgData, 0o600)
	cfg, err := outpost.LoadConfig(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	o, err := outpost.New(cfg, quiet)
	if err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go o.Serve(ctx, ln)
	return &env{t: t, st: st, ca: ca, approver: approver.ID, agent: agent.ID, addr: ln.Addr().String(), hostKey: o.HostKey()}
}

// grant makes an approved grant for machines, signed by ca, and returns the
// agent's certificate signer and the grant ID.
func (e *env) grant(ca ssh.Signer, machines ...string) (ssh.Signer, string) {
	e.t.Helper()
	ctx := context.Background()
	key := p384(e.t)
	g, err := e.st.CreateGrant(ctx, store.NewGrant{
		AgentID: e.agent, Name: "test", Reason: "test", PublicKey: authorized(key.PublicKey()),
		Machines: machines, ExpiresAt: time.Now().Add(time.Hour),
	})
	if err != nil {
		e.t.Fatal(err)
	}
	terms := grantcert.Terms{
		GrantID: g.ID, Serial: uint64(g.Serial), Machines: machines,
		ValidAfter: time.Now().Add(-grantcert.Backdate), ValidBefore: g.RequestedExpiresAt,
	}
	cert := grantcert.New(key.PublicKey(), terms)
	if err := grantcert.Sign(cert, ca); err != nil {
		e.t.Fatal(err)
	}
	err = e.st.ApproveGrant(ctx, g.ID, store.Approval{
		ApproverID: e.approver, Certificate: grantcert.Format(cert), Machines: machines,
		ValidAfter: terms.ValidAfter, ExpiresAt: terms.ValidBefore,
	})
	if err != nil {
		e.t.Fatal(err)
	}
	signer, err := ssh.NewCertSigner(cert, key)
	if err != nil {
		e.t.Fatal(err)
	}
	return signer, g.ID
}

func (e *env) dial(signer ssh.Signer) (*ssh.Client, error) {
	return ssh.Dial("tcp", e.addr, &ssh.ClientConfig{
		User:            "agent",
		Auth:            []ssh.AuthMethod{ssh.PublicKeys(signer)},
		HostKeyCallback: ssh.FixedHostKey(e.hostKey),
		Timeout:         5 * time.Second,
	})
}

type result struct {
	stdout, stderr string
	exit           int
}

func (e *env) run(c *ssh.Client, command, stdin string) result {
	e.t.Helper()
	sess, err := c.NewSession()
	if err != nil {
		e.t.Fatal(err)
	}
	defer sess.Close()
	var out, errOut bytes.Buffer
	sess.Stdin, sess.Stdout, sess.Stderr = strings.NewReader(stdin), &out, &errOut
	err = sess.Run(command)
	r := result{stdout: out.String(), stderr: errOut.String()}
	var exitErr *ssh.ExitError
	if errors.As(err, &exitErr) {
		r.exit = exitErr.ExitStatus()
	} else if err != nil {
		e.t.Fatalf("run %q: %v", command, err)
	}
	return r
}

// session waits for the grant's only session to have ended, and returns it
// with its events.
func (e *env) session(grantID string) (store.Session, []store.Event) {
	e.t.Helper()
	ctx := context.Background()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		sessions, err := e.st.ListSessions(ctx, grantID)
		if err != nil {
			e.t.Fatal(err)
		}
		if len(sessions) == 1 && !sessions[0].EndedAt.IsZero() {
			events, err := e.st.Events(ctx, sessions[0].ID, 0, 1000)
			if err != nil {
				e.t.Fatal(err)
			}
			return sessions[0], events
		}
		time.Sleep(50 * time.Millisecond)
	}
	e.t.Fatalf("no ended session for %s", grantID)
	return store.Session{}, nil
}

func collect(events []store.Event, kind string) string {
	var b strings.Builder
	for _, ev := range events {
		if ev.Kind == kind {
			b.Write(ev.Data)
		}
	}
	return b.String()
}

func TestOutpost(t *testing.T) {
	e := setup(t)

	t.Run("runs and records", func(t *testing.T) {
		signer, id := e.grant(e.ca, "box")
		c, err := e.dial(signer)
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		r := e.run(c, `cat; echo; echo "user=$WRIT_GRANT"; echo oops >&2; exit 3`, "piped in")
		if r.stdout != "piped in\nuser="+id+"\n" || r.stderr != "oops\n" || r.exit != 3 {
			t.Errorf("got %+v", r)
		}
		sess, events := e.session(id)
		if sess.Command == "" || sess.ExitStatus == nil || *sess.ExitStatus != 3 || sess.Machine != "box" {
			t.Errorf("session = %+v", sess)
		}
		if collect(events, "stdin") != "piped in" || collect(events, "stdout") != r.stdout || collect(events, "stderr") != "oops\n" {
			t.Errorf("events don't match: %+v", events)
		}
	})

	t.Run("no pty, shell or sftp", func(t *testing.T) {
		signer, _ := e.grant(e.ca, "*")
		c, err := e.dial(signer)
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()

		sess, _ := c.NewSession()
		if err := sess.RequestPty("xterm", 24, 80, ssh.TerminalModes{}); err == nil {
			t.Error("pty granted")
		}
		sess.Close()

		sess, _ = c.NewSession()
		var errOut bytes.Buffer
		sess.Stderr = &errOut
		sess.Shell()
		sess.Wait()
		if !strings.Contains(errOut.String(), "interactive shells aren't allowed") {
			t.Errorf("shell: %q", errOut.String())
		}
		sess.Close()

		sess, _ = c.NewSession()
		if err := sess.RequestSubsystem("sftp"); err == nil {
			t.Error("sftp granted")
		}
		sess.Close()

		if _, err := c.Dial("tcp", "127.0.0.1:22"); err == nil {
			t.Error("port forwarding allowed")
		}
	})

	t.Run("refuses other CAs and machines", func(t *testing.T) {
		signer, _ := e.grant(p384(t), "box")
		if c, err := e.dial(signer); err == nil {
			c.Close()
			t.Error("untrusted CA let in")
		}
		signer, _ = e.grant(e.ca, "other")
		if c, err := e.dial(signer); err == nil {
			c.Close()
			t.Error("certificate for another machine let in")
		}
	})

	t.Run("revocation kills and refuses", func(t *testing.T) {
		signer, id := e.grant(e.ca, "box")
		c, err := e.dial(signer)
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		go func() {
			time.Sleep(500 * time.Millisecond)
			e.st.RevokeGrant(context.Background(), id, e.approver, "enough")
		}()
		start := time.Now()
		r := e.run(c, "while true; do echo tick; sleep 0.1; done", "")
		if time.Since(start) > 5*time.Second || !strings.Contains(r.stderr, "killed: grant revoked") {
			t.Errorf("after %s: %+v", time.Since(start), r.stderr)
		}
		sess, events := e.session(id)
		if sess.EndReason != "grant revoked" || !strings.Contains(collect(events, "note"), "killed") {
			t.Errorf("session = %+v", sess)
		}
		// The connection's still up, but new sessions are refused.
		r = e.run(c, "echo hi", "")
		if r.exit != 255 || !strings.Contains(r.stderr, "revoked") {
			t.Errorf("after revocation: %+v", r)
		}
	})
}
