//go:build integration

package service

import (
	"context"
	"database/sql"
	"io"
	"log/slog"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"

	"github.com/wnda-system/wids-backend/internal/config"
	"github.com/wnda-system/wids-backend/internal/gen/api"
	"github.com/wnda-system/wids-backend/internal/model"
	"github.com/wnda-system/wids-backend/internal/repository"
	"github.com/wnda-system/wids-backend/migrations"
)

func TestIngestStatusIntegration(t *testing.T) {
	url := os.Getenv("WIDS_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("WIDS_TEST_DATABASE_URL not set")
	}
	ctx := context.Background()
	sdb, err := sql.Open("pgx", url)
	if err != nil {
		t.Fatal(err)
	}
	defer sdb.Close()
	p, err := goose.NewProvider(goose.DialectPostgres, sdb, migrations.FS)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.DownTo(ctx, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Up(ctx); err != nil {
		t.Fatal(err)
	}
	pool, err := pgxpool.New(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	svc := New(repository.New(pool), nil, nil, config.Config{BlobDir: t.TempDir()}, nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
	id, _, err := svc.CreateDevice(ctx, "sensor-1")
	if err != nil {
		t.Fatal(err)
	}
	dev := &model.DevicePrincipal{ID: id, Name: "sensor-1"}

	if _, err := svc.GetDeviceStatus(ctx, id); err == nil {
		t.Fatal("status returned before any was sent")
	}
	now := time.Now().Unix()
	mk := func(at int64, power float64) api.SensorStatus {
		return api.SensorStatus{SentAt: at, Brain: &api.BrainStatus{Power: power, Level: "Ready", ATrusted: true}}
	}
	// newest, repeated, then an older one that must be ignored
	for _, st := range []api.SensorStatus{mk(now, 99.7), mk(now, 99.7), mk(now-60, 10)} {
		if err := svc.IngestStatus(ctx, dev, st); err != nil {
			t.Fatal(err)
		}
	}
	got, err := svc.GetDeviceStatus(ctx, id)
	if err != nil || got.Brain == nil || got.Brain.Power != 99.7 {
		t.Fatalf("got %+v err %v", got, err)
	}
	var n int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM device_status`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("rows=%d err=%v", n, err)
	}
	if err := svc.IngestStatus(ctx, dev, mk(now+86400, 1)); err == nil {
		t.Fatal("far-future status accepted")
	}

	if err := svc.IngestTraining(ctx, dev, api.TrainingInfo{Now: now}); err != nil {
		t.Fatal(err)
	}
	if tr, err := svc.GetDeviceTraining(ctx, id); err != nil || tr.Now != now {
		t.Fatalf("training %+v err %v", tr, err)
	}
}
