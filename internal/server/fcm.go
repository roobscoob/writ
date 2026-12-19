package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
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
	// Not on the agent's request: a slow push mustn't hold up its reply.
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
			if a.PushToken == "" || !a.RevokedAt.IsZero() {
				continue
			}
			sent++
			name, err := f.send(ctx, a.PushToken, g)
			if err != nil {
				f.log.Error("push failed", "approver", a.Name, "grant", g.ID, "err", err)
				continue
			}
			f.log.Info("pushed", "approver", a.Name, "grant", g.ID, "message", name)
		}
		if sent == 0 {
			f.log.Warn("no approver has a push token", "grant", g.ID)
		}
	}()
}

// send pushes to one device and returns FCM's name for the message.
func (f *FCM) send(ctx context.Context, deviceToken string, g store.Grant) (string, error) {
	token, err := f.tokens.Token()
	if err != nil {
		return "", err
	}
	body, _ := json.Marshal(map[string]any{"message": map[string]any{
		"token": deviceToken,
		"data": map[string]string{
			"type":     "grant_requested",
			"grant_id": g.ID,
			"title":    "Access request",
			"body":     "An agent is asking for SSH access",
		},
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

// WithPush adds FCM to the log notifier.
func WithPush(log *slog.Logger, f *FCM) Notifier {
	return bothNotifiers{LogNotifier{log}, f}
}
