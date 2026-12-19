package server

import (
	"encoding/json"
	"io"
	"net/http"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/roobscoob/writ/internal/store"
)

func TestHistoryTickets(t *testing.T) {
	e := setup(t)
	agent := e.agent("claude")
	out, isErr := call(t, agent, "get_history_access", nil)
	if isErr {
		t.Fatal(out)
	}
	ticket := regexp.MustCompile(`writ_history_[0-9]+_[a-z2-7]+`).FindString(out)
	if ticket == "" || !strings.Contains(out, "/api/history/sessions") {
		t.Fatalf("no ticket or URLs:\n%s", out)
	}
	get := func(token string) int {
		req, _ := http.NewRequest("GET", e.url+"/api/history/grants", nil)
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	if c := get(ticket); c != 200 {
		t.Errorf("with ticket: %d", c)
	}
	if c := get(""); c != 401 {
		t.Errorf("without auth: %d", c)
	}
	// Forged, tampered and expired tickets don't work.
	if c := get(ticket[:len(ticket)-2] + "aa"); c != 401 {
		t.Errorf("tampered: %d", c)
	}
	srv := New(e.st, Options{})
	old, _, _ := srv.historyTicket(time.Now().Add(-2 * time.Hour))
	if c := get(old); c != 401 {
		t.Errorf("expired: %d", c)
	}
	// An approver's token isn't an agent's.
	if c := get(e.approver); c != 401 {
		t.Errorf("approver token: %d", c)
	}
}

func TestHistoryContent(t *testing.T) {
	e := setup(t)
	agent := e.agent("claude")
	_, token, _ := e.st.CreateAgent(t.Context(), "reader")
	id := e.request(agent)
	ctx := t.Context()
	g, _ := e.st.Grant(ctx, id)
	sess, err := e.st.CreateSession(ctx, store.Session{GrantID: g.ID, Machine: "box", ClientAddr: "x", Command: "ls /; echo oops >&2"})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	e.st.AppendEvents(ctx, sess.ID, []store.Event{
		{Seq: 1, Time: now, Kind: "stdout", Data: []byte("bin\nnix\n")},
		{Seq: 2, Time: now, Kind: "stderr", Data: []byte("oops\n")},
		{Seq: 3, Time: now, Kind: "stdout", Data: []byte{0xff, 'x', '\n'}},
	})
	zero := 0
	e.st.EndSession(ctx, sess.ID, &zero, "")

	get := func(path string) string {
		req, _ := http.NewRequest("GET", e.url+path, nil)
		req.Header.Set("Authorization", "Bearer "+token) // another agent: history is everyone's
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != 200 {
			t.Fatalf("%s: %d %s", path, resp.StatusCode, body)
		}
		return string(body)
	}
	var sessions struct {
		Sessions []historySession `json:"sessions"`
	}
	json.Unmarshal([]byte(get("/api/history/sessions?machine=box")), &sessions)
	if len(sessions.Sessions) != 1 || sessions.Sessions[0].Agent != "claude" || *sessions.Sessions[0].ExitStatus != 0 {
		t.Errorf("sessions: %+v", sessions)
	}
	text := get("/api/history/sessions/" + sess.ID + "?format=text")
	for _, want := range []string{"on box, grant " + id + " (claude)", ", exit 0", "$ ls /; echo oops >&2\nbin\nnix\n[stderr] oops\n", "\uFFFDx\n"} {
		if !strings.Contains(text, want) {
			t.Errorf("transcript lacks %q:\n%s", want, text)
		}
	}
	var ev struct {
		Events []historyEvent `json:"events"`
	}
	json.Unmarshal([]byte(get("/api/history/sessions/"+sess.ID)), &ev)
	if len(ev.Events) != 3 || ev.Events[0].Text == nil || ev.Events[2].Base64 == nil {
		t.Errorf("events: %+v", ev.Events)
	}
	if !strings.Contains(get("/api/history/grants?agent=claude"), `"id":"`+id+`"`) {
		t.Error("grant missing from history")
	}
	if strings.Contains(get("/api/history/grants?machine=nowhere"), id) {
		t.Error("machine filter let it through")
	}
}
