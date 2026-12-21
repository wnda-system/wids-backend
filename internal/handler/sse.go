package handler

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"github.com/wnda-system/wids-backend/internal/gen/api"
)

// SSEPingInterval is how often a comment line keeps proxies from timing out.
const SSEPingInterval = 20 * time.Second

// sseResponse implements api.StreamAlertsResponseObject. It blocks in
// VisitStreamAlertsResponse until the client goes away or the hub drops it.
type sseResponse struct {
	ctx    context.Context
	events <-chan api.Alert
	ping   time.Duration
	done   func()
}

func (r sseResponse) VisitStreamAlertsResponse(w http.ResponseWriter) error {
	if r.done != nil {
		defer r.done()
	}
	rc := http.NewResponseController(w)
	_ = rc.SetWriteDeadline(time.Time{}) // best effort: no write deadline for a long-lived stream
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-cache")
	h.Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	if _, err := fmt.Fprint(w, ": connected\n\n"); err != nil {
		return nil
	}
	_ = rc.Flush()

	ping := r.ping
	if ping <= 0 {
		ping = SSEPingInterval
	}
	t := time.NewTicker(ping)
	defer t.Stop()
	for {
		select {
		case <-r.ctx.Done():
			return nil
		case a, ok := <-r.events:
			if !ok { // dropped by the hub: let the client reconnect
				return nil
			}
			b, err := json.Marshal(a)
			if err != nil {
				continue
			}
			if _, err := fmt.Fprintf(w, "event: alert\ndata: %s\n\n", b); err != nil {
				return nil
			}
			_ = rc.Flush()
		case <-t.C:
			if _, err := fmt.Fprint(w, ": ping\n\n"); err != nil {
				return nil
			}
			_ = rc.Flush()
		}
	}
}
