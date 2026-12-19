package server

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/roobscoob/writ/internal/store"
)

// History is the record of every request and session, for agents to read:
//
//	GET /api/history/grants?machine=&agent=&before=&limit=
//	GET /api/history/grants/{id}
//	GET /api/history/sessions?machine=&agent=&before=&limit=
//	GET /api/history/sessions/{id}[?format=text]
//
// An agent authenticates with its token, or with a history ticket from
// get_history_access: an agent in a sandbox (claude.ai) never sees its
// connector's token, but can curl with a ticket. Tickets are read-only and
// last an hour.

const (
	historyTicketPrefix = "writ_history_"
	historyTicketTTL    = time.Hour
	historyMaxLimit     = 200
)

func (s *Server) historyTicket(now time.Time) (string, time.Time, error) {
	exp := now.Add(historyTicketTTL).Truncate(time.Second)
	mac, err := s.historyMAC(exp.Unix())
	if err != nil {
		return "", time.Time{}, err
	}
	return historyTicketPrefix + strconv.FormatInt(exp.Unix(), 10) + "_" + mac, exp, nil
}

func (s *Server) historyMAC(exp int64) (string, error) {
	key, err := s.relayKey()
	if err != nil {
		return "", err
	}
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte("writ history ticket\x00" + strconv.FormatInt(exp, 10)))
	return strings.ToLower(ticketEncoding.EncodeToString(mac.Sum(nil))), nil
}

func (s *Server) checkHistoryTicket(ticket string) bool {
	rest, ok := strings.CutPrefix(ticket, historyTicketPrefix)
	if !ok {
		return false
	}
	expStr, mac, ok := strings.Cut(rest, "_")
	if !ok {
		return false
	}
	exp, err := strconv.ParseInt(expStr, 10, 64)
	if err != nil || !s.now().Before(time.Unix(exp, 0)) {
		return false
	}
	want, err := s.historyMAC(exp)
	return err == nil && hmac.Equal([]byte(mac), []byte(want))
}

// historyAuth requires an agent token or a current history ticket.
func (s *Server) historyAuth(h http.HandlerFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		token = strings.TrimSpace(token)
		switch {
		case !ok:
			writeError(w, http.StatusUnauthorized, "no bearer token: use an agent token or a ticket from get_history_access")
			return
		case strings.HasPrefix(token, historyTicketPrefix):
			if !s.checkHistoryTicket(token) {
				writeError(w, http.StatusUnauthorized, "bad or expired history ticket: get a new one with get_history_access")
				return
			}
		default:
			if _, err := s.store.AgentByToken(r.Context(), token); err != nil {
				writeError(w, http.StatusUnauthorized, "unknown agent token")
				return
			}
		}
		h(w, r)
	})
}

func (s *Server) historyRoutes(mux *http.ServeMux) {
	mux.Handle("GET /api/history/grants", s.historyAuth(s.handleHistoryGrants))
	mux.Handle("GET /api/history/grants/{id}", s.historyAuth(s.handleHistoryGrant))
	mux.Handle("GET /api/history/sessions", s.historyAuth(s.handleHistorySessions))
	mux.Handle("GET /api/history/sessions/{id}", s.historyAuth(s.handleHistorySession))
}

// historyGrant is a grant as history shows it: what was asked, what was
// decided, and its sessions.
type historyGrant struct {
	ID                string           `json:"id"`
	Agent             string           `json:"agent"`
	State             string           `json:"state"`
	Name              string           `json:"name"`
	Reason            string           `json:"reason"`
	RequestedMachines []string         `json:"requested_machines"`
	Machines          []string         `json:"machines,omitempty"`
	CreatedAt         time.Time        `json:"created_at"`
	DecidedAt         *time.Time       `json:"decided_at,omitempty"`
	Approver          string           `json:"approver,omitempty"`
	DenyReason        string           `json:"deny_reason,omitempty"`
	ExpiresAt         *time.Time       `json:"expires_at,omitempty"`
	RevokedAt         *time.Time       `json:"revoked_at,omitempty"`
	RevokeReason      string           `json:"revoke_reason,omitempty"`
	Sessions          []historySession `json:"sessions,omitempty"`
}

type historySession struct {
	ID         string     `json:"id"`
	GrantID    string     `json:"grant_id"`
	Agent      string     `json:"agent,omitempty"`
	Machine    string     `json:"machine"`
	Command    string     `json:"command,omitempty"`
	Subsystem  string     `json:"subsystem,omitempty"`
	StartedAt  time.Time  `json:"started_at"`
	EndedAt    *time.Time `json:"ended_at,omitempty"`
	ExitStatus *int       `json:"exit_status,omitempty"`
	EndReason  string     `json:"end_reason,omitempty"`
}

// historyEvent is an event with its bytes as text when they're UTF-8, else
// base64.
type historyEvent struct {
	Seq    int64     `json:"seq"`
	Time   time.Time `json:"time"`
	Kind   string    `json:"kind"`
	Text   *string   `json:"text,omitempty"`
	Base64 []byte    `json:"base64,omitempty"`
}

func toHistoryGrant(g store.Grant, now time.Time) historyGrant {
	h := historyGrant{
		ID: g.ID, Agent: g.AgentName, State: string(g.State(now)), Name: g.Name, Reason: g.Reason,
		RequestedMachines: g.RequestedMachines, Machines: g.Machines, CreatedAt: g.CreatedAt,
		DecidedAt: optTime(g.DecidedAt), Approver: g.ApproverName, DenyReason: g.DenyReason,
		RevokedAt: optTime(g.RevokedAt), RevokeReason: g.RevokeReason,
	}
	if g.Status == store.StatusApproved || g.Status == store.StatusRevoked {
		h.ExpiresAt = optTime(g.ExpiresAt)
	}
	return h
}

func toHistorySession(sess store.Session, agent string) historySession {
	return historySession{
		ID: sess.ID, GrantID: sess.GrantID, Agent: agent, Machine: sess.Machine, Command: sess.Command,
		Subsystem: sess.Subsystem, StartedAt: sess.StartedAt, EndedAt: optTime(sess.EndedAt),
		ExitStatus: sess.ExitStatus, EndReason: sess.EndReason,
	}
}

func historyLimit(r *http.Request, def int) int {
	n, err := strconv.Atoi(r.URL.Query().Get("limit"))
	if err != nil || n <= 0 {
		return def
	}
	return min(n, historyMaxLimit)
}

func historyBefore(r *http.Request) (time.Time, error) {
	v := r.URL.Query().Get("before")
	if v == "" {
		return time.Time{}, nil
	}
	return time.Parse(time.RFC3339Nano, v)
}

func (s *Server) handleHistoryGrants(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	machine, agent := q.Get("machine"), q.Get("agent")
	before, err := historyBefore(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "before: "+err.Error())
		return
	}
	limit := historyLimit(r, 50)
	grants, err := s.store.ListGrants(r.Context(), 5000)
	if err != nil {
		s.internalError(w, err)
		return
	}
	now := s.now()
	out := []historyGrant{}
	for _, g := range grants {
		if len(out) == limit {
			break
		}
		if !before.IsZero() && !g.CreatedAt.Before(before) {
			continue
		}
		if agent != "" && g.AgentName != agent {
			continue
		}
		if machine != "" && !slices.Contains(g.RequestedMachines, machine) && !slices.Contains(g.RequestedMachines, "*") {
			continue
		}
		out = append(out, toHistoryGrant(g, now))
	}
	resp := map[string]any{"grants": out}
	if len(out) == limit {
		resp["next_before"] = out[len(out)-1].CreatedAt.Format(time.RFC3339Nano)
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleHistoryGrant(w http.ResponseWriter, r *http.Request) {
	g, ok := s.grantOr404(w, r)
	if !ok {
		return
	}
	sessions, err := s.store.ListSessions(r.Context(), g.ID)
	if err != nil {
		s.internalError(w, err)
		return
	}
	h := toHistoryGrant(g, s.now())
	for _, sess := range sessions {
		h.Sessions = append(h.Sessions, toHistorySession(sess, ""))
	}
	writeJSON(w, http.StatusOK, h)
}

func (s *Server) handleHistorySessions(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	before, err := historyBefore(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "before: "+err.Error())
		return
	}
	limit := historyLimit(r, 50)
	sessions, err := s.store.RecentSessions(r.Context(), q.Get("machine"), q.Get("agent"), before, limit)
	if err != nil {
		s.internalError(w, err)
		return
	}
	out := []historySession{}
	for _, si := range sessions {
		out = append(out, toHistorySession(si.Session, si.AgentName))
	}
	resp := map[string]any{"sessions": out}
	if len(out) == limit {
		resp["next_before"] = out[len(out)-1].StartedAt.Format(time.RFC3339Nano)
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleHistorySession(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	sess, err := s.store.Session(ctx, r.PathValue("id"))
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "no such session")
		return
	}
	if err != nil {
		s.internalError(w, err)
		return
	}
	g, err := s.store.Grant(ctx, sess.GrantID)
	if err != nil {
		s.internalError(w, err)
		return
	}
	events, err := s.allEvents(ctx, sess.ID)
	if err != nil {
		s.internalError(w, err)
		return
	}
	if r.URL.Query().Get("format") == "text" {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Write([]byte(transcript(sess, g.AgentName, events)))
		return
	}
	out := []historyEvent{}
	for _, e := range events {
		he := historyEvent{Seq: e.Seq, Time: e.Time, Kind: e.Kind}
		if utf8.Valid(e.Data) {
			t := string(e.Data)
			he.Text = &t
		} else {
			he.Base64 = e.Data
		}
		out = append(out, he)
	}
	writeJSON(w, http.StatusOK, map[string]any{"session": toHistorySession(sess, g.AgentName), "events": out})
}

func (s *Server) allEvents(ctx context.Context, sessionID string) ([]store.Event, error) {
	var all []store.Event
	var after int64
	for {
		page, err := s.store.Events(ctx, sessionID, after, 1000)
		if err != nil {
			return nil, err
		}
		all = append(all, page...)
		if len(page) < 1000 {
			return all, nil
		}
		after = page[len(page)-1].Seq
	}
}

// transcript renders a session as text: a header, the command, then its
// streams in order. stdout is as it was; stderr, stdin and writ's own notes
// are marked at the start of each of their lines.
func transcript(sess store.Session, agent string, events []store.Event) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# session %s on %s, grant %s (%s), started %s", sess.ID, sess.Machine, sess.GrantID, agent,
		sess.StartedAt.UTC().Format(time.RFC3339))
	switch {
	case sess.EndedAt.IsZero():
		b.WriteString(", still running")
	case sess.ExitStatus != nil:
		fmt.Fprintf(&b, ", exit %d", *sess.ExitStatus)
	}
	if sess.EndReason != "" {
		fmt.Fprintf(&b, " (%s)", sess.EndReason)
	}
	b.WriteString("\n")
	if sess.Command != "" {
		b.WriteString("$ " + sess.Command + "\n")
	}
	prefix := map[string]string{"stderr": "[stderr] ", "stdin": "[stdin] ", "note": "[writ] "}
	lineStart, last := true, ""
	for _, e := range events {
		text := strings.ReplaceAll(strings.ToValidUTF8(string(e.Data), "�"), "\r\n", "\n")
		if e.Kind != last && !lineStart {
			b.WriteString("\n")
			lineStart = true
		}
		last = e.Kind
		for _, c := range text {
			if lineStart {
				b.WriteString(prefix[e.Kind])
				lineStart = false
			}
			b.WriteRune(c)
			if c == '\n' {
				lineStart = true
			}
		}
	}
	if !lineStart {
		b.WriteString("\n")
	}
	return b.String()
}

// --- get_history_access ---

func (s *Server) historyAccessTool(ctx context.Context, req *mcp.CallToolRequest, _ any) (*mcp.CallToolResult, any, error) {
	if _, err := agentFrom(req); err != nil {
		return nil, nil, err
	}
	ticket, exp, err := s.historyTicket(s.now())
	if err != nil {
		return nil, nil, err
	}
	base := s.opts.PublicURL
	if base == "" {
		base = "<the URL you reach writ's MCP at, without /mcp>"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "History of every request and session on writ, by every agent, readable until %s with this ticket:\n\n",
		exp.UTC().Format(time.RFC3339))
	fmt.Fprintf(&b, "export WRIT_HISTORY_TICKET=%s\n\n", ticket)
	h := `curl -fsS -H "Authorization: Bearer $WRIT_HISTORY_TICKET" `
	fmt.Fprintf(&b, "Recent sessions (each a command, newest first):\n  %s'%s/api/history/sessions?limit=20'\n", h, base)
	fmt.Fprintf(&b, "One session's full transcript, as text:\n  %s'%s/api/history/sessions/<id>?format=text'\n", h, base)
	fmt.Fprintf(&b, "Requests, newest first, with their reasons and decisions:\n  %s'%s/api/history/grants?limit=20'\n", h, base)
	fmt.Fprintf(&b, "One request and its sessions:\n  %s'%s/api/history/grants/<id>'\n\n", h, base)
	b.WriteString("Filters: machine=<name>, agent=<name>, limit (max 200), and before=<next_before from the last page> for the page after.\n")
	return text(b.String()), nil, nil
}
