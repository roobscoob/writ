package outpost

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/roobscoob/writ/internal/api"
	"github.com/roobscoob/writ/internal/grantcert"
	"golang.org/x/crypto/ssh"
)

type Outpost struct {
	cfg     *Config
	log     *slog.Logger
	client  *client
	cas     []ssh.PublicKey
	hostKey ssh.Signer
	ssh     *ssh.ServerConfig
}

func New(cfg *Config, log *slog.Logger) (*Outpost, error) {
	cas, err := cfg.cas()
	if err != nil {
		return nil, err
	}
	hostKey, err := LoadOrCreateHostKey(cfg.HostKeyFile)
	if err != nil {
		return nil, fmt.Errorf("host key: %w", err)
	}
	o := &Outpost{cfg: cfg, log: log, client: newClient(cfg.Server, cfg.Token), cas: cas, hostKey: hostKey}
	o.ssh = &ssh.ServerConfig{
		Config: ssh.Config{
			// Hybrid post-quantum key exchange only, and 256-bit ciphers.
			KeyExchanges: []string{ssh.KeyExchangeMLKEM768X25519},
			Ciphers:      []string{"aes256-gcm@openssh.com", "chacha20-poly1305@openssh.com"},
		},
		// Signature algorithms (certificates map to these): no SHA-1 or
		// SHA-256 RSA, no P-256, no Ed25519.
		PublicKeyAuthAlgorithms: []string{
			ssh.KeyAlgoRSASHA512, ssh.KeyAlgoECDSA384, ssh.KeyAlgoECDSA521,
			ssh.KeyAlgoMLDSA44Ed25519, ssh.KeyAlgoMLDSA65, ssh.KeyAlgoMLDSA87,
		},
		PublicKeyCallback: o.authenticate,
		MaxAuthTries:      3,
		ServerVersion:     "SSH-2.0-writ-outpost",
	}
	o.ssh.AddHostKey(hostKey)
	return o, nil
}

// HostKey is the outpost's public host key.
func (o *Outpost) HostKey() ssh.PublicKey { return o.hostKey.PublicKey() }

func (o *Outpost) Run(ctx context.Context) error {
	ln, err := o.listen(ctx)
	if err != nil {
		return err
	}
	return o.Serve(ctx, ln)
}

// Serve accepts SSH connections on ln until ctx is done.
func (o *Outpost) Serve(ctx context.Context, ln net.Listener) error {
	_, port, _ := net.SplitHostPort(ln.Addr().String())
	portNum, _ := strconv.Atoi(port)
	go o.helloLoop(ctx, portNum, dialable(ln.Addr()))
	go func() {
		<-ctx.Done()
		ln.Close()
	}()
	o.log.Info("listening", "addr", ln.Addr(), "machine", o.cfg.Machine,
		"host_key", ssh.FingerprintSHA256(o.hostKey.PublicKey()))
	for {
		nc, err := ln.Accept()
		if ctx.Err() != nil {
			return nil
		}
		if err != nil {
			o.log.Error("accept", "err", err)
			time.Sleep(time.Second)
			continue
		}
		go o.handleConn(ctx, nc)
	}
}

// listen keeps trying, since the address may be the tailnet's, which comes
// up after the outpost at boot.
func (o *Outpost) listen(ctx context.Context) (net.Listener, error) {
	for {
		ln, err := net.Listen("tcp", o.cfg.Listen)
		if err == nil {
			return ln, nil
		}
		o.log.Warn("can't listen yet", "addr", o.cfg.Listen, "err", err)
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(5 * time.Second):
		}
	}
}

// dialable is the listener's address if the server could dial it, which a
// wildcard (":2222") isn't.
func dialable(a net.Addr) string {
	tcp, ok := a.(*net.TCPAddr)
	if !ok || tcp.IP == nil || tcp.IP.IsUnspecified() {
		return ""
	}
	return tcp.String()
}

// helloLoop tells the server where this outpost is and that it's up.
func (o *Outpost) helloLoop(ctx context.Context, port int, listen string) {
	hello := api.OutpostHello{
		Address:  o.cfg.Address,
		Port:     port,
		Listen:   listen,
		HostKey:  strings.TrimSpace(string(ssh.MarshalAuthorizedKey(o.hostKey.PublicKey()))),
		Starting: true,
	}
	for {
		reqCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
		err := o.client.hello(reqCtx, hello)
		cancel()
		wait := time.Minute
		if err != nil {
			o.log.Warn("hello", "err", err)
			wait = 10 * time.Second
		} else {
			hello.Starting = false
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
	}
}

// authenticate lets in a current writ certificate for this machine, signed
// by a pinned CA, logging in as the agent principal.
func (o *Outpost) authenticate(meta ssh.ConnMetadata, key ssh.PublicKey) (*ssh.Permissions, error) {
	perms, err := o.checkCert(meta.User(), key)
	if err != nil {
		o.log.Warn("auth refused", "client", meta.RemoteAddr(), "user", meta.User(), "err", err)
	}
	return perms, err
}

func (o *Outpost) checkCert(user string, key ssh.PublicKey) (*ssh.Permissions, error) {
	if user != grantcert.Principal {
		return nil, fmt.Errorf("log in as %q", grantcert.Principal)
	}
	cert, ok := key.(*ssh.Certificate)
	if !ok {
		return nil, errors.New("a writ certificate is required")
	}
	terms, err := grantcert.Check(cert, time.Now())
	if err != nil {
		return nil, err
	}
	trusted := false
	for _, ca := range o.cas {
		if grantcert.SameKey(cert.SignatureKey, ca) {
			trusted = true
		}
	}
	if !trusted {
		return nil, fmt.Errorf("certificate signed by untrusted CA %s", ssh.FingerprintSHA256(cert.SignatureKey))
	}
	if !terms.Allows(o.cfg.Machine) {
		return nil, fmt.Errorf("certificate doesn't cover %s", o.cfg.Machine)
	}
	return &ssh.Permissions{Extensions: map[string]string{
		"writ-cert":  grantcert.Format(cert),
		"writ-grant": terms.GrantID,
		"writ-until": strconv.FormatInt(terms.ValidBefore.Unix(), 10),
	}}, nil
}

func (o *Outpost) handleConn(ctx context.Context, nc net.Conn) {
	defer nc.Close()
	nc.SetDeadline(time.Now().Add(30 * time.Second))
	sconn, chans, reqs, err := ssh.NewServerConn(nc, o.ssh)
	if err != nil {
		o.log.Debug("handshake", "client", nc.RemoteAddr(), "err", err)
		return
	}
	defer sconn.Close()
	nc.SetDeadline(time.Time{})

	until, _ := strconv.ParseInt(sconn.Permissions.Extensions["writ-until"], 10, 64)
	expiry := time.Unix(until, 0)
	// The connection ends when the certificate does.
	timer := time.AfterFunc(time.Until(expiry), func() { sconn.Close() })
	defer timer.Stop()

	o.log.Info("connected", "client", sconn.RemoteAddr(), "grant", sconn.Permissions.Extensions["writ-grant"])
	go ssh.DiscardRequests(reqs) // tcpip-forward and the like are refused
	for nch := range chans {
		if nch.ChannelType() != "session" {
			nch.Reject(ssh.Prohibited, "writ allows only session channels")
			continue
		}
		ch, chReqs, err := nch.Accept()
		if err != nil {
			continue
		}
		go o.handleSession(ctx, sconn, ch, chReqs, expiry)
	}
}

func (o *Outpost) handleSession(ctx context.Context, sconn *ssh.ServerConn, ch ssh.Channel, reqs <-chan *ssh.Request, expiry time.Time) {
	started := false
	for req := range reqs {
		switch {
		case req.Type == "exec" && !started:
			var p struct{ Command string }
			if err := ssh.Unmarshal(req.Payload, &p); err != nil {
				req.Reply(false, nil)
				ch.Close()
				return
			}
			req.Reply(true, nil)
			started = true
			go o.runExec(ctx, sconn, ch, p.Command, expiry)
		case req.Type == "shell" && !started:
			req.Reply(true, nil)
			refuse(ch, "writ: interactive shells aren't allowed; run one command per ssh invocation")
			return
		case req.Type == "subsystem" && !started:
			req.Reply(false, nil)
			refuse(ch, "writ: subsystems (sftp, scp) aren't allowed; pipe files through a command")
			return
		default:
			// pty-req, env, x11-req, auth-agent-req, signal, window-change...
			if req.WantReply {
				req.Reply(false, nil)
			}
		}
	}
}

func refuse(ch ssh.Channel, msg string) {
	fmt.Fprintln(ch.Stderr(), msg)
	exitStatus(ch, 255)
	ch.Close()
}

func exitStatus(ch ssh.Channel, code int) {
	ch.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{uint32(code)}))
}

// proc is a command made ready to run as the agent user.
type proc struct {
	cmd     *exec.Cmd
	stdin   io.WriteCloser
	stdout  io.ReadCloser
	stderr  io.ReadCloser
	started func() error // after Start: Windows puts it in a job
	kill    func()       // kill it and everything it started
	cleanup func()
}

func (o *Outpost) runExec(ctx context.Context, sconn *ssh.ServerConn, ch ssh.Channel, command string, expiry time.Time) {
	defer ch.Close()
	log := o.log.With("client", sconn.RemoteAddr(), "grant", sconn.Permissions.Extensions["writ-grant"])

	openCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	id, err := o.client.open(openCtx, api.OpenSession{
		Certificate: sconn.Permissions.Extensions["writ-cert"],
		ClientAddr:  sconn.RemoteAddr().String(),
		Command:     command,
	})
	cancel()
	if err != nil {
		log.Warn("session refused", "err", err)
		refuse(ch, "writ: "+err.Error())
		return
	}
	log = log.With("session", id)
	rec := newRecorder(o.client, id, log)

	p, err := o.newProc(command, []string{"WRIT_GRANT=" + sconn.Permissions.Extensions["writ-grant"], "WRIT_SESSION=" + id})
	if err == nil {
		err = o.start(p)
	}
	if err != nil {
		log.Error("starting command", "err", err)
		rec.note("couldn't start the command: " + err.Error())
		fmt.Fprintln(ch.Stderr(), "writ: couldn't start the command:", err)
		exitStatus(ch, 255)
		rec.close(nil, "couldn't start the command")
		return
	}
	defer p.cleanup()
	log.Info("running", "command", command)

	// Everything is recorded before it's passed on.
	go func() {
		stdin := p.stdin
		defer stdin.Close()
		buf := make([]byte, maxChunk)
		for {
			n, err := ch.Read(buf)
			if n > 0 {
				if rec.add("stdin", buf[:n]) != nil {
					return
				}
				if _, err := stdin.Write(buf[:n]); err != nil {
					return
				}
			}
			if err != nil {
				return
			}
		}
	}()
	var wg sync.WaitGroup
	copyOut := func(r io.Reader, w io.Writer, kind string) {
		defer wg.Done()
		buf := make([]byte, maxChunk)
		recording := true
		for {
			n, err := r.Read(buf)
			if n > 0 && recording {
				if rec.add(kind, buf[:n]) != nil {
					// Nothing can be recorded: the process is being killed;
					// drain without passing anything on.
					recording = false
				} else {
					w.Write(buf[:n])
				}
			}
			if err != nil {
				return
			}
		}
	}
	wg.Add(2)
	go copyOut(p.stdout, ch, "stdout")
	go copyOut(p.stderr, ch.Stderr(), "stderr")

	var reason string
	var reasonMu sync.Mutex
	done := make(chan struct{})
	go func() {
		expired := time.NewTimer(time.Until(expiry))
		defer expired.Stop()
		var why string
		select {
		case <-done:
			return
		case <-rec.stop:
			why = rec.stopReason()
		case <-expired.C:
			why = "certificate expired"
		case <-ctx.Done():
			why = "outpost shutting down"
		}
		reasonMu.Lock()
		reason = why
		reasonMu.Unlock()
		rec.note("writ: killed: " + why)
		fmt.Fprintln(ch.Stderr(), "writ: killed:", why)
		p.kill()
	}()

	wg.Wait()
	err = p.cmd.Wait()
	close(done)
	code := 0
	if p.cmd.ProcessState != nil {
		code = p.cmd.ProcessState.ExitCode()
	}
	if code < 0 {
		code = 255
	}
	if err != nil && p.cmd.ProcessState == nil {
		code = 255
	}
	exitStatus(ch, code)
	reasonMu.Lock()
	why := reason
	reasonMu.Unlock()
	log.Info("finished", "exit", code, "reason", why)
	rec.close(&code, why)
}

// start starts p with pipes for its input and output.
func (o *Outpost) start(p *proc) error {
	var err error
	if p.stdin, err = p.cmd.StdinPipe(); err != nil {
		return err
	}
	if p.stdout, err = p.cmd.StdoutPipe(); err != nil {
		return err
	}
	if p.stderr, err = p.cmd.StderrPipe(); err != nil {
		return err
	}
	if err := p.cmd.Start(); err != nil {
		return err
	}
	if p.started != nil {
		if err := p.started(); err != nil {
			p.kill()
			p.cmd.Wait()
			return err
		}
	}
	return nil
}
