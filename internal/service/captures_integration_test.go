//go:build integration

package service

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"io"
	"log/slog"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"

	"github.com/wnda-system/wids-backend/internal/config"
	"github.com/wnda-system/wids-backend/internal/gen/api"
	"github.com/wnda-system/wids-backend/internal/model"
	"github.com/wnda-system/wids-backend/internal/repository"
	"github.com/wnda-system/wids-backend/internal/storage"
	"github.com/wnda-system/wids-backend/migrations"
)

func TestCaptureLifecycleIntegration(t *testing.T) {
	url := os.Getenv("WIDS_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("WIDS_TEST_DATABASE_URL not set")
	}
	ctx := context.Background()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	refuse := func(what string, err error) {
		t.Helper()
		if err == nil {
			t.Fatalf("%s was accepted", what)
		}
	}
	sdb, err := sql.Open("pgx", url)
	must(err)
	defer sdb.Close()
	p, err := goose.NewProvider(goose.DialectPostgres, sdb, migrations.FS)
	must(err)
	_, err = p.DownTo(ctx, 0)
	must(err)
	_, err = p.Up(ctx)
	must(err)
	pool, err := pgxpool.New(ctx, url)
	must(err)
	defer pool.Close()
	dir := t.TempDir()
	store, err := storage.NewLocalFS(dir)
	must(err)
	svc := New(repository.New(pool), store, nil, config.Config{BlobDir: dir}, nil, slog.New(slog.NewTextHandler(io.Discard, nil)))

	id, _, err := svc.CreateDevice(ctx, "sensor-1")
	must(err)
	otherID, _, err := svc.CreateDevice(ctx, "sensor-2")
	must(err)
	dev, other := &model.DevicePrincipal{ID: id}, &model.DevicePrincipal{ID: otherID}
	var uid int64
	must(pool.QueryRow(ctx, `INSERT INTO users (username, password_hash, role) VALUES ('boss','x','admin') RETURNING id`).Scan(&uid))
	boss := &model.Principal{ID: uid, Username: "boss", Role: model.RoleAdmin}
	req := api.CaptureCreate{DeviceId: id, Profile: api.CaptureField, Channel: 100, Width: api.WidthHT40Plus, DurationS: 60}

	_, err = svc.CreateCapture(ctx, boss, req)
	refuse("capture on an offline sensor", err)
	_, err = pool.Exec(ctx, `UPDATE devices SET last_seen = now()`)
	must(err)

	// cancel while queued: the device can no longer claim it
	c, err := svc.CreateCapture(ctx, boss, req)
	must(err)
	_, err = svc.CreateCapture(ctx, boss, req)
	refuse("second open capture", err)
	c, err = svc.StopCapture(ctx, boss, c.Id)
	must(err)
	if c.State != api.CaptureCancelled {
		t.Fatalf("state %s", c.State)
	}
	refuse("claim of a cancelled capture", svc.ReportCapture(ctx, dev, c.Id, api.CaptureReport{State: api.CaptureStarting}))

	c, err = svc.CreateCapture(ctx, boss, req)
	must(err)
	job, err := svc.PollCapture(ctx, dev)
	must(err)
	if job.Capture == nil || job.Capture.Id != c.Id {
		t.Fatalf("poll %+v", job)
	}
	if j, _ := svc.PollCapture(ctx, other); j.Capture != nil {
		t.Fatal("another device sees the capture")
	}
	refuse("report by another device", svc.ReportCapture(ctx, other, c.Id, api.CaptureReport{State: api.CaptureStarting}))
	must(svc.ReportCapture(ctx, dev, c.Id, api.CaptureReport{State: api.CaptureStarting}))
	refuse("second claim", svc.ReportCapture(ctx, dev, c.Id, api.CaptureReport{State: api.CaptureStarting}))
	mark := api.CaptureMarkCreate{Attack: api.AttackDeauth, Pmf: api.PmfOff}
	_, err = svc.StartCaptureMark(ctx, boss, c.Id, mark)
	refuse("mark before recording", err)
	n := int64(42)
	must(svc.ReportCapture(ctx, dev, c.Id, api.CaptureReport{State: api.CaptureCapturing, Packets: &n}))
	_, err = svc.StartCaptureMark(ctx, boss, c.Id, mark)
	must(err)
	_, err = svc.StartCaptureMark(ctx, boss, c.Id, mark)
	refuse("two running marks", err)

	data := "packets"
	h := sha256.Sum256([]byte(data))
	sum := hex.EncodeToString(h[:])
	refuse("upload while recording", svc.UploadCaptureFile(ctx, dev, c.Id, sum, strings.NewReader(data)))
	must(svc.ReportCapture(ctx, dev, c.Id, api.CaptureReport{State: api.CaptureSaving}))
	refuse("corrupt upload", svc.UploadCaptureFile(ctx, dev, c.Id, sum, strings.NewReader("other")))
	refuse("upload by another device", svc.UploadCaptureFile(ctx, other, c.Id, sum, strings.NewReader(data)))
	must(svc.UploadCaptureFile(ctx, dev, c.Id, sum, strings.NewReader(data)))
	must(svc.UploadCaptureFile(ctx, dev, c.Id, sum, strings.NewReader(data))) // repeat
	must(svc.ReportCapture(ctx, dev, c.Id, api.CaptureReport{State: api.CaptureDone}))
	resumed := true
	must(svc.ReportCapture(ctx, dev, c.Id, api.CaptureReport{State: api.CaptureDone, DetectionResumed: &resumed}))

	list, err := svc.ListCaptures(ctx)
	must(err)
	got := list[0]
	if len(list) != 2 || got.State != api.CaptureDone || !got.FileAvailable || got.Packets != 42 ||
		len(got.Marks) != 1 || got.Marks[0].End == nil || got.DetectionResumed == nil || !*got.DetectionResumed {
		t.Fatalf("got %+v", got)
	}
	rc, _, _, err := svc.OpenCaptureFile(ctx, boss, c.Id)
	must(err)
	b, _ := io.ReadAll(rc)
	_ = rc.Close()
	if string(b) != data {
		t.Fatalf("downloaded %q", b)
	}
	// The viewer-accessible evidence endpoint must not serve captures.
	var blobID int64
	must(pool.QueryRow(ctx, `SELECT blob_id FROM captures WHERE id=$1`, c.Id).Scan(&blobID))
	_, _, _, err = svc.OpenBlob(ctx, blobID)
	refuse("capture through the evidence endpoint", err)

	// an unclaimed capture expires
	c, err = svc.CreateCapture(ctx, boss, req)
	must(err)
	_, err = pool.Exec(ctx, `UPDATE captures SET created_at = now() - interval '3 minutes' WHERE id=$1`, c.Id)
	must(err)
	if n, err := svc.Repo.Q.ExpireCaptures(ctx); err != nil || n != 1 {
		t.Fatalf("expired %d %v", n, err)
	}
	_, err = p.DownTo(ctx, 2) // the down migration works with data present
	must(err)
}
