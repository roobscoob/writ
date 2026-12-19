// Package server is writ's HTTP server: the MCP endpoint agents request
// access through, and the API approvers decide with.
package server

import (
	"context"
	"log/slog"
	"net/http"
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
}

type LogNotifier struct{ Logger *slog.Logger }

func (n LogNotifier) GrantRequested(_ context.Context, g store.Grant) {
	n.Logger.Info("grant requested", "id", g.ID, "agent", g.AgentName, "name", g.Name, "machines", g.RequestedMachines)
}

type Options struct {
	// MaxDuration is the longest access an agent may ask for. Approvers can
	// grant up to MaxApprovedDuration regardless.
	MaxDuration time.Duration
	// MaxPending is how many undecided requests one agent may have at once.
	MaxPending int
	Notifier   Notifier
	Logger     *slog.Logger
}

// MaxApprovedDuration caps what an approver can sign, against typos.
const MaxApprovedDuration = 30 * 24 * time.Hour

type Server struct {
	store *store.Store
	opts  Options
	log   *slog.Logger
	mcp   *mcp.Server
	hub   hub
	now   func() time.Time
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
	s := &Server{store: st, opts: opts, log: opts.Logger, now: time.Now}
	s.mcp = s.newMCPServer()
	return s
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()

	mcpHandler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return s.mcp },
		&mcp.StreamableHTTPOptions{
			// The protection is against DNS rebinding, which a bearer token
			// already stops, and it would refuse every request proxied in
			// from localhost (tailscale serve, nginx).
			DisableLocalhostProtection: true,
		})
	requireAgent := auth.RequireBearerToken(s.verifyAgent, &auth.RequireBearerTokenOptions{
		AllowMissingExpiration: true,
	})
	mux.Handle("/mcp", requireAgent(mcpHandler))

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

	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("ok\n")) })
	return mux
}

// hub wakes waiters: tool calls waiting on a grant's decision, and
// approvers tailing a session ("session:<id>").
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
