package worker

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"

	"github.com/wnda-system/wids-backend/internal/gen/db"
	"github.com/wnda-system/wids-backend/internal/model"
	"github.com/wnda-system/wids-backend/internal/repository"
	"github.com/wnda-system/wids-backend/internal/storage"
)

// Deps are what the jobs need.
type Deps struct {
	Repo  *repository.Repo
	Store storage.BlobStore
	Log   *slog.Logger
	HTTP  *http.Client
	// River is set after the client is built; jobs use it to enqueue webhooks.
	River *river.Client[pgx.Tx]
}

// NewInsertOnlyClient builds a River client that can enqueue jobs but does not
// run them (used by `serve`).
func NewInsertOnlyClient(pool *pgxpool.Pool) (*river.Client[pgx.Tx], error) {
	return river.NewClient(riverpgxv5.New(pool), &river.Config{})
}

// NewClient builds the full worker client with workers and periodic jobs.
func NewClient(pool *pgxpool.Pool, d *Deps) (*river.Client[pgx.Tx], error) {
	if d.HTTP == nil {
		d.HTTP = &http.Client{Timeout: 10 * time.Second}
	}
	workers := river.NewWorkers()
	river.AddWorker(workers, &webhookWorker{d: d})
	river.AddWorker(workers, &offlineWorker{d: d})
	river.AddWorker(workers, &retentionWorker{d: d})
	c, err := river.NewClient(riverpgxv5.New(pool), &river.Config{
		Queues:  map[string]river.QueueConfig{river.QueueDefault: {MaxWorkers: 10}},
		Workers: workers,
		Logger:  d.Log,
		PeriodicJobs: []*river.PeriodicJob{
			river.NewPeriodicJob(river.PeriodicInterval(time.Minute),
				func() (river.JobArgs, *river.InsertOpts) { return OfflineCheckArgs{}, nil },
				&river.PeriodicJobOpts{ID: "offline_check", RunOnStart: true}),
			river.NewPeriodicJob(river.PeriodicInterval(time.Hour),
				func() (river.JobArgs, *river.InsertOpts) { return RetentionArgs{}, nil },
				&river.PeriodicJobOpts{ID: "retention", RunOnStart: true}),
		},
	})
	if err != nil {
		return nil, err
	}
	d.River = c
	return c, nil
}

// ---------------------------------------------------------------- webhook

type webhookWorker struct {
	river.WorkerDefaults[WebhookArgs]
	d *Deps
}

func (w *webhookWorker) Work(ctx context.Context, job *river.Job[WebhookArgs]) error {
	st, err := w.d.Repo.Q.GetSettings(ctx)
	if err != nil {
		return err
	}
	if !st.WebhookEnabled || st.WebhookUrl == nil || *st.WebhookUrl == "" {
		return nil
	}
	row, err := w.d.Repo.Q.GetAlert(ctx, job.Args.AlertID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil // alert deleted; nothing to send
	}
	if err != nil {
		return err
	}
	body, err := json.Marshal(model.AlertFromRow(row))
	if err != nil {
		return err
	}
	cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(cctx, http.MethodPost, *st.WebhookUrl, bytes.NewReader(body))
	if err != nil {
		return river.JobCancel(err) // bad URL will never succeed
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "wids-webhook/1")
	resp, err := w.d.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return fmt.Errorf("webhook returned status %d", resp.StatusCode)
	}
	return nil
}

// ---------------------------------------------------------------- offline

type offlineWorker struct {
	river.WorkerDefaults[OfflineCheckArgs]
	d *Deps
}

func (w *offlineWorker) Work(ctx context.Context, _ *river.Job[OfflineCheckArgs]) error {
	if _, err := w.d.Repo.Q.ExpireCaptures(ctx); err != nil {
		return err
	}
	ids, err := w.d.Repo.Q.ListOfflineDevices(ctx)
	if err != nil {
		return err
	}
	for _, id := range ids {
		eid := fmt.Sprintf("offline-%d", time.Now().Unix())
		err := w.d.Repo.InTx(ctx, func(tx pgx.Tx, q *db.Queries) error {
			alertID, ierr := q.InsertSystemAlert(ctx, db.InsertSystemAlertParams{DeviceID: id, EdgeEventID: eid})
			if ierr != nil && !errors.Is(ierr, pgx.ErrNoRows) {
				return ierr
			}
			if err := q.MarkOfflineAlerted(ctx, id); err != nil {
				return err
			}
			if ierr != nil { // event id already exists: skip the webhook
				return nil
			}
			_, err := w.d.River.InsertTx(ctx, tx, WebhookArgs{AlertID: alertID}, nil)
			return err
		})
		if err != nil {
			w.d.Log.Error("offline check failed", "device_id", id, "err", err)
		}
	}
	return nil
}

// -------------------------------------------------------------- retention

type retentionWorker struct {
	river.WorkerDefaults[RetentionArgs]
	d *Deps
}

func (w *retentionWorker) Work(ctx context.Context, _ *river.Job[RetentionArgs]) error {
	st, err := w.d.Repo.Q.GetSettings(ctx)
	if err != nil {
		return err
	}
	var total int64
	for ctx.Err() == nil {
		n, err := w.d.Repo.Q.DeleteOldFeatures(ctx, st.RetentionFeaturesDays)
		if err != nil {
			return err
		}
		total += n
		if n < 10000 {
			break
		}
	}
	blobs := 0
	for ctx.Err() == nil {
		rows, err := w.d.Repo.Q.ListExpiredBlobs(ctx)
		if err != nil {
			return err
		}
		if len(rows) == 0 {
			break
		}
		for _, b := range rows {
			if err := w.d.Store.Delete(ctx, b.StorageKey); err != nil {
				return err
			}
			if err := w.d.Repo.Q.DeleteBlob(ctx, b.ID); err != nil {
				return err
			}
			blobs++
		}
	}
	sessions, err := w.d.Repo.Q.DeleteExpiredSessions(ctx)
	if err != nil {
		return err
	}
	w.d.Log.Info("retention done", "feature_rows", total, "blobs", blobs, "sessions", sessions)
	return nil
}
