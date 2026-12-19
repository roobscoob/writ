package outpost

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/roobscoob/writ/internal/api"
)

// client talks to the writ server's outpost API.
type client struct {
	base  string
	token string
	http  *http.Client
}

func newClient(base, token string) *client {
	return &client{base: base, token: token, http: &http.Client{Timeout: 20 * time.Second}}
}

// httpError is a response the server gave, as opposed to not reaching it.
type httpError struct {
	Status  int
	Message string
}

func (e *httpError) Error() string { return e.Message }

func (c *client) do(ctx context.Context, method, path string, body, out any) error {
	data, err := json.Marshal(body)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, bytes.NewReader(data))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+c.token)
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	respBody, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode >= 300 {
		var e api.Error
		msg := strings.TrimSpace(string(respBody))
		if json.Unmarshal(respBody, &e) == nil && e.Error != "" {
			msg = e.Error
		}
		return &httpError{Status: resp.StatusCode, Message: fmt.Sprintf("writ server: %s", msg)}
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(respBody, out)
}

func (c *client) hello(ctx context.Context, h api.OutpostHello) error {
	return c.do(ctx, "PUT", "/api/outpost/machine", h, nil)
}

func (c *client) open(ctx context.Context, req api.OpenSession) (string, error) {
	var out api.OpenedSession
	err := c.do(ctx, "POST", "/api/outpost/sessions", req, &out)
	return out.ID, err
}

func (c *client) events(ctx context.Context, id string, events []api.Event) (api.EventAck, error) {
	var ack api.EventAck
	err := c.do(ctx, "POST", "/api/outpost/sessions/"+id+"/events", api.EventBatch{Events: events}, &ack)
	return ack, err
}

func (c *client) end(ctx context.Context, id string, req api.EndSession) error {
	return c.do(ctx, "POST", "/api/outpost/sessions/"+id+"/end", req, nil)
}
