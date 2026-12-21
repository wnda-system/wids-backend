//go:build integration

package service

import (
	"context"
	"database/sql"
	"io"
	"log/slog"
	"os"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"

	"github.com/wnda-system/wids-backend/internal/config"
	"github.com/wnda-system/wids-backend/internal/gen/api"
	"github.com/wnda-system/wids-backend/internal/model"
	"github.com/wnda-system/wids-backend/internal/repository"
	"github.com/wnda-system/wids-backend/migrations"
)

// Run with: WIDS_TEST_DATABASE_URL=postgres://... go test -tags integration ./internal/service
// The database is reset (goose down/up), so use a scratch database.
func TestIngestAlertsUpsertIntegration(t *testing.T) {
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
	peak := 0.5
	mk := func(end int64, peak float64) api.EdgeAlertBatch {
		return api.EdgeAlertBatch{Alerts: []api.EdgeAlert{{
			EdgeEventId: "e1", Start: 1_800_000_000, End: end, Seconds: int(end - 1_800_000_000),
			Detector: api.DetectorB, Types: []string{"Deauth flood"}, Confidence: api.ConfidenceRule, PeakScore: &peak,
		}}}
	}
	if n, err := svc.IngestAlerts(ctx, dev, mk(1_800_000_005, peak)); err != nil || n != 1 {
		t.Fatalf("first ingest: %d %v", n, err)
	}
	actor := &model.Principal{ID: 0, Username: "tester", Role: model.RoleAdmin}
	_ = actor
	if _, err := pool.Exec(ctx, `UPDATE alerts SET status='acknowledged'`); err != nil {
		t.Fatal(err)
	}
	if n, err := svc.IngestAlerts(ctx, dev, mk(1_800_000_010, 0.2)); err != nil || n != 1 {
		t.Fatalf("second ingest: %d %v", n, err)
	}
	var status string
	var seconds int
	var gotPeak float64
	if err := pool.QueryRow(ctx, `SELECT status::text, seconds, peak_score FROM alerts`).Scan(&status, &seconds, &gotPeak); err != nil {
		t.Fatal(err)
	}
	if status != "acknowledged" || seconds != 10 || gotPeak != 0.5 {
		t.Fatalf("status=%s seconds=%d peak=%v", status, seconds, gotPeak)
	}
	bad := mk(1_800_000_020, 0.1)
	bad.Alerts[0].Detector = api.DetectorSystem
	if _, err := svc.IngestAlerts(ctx, dev, bad); err == nil {
		t.Fatal("system detector accepted")
	}
}
