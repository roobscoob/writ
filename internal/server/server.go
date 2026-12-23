// Package server is writ's HTTP server: the MCP endpoint agents request
// access through, and the API approvers decide with.
package server

import (
	"context"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/roobscoob/writ/internal/store"
)

// Notifier tells approvers a grant is waiting on them. Push notifications
// (FCM) come with the Android app; until then it's a log line.
type Notifier interface {
	GrantRequested(ctx context.Context, g store.Grant)
	// GrantExtended says an agent moved its lease (from old to g.ExpiresAt);
	// it needed no approval, so this is how the approver hears of it.
	GrantExtended(ctx context.Context, g store.Grant, old time.Time)
	// GrantDecided says an approver approved, denied or revoked a grant, so
	// the others can stop asking about it, and so a decision made on one
	// device is seen on the rest.
	GrantDecided(ctx context.Context, g store.Grant, by store.Approver)
}

type LogNotifier struct{ Logger *slog.Logger }

func (n LogNotifier) GrantRequested(_ context.Context, g store.Grant) {
	n.Logger.Info("grant requested", "id", g.ID, "agent", g.AgentName, "name", g.Name, "machines", g.RequestedMachines)
}

func (n LogNotifier) GrantExtended(_ context.Context, g store.Grant, old time.Time) {
	n.Logger.Info("grant extended", "id", g.ID, "agent", g.AgentName, "from", old, "to", g.ExpiresAt)
}

func (n LogNotifier) GrantDecided(_ context.Context, g store.Grant, by store.Approver) {
	n.Logger.Info("grant decided", "id", g.ID, "agent", g.AgentName, "status", g.Status, "by", by.Name)
}

type Options struct {
	// MaxDuration is the longest access an agent may ask for. Approvers can
	// grant up to MaxApprovedDuration regardless.
	MaxDuration time.Duration
	// MaxPending is how many undecided requests one agent may have at once.
	MaxPending int
	Notifier   Notifier
	Logger     *slog.Logger
	// PublicURL is where PublicHandler is reachable from the internet (e.g.
	// https://writ-mcp.hall.ly), for agents off the tailnet. Empty means no
	// public side: no relay tickets, and no relay instructions.
	PublicURL string
	// DLDir holds the static ssh and ssh-keygen served at /dl/ for agents
	// without an ssh client.
	DLDir string
}

// MaxApprovedDuration caps what an approver can sign, against typos.
const MaxApprovedDuration = 30 * 24 * time.Hour

type Server struct {
	store *store.Store
	opts  Options
	log   *slog.Logger
	hub   hub
	now   func() time.Time

	relayKeyOnce sync.Once
	relayKeyVal  []byte
	relayKeyErr  error

	sumsOnce sync.Once
	sums     string
	sumsErr  error
}

func New(st *store.Store, opts Options) *Server {
	if opts.MaxDuration == 0 {
		opts.MaxDuration = 7 * 24 * time.Hour
	}
	if opts.MaxPending == 0 {
		opts.MaxPending = 3
	}
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	if opts.Notifier == nil {
		opts.Notifier = LogNotifier{opts.Logger}
	}
	opts.PublicURL = strings.TrimSuffix(opts.PublicURL, "/")
	return &Server{store: st, opts: opts, log: opts.Logger, now: time.Now}
}

// agentMCP is the MCP endpoint, for an agent's bearer token. Each session
// gets its own server (see newMCPServer); public is whether this is the
// internet-facing endpoint.
func (s *Server) agentMCP(public bool) http.Handler {
	mcpHandler := mcp.NewStreamableHTTPHandler(func(r *http.Request) *mcp.Server { return s.newMCPServer(r.Context(), public) },
		&mcp.StreamableHTTPOptions{
			// The protection is against DNS rebinding, which a bearer token
			// already stops, and it would refuse every request proxied in
			// from localhost (tailscale serve, nginx, cloudflared).
			DisableLocalhostProtection: true,
		})
	requireAgent := auth.RequireBearerToken(s.verifyAgent, &auth.RequireBearerTokenOptions{
		AllowMissingExpiration: true,
	})
	return requireAgent(mcpHandler)
}

// Handler is everything, for the tailnet.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.Handle("/mcp", s.agentMCP(false))

	mux.HandleFunc("POST /api/pair", s.handlePair)
	mux.Handle("GET /api/grants", s.approver(s.handleListGrants))
	mux.Handle("GET /api/grants/{id}", s.approver(s.handleGetGrant))
	mux.Handle("POST /api/grants/{id}/approve", s.approver(s.handleApprove))
	mux.Handle("POST /api/grants/{id}/deny", s.approver(s.handleDeny))
	mux.Handle("POST /api/grants/{id}/revoke", s.approver(s.handleRevoke))
	mux.Handle("GET /api/machines", s.approver(s.handleListMachines))
	mux.Handle("PUT /api/push-token", s.approver(s.handlePushToken))
	mux.Handle("GET /api/grants/{id}/sessions", s.approver(s.handleListSessions))
	mux.Handle("GET /api/sessions/{id}", s.approver(s.handleGetSession))
	mux.Handle("GET /api/sessions/{id}/events", s.approver(s.handleSessionEventsFor))

	mux.Handle("PUT /api/outpost/machine", s.outpost(s.handleOutpostHello))
	mux.Handle("POST /api/outpost/sessions", s.outpost(s.handleOpenSession))
	mux.Handle("POST /api/outpost/sessions/{id}/events", s.outpost(s.handleSessionEvents))
	mux.Handle("POST /api/outpost/sessions/{id}/end", s.outpost(s.handleEndSession))

	s.historyRoutes(mux)

	mux.HandleFunc("GET /healthz", healthz)
	return mux
}

// PublicHandler is the part safe to put on the internet, for agents off the
// tailnet: MCP, the SSH relay, the downloads and history (for agents). The approver and outpost
// APIs stay on the tailnet.
func (s *Server) PublicHandler() http.Handler {
	mux := http.NewServeMux()
	mux.Handle("/mcp", s.agentMCP(true))
	mux.HandleFunc("GET /ssh/{machine}", s.handleRelay)
	mux.HandleFunc("GET /dl/{file}", s.handleDownload)
	s.historyRoutes(mux)
	mux.HandleFunc("GET /healthz", healthz)
	return mux
}

func healthz(w http.ResponseWriter, _ *http.Request) { w.Write([]byte("ok\n")) }

// grantsTopic is notified when any grant is requested, decided or extended.
const grantsTopic = "grants"

// grantChanged wakes whoever is waiting on grant id, or on any grant.
func (s *Server) grantChanged(id string) {
	s.hub.notify(id)
	s.hub.notify(grantsTopic)
}

// hub wakes waiters: tool calls waiting on a grant's decision, approvers
// waiting for any grant to change (grantsTopic), and approvers tailing a
// session ("session:<id>").
type hub struct {
	mu      sync.Mutex
	waiters map[string]chan struct{}
}

// wait returns a channel closed at the next notify for id. Take it before
// reading the grant, or a decision in between is missed.
func (h *hub) wait(id string) <-chan struct{} {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.waiters == nil {
		h.waiters = map[string]chan struct{}{}
	}
	ch, ok := h.waiters[id]
	if !ok {
		ch = make(chan struct{})
		h.waiters[id] = ch
	}
	return ch
}

func (h *hub) notify(id string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if ch, ok := h.waiters[id]; ok {
		close(ch)
		delete(h.waiters, id)
	}
}
