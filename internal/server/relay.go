package server

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	_ "embed"
	"encoding/base32"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
	"github.com/roobscoob/writ/internal/grantcert"
	"github.com/roobscoob/writ/internal/store"
)

// The relay lets an agent that can't reach the tailnet (a cloud sandbox with
// HTTPS out and nothing else) reach an outpost: /ssh/{machine} is a WebSocket
// whose bytes go to the outpost's SSH port and back. It carries SSH, so it
// sees only ciphertext; the outpost still checks the certificate and records
// everything. It opens only with a relay ticket for an active grant covering
// the machine, and closes when the grant ends.

//go:embed writ-proxy.py
var proxyScript string

const ticketPrefix = "writ_relay_"

// relayRecheck bounds how long a relay outlives a grant ended by something
// the hub doesn't announce.
const relayRecheck = 10 * time.Second

var ticketEncoding = base32.StdEncoding.WithPadding(base32.NoPadding)

func (s *Server) relayKey() ([]byte, error) {
	s.relayKeyOnce.Do(func() {
		s.relayKeyVal, s.relayKeyErr = s.store.RelayKey(context.Background())
	})
	return s.relayKeyVal, s.relayKeyErr
}

// relayTicket is the token an agent presents to the relay for a grant:
// the grant ID and an HMAC of it under the server's relay key.
func (s *Server) relayTicket(grantID string) (string, error) {
	key, err := s.relayKey()
	if err != nil {
		return "", err
	}
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte("writ relay ticket\x00" + grantID))
	return ticketPrefix + grantID + "_" + strings.ToLower(ticketEncoding.EncodeToString(mac.Sum(nil))), nil
}

// checkTicket returns the grant a ticket is for, if it's genuine.
func (s *Server) checkTicket(ticket string) (string, bool) {
	rest, ok := strings.CutPrefix(ticket, ticketPrefix)
	if !ok {
		return "", false
	}
	id, _, ok := strings.Cut(rest, "_")
	if !ok || id == "" {
		return "", false
	}
	want, err := s.relayTicket(id)
	if err != nil {
		return "", false
	}
	return id, hmac.Equal([]byte(ticket), []byte(want))
}

func (s *Server) handleRelay(w http.ResponseWriter, r *http.Request) {
	ticket, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok {
		writeError(w, http.StatusUnauthorized, "no relay ticket (Authorization: Bearer writ_relay_...)")
		return
	}
	grantID, ok := s.checkTicket(strings.TrimSpace(ticket))
	if !ok {
		writeError(w, http.StatusUnauthorized, "bad relay ticket")
		return
	}
	g, err := s.store.Grant(r.Context(), grantID)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusUnauthorized, "bad relay ticket")
		return
	}
	if err != nil {
		s.internalError(w, err)
		return
	}
	if st := g.State(s.now()); st != store.StateActive {
		writeError(w, http.StatusForbidden, fmt.Sprintf("grant %s is %s", g.ID, st))
		return
	}
	name := r.PathValue("machine")
	m, err := s.store.Machine(r.Context(), name)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, fmt.Sprintf("no machine %q", name))
		return
	}
	if err != nil {
		s.internalError(w, err)
		return
	}
	if !(grantcert.Terms{Machines: g.Machines}).Allows(name) {
		writeError(w, http.StatusForbidden, fmt.Sprintf("grant %s doesn't cover %s", g.ID, name))
		return
	}

	backend, err := (&net.Dialer{Timeout: 10 * time.Second}).DialContext(r.Context(), "tcp", m.Dial())
	if err != nil {
		s.log.Warn("relay: outpost unreachable", "grant", g.ID, "machine", name, "addr", m.Dial(), "err", err)
		writeError(w, http.StatusBadGateway, fmt.Sprintf("can't reach the %s outpost", name))
		return
	}
	ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{CompressionMode: websocket.CompressionDisabled})
	if err != nil {
		backend.Close()
		return // Accept has answered
	}
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	client := websocket.NetConn(ctx, ws, websocket.MessageBinary)
	log := s.log.With("grant", g.ID, "machine", name, "client", r.RemoteAddr)
	log.Info("relay opened", "addr", m.Dial())

	var up, down atomic.Int64
	done := make(chan struct{}, 2)
	go func() {
		n, _ := io.Copy(backend, client)
		up.Add(n)
		done <- struct{}{}
	}()
	go func() {
		n, _ := io.Copy(client, backend)
		down.Add(n)
		done <- struct{}{}
	}()

	reason := "closed"
	finished := 0
	// The lease can move (extend_ssh_access), so the end is re-read rather
	// than timed once.
	expiry := time.NewTimer(time.Until(g.ExpiresAt))
	defer expiry.Stop()
	tick := time.NewTicker(relayRecheck)
	defer tick.Stop()
watch:
	for {
		changed := s.hub.wait(g.ID) // revocation announces itself here
		select {
		case <-done:
			finished++
			break watch
		case <-expiry.C:
		case <-changed:
		case <-tick.C:
		}
		cur, err := s.store.Grant(context.Background(), g.ID)
		if err != nil || cur.State(s.now()) != store.StateActive {
			reason = "grant ended"
			break watch
		}
		expiry.Reset(time.Until(cur.ExpiresAt))
	}
	client.Close()
	backend.Close()
	for ; finished < 2; finished++ {
		<-done
	}
	log.Info("relay closed", "reason", reason, "bytes_up", up.Load(), "bytes_down", down.Load())
}

// checksums is SHA256SUMS for the downloads, in sha256sum -c's format.
func (s *Server) checksums() (string, error) {
	s.sumsOnce.Do(func() {
		var b strings.Builder
		proxy := sha256.Sum256([]byte(strings.ReplaceAll(proxyScript, "{{PUBLIC_URL}}", s.opts.PublicURL)))
		fmt.Fprintf(&b, "%x  writ-proxy.py\n", proxy)
		if s.opts.DLDir != "" {
			for _, name := range []string{"ssh", "ssh-keygen"} {
				data, err := os.ReadFile(filepath.Join(s.opts.DLDir, name))
				if err != nil {
					s.sumsErr = err
					return
				}
				fmt.Fprintf(&b, "%x  %s\n", sha256.Sum256(data), name)
			}
		}
		s.sums = b.String()
	})
	return s.sums, s.sumsErr
}

// handleDownload serves the ProxyCommand script, with this server's public
// URL in it, and static ssh binaries for agents without them.
func (s *Server) handleDownload(w http.ResponseWriter, r *http.Request) {
	switch file := r.PathValue("file"); file {
	case "writ-proxy.py":
		w.Header().Set("Content-Type", "text/x-python; charset=utf-8")
		io.WriteString(w, strings.ReplaceAll(proxyScript, "{{PUBLIC_URL}}", s.opts.PublicURL))
	case "SHA256SUMS":
		sums, err := s.checksums()
		if err != nil {
			s.internalError(w, err)
			return
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		io.WriteString(w, sums)
	case "ssh", "ssh-keygen":
		if s.opts.DLDir == "" {
			writeError(w, http.StatusNotFound, "this server has no ssh binaries to give out")
			return
		}
		w.Header().Set("Content-Type", "application/octet-stream")
		http.ServeFile(w, r, filepath.Join(s.opts.DLDir, file))
	default:
		writeError(w, http.StatusNotFound, "no such download")
	}
}
