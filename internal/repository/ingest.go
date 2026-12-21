package repository

import (
	"context"
	"encoding/json"
	"time"

	"github.com/jackc/pgx/v5"
)

// FeatureRow is one feature window ready to store.
type FeatureRow struct {
	Win      int64
	Features json.RawMessage
	AScore   *float64
	AAlert   bool
	BAlert   bool
}

const upsertFeature = `
INSERT INTO feature_windows (device_id, ts, feature_version, features, a_score, a_alert, b_alert)
VALUES ($1, to_timestamp($2::bigint), $3, $4, $5, $6, $7)
ON CONFLICT (device_id, ts) DO UPDATE SET
    feature_version = EXCLUDED.feature_version, features = EXCLUDED.features,
    a_score = EXCLUDED.a_score, a_alert = EXCLUDED.a_alert, b_alert = EXCLUDED.b_alert`

// UpsertFeatures stores windows in one batch.
func (r *Repo) UpsertFeatures(ctx context.Context, deviceID int64, version int, rows []FeatureRow) error {
	if len(rows) == 0 {
		return nil
	}
	b := &pgx.Batch{}
	for _, w := range rows {
		b.Queue(upsertFeature, deviceID, w.Win, version, w.Features, w.AScore, w.AAlert, w.BAlert)
	}
	br := r.Pool.SendBatch(ctx, b)
	defer br.Close()
	for range rows {
		if _, err := br.Exec(); err != nil {
			return err
		}
	}
	return br.Close()
}

// AlertRow is an edge alert ready to store.
type AlertRow struct {
	EdgeEventID string
	Start, End  int64
	Seconds     int
	Detector    string
	Types       []string
	Confidence  string
	PeakScore   *float64
	Features    json.RawMessage
	Details     json.RawMessage
	Explain     []string
}

const upsertAlert = `
INSERT INTO alerts (device_id, edge_event_id, start_ts, end_ts, seconds, detector, types, confidence, peak_score, features, details, explain)
VALUES ($1, $2, to_timestamp($3::bigint), to_timestamp($4::bigint), $5, $6, $7, $8::alert_confidence, $9, $10, $11, $12)
ON CONFLICT (device_id, edge_event_id) DO UPDATE SET
    end_ts = EXCLUDED.end_ts, seconds = EXCLUDED.seconds, types = EXCLUDED.types,
    features = EXCLUDED.features, details = EXCLUDED.details, explain = EXCLUDED.explain,
    peak_score = GREATEST(alerts.peak_score, EXCLUDED.peak_score), updated_at = now()
WHERE alerts.start_ts = EXCLUDED.start_ts
RETURNING id, (xmax = 0) AS inserted`

// UpsertAlert stores one alert inside tx. ok is false when an existing event
// has a different start (the row is left untouched).
func UpsertAlert(ctx context.Context, tx pgx.Tx, deviceID int64, a AlertRow) (id int64, inserted, ok bool, err error) {
	err = tx.QueryRow(ctx, upsertAlert, deviceID, a.EdgeEventID, a.Start, a.End, a.Seconds, a.Detector,
		a.Types, a.Confidence, a.PeakScore, a.Features, a.Details, a.Explain).Scan(&id, &inserted)
	if err == pgx.ErrNoRows {
		return 0, false, false, nil
	}
	if err != nil {
		return 0, false, false, err
	}
	return id, inserted, true, nil
}

// APRow is an observed access point.
type APRow struct {
	BSSID     string
	SSID      *string
	Channel   *int
	SignalDBM *float32
	FirstSeen *int64
	LastSeen  int64
}

const upsertAP = `
INSERT INTO access_points (bssid, ssid, channel, signal_dbm, first_seen, last_seen, last_device_id)
VALUES ($1, $2, $3, $4, COALESCE(to_timestamp($5::bigint), now()), to_timestamp($6::bigint), $7)
ON CONFLICT (bssid) DO UPDATE SET
    ssid = COALESCE(EXCLUDED.ssid, access_points.ssid), channel = EXCLUDED.channel,
    signal_dbm = EXCLUDED.signal_dbm, last_seen = GREATEST(access_points.last_seen, EXCLUDED.last_seen),
    last_device_id = EXCLUDED.last_device_id`

// UpsertAccessPoints stores observations inside tx. Classification, note and
// first_seen of existing rows are never overwritten.
func UpsertAccessPoints(ctx context.Context, tx pgx.Tx, deviceID int64, aps []APRow) error {
	if len(aps) == 0 {
		return nil
	}
	b := &pgx.Batch{}
	for _, a := range aps {
		b.Queue(upsertAP, a.BSSID, a.SSID, a.Channel, a.SignalDBM, a.FirstSeen, a.LastSeen, deviceID)
	}
	br := tx.SendBatch(ctx, b)
	for range aps {
		if _, err := br.Exec(); err != nil {
			_ = br.Close()
			return err
		}
	}
	return br.Close()
}

// Now returns the database clock (used to keep window checks consistent).
func (r *Repo) Now(ctx context.Context) (time.Time, error) {
	var t time.Time
	err := r.Pool.QueryRow(ctx, `SELECT now()`).Scan(&t)
	return t, err
}
