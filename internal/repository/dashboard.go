package repository

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/wnda-system/wids-backend/internal/gen/api"
)

const tz = "Asia/Bangkok"

// Overview computes the dashboard KPIs.
func (r *Repo) Overview(ctx context.Context) (api.Overview, error) {
	o := api.Overview{
		OpenByConfidence: []api.CountByKey{}, TopTypes7d: []api.CountByKey{},
		AlertsHourly24h: []api.SeriesPoint{}, AlertsDaily7d: []api.SeriesPoint{},
	}
	err := r.Pool.QueryRow(ctx, `
SELECT
  (SELECT count(*) FROM alerts WHERE status = 'open'),
  (SELECT count(*) FROM alerts WHERE start_ts >= now() - interval '24 hours'),
  (SELECT count(*) FROM devices d, settings s WHERE d.disabled_at IS NULL AND d.last_seen IS NOT NULL
        AND d.last_seen > now() - make_interval(secs => s.offline_after_seconds::float8)),
  (SELECT count(*) FROM devices WHERE disabled_at IS NULL),
  (SELECT count(*) FROM access_points WHERE first_seen >= now() - interval '24 hours')`).
		Scan(&o.OpenAlerts, &o.Alerts24h, &o.DevicesOnline, &o.DevicesTotal, &o.NewAps24h)
	if err != nil {
		return o, err
	}
	var fps float64
	if err := r.Pool.QueryRow(ctx, `
SELECT COALESCE(sum(a), 0)::float8 FROM (
  SELECT avg((features->>'frames')::float8) AS a FROM feature_windows
  WHERE ts >= now() - interval '60 seconds' GROUP BY device_id) x`).Scan(&fps); err != nil {
		return o, err
	}
	o.FramesPerSec = float32(fps)

	if o.OpenByConfidence, err = r.countByKey(ctx,
		`SELECT confidence::text, count(*) FROM alerts WHERE status = 'open' GROUP BY 1 ORDER BY 2 DESC, 1`); err != nil {
		return o, err
	}
	if o.TopTypes7d, err = r.countByKey(ctx, `
SELECT t, count(*) FROM alerts, unnest(types) AS t
WHERE start_ts >= now() - interval '7 days' GROUP BY t ORDER BY 2 DESC, 1 LIMIT 8`); err != nil {
		return o, err
	}
	if o.AlertsHourly24h, err = r.series(ctx, "hour", "23 hours", "1 hour"); err != nil {
		return o, err
	}
	if o.AlertsDaily7d, err = r.series(ctx, "day", "6 days", "1 day"); err != nil {
		return o, err
	}
	return o, nil
}

func (r *Repo) countByKey(ctx context.Context, q string) ([]api.CountByKey, error) {
	rows, err := r.Pool.Query(ctx, q)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []api.CountByKey{}
	for rows.Next() {
		var c api.CountByKey
		if err := rows.Scan(&c.Key, &c.Count); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// series returns zero-filled alert counts per local (Bangkok) bucket.
func (r *Repo) series(ctx context.Context, unit, back, step string) ([]api.SeriesPoint, error) {
	q := fmt.Sprintf(`
WITH b AS (
  SELECT date_trunc('%[1]s', now() AT TIME ZONE '%[4]s') AS cur
), g AS (
  SELECT generate_series(b.cur - interval '%[2]s', b.cur, interval '%[3]s') AS t FROM b
), c AS (
  SELECT date_trunc('%[1]s', start_ts AT TIME ZONE '%[4]s') AS t, count(*) AS n
  FROM alerts, b
  WHERE start_ts >= ((b.cur - interval '%[2]s') AT TIME ZONE '%[4]s')
  GROUP BY 1
)
SELECT (g.t AT TIME ZONE '%[4]s') AS t, COALESCE(c.n, 0) FROM g LEFT JOIN c USING (t) ORDER BY g.t`,
		unit, back, step, tz)
	rows, err := r.Pool.Query(ctx, q)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []api.SeriesPoint{}
	for rows.Next() {
		var p api.SeriesPoint
		if err := rows.Scan(&p.T, &p.Count); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// TimeseriesPoint is one averaged bucket.
type TimeseriesPoint struct {
	T      time.Time
	Values map[string]*float64
}

// Timeseries averages the metrics into step-second buckets. Metric names must
// already be validated against [a-z0-9_]+; they are still passed as parameters.
func (r *Repo) Timeseries(ctx context.Context, deviceID int64, from, to time.Time, metrics []string, stepSec int) ([]TimeseriesPoint, error) {
	var sel strings.Builder
	args := []any{deviceID, from, to, float64(stepSec)}
	for _, m := range metrics {
		if m == "a_score" {
			sel.WriteString(", avg(a_score)")
			continue
		}
		args = append(args, m)
		fmt.Fprintf(&sel, ", avg((features->>$%d::text)::float8)", len(args))
	}
	q := `SELECT date_bin(make_interval(secs => $4::float8), ts, $2::timestamptz) AS t` + sel.String() + `
FROM feature_windows WHERE device_id = $1 AND ts >= $2 AND ts < $3 GROUP BY 1 ORDER BY 1`
	rows, err := r.Pool.Query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []TimeseriesPoint{}
	for rows.Next() {
		vals := make([]*float64, len(metrics))
		dest := make([]any, 0, len(metrics)+1)
		var t time.Time
		dest = append(dest, &t)
		for i := range vals {
			dest = append(dest, &vals[i])
		}
		if err := rows.Scan(dest...); err != nil {
			return nil, err
		}
		p := TimeseriesPoint{T: t, Values: map[string]*float64{}}
		for i, m := range metrics {
			p.Values[m] = vals[i]
		}
		out = append(out, p)
	}
	return out, rows.Err()
}
