package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/roobscoob/writ/internal/grantcert"
	"github.com/roobscoob/writ/internal/store"
	"golang.org/x/crypto/ssh"
)

const (
	defaultWait = 50 * time.Second
	maxWait     = 10 * time.Minute
	// progressEvery keeps clients that reset their timeout on progress from
	// giving up on a long wait.
	progressEvery = 10 * time.Second
)

func (s *Server) newMCPServer() *mcp.Server {
	m := mcp.NewServer(&mcp.Implementation{Name: "writ", Version: "0.1.0"}, &mcp.ServerOptions{
		Instructions: `writ gives you short-lived SSH access to machines, approved by a human on their phone. ` +
			`Call list_machines to see what exists, then request_ssh_access. ` +
			`Every command you run and all of its output is recorded and shown to the approver.`,
	})
	mcp.AddTool(m, &mcp.Tool{
		Name:        "list_machines",
		Description: "List the machines writ can grant SSH access to.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
	}, s.listMachinesTool)
	mcp.AddTool(m, &mcp.Tool{
		Name: "request_ssh_access",
		Description: `Ask for a short-lived SSH certificate. A human approves or denies it on their phone; ` +
			`they may also shorten the time or drop machines.

First generate a fresh keypair for this request (Ed25519 and P-256 keys are refused):
  ssh-keygen -t rsa -b 4096 -N '' -C writ -f ~/.ssh/writ-<short-name>
and pass the contents of the .pub file as public_key. The private key never leaves your machine.

The call waits up to wait_seconds for a decision. If it comes back pending, call check_ssh_request ` +
			`with the returned id to keep waiting; don't make a second request for the same work.

Once approved you log in as the user "agent". Interactive shells (PTYs), port forwarding, agent ` +
			`forwarding and sftp/scp aren't allowed: run one command per ssh invocation, and move files by piping them through commands. Every command and its full output ` +
			`is recorded and visible to the approver.`,
		Annotations: &mcp.ToolAnnotations{OpenWorldHint: ptr(true)},
	}, s.requestTool)
	mcp.AddTool(m, &mcp.Tool{
		Name: "check_ssh_request",
		Description: `Check on, or keep waiting for, a request made with request_ssh_access. Returns the ` +
			`certificate and connection details once approved, the reason if denied, and whether access has ` +
			`since expired or been revoked.`,
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
	}, s.checkTool)
	return m
}

func ptr[T any](v T) *T { return &v }

func (s *Server) verifyAgent(ctx context.Context, token string, _ *http.Request) (*auth.TokenInfo, error) {
	a, err := s.store.AgentByToken(ctx, token)
	if errors.Is(err, store.ErrNotFound) {
		return nil, auth.ErrInvalidToken
	}
	if err != nil {
		return nil, err
	}
	return &auth.TokenInfo{UserID: a.Name, Extra: map[string]any{"agent_id": a.ID}}, nil
}

func agentFrom(req *mcp.CallToolRequest) (int64, error) {
	if req.Extra == nil || req.Extra.TokenInfo == nil {
		return 0, errors.New("not authenticated")
	}
	id, ok := req.Extra.TokenInfo.Extra["agent_id"].(int64)
	if !ok {
		return 0, errors.New("not authenticated")
	}
	return id, nil
}

// --- list_machines ---

func (s *Server) listMachinesTool(ctx context.Context, req *mcp.CallToolRequest, _ any) (*mcp.CallToolResult, any, error) {
	machines, err := s.store.ListMachines(ctx)
	if err != nil {
		return nil, nil, err
	}
	if len(machines) == 0 {
		return text("No machines are enrolled yet."), nil, nil
	}
	var b strings.Builder
	b.WriteString("Machines (use these names in request_ssh_access, or [\"*\"] for all):\n")
	for _, m := range machines {
		fmt.Fprintf(&b, "- %s (%s)\n", m.Name, m.Address)
	}
	return text(b.String()), nil, nil
}

// --- request_ssh_access ---

type requestInput struct {
	Name        string   `json:"name" jsonschema:"One line saying what the access is for, e.g. 'Find why Plex transcodes fail on kokuzo'."`
	Reason      string   `json:"reason" jsonschema:"Long form: why you need access, what you plan to run, and what you will and won't change. The approver decides from this."`
	PublicKey   string   `json:"public_key" jsonschema:"The OpenSSH public key line of the fresh keypair you generated for this request."`
	Machines    []string `json:"machines" jsonschema:"Machine names from list_machines, or [\"*\"] for every machine. Ask for no more than you need."`
	ExpiresAt   string   `json:"expires_at,omitempty" jsonschema:"When access should end, in RFC 3339 (e.g. 2026-12-19T18:00:00Z). Give this or duration."`
	Duration    string   `json:"duration,omitempty" jsonschema:"How long from now access should last, e.g. '45m' or '3h'. Give this or expires_at."`
	WaitSeconds int      `json:"wait_seconds,omitempty" jsonschema:"How long to wait for a decision before returning pending. Default 50, max 600."`
}

func (s *Server) requestTool(ctx context.Context, req *mcp.CallToolRequest, in requestInput) (*mcp.CallToolResult, any, error) {
	agentID, err := agentFrom(req)
	if err != nil {
		return nil, nil, err
	}
	n, err := s.validateRequest(ctx, agentID, in)
	if err != nil {
		return nil, nil, err
	}
	pending, err := s.store.CountPending(ctx, agentID)
	if err != nil {
		return nil, nil, err
	}
	if pending >= s.opts.MaxPending {
		return nil, nil, fmt.Errorf("you already have %d requests waiting; wait on those with check_ssh_request", pending)
	}
	g, err := s.store.CreateGrant(ctx, n)
	if err != nil {
		return nil, nil, err
	}
	s.opts.Notifier.GrantRequested(ctx, g)
	return s.waitAndReport(ctx, req, g.ID, in.WaitSeconds)
}

func (s *Server) validateRequest(ctx context.Context, agentID int64, in requestInput) (store.NewGrant, error) {
	name := strings.TrimSpace(in.Name)
	if name == "" || strings.ContainsAny(name, "\r\n") || len(name) > 120 {
		return store.NewGrant{}, errors.New("name must be one line of at most 120 characters")
	}
	reason := strings.TrimSpace(in.Reason)
	if reason == "" || len(reason) > 20000 {
		return store.NewGrant{}, errors.New("reason must be given, and under 20000 characters")
	}

	key, _, _, _, err := ssh.ParseAuthorizedKey([]byte(in.PublicKey))
	if err != nil {
		return store.NewGrant{}, fmt.Errorf("public_key: %w", err)
	}
	if _, isCert := key.(*ssh.Certificate); isCert {
		return store.NewGrant{}, errors.New("public_key must be a plain public key, not a certificate")
	}
	if err := grantcert.CheckKey(key); err != nil {
		return store.NewGrant{}, fmt.Errorf("public_key: %w; generate one with ssh-keygen -t rsa -b 4096", err)
	}

	machines, err := grantcert.NormalizeMachines(in.Machines)
	if err != nil {
		return store.NewGrant{}, fmt.Errorf("machines: %w", err)
	}
	if err := s.checkMachinesExist(ctx, machines); err != nil {
		return store.NewGrant{}, fmt.Errorf("%w (see list_machines)", err)
	}

	now := s.now()
	var expires time.Time
	switch {
	case in.ExpiresAt != "" && in.Duration != "":
		return store.NewGrant{}, errors.New("give expires_at or duration, not both")
	case in.ExpiresAt != "":
		expires, err = time.Parse(time.RFC3339, in.ExpiresAt)
		if err != nil {
			return store.NewGrant{}, fmt.Errorf("expires_at: %w", err)
		}
	case in.Duration != "":
		d, err := time.ParseDuration(in.Duration)
		if err != nil {
			return store.NewGrant{}, fmt.Errorf("duration: %w", err)
		}
		expires = now.Add(d)
	default:
		return store.NewGrant{}, errors.New("give expires_at or duration")
	}
	if !expires.After(now.Add(time.Minute)) {
		return store.NewGrant{}, errors.New("access must last at least a minute from now")
	}
	if expires.Sub(now) > s.opts.MaxDuration {
		return store.NewGrant{}, fmt.Errorf("access can last at most %s", s.opts.MaxDuration)
	}

	return store.NewGrant{
		AgentID:   agentID,
		Name:      name,
		Reason:    reason,
		PublicKey: strings.TrimSpace(string(ssh.MarshalAuthorizedKey(key))),
		Machines:  machines,
		ExpiresAt: expires.Truncate(time.Second),
	}, nil
}

// --- check_ssh_request ---

type checkInput struct {
	ID          string `json:"id" jsonschema:"The request id returned by request_ssh_access."`
	WaitSeconds int    `json:"wait_seconds,omitempty" jsonschema:"How long to wait for a decision if still pending. Default 50, max 600; 0 uses the default."`
}

func (s *Server) checkTool(ctx context.Context, req *mcp.CallToolRequest, in checkInput) (*mcp.CallToolResult, any, error) {
	agentID, err := agentFrom(req)
	if err != nil {
		return nil, nil, err
	}
	g, err := s.store.Grant(ctx, in.ID)
	if errors.Is(err, store.ErrNotFound) || (err == nil && g.AgentID != agentID) {
		return nil, nil, fmt.Errorf("no request %q of yours", in.ID)
	}
	if err != nil {
		return nil, nil, err
	}
	return s.waitAndReport(ctx, req, g.ID, in.WaitSeconds)
}

// --- waiting and reporting ---

func (s *Server) waitAndReport(ctx context.Context, req *mcp.CallToolRequest, id string, waitSeconds int) (*mcp.CallToolResult, any, error) {
	wait := defaultWait
	if waitSeconds > 0 {
		wait = min(time.Duration(waitSeconds)*time.Second, maxWait)
	}
	g, err := s.waitForDecision(ctx, req, id, wait)
	if err != nil {
		return nil, nil, err
	}
	report, err := s.report(ctx, g)
	if err != nil {
		return nil, nil, err
	}
	return text(report), nil, nil
}

// waitForDecision returns the grant once it's no longer pending, or as it is
// when wait runs out.
func (s *Server) waitForDecision(ctx context.Context, req *mcp.CallToolRequest, id string, wait time.Duration) (store.Grant, error) {
	start := s.now()
	deadline := time.NewTimer(wait)
	defer deadline.Stop()
	tick := time.NewTicker(progressEvery)
	defer tick.Stop()
	for {
		decided := s.hub.wait(id)
		g, err := s.store.Grant(ctx, id)
		if err != nil || g.State(s.now()) != store.StatePending {
			return g, err
		}
		select {
		case <-decided:
		case <-tick.C:
			if token := req.Params.GetProgressToken(); token != nil {
				waited := s.now().Sub(start)
				req.Session.NotifyProgress(ctx, &mcp.ProgressNotificationParams{
					ProgressToken: token,
					Progress:      waited.Seconds(),
					Total:         wait.Seconds(),
					Message:       "waiting for approval",
				})
			}
		case <-deadline.C:
			return g, nil
		case <-ctx.Done():
			return g, ctx.Err()
		}
	}
}

func (s *Server) report(ctx context.Context, g store.Grant) (string, error) {
	now := s.now()
	var b strings.Builder
	switch g.State(now) {
	case store.StatePending:
		fmt.Fprintf(&b, "Request %s (%q) is waiting for approval; it was sent %s ago.\n", g.ID, g.Name, now.Sub(g.CreatedAt).Round(time.Second))
		fmt.Fprintf(&b, "Call check_ssh_request with id %q to keep waiting. Don't make a new request for the same work.\n", g.ID)
	case store.StateLapsed:
		fmt.Fprintf(&b, "Request %s lapsed unanswered at %s. If you still need access, check with the user before asking again.\n",
			g.ID, g.RequestedExpiresAt.Format(time.RFC3339))
	case store.StateDenied:
		fmt.Fprintf(&b, "Request %s was denied by %s.\n", g.ID, g.ApproverName)
		if g.DenyReason != "" {
			fmt.Fprintf(&b, "Reason: %s\n", g.DenyReason)
		}
		b.WriteString("Don't ask again for the same thing. If the reason says what would be acceptable, you may make that narrower request; otherwise check with the user.\n")
	case store.StateRevoked:
		fmt.Fprintf(&b, "Access under %s was revoked by %s at %s.\n", g.ID, g.RevokedByName, g.RevokedAt.Format(time.RFC3339))
		if g.RevokeReason != "" {
			fmt.Fprintf(&b, "Reason: %s\n", g.RevokeReason)
		}
		b.WriteString("Stop using this certificate.\n")
	case store.StateExpired:
		fmt.Fprintf(&b, "Access under %s expired at %s. Make a new request if you still need access.\n", g.ID, g.ExpiresAt.Format(time.RFC3339))
	case store.StateActive:
		if err := s.reportApproved(ctx, &b, g, now); err != nil {
			return "", err
		}
	}
	return b.String(), nil
}

func (s *Server) reportApproved(ctx context.Context, b *strings.Builder, g store.Grant, now time.Time) error {
	all, err := s.store.ListMachines(ctx)
	if err != nil {
		return err
	}
	terms := grantcert.Terms{Machines: g.Machines}
	var machines []store.Machine
	for _, m := range all {
		if terms.Allows(m.Name) {
			machines = append(machines, m)
		}
	}

	fmt.Fprintf(b, "Request %s was approved by %s. Access lasts until %s (%s from now) on: %s.\n",
		g.ID, g.ApproverName, g.ExpiresAt.Format(time.RFC3339), g.ExpiresAt.Sub(now).Round(time.Minute), strings.Join(g.Machines, ", "))
	if !g.ExpiresAt.Equal(g.RequestedExpiresAt) || strings.Join(g.Machines, ",") != strings.Join(g.RequestedMachines, ",") {
		fmt.Fprintf(b, "(You asked for %s until %s; the approver changed that.)\n",
			strings.Join(g.RequestedMachines, ", "), g.RequestedExpiresAt.Format(time.RFC3339))
	}
	b.WriteString("\n1. Save this certificate next to your private key as <private key path>-cert.pub; ssh -i <private key path> then uses it automatically:\n\n")
	b.WriteString(g.Certificate + "\n")
	b.WriteString("\n2. Save these host keys to <private key path>-known_hosts:\n\n")
	var missing []string
	for _, m := range machines {
		if m.HostKey == "" {
			missing = append(missing, m.Name)
			continue
		}
		fmt.Fprintf(b, "[%s]:%d %s\n", m.Address, m.Port, m.HostKey)
	}
	if len(missing) > 0 {
		fmt.Fprintf(b, "(No host key is known yet for: %s. Don't connect to those without one.)\n", strings.Join(missing, ", "))
	}
	b.WriteString("\n3. Run one command per ssh invocation, as the user \"agent\". IdentitiesOnly keeps ssh from offering other keys first, which uses up the outpost's three attempts:\n\n")
	for _, m := range machines {
		fmt.Fprintf(b, "ssh -i <private key path> -o IdentitiesOnly=yes -o UserKnownHostsFile=<private key path>-known_hosts -o StrictHostKeyChecking=yes -p %d agent@%s '<command>'   # %s\n",
			m.Port, m.Address, m.Name)
	}
	b.WriteString("\nNo PTY, port forwarding, agent forwarding or sftp/scp: move files by piping them through a command (cat > file, cat file). Every command, its input and its output are recorded and shown to the approver.\n")
	return nil
}

func text(s string) *mcp.CallToolResult {
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: s}}}
}
