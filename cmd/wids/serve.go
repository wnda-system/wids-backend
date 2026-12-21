package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"

	"github.com/wnda-system/wids-backend/internal/config"
	"github.com/wnda-system/wids-backend/internal/handler"
	"github.com/wnda-system/wids-backend/internal/repository"
	"github.com/wnda-system/wids-backend/internal/service"
	"github.com/wnda-system/wids-backend/internal/storage"
	"github.com/wnda-system/wids-backend/internal/worker"
)

type app struct {
	cfg  config.Config
	log  *slog.Logger
	pool *pgxpool.Pool
	repo *repository.Repo
}

func setup(ctx context.Context) (*app, error) {
	cfg, err := config.Load()
	if err != nil {
		return nil, err
	}
	log := slog.New(slog.NewJSONHandler(os.Stderr, &slog.HandlerOptions{Level: cfg.Level()}))
	slog.SetDefault(log)
	pool, err := pgxpool.New(ctx, cfg.DatabaseURL)
	if err != nil {
		return nil, fmt.Errorf("database: %w", err)
	}
	return &app{cfg: cfg, log: log, pool: pool, repo: repository.New(pool)}, nil
}

func cmdServe(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("serve", flag.ExitOnError)
	withWorker := fs.Bool("with-worker", false, "also run the job worker in this process")
	_ = fs.Parse(args)

	a, err := setup(ctx)
	if err != nil {
		return err
	}
	defer a.pool.Close()
	store, err := storage.NewLocalFS(a.cfg.BlobDir)
	if err != nil {
		return err
	}

	var rc *river.Client[pgx.Tx]
	deps := &worker.Deps{Repo: a.repo, Store: store, Log: a.log}
	if *withWorker {
		rc, err = worker.NewClient(a.pool, deps)
	} else {
		rc, err = worker.NewInsertOnlyClient(a.pool)
	}
	if err != nil {
		return err
	}
	svc := service.New(a.repo, store, rc, a.cfg, nil, a.log)
	svc.Hub = service.NewHub(a.cfg.DatabaseURL, svc.LoadAlert, a.log)

	engine, err := handler.NewRouter(&handler.Handler{Svc: svc, Cfg: a.cfg}, svc, a.log)
	if err != nil {
		return err
	}
	srv := &http.Server{
		Addr: a.cfg.ListenAddr, Handler: engine,
		ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 120 * time.Second,
		BaseContext: func(net.Listener) context.Context { return ctx }, // SSE ends on shutdown
	}

	go svc.Hub.Run(ctx)
	if *withWorker {
		if err := rc.Start(ctx); err != nil {
			return err
		}
	}
	errc := make(chan error, 1)
	go func() {
		a.log.Info("listening", "addr", a.cfg.ListenAddr, "origins", a.cfg.Origins())
		errc <- srv.ListenAndServe()
	}()
	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
	}
	a.log.Info("shutting down")
	sctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	err = srv.Shutdown(sctx)
	if *withWorker {
		if serr := rc.Stop(sctx); serr != nil && err == nil {
			err = serr
		}
	}
	if errors.Is(err, http.ErrServerClosed) {
		err = nil
	}
	return err
}

func cmdWorker(ctx context.Context, _ []string) error {
	a, err := setup(ctx)
	if err != nil {
		return err
	}
	defer a.pool.Close()
	store, err := storage.NewLocalFS(a.cfg.BlobDir)
	if err != nil {
		return err
	}
	rc, err := worker.NewClient(a.pool, &worker.Deps{Repo: a.repo, Store: store, Log: a.log})
	if err != nil {
		return err
	}
	if err := rc.Start(ctx); err != nil {
		return err
	}
	a.log.Info("worker started")
	<-ctx.Done()
	a.log.Info("worker stopping")
	sctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	return rc.Stop(sctx)
}
