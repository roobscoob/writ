package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/roobscoob/writ/internal/api"
	"github.com/roobscoob/writ/internal/grantcert"
	"github.com/roobscoob/writ/internal/store"
	"golang.org/x/crypto/ssh"
)

type approverHandler func(w http.ResponseWriter, r *http.Request, a store.Approver)

// approver requires an approver's bearer token.
func (s *Server) approver(h approverHandler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !ok {
			writeError(w, http.StatusUnauthorized, "no bearer token")
			return
		}
		a, err := s.store.ApproverByToken(r.Context(), token)
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusUnauthorized, "unknown or revoked token")
			return
		}
		if err != nil {
			s.internalError(w, err)
			return
		}
		h(w, r, a)
	})
}

func (s *Server) handlePair(w http.ResponseWriter, r *http.Request) {
	var req api.PairRequest
	if !readJSON(w, r, &req) {
		return
	}
	key, _, _, _, err := ssh.ParseAuthorizedKey([]byte(req.CAKey))
	if err != nil {
		writeError(w, http.StatusBadRequest, "ca_key: "+err.Error())
		return
	}
	if err := grantcert.CheckKey(key); err != nil {
		writeError(w, http.StatusBadRequest, "ca_key: "+err.Error())
		return
	}
	caKey := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(key)))
	a, token, err := s.store.Pair(r.Context(), req.Code, caKey, req.PushToken)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusForbidden, "unknown or expired pairing code")
		return
	}
	if errors.Is(err, store.ErrConflict) {
		writeError(w, http.StatusConflict, err.Error())
		return
	}
	if err != nil {
		s.internalError(w, err)
		return
	}
	s.log.Info("approver paired", "approver", a.Name, "ca", ssh.FingerprintSHA256(key))
	writeJSON(w, http.StatusOK, api.PairResponse{Token: token, Approver: a.Name})
}

const maxGrantsWait = 60 * time.Second

// handleListGrants returns pending and active grants, or with ?state=all
// every recent one. The response has an ETag. With ?wait=N and that tag in
// If-None-Match, it waits up to N seconds for the list to change and answers
// 304 if it doesn't: how the Mac app hears of requests without a push
// service.
func (s *Server) handleListGrants(w http.ResponseWriter, r *http.Request, _ store.Approver) {
	all := r.URL.Query().Get("state") == "all"
	waitSeconds, _ := strconv.Atoi(r.URL.Query().Get("wait"))
	wait := min(time.Duration(max(waitSeconds, 0))*time.Second, maxGrantsWait)
	seen := r.Header.Get("If-None-Match")
	deadline := s.now().Add(wait)
	for {
		changed := s.hub.wait(grantsTopic)
		body, next, err := s.listGrants(r.Context(), all)
		if err != nil {
			s.internalError(w, err)
			return
		}
		sum := sha256.Sum256(body)
		tag := `"` + hex.EncodeToString(sum[:16]) + `"`
		w.Header().Set("ETag", tag)
		if tag != seen {
			w.Header().Set("Content-Type", "application/json")
			w.Write(body)
			return
		}
		now := s.now()
		if !now.Before(deadline) {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		// A request lapsing or access expiring changes the list too, with
		// nothing to announce it.
		wake := deadline
		if !next.IsZero() && next.Before(wake) {
			wake = next
		}
		timer := time.NewTimer(max(wake.Sub(now), 10*time.Millisecond))
		select {
		case <-changed:
		case <-timer.C:
		case <-r.Context().Done():
			timer.Stop()
			return
		}
		timer.Stop()
	}
}

// listGrants is the grants list as JSON, and when it will next change by
// itself (zero if it won't).
func (s *Server) listGrants(ctx context.Context, all bool) ([]byte, time.Time, error) {
	grants, err := s.store.ListGrants(ctx, 500)
	if err != nil {
		return nil, time.Time{}, err
	}
	// "open" (the default) is what needs attention or is live: pending and
	// active grants.
	now := s.now()
	var next time.Time
	out := []api.Grant{}
	for _, g := range grants {
		st := g.State(now)
		var ends time.Time
		switch st {
		case store.StatePending:
			ends = g.RequestedExpiresAt
		case store.StateActive:
			ends = g.ExpiresAt
		}
		if !ends.IsZero() && (next.IsZero() || ends.Before(next)) {
			next = ends
		}
		if all || !ends.IsZero() {
			out = append(out, toAPIGrant(g, now))
		}
	}
	body, err := json.Marshal(out)
	return append(body, '\n'), next, err
}

func (s *Server) handleGetGrant(w http.ResponseWriter, r *http.Request, _ store.Approver) {
	g, ok := s.grantOr404(w, r)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, toAPIGrant(g, s.now()))
}

func (s *Server) handleApprove(w http.ResponseWriter, r *http.Request, a store.Approver) {
	var req api.ApproveRequest
	if !readJSON(w, r, &req) {
		return
	}
	g, ok := s.grantOr404(w, r)
	if !ok {
		return
	}
	if g.Status != store.StatusPending {
		writeError(w, http.StatusConflict, fmt.Sprintf("grant is %s", g.State(s.now())))
		return
	}
	approval, err := s.checkApproval(r.Context(), a, g, req.Certificate, req.LeaseUntil)
	if err != nil {
		s.log.Warn("approval refused", "id", g.ID, "approver", a.Name, "err", err)
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := s.store.ApproveGrant(r.Context(), g.ID, approval); err != nil {
		s.storeError(w, err)
		return
	}
	s.grantChanged(g.ID)
	s.log.Info("grant approved", "id", g.ID, "approver", a.Name, "machines", approval.Machines,
		"until", approval.LeaseUntil, "extendable_until", approval.ExpiresAt)
	s.respondDecided(w, r, g.ID, a)
}

// checkApproval checks that certificate is a current writ certificate for
// exactly this grant's key, ID and serial, signed by this approver's CA, on
// known machines.
func (s *Server) checkApproval(ctx context.Context, a store.Approver, g store.Grant, certificate string, leaseUntil *time.Time) (store.Approval, error) {
	now := s.now()
	cert, err := grantcert.Parse(certificate)
	if err != nil {
		return store.Approval{}, err
	}
	terms, err := grantcert.Check(cert, now)
	if err != nil {
		return store.Approval{}, err
	}
	caKey, _, _, _, err := ssh.ParseAuthorizedKey([]byte(a.CAKey))
	if err != nil {
		return store.Approval{}, fmt.Errorf("your CA key on file is unreadable: %w", err)
	}
	if !grantcert.SameKey(cert.SignatureKey, caKey) {
		return store.Approval{}, fmt.Errorf("certificate isn't signed by your CA key (%s)", ssh.FingerprintSHA256(caKey))
	}
	agentKey, _, _, _, err := ssh.ParseAuthorizedKey([]byte(g.PublicKey))
	if err != nil {
		return store.Approval{}, err
	}
	if !grantcert.SameKey(cert.Key, agentKey) {
		return store.Approval{}, fmt.Errorf("certificate is for a different key than the agent's")
	}
	if terms.GrantID != g.ID || terms.Serial != uint64(g.Serial) {
		return store.Approval{}, fmt.Errorf("certificate is for grant %s (serial %d), not %s (serial %d)",
			terms.GrantID, terms.Serial, g.ID, g.Serial)
	}
	if terms.ValidBefore.Sub(now) > MaxApprovedDuration {
		return store.Approval{}, fmt.Errorf("certificate runs past %s from now", MaxApprovedDuration)
	}
	if err := s.checkMachinesExist(ctx, terms.Machines); err != nil {
		return store.Approval{}, err
	}
	lease := terms.ValidBefore
	if leaseUntil != nil {
		lease = leaseUntil.Truncate(time.Second)
		if !lease.After(now) || lease.After(terms.ValidBefore) {
			return store.Approval{}, fmt.Errorf("lease_until must be after now and no later than the certificate's expiry")
		}
	}
	return store.Approval{
		ApproverID:  a.ID,
		Certificate: grantcert.Format(cert),
		Machines:    terms.Machines,
		ValidAfter:  terms.ValidAfter,
		ExpiresAt:   terms.ValidBefore,
		LeaseUntil:  lease,
	}, nil
}

func (s *Server) handleDeny(w http.ResponseWriter, r *http.Request, a store.Approver) {
	var req api.DenyRequest
	if !readJSON(w, r, &req) {
		return
	}
	id := r.PathValue("id")
	if err := s.store.DenyGrant(r.Context(), id, a.ID, strings.TrimSpace(req.Reason)); err != nil {
		s.storeError(w, err)
		return
	}
	s.grantChanged(id)
	s.log.Info("grant denied", "id", id, "approver", a.Name)
	s.respondDecided(w, r, id, a)
}

func (s *Server) handleRevoke(w http.ResponseWriter, r *http.Request, a store.Approver) {
	var req api.RevokeRequest
	if !readJSON(w, r, &req) {
		return
	}
	id := r.PathValue("id")
	if err := s.store.RevokeGrant(r.Context(), id, a.ID, strings.TrimSpace(req.Reason)); err != nil {
		s.storeError(w, err)
		return
	}
	s.grantChanged(id)
	s.log.Info("grant revoked", "id", id, "approver", a.Name)
	s.respondDecided(w, r, id, a)
}

func (s *Server) handleListMachines(w http.ResponseWriter, r *http.Request, _ store.Approver) {
	machines, err := s.store.ListMachines(r.Context())
	if err != nil {
		s.internalError(w, err)
		return
	}
	out := []api.Machine{}
	for _, m := range machines {
		out = append(out, api.Machine{
			Name: m.Name, Description: m.Description, Address: m.Address, Port: m.Port, HostKey: m.HostKey,
			LastSeenAt: optTime(m.LastSeenAt),
		})
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handlePushToken(w http.ResponseWriter, r *http.Request, a store.Approver) {
	var req api.PushTokenRequest
	if !readJSON(w, r, &req) {
		return
	}
	if err := s.store.SetPushToken(r.Context(), a.ID, req.Token); err != nil {
		s.internalError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// checkMachinesExist refuses machine names that aren't enrolled.
func (s *Server) checkMachinesExist(ctx context.Context, names []string) error {
	if slices.Equal(names, []string{grantcert.AllMachines}) {
		return nil
	}
	machines, err := s.store.ListMachines(ctx)
	if err != nil {
		return err
	}
	var unknown []string
	for _, n := range names {
		if !slices.ContainsFunc(machines, func(m store.Machine) bool { return m.Name == n }) {
			unknown = append(unknown, n)
		}
	}
	if len(unknown) > 0 {
		return fmt.Errorf("unknown machines: %s", strings.Join(unknown, ", "))
	}
	return nil
}

func (s *Server) grantOr404(w http.ResponseWriter, r *http.Request) (store.Grant, bool) {
	g, err := s.store.Grant(r.Context(), r.PathValue("id"))
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "no such grant")
		return g, false
	}
	if err != nil {
		s.internalError(w, err)
		return g, false
	}
	return g, true
}

// respondDecided answers with the grant approver a just decided, and tells
// the other approvers.
func (s *Server) respondDecided(w http.ResponseWriter, r *http.Request, id string, a store.Approver) {
	g, err := s.store.Grant(r.Context(), id)
	if err != nil {
		s.internalError(w, err)
		return
	}
	s.opts.Notifier.GrantDecided(r.Context(), g, a)
	writeJSON(w, http.StatusOK, toAPIGrant(g, s.now()))
}

func (s *Server) storeError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, store.ErrNotFound):
		writeError(w, http.StatusNotFound, "no such grant")
	case errors.Is(err, store.ErrConflict):
		writeError(w, http.StatusConflict, err.Error())
	default:
		s.internalError(w, err)
	}
}

func (s *Server) internalError(w http.ResponseWriter, err error) {
	s.log.Error("internal error", "err", err)
	writeError(w, http.StatusInternalServerError, "internal error")
}

func toAPIGrant(g store.Grant, now time.Time) api.Grant {
	fingerprint := ""
	if key, _, _, _, err := ssh.ParseAuthorizedKey([]byte(g.PublicKey)); err == nil {
		fingerprint = ssh.FingerprintSHA256(key)
	}
	return api.Grant{
		ID: g.ID, Serial: g.Serial, Agent: g.AgentName, State: string(g.State(now)),
		Name: g.Name, Reason: g.Reason, PublicKey: g.PublicKey, PublicKeyFingerprint: fingerprint,
		RequestedMachines: g.RequestedMachines, RequestedExpiresAt: g.RequestedExpiresAt, CreatedAt: g.CreatedAt,
		DecidedAt: optTime(g.DecidedAt), Approver: g.ApproverName, DenyReason: g.DenyReason,
		Certificate: g.Certificate, Machines: g.Machines,
		ValidAfter: optTime(g.ValidAfter), ExpiresAt: optTime(g.ExpiresAt), ExtendableUntil: extendable(g, now),
		RevokedAt: optTime(g.RevokedAt), RevokedBy: g.RevokedByName, RevokeReason: g.RevokeReason,
	}
}

// extendable is how far an active grant's lease can still go, if further
// than it is.
func extendable(g store.Grant, now time.Time) *time.Time {
	if g.State(now) != store.StateActive || !g.CertExpiresAt.After(g.ExpiresAt) {
		return nil
	}
	return optTime(g.CertExpiresAt)
}

func optTime(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	return &t
}

func readJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		writeError(w, http.StatusBadRequest, "bad JSON: "+err.Error())
		return false
	}
	return true
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, api.Error{Error: msg})
}
