// Package repository wraps the sqlc queries and holds the hand-written SQL
// that sqlc cannot express (dynamic columns, batches, generate_series).
package repository

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/wnda-system/wids-backend/internal/gen/db"
	"github.com/wnda-system/wids-backend/internal/model"
)

// Repo is the database access object.
type Repo struct {
	Pool *pgxpool.Pool
	Q    *db.Queries
}

// New builds a Repo on a pool.
func New(pool *pgxpool.Pool) *Repo { return &Repo{Pool: pool, Q: db.New(pool)} }

// InTx runs fn in a transaction, committing when fn returns nil.
func (r *Repo) InTx(ctx context.Context, fn func(tx pgx.Tx, q *db.Queries) error) error {
	tx, err := r.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	if err := fn(tx, r.Q.WithTx(tx)); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// NotFound turns pgx.ErrNoRows into a model not-found error.
func NotFound(err error, what string) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return model.NotFound("%s not found", what)
	}
	return err
}
