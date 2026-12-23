package server

import (
	"context"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/roobscoob/writ/internal/api"
	"github.com/roobscoob/writ/internal/grantcert"
	"github.com/roobscoob/writ/internal/store"
)

// recorder notes what approvers would have been told.
type recorder struct {
	mu       sync.Mutex
	extended []string
	decided  []string
}

func (r *recorder) GrantRequested(context.Context, store.Grant) {}

func (r *recorder) GrantExtended(_ context.Context, g store.Grant, old time.Time) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.extended = append(r.extended, g.ID+" "+old.UTC().Format(time.RFC3339)+" -> "+g.ExpiresAt.UTC().Format(time.RFC3339))
}

func (r *recorder) GrantDecided(_ context.Context, g store.Grant, by store.Approver) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.decided = append(r.decided, g.ID+" "+string(g.Status)+" by "+by.Name)
}

func TestExtend(t *testing.T) {
	rec := &recorder{}
	e := setupWith(t, rec)
	agent := e.agent("claude")
	id := e.request(agent)

	// Signed for six hours, leased for one: the agent can extend to six.
	ceiling := time.Now().Add(6 * time.Hour).Truncate(time.Second)
	lease := time.Now().Add(time.Hour).Truncate(time.Second)
	cert := e.sign(e.ca, id, func(t *grantcert.Terms) { t.ValidBefore = ceiling })
	tooLong := ceiling.Add(time.Minute)
	e.do("POST", "/api/grants/"+id+"/approve", e.approver, api.ApproveRequest{Certificate: cert, LeaseUntil: &tooLong}, http.StatusBadRequest, nil)
	var g api.Grant
	e.do("POST", "/api/grants/"+id+"/approve", e.approver, api.ApproveRequest{Certificate: cert, LeaseUntil: &lease}, http.StatusOK, &g)
	if !g.ExpiresAt.Equal(lease) || g.ExtendableUntil == nil || !g.ExtendableUntil.Equal(ceiling) {
		t.Fatalf("after approval: expires %v, extendable %v", g.ExpiresAt, g.ExtendableUntil)
	}
	if out, _ := call(t, agent, "check_ssh_request", map[string]any{"id": id}); !strings.Contains(out, "extend_ssh_access can move the end up to") {
		t.Errorf("report doesn't mention extending:\n%s", out)
	}

	// Within the ceiling: at once, and the approver hears of it.
	out, isErr := call(t, agent, "extend_ssh_access", map[string]any{"id": id, "duration": "3h", "reason": "the scrub is slow"})
	if isErr || !strings.Contains(out, "now lasts until") {
		t.Fatalf("extend: %s", out)
	}
	e.do("GET", "/api/grants/"+id, e.approver, nil, http.StatusOK, &g)
	if d := time.Until(*g.ExpiresAt); d < 2*time.Hour+50*time.Minute || d > 3*time.Hour+time.Minute {
		t.Errorf("lease now %s away", d)
	}
	if len(rec.extended) != 1 || !strings.HasPrefix(rec.extended[0], id) {
		t.Errorf("notified %q", rec.extended)
	}

	// Past the ceiling: refused, with the limit.
	if out, isErr := call(t, agent, "extend_ssh_access", map[string]any{"id": id, "duration": "8h", "reason": "x"}); !isErr || !strings.Contains(out, "the most this approval allows") {
		t.Errorf("past the ceiling: %s", out)
	}
	// Someone else's grant: no such thing.
	if out, isErr := call(t, e.agent("other"), "extend_ssh_access", map[string]any{"id": id, "duration": "2h", "reason": "x"}); !isErr {
		t.Errorf("another agent extended it: %s", out)
	}
	// After revocation: refused.
	e.do("POST", "/api/grants/"+id+"/revoke", e.approver, api.RevokeRequest{Reason: "done"}, http.StatusOK, nil)
	if out, isErr := call(t, agent, "extend_ssh_access", map[string]any{"id": id, "duration": "2h", "reason": "x"}); !isErr || !strings.Contains(out, "revoked") {
		t.Errorf("after revocation: %s", out)
	}
}

// A lease that has run out ends access even though the certificate hasn't.
func TestLeaseEndsAccess(t *testing.T) {
	e := setup(t)
	agent := e.agent("claude")
	id := e.request(agent)
	cert := e.sign(e.ca, id, func(t *grantcert.Terms) { t.ValidBefore = time.Now().Add(6 * time.Hour) })
	lease := time.Now().Add(2 * time.Second).Truncate(time.Second).Add(time.Second)
	e.do("POST", "/api/grants/"+id+"/approve", e.approver, api.ApproveRequest{Certificate: cert, LeaseUntil: &lease}, http.StatusOK, nil)
	time.Sleep(time.Until(lease) + 100*time.Millisecond)
	out, _ := call(t, agent, "check_ssh_request", map[string]any{"id": id})
	if !strings.Contains(out, "expired") {
		t.Errorf("after the lease: %s", out)
	}
	if out, isErr := call(t, agent, "extend_ssh_access", map[string]any{"id": id, "duration": "1h", "reason": "x"}); !isErr {
		t.Errorf("extended an expired lease: %s", out)
	}
}
