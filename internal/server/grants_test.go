package server

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/roobscoob/writ/internal/api"
	"github.com/roobscoob/writ/internal/grantcert"
)

// list gets the grants list, waiting for a change from tag.
func (e *env) list(tag, wait string) (int, string, []api.Grant) {
	e.t.Helper()
	req, _ := http.NewRequest("GET", e.url+"/api/grants?wait="+wait, nil)
	req.Header.Set("Authorization", "Bearer "+e.approver)
	if tag != "" {
		req.Header.Set("If-None-Match", tag)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		e.t.Error(err)
		return 0, "", nil
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	var grants []api.Grant
	if resp.StatusCode == http.StatusOK {
		if err := json.Unmarshal(body, &grants); err != nil {
			e.t.Error(err)
		}
	}
	return resp.StatusCode, resp.Header.Get("ETag"), grants
}

func TestListGrantsWaits(t *testing.T) {
	e := setup(t)
	agent := e.agent("claude")

	// Without a tag there's nothing to wait for.
	start := time.Now()
	code, tag, grants := e.list("", "30")
	if code != http.StatusOK || tag == "" || len(grants) != 0 || time.Since(start) > 5*time.Second {
		t.Fatalf("first list: %d %q %v after %s", code, tag, grants, time.Since(start))
	}
	// Nothing changes: 304 once the wait is over.
	if code, same, _ := e.list(tag, "1"); code != http.StatusNotModified || same != tag {
		t.Errorf("unchanged list: %d %q, want 304 %q", code, same, tag)
	}

	// Each kind of change ends a wait.
	during := func(what string, change func()) []api.Grant {
		t.Helper()
		go func() {
			time.Sleep(200 * time.Millisecond)
			change()
		}()
		start := time.Now()
		code, next, grants := e.list(tag, "20")
		if code != http.StatusOK || next == tag || time.Since(start) > 10*time.Second {
			t.Fatalf("%s: %d after %s", what, code, time.Since(start))
		}
		tag = next
		return grants
	}
	var id string
	grants = during("request", func() { id = e.request(agent) })
	if len(grants) != 1 || grants[0].State != "pending" {
		t.Fatalf("after the request: %+v", grants)
	}
	cert := e.sign(e.ca, grants[0].ID, func(t *grantcert.Terms) { t.ValidBefore = time.Now().Add(6 * time.Hour) })
	lease := time.Now().Add(4 * time.Second).Truncate(time.Second)
	grants = during("approval", func() {
		e.do("POST", "/api/grants/"+grants[0].ID+"/approve", e.approver, api.ApproveRequest{Certificate: cert, LeaseUntil: &lease}, http.StatusOK, nil)
	})
	if len(grants) != 1 || grants[0].State != "active" {
		t.Fatalf("after the approval: %+v", grants)
	}
	// Access running out ends one too, though nothing announces it.
	grants = during("expiry", func() {})
	if len(grants) != 0 {
		t.Fatalf("after the expiry: %+v", grants)
	}
	_ = id
}

func TestDecisionsAreAnnounced(t *testing.T) {
	rec := &recorder{}
	e := setupWith(t, rec)
	agent := e.agent("claude")
	denied, approved := e.request(agent), e.request(agent)
	e.do("POST", "/api/grants/"+denied+"/deny", e.approver, api.DenyRequest{}, http.StatusOK, nil)
	e.do("POST", "/api/grants/"+approved+"/approve", e.approver, api.ApproveRequest{Certificate: e.sign(e.ca, approved, nil)}, http.StatusOK, nil)
	// Losing the race to another device isn't a decision.
	e.do("POST", "/api/grants/"+approved+"/deny", e.approver, api.DenyRequest{}, http.StatusConflict, nil)
	e.do("POST", "/api/grants/"+approved+"/revoke", e.approver, api.RevokeRequest{}, http.StatusOK, nil)
	want := []string{denied + " denied by phone", approved + " approved by phone", approved + " revoked by phone"}
	if !slices.Equal(rec.decided, want) {
		t.Errorf("announced %q, want %q", rec.decided, want)
	}
}

func TestRepair(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	id := e.request(e.agent("claude"))
	e.do("POST", "/api/grants/"+id+"/deny", e.approver, api.DenyRequest{}, http.StatusOK, nil)

	// A name in use can't be taken, even with a code made before it was.
	if _, err := e.st.CreatePairingCode(ctx, "phone", time.Minute); err == nil {
		t.Error("made a pairing code for a name in use")
	}
	pair := func(code string, want int) (out api.PairResponse) {
		e.do("POST", "/api/pair", "", api.PairRequest{Code: code, CAKey: authorized(p384(t).PublicKey())}, want, &out)
		return
	}
	one, _ := e.st.CreatePairingCode(ctx, "macbook", time.Minute)
	two, _ := e.st.CreatePairingCode(ctx, "macbook", time.Minute)
	pair(one, http.StatusOK)
	pair(two, http.StatusConflict)

	// A revoked name can, more than once, and history keeps the old one.
	for range 2 {
		if err := e.st.RevokeApprover(ctx, "phone"); err != nil {
			t.Fatal(err)
		}
		code, err := e.st.CreatePairingCode(ctx, "phone", time.Minute)
		if err != nil {
			t.Fatal(err)
		}
		e.approver = pair(code, http.StatusOK).Token
	}
	var g api.Grant
	e.do("GET", "/api/grants/"+id, e.approver, nil, http.StatusOK, &g)
	if g.Approver != "phone (revoked #1)" {
		t.Errorf("the old decision is now by %q", g.Approver)
	}
}
