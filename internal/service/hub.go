package service

import (
	"context"
	"log/slog"
	"strconv"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/wnda-system/wids-backend/internal/gen/api"
)

// AlertLoader loads an alert by id.
type AlertLoader func(ctx context.Context, id int64) (api.Alert, error)

// Hub owns one dedicated connection that LISTENs on alert_changed and fans
// alerts out to SSE subscribers. Slow subscribers are dropped.
type Hub struct {
	dsn  string
	load AlertLoader
	log  *slog.Logger

	mu   sync.Mutex
	subs map[*Subscription]struct{}
}

// Subscription receives alerts on C. C is closed when the subscriber is
// unsubscribed or dropped for being slow.
type Subscription struct {
	C chan api.Alert
}

// NewHub creates a hub. Call Run to start listening.
func NewHub(dsn string, load AlertLoader, log *slog.Logger) *Hub {
	return &Hub{dsn: dsn, load: load, log: log, subs: map[*Subscription]struct{}{}}
}

const subBuffer = 32

// Subscribe registers a subscriber.
func (h *Hub) Subscribe() *Subscription {
	s := &Subscription{C: make(chan api.Alert, subBuffer)}
	h.mu.Lock()
	h.subs[s] = struct{}{}
	h.mu.Unlock()
	return s
}

// Unsubscribe removes a subscriber. Safe to call more than once.
func (h *Hub) Unsubscribe(s *Subscription) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if _, ok := h.subs[s]; ok {
		delete(h.subs, s)
		close(s.C)
	}
}

// Publish delivers a to all subscribers without blocking; a subscriber with
// a full buffer is dropped.
func (h *Hub) Publish(a api.Alert) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for s := range h.subs {
		select {
		case s.C <- a:
		default:
			delete(h.subs, s)
			close(s.C)
			h.log.Warn("sse subscriber dropped: too slow")
		}
	}
}

// SubscriberCount is for tests and metrics.
func (h *Hub) SubscriberCount() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.subs)
}

// Run listens until ctx ends, reconnecting with exponential backoff.
func (h *Hub) Run(ctx context.Context) {
	backoff := time.Second
	for ctx.Err() == nil {
		connected, err := h.listen(ctx)
		if ctx.Err() != nil {
			return
		}
		if connected {
			backoff = time.Second
		}
		h.log.Warn("alert listener disconnected", "err", err, "retry_in", backoff)
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
		backoff = min(backoff*2, 30*time.Second)
	}
}

func (h *Hub) listen(ctx context.Context) (connected bool, err error) {
	conn, err := pgx.Connect(ctx, h.dsn)
	if err != nil {
		return false, err
	}
	defer conn.Close(context.WithoutCancel(ctx))
	if _, err := conn.Exec(ctx, "LISTEN alert_changed"); err != nil {
		return false, err
	}
	h.log.Info("listening for alert changes")
	for {
		n, err := conn.WaitForNotification(ctx)
		if err != nil {
			return true, err
		}
		id, perr := strconv.ParseInt(n.Payload, 10, 64)
		if perr != nil {
			continue
		}
		a, lerr := h.load(ctx, id)
		if lerr != nil {
			h.log.Warn("load alert for sse failed", "id", id, "err", lerr)
			continue
		}
		h.Publish(a)
	}
}
