// Package service holds the business rules between the HTTP handlers and the
// repository.
package service

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/riverqueue/river"

	"github.com/wnda-system/wids-backend/internal/config"
	"github.com/wnda-system/wids-backend/internal/gen/db"
	"github.com/wnda-system/wids-backend/internal/model"
	"github.com/wnda-system/wids-backend/internal/repository"
	"github.com/wnda-system/wids-backend/internal/storage"
)

// Service bundles the dependencies of every use case.
type Service struct {
	Repo    *repository.Repo
	Store   storage.BlobStore
	River   *river.Client[pgx.Tx]
	Cfg     config.Config
	Hub     *Hub
	Limiter *RateLimiter
	Log     *slog.Logger
}

// New builds the service. River may be an insert-only client.
func New(repo *repository.Repo, store storage.BlobStore, rc *river.Client[pgx.Tx], cfg config.Config, hub *Hub, log *slog.Logger) *Service {
	return &Service{Repo: repo, Store: store, River: rc, Cfg: cfg, Hub: hub, Limiter: NewRateLimiter(10, 5*time.Minute), Log: log}
}

// audit writes an audit_log row using q (a transaction when atomicity matters).
func audit(ctx context.Context, q *db.Queries, actor *model.Principal, action, target string, details map[string]any) error {
	if details == nil {
		details = map[string]any{}
	}
	raw, _ := json.Marshal(details)
	p := db.InsertAuditParams{Action: action, Target: target, Details: raw}
	if actor != nil {
		p.UserID = &actor.ID
		p.Username = &actor.Username
	}
	return q.InsertAudit(ctx, p)
}

func isUniqueViolation(err error) bool {
	var pe *pgconn.PgError
	return errors.As(err, &pe) && pe.Code == "23505"
}
