package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"time"

	"github.com/roobscoob/writ/internal/store"
	"golang.org/x/oauth2"
	"golang.org/x/oauth2/google"
)

// FCM pushes to approvers' phones through Firebase Cloud Messaging. The
// message carries only the grant ID: Google never sees what was asked for,
// and the app fetches the rest over the tailnet.
type FCM struct {
	store   *store.Store
	log     *slog.Logger
	project string
	tokens  oauth2.TokenSource
	http    *http.Client
}

// NewFCM reads a Firebase service account key.
func NewFCM(ctx context.Context, serviceAccountJSON []byte, st *store.Store, log *slog.Logger) (*FCM, error) {
	creds, err := google.CredentialsFromJSONWithType(ctx, serviceAccountJSON, google.ServiceAccount,
		"https://www.googleapis.com/auth/firebase.messaging")
	if err != nil {
		return nil, err
	}
	if creds.ProjectID == "" {
		return nil, fmt.Errorf("service account key has no project_id")
	}
	return &FCM{
		store: st, log: log, project: creds.ProjectID, tokens: creds.TokenSource,
		http: &http.Client{Timeout: 15 * time.Second},
	}, nil
}

func (f *FCM) GrantRequested(_ context.Context, g store.Grant) {
	f.push("grant_requested", g.ID, "Access request", "An agent is asking for SSH access")
}

func (f *FCM) GrantExtended(_ context.Context, g store.Grant, _ time.Time) {
	f.push("grant_extended", g.ID, "Access extended", "An agent extended its SSH access")
}

// GrantDecided tells every approver but the one who decided.
func (f *FCM) GrantDecided(_ context.Context, g store.Grant, by store.Approver) {
	f.push("grant_decided", g.ID, "Request decided", "Another of your devices decided an access request", by.ID)
}

// push sends every approver, except the ones given, a data message about a
// grant. It carries only the grant ID and generic text: Google never sees what
// was asked for, and the app fetches the rest over the tailnet. It doesn't
// hold up the caller's reply.
func (f *FCM) push(kind, grantID, title, body string, except ...int64) {
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		approvers, err := f.store.ListApprovers(ctx)
		if err != nil {
			f.log.Error("push: listing approvers", "err", err)
			return
		}
		sent := 0
		for _, a := range approvers {
			if a.PushToken == "" || !a.RevokedAt.IsZero() || slices.Contains(except, a.ID) {
				continue
			}
			sent++
			name, err := f.send(ctx, a.PushToken, map[string]string{
				"type": kind, "grant_id": grantID, "title": title, "body": body,
			})
			if err != nil {
				f.log.Error("push failed", "kind", kind, "approver", a.Name, "grant", grantID, "err", err)
				continue
			}
			f.log.Info("pushed", "kind", kind, "approver", a.Name, "grant", grantID, "message", name)
		}
		if sent == 0 && len(except) == 0 {
			f.log.Warn("no approver has a push token", "grant", grantID)
		}
	}()
}

// send pushes data to one device and returns FCM's name for the message.
func (f *FCM) send(ctx context.Context, deviceToken string, data map[string]string) (string, error) {
	token, err := f.tokens.Token()
	if err != nil {
		return "", err
	}
	body, _ := json.Marshal(map[string]any{"message": map[string]any{
		"token":   deviceToken,
		"data":    data,
		"android": map[string]any{"priority": "HIGH"},
	}})
	req, err := http.NewRequestWithContext(ctx, "POST",
		"https://fcm.googleapis.com/v1/projects/"+f.project+"/messages:send", bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	token.SetAuthHeader(req)
	resp, err := f.http.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if resp.StatusCode >= 300 {
		return "", fmt.Errorf("%s: %s", resp.Status, respBody)
	}
	var out struct {
		Name string `json:"name"`
	}
	json.Unmarshal(respBody, &out)
	return out.Name, nil
}

// bothNotifiers logs and pushes.
type bothNotifiers []Notifier

func (n bothNotifiers) GrantRequested(ctx context.Context, g store.Grant) {
	for _, x := range n {
		x.GrantRequested(ctx, g)
	}
}

func (n bothNotifiers) GrantExtended(ctx context.Context, g store.Grant, old time.Time) {
	for _, x := range n {
		x.GrantExtended(ctx, g, old)
	}
}

func (n bothNotifiers) GrantDecided(ctx context.Context, g store.Grant, by store.Approver) {
	for _, x := range n {
		x.GrantDecided(ctx, g, by)
	}
}

// WithPush adds FCM to the log notifier.
func WithPush(log *slog.Logger, f *FCM) Notifier {
	return bothNotifiers{LogNotifier{log}, f}
}
