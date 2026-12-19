package server

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/roobscoob/writ/internal/api"
	"github.com/roobscoob/writ/internal/grantcert"
	"github.com/roobscoob/writ/internal/store"
	"golang.org/x/crypto/ssh"
)

// --- the outpost API ---

type outpostHandler func(w http.ResponseWriter, r *http.Request, m store.Machine)

// outpost requires a machine's outpost token.
func (s *Server) outpost(h outpostHandler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !ok {
			writeError(w, http.StatusUnauthorized, "no bearer token")
			return
		}
		m, err := s.store.MachineByToken(r.Context(), token)
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusUnauthorized, "unknown outpost token")
			return
		}
		if err != nil {
			s.internalError(w, err)
			return
		}
		h(w, r, m)
	})
}

func (s *Server) handleOutpostHello(w http.ResponseWriter, r *http.Request, m store.Machine) {
	var req api.OutpostHello
	if !readJSON(w, r, &req) {
		return
	}
	key, _, _, _, err := ssh.ParseAuthorizedKey([]byte(req.HostKey))
	if err != nil {
		writeError(w, http.StatusBadRequest, "host_key: "+err.Error())
		return
	}
	if err := grantcert.CheckKey(key); err != nil {
		writeError(w, http.StatusBadRequest, "host_key: "+err.Error())
		return
	}
	if req.Address == "" || req.Port < 1 || req.Port > 65535 {
		writeError(w, http.StatusBadRequest, "address and port are required")
		return
	}
	if req.Listen != "" {
		host, _, err := net.SplitHostPort(req.Listen)
		if err != nil || net.ParseIP(host) == nil || net.ParseIP(host).IsUnspecified() {
			writeError(w, http.StatusBadRequest, "listen must be an ip:port the server can dial")
			return
		}
	}
	hostKey := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(key)))
	if err := s.store.OutpostHello(r.Context(), m.Name, req.Address, req.Port, hostKey, req.Listen); err != nil {
		s.internalError(w, err)
		return
	}
	if req.Starting {
		if err := s.store.EndOpenSessions(r.Context(), m.Name, "outpost restarted"); err != nil {
			s.internalError(w, err)
			return
		}
		s.log.Info("outpost started", "machine", m.Name, "address", req.Address, "port", req.Port)
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleOpenSession(w http.ResponseWriter, r *http.Request, m store.Machine) {
	var req api.OpenSession
	if !readJSON(w, r, &req) {
		return
	}
	g, err := s.checkSessionCert(r.Context(), m, req.Certificate)
	if err != nil {
		s.log.Warn("session refused", "machine", m.Name, "client", req.ClientAddr, "err", err)
		writeError(w, http.StatusForbidden, err.Error())
		return
	}
	sess, err := s.store.CreateSession(r.Context(), store.Session{
		GrantID: g.ID, Machine: m.Name, ClientAddr: req.ClientAddr,
		Command: req.Command, Subsystem: req.Subsystem,
	})
	if err != nil {
		s.internalError(w, err)
		return
	}
	s.log.Info("session opened", "id", sess.ID, "grant", g.ID, "machine", m.Name, "command", req.Command)
	writeJSON(w, http.StatusOK, api.OpenedSession{ID: sess.ID})
}

// checkSessionCert checks that certificate is exactly the one approved for an
// active grant that covers machine m.
func (s *Server) checkSessionCert(ctx context.Context, m store.Machine, certificate string) (store.Grant, error) {
	cert, err := grantcert.Parse(certificate)
	if err != nil {
		return store.Grant{}, err
	}
	g, err := s.store.Grant(ctx, cert.KeyId)
	if err != nil {
		return store.Grant{}, fmt.Errorf("grant %q: %w", cert.KeyId, err)
	}
	if st := g.State(s.now()); st != store.StateActive {
		return store.Grant{}, fmt.Errorf("grant %s is %s", g.ID, st)
	}
	approved, err := grantcert.Parse(g.Certificate)
	if err != nil {
		return store.Grant{}, err
	}
	if !grantcert.SameKey(cert, approved) {
		return store.Grant{}, fmt.Errorf("certificate isn't the one approved for grant %s", g.ID)
	}
	if !(grantcert.Terms{Machines: g.Machines}).Allows(m.Name) {
		return store.Grant{}, fmt.Errorf("grant %s doesn't cover %s", g.ID, m.Name)
	}
	return g, nil
}

func (s *Server) handleSessionEvents(w http.ResponseWriter, r *http.Request, m store.Machine) {
	var req api.EventBatch
	if !readJSON(w, r, &req) {
		return
	}
	sess, ok := s.outpostSession(w, r, m)
	if !ok {
		return
	}
	events := make([]store.Event, 0, len(req.Events))
	for _, e := range req.Events {
		events = append(events, store.Event{Seq: e.Seq, Time: e.Time, Kind: e.Kind, Data: e.Data})
	}
	if err := s.store.AppendEvents(r.Context(), sess.ID, events); err != nil {
		if errors.Is(err, store.ErrConflict) {
			writeError(w, http.StatusConflict, "session has ended")
			return
		}
		s.internalError(w, err)
		return
	}
	if len(events) > 0 {
		s.hub.notify("session:" + sess.ID)
	}
	g, err := s.store.Grant(r.Context(), sess.GrantID)
	if err != nil {
		s.internalError(w, err)
		return
	}
	var ack api.EventAck
	if st := g.State(s.now()); st != store.StateActive {
		ack = api.EventAck{Stop: true, Reason: "grant " + string(st)}
	}
	writeJSON(w, http.StatusOK, ack)
}

func (s *Server) handleEndSession(w http.ResponseWriter, r *http.Request, m store.Machine) {
	var req api.EndSession
	if !readJSON(w, r, &req) {
		return
	}
	sess, ok := s.outpostSession(w, r, m)
	if !ok {
		return
	}
	if err := s.store.EndSession(r.Context(), sess.ID, req.ExitStatus, req.Reason); err != nil {
		s.internalError(w, err)
		return
	}
	s.hub.notify("session:" + sess.ID)
	exit := "none"
	if req.ExitStatus != nil {
		exit = strconv.Itoa(*req.ExitStatus)
	}
	s.log.Info("session ended", "id", sess.ID, "machine", m.Name, "exit", exit, "reason", req.Reason)
	w.WriteHeader(http.StatusNoContent)
}

// outpostSession finds the session in the path, which must be m's.
func (s *Server) outpostSession(w http.ResponseWriter, r *http.Request, m store.Machine) (store.Session, bool) {
	sess, err := s.store.Session(r.Context(), r.PathValue("id"))
	if errors.Is(err, store.ErrNotFound) || (err == nil && sess.Machine != m.Name) {
		writeError(w, http.StatusNotFound, "no such session")
		return sess, false
	}
	if err != nil {
		s.internalError(w, err)
		return sess, false
	}
	return sess, true
}

// --- sessions for approvers ---

func (s *Server) handleListSessions(w http.ResponseWriter, r *http.Request, _ store.Approver) {
	sessions, err := s.store.ListSessions(r.Context(), r.PathValue("id"))
	if err != nil {
		s.internalError(w, err)
		return
	}
	out := []api.Session{}
	for _, sess := range sessions {
		out = append(out, toAPISession(sess))
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleGetSession(w http.ResponseWriter, r *http.Request, _ store.Approver) {
	sess, err := s.store.Session(r.Context(), r.PathValue("id"))
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "no such session")
		return
	}
	if err != nil {
		s.internalError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, toAPISession(sess))
}

const maxEventsWait = 60 * time.Second

// handleSessionEventsFor returns events after ?after=, waiting up to ?wait=
// seconds for some if there are none yet and the session is open.
func (s *Server) handleSessionEventsFor(w http.ResponseWriter, r *http.Request, _ store.Approver) {
	id := r.PathValue("id")
	after, _ := strconv.ParseInt(r.URL.Query().Get("after"), 10, 64)
	waitSeconds, _ := strconv.Atoi(r.URL.Query().Get("wait"))
	wait := min(time.Duration(max(waitSeconds, 0))*time.Second, maxEventsWait)
	deadline := time.NewTimer(wait)
	defer deadline.Stop()
	for {
		changed := s.hub.wait("session:" + id)
		sess, err := s.store.Session(r.Context(), id)
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "no such session")
			return
		}
		if err != nil {
			s.internalError(w, err)
			return
		}
		events, err := s.store.Events(r.Context(), id, after, 1000)
		if err != nil {
			s.internalError(w, err)
			return
		}
		ended := !sess.EndedAt.IsZero()
		if len(events) > 0 || ended || wait == 0 {
			out := api.Events{Events: []api.Event{}, Ended: ended && len(events) < 1000}
			for _, e := range events {
				out.Events = append(out.Events, api.Event{Seq: e.Seq, Time: e.Time, Kind: e.Kind, Data: e.Data})
			}
			writeJSON(w, http.StatusOK, out)
			return
		}
		select {
		case <-changed:
		case <-deadline.C:
			wait = 0
		case <-r.Context().Done():
			return
		}
	}
}

func toAPISession(sess store.Session) api.Session {
	return api.Session{
		ID: sess.ID, GrantID: sess.GrantID, Machine: sess.Machine, ClientAddr: sess.ClientAddr,
		Command: sess.Command, Subsystem: sess.Subsystem,
		StartedAt: sess.StartedAt, EndedAt: optTime(sess.EndedAt),
		ExitStatus: sess.ExitStatus, EndReason: sess.EndReason,
	}
}
