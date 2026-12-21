package handler

import (
	"bufio"
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/wnda-system/wids-backend/internal/config"
	"github.com/wnda-system/wids-backend/internal/gen/api"
	"github.com/wnda-system/wids-backend/internal/model"
)

func TestSSEResponse(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	ch := make(chan api.Alert, 2)
	ch <- api.Alert{Id: 7, Types: []string{"Deauth flood"}}
	done := false
	resp := sseResponse{ctx: ctx, events: ch, ping: 20 * time.Millisecond, done: func() { done = true }}
	rec := httptest.NewRecorder()
	finished := make(chan error, 1)
	go func() { finished <- resp.VisitStreamAlertsResponse(rec) }()
	time.Sleep(120 * time.Millisecond) // let an event and a few pings go out
	cancel()
	if err := <-finished; err != nil {
		t.Fatal(err)
	}
	if !done {
		t.Error("done callback not called")
	}
	h := rec.Header()
	if h.Get("Content-Type") != "text/event-stream" || h.Get("Cache-Control") != "no-cache" || h.Get("X-Accel-Buffering") != "no" {
		t.Errorf("headers: %v", h)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "event: alert\ndata: {") || !strings.Contains(body, `"id":7`) {
		t.Errorf("no alert event: %q", body)
	}
	if !strings.Contains(body, ": ping\n\n") {
		t.Errorf("no ping: %q", body)
	}
	sc := bufio.NewScanner(strings.NewReader(body))
	for sc.Scan() {
		if strings.HasPrefix(sc.Text(), "data: ") && strings.Contains(sc.Text(), "\n") {
			t.Error("data must be one line")
		}
	}
}

func TestSSEEndsWhenChannelClosed(t *testing.T) {
	ch := make(chan api.Alert)
	close(ch)
	resp := sseResponse{ctx: context.Background(), events: ch}
	if err := resp.VisitStreamAlertsResponse(httptest.NewRecorder()); err != nil {
		t.Fatal(err)
	}
}

type fakeAuth struct{}

func (fakeAuth) AuthenticateSession(context.Context, string) (*model.Principal, error) {
	return nil, model.Unauthorized("authentication required")
}
func (fakeAuth) AuthenticateDevice(context.Context, string) (*model.DevicePrincipal, error) {
	return nil, model.Unauthorized("authentication required")
}

func testRouter(t *testing.T) http.Handler {
	t.Helper()
	h := &Handler{Cfg: config.Config{PublicOrigin: "https://localhost, https://10.0.0.5"}}
	r, err := NewRouter(h, fakeAuth{}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func do(r http.Handler, method, path, body string, hdr map[string]string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func TestRouterGuards(t *testing.T) {
	r := testRouter(t)
	json := map[string]string{"Content-Type": "application/json"}
	withOrigin := map[string]string{"Content-Type": "application/json", "Origin": "https://10.0.0.5"}
	login := `{"username":"a","password":"b"}`

	if w := do(r, "POST", "/api/v1/auth/login", login, json); w.Code != 403 {
		t.Errorf("login without Origin: %d", w.Code)
	}
	if w := do(r, "POST", "/api/v1/auth/login", `{"username":""}`, withOrigin); w.Code != 400 {
		t.Errorf("invalid login body: %d %s", w.Code, w.Body)
	}
	if w := do(r, "GET", "/api/v1/auth/me", "", nil); w.Code != 401 {
		t.Errorf("me without cookie: %d", w.Code)
	} else if ct := w.Header().Get("Content-Type"); ct != "application/problem+json" {
		t.Errorf("content type %q", ct)
	}
	if w := do(r, "POST", "/api/v1/ingest/alerts", `{"alerts":[]}`, json); w.Code != 400 {
		t.Errorf("empty alerts batch should fail validation, got %d", w.Code)
	}
	if w := do(r, "POST", "/api/v1/ingest/features", `{"feature_version":1,"windows":[{"win":1,"features":{}}]}`, json); w.Code != 401 {
		t.Errorf("ingest without key: %d", w.Code)
	}
	if w := do(r, "GET", "/api/v1/healthz", "", nil); w.Code != 200 {
		t.Errorf("healthz: %d", w.Code)
	}
}

func TestChunkParamsValidatedByHand(t *testing.T) {
	r := testRouter(t)
	sha := strings.Repeat("a", 64)
	cases := []struct {
		name, path string
		hdr        map[string]string
		want       int
	}{
		{"bad chunk id", "/api/v1/ingest/chunks/a..b?alert_event_id=e&start=1&end=2", map[string]string{"X-Content-SHA256": sha}, 400},
		{"bad sha", "/api/v1/ingest/chunks/ok?alert_event_id=e&start=1&end=2", map[string]string{"X-Content-SHA256": "zz"}, 400},
		{"missing event id", "/api/v1/ingest/chunks/ok?start=1&end=2", map[string]string{"X-Content-SHA256": sha}, 400},
		{"valid params reach auth", "/api/v1/ingest/chunks/ok?alert_event_id=e&start=1&end=2", map[string]string{"X-Content-SHA256": sha}, 401},
	}
	for _, tc := range cases {
		if w := do(r, "PUT", tc.path, "data", tc.hdr); w.Code != tc.want {
			t.Errorf("%s: got %d want %d (%s)", tc.name, w.Code, tc.want, w.Body)
		}
	}
}
