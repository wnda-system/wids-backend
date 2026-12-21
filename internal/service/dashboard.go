package service

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/wnda-system/wids-backend/internal/gen/api"
	"github.com/wnda-system/wids-backend/internal/gen/db"
	"github.com/wnda-system/wids-backend/internal/model"
	"github.com/wnda-system/wids-backend/internal/repository"
	"github.com/wnda-system/wids-backend/internal/storage"
)

func (s *Service) Overview(ctx context.Context) (api.Overview, error) { return s.Repo.Overview(ctx) }

var metricRe = regexp.MustCompile(`^[a-z0-9_]{1,64}$`)

const maxBuckets = 5000

// ValidateMetrics whitelists metric names and removes duplicates.
func ValidateMetrics(in []string) ([]string, error) {
	seen := map[string]bool{}
	out := make([]string, 0, len(in))
	for _, m := range in {
		m = strings.TrimSpace(m)
		if !metricRe.MatchString(m) {
			return nil, model.Invalid("invalid metric name %q", m)
		}
		if !seen[m] {
			seen[m] = true
			out = append(out, m)
		}
	}
	if len(out) == 0 {
		return nil, model.Invalid("at least one metric is required")
	}
	return out, nil
}

// PickStep returns the bucket size in seconds: the requested step, or
// max(1, range/300), raised so there are at most maxBuckets points.
func PickStep(from, to time.Time, step *int) int {
	rng := int(to.Sub(from).Seconds())
	st := 0
	if step != nil {
		st = *step
	}
	if st <= 0 {
		st = rng / 300
	}
	if st < 1 {
		st = 1
	}
	if rng/st > maxBuckets {
		st = int(math.Ceil(float64(rng) / maxBuckets))
	}
	return st
}

func (s *Service) Timeseries(ctx context.Context, p api.GetTimeseriesParams) (api.Timeseries, error) {
	metrics, err := ValidateMetrics(p.Metrics)
	if err != nil {
		return api.Timeseries{}, err
	}
	if !p.To.After(p.From) {
		return api.Timeseries{}, model.Unprocessable("'to' must be after 'from'")
	}
	step := PickStep(p.From, p.To, p.Step)
	pts, err := s.Repo.Timeseries(ctx, p.DeviceId, p.From, p.To, metrics, step)
	if err != nil {
		return api.Timeseries{}, err
	}
	out := api.Timeseries{Step: step, Metrics: metrics}
	out.Points = make([]struct {
		T      time.Time           `json:"t"`
		Values map[string]*float64 `json:"values"`
	}, 0, len(pts))
	for _, pt := range pts {
		out.Points = append(out.Points, struct {
			T      time.Time           `json:"t"`
			Values map[string]*float64 `json:"values"`
		}{T: pt.T, Values: pt.Values})
	}
	return out, nil
}

func strp[T ~string](v *T) *string {
	if v == nil {
		return nil
	}
	s := string(*v)
	return &s
}

func (s *Service) ListAlerts(ctx context.Context, p api.ListAlertsParams) (api.AlertPage, error) {
	limit, offset := 50, 0
	if p.Limit != nil {
		limit = clamp(*p.Limit, 1, 200)
	}
	if p.Offset != nil && *p.Offset > 0 {
		offset = *p.Offset
	}
	rows, err := s.Repo.Q.ListAlerts(ctx, db.ListAlertsParams{
		Status: strp(p.Status), Confidence: strp(p.Confidence), Detector: strp(p.Detector), Type: p.Type,
		DeviceID: p.DeviceId, FromTs: p.From, ToTs: p.To, Lim: int32(limit), Off: int32(offset),
	})
	if err != nil {
		return api.AlertPage{}, err
	}
	total, err := s.Repo.Q.CountAlerts(ctx, db.CountAlertsParams{
		Status: strp(p.Status), Confidence: strp(p.Confidence), Detector: strp(p.Detector), Type: p.Type,
		DeviceID: p.DeviceId, FromTs: p.From, ToTs: p.To,
	})
	if err != nil {
		return api.AlertPage{}, err
	}
	items := make([]api.Alert, 0, len(rows))
	for _, r := range rows {
		items = append(items, model.AlertFromListRow(r))
	}
	return api.AlertPage{Items: items, Total: total}, nil
}

func clamp(v, lo, hi int) int { return min(max(v, lo), hi) }

// LoadAlert returns one alert (used by the hub and the webhook too).
func (s *Service) LoadAlert(ctx context.Context, id int64) (api.Alert, error) {
	r, err := s.Repo.Q.GetAlert(ctx, id)
	if err != nil {
		return api.Alert{}, repository.NotFound(err, "alert")
	}
	return model.AlertFromRow(r), nil
}

func actions(rows []db.AlertAction) []api.AlertAction {
	out := make([]api.AlertAction, 0, len(rows))
	for _, a := range rows {
		out = append(out, api.AlertAction{Id: a.ID, Username: a.Username, FromStatus: api.AlertStatus(a.FromStatus),
			ToStatus: api.AlertStatus(a.ToStatus), Comment: a.Comment, At: a.At})
	}
	return out
}

func (s *Service) detail(ctx context.Context, q *db.Queries, id int64) (api.AlertDetail, error) {
	r, err := q.GetAlert(ctx, id)
	if err != nil {
		return api.AlertDetail{}, repository.NotFound(err, "alert")
	}
	acts, err := q.ListAlertActions(ctx, id)
	if err != nil {
		return api.AlertDetail{}, err
	}
	return alertDetail(model.AlertFromRow(r), actions(acts)), nil
}

func alertDetail(a api.Alert, acts []api.AlertAction) api.AlertDetail {
	return api.AlertDetail{
		Actions: acts, Confidence: a.Confidence, CreatedAt: a.CreatedAt, Details: a.Details, Detector: a.Detector,
		DeviceId: a.DeviceId, DeviceName: a.DeviceName, EdgeEventId: a.EdgeEventId, End: a.End,
		EvidenceCount: a.EvidenceCount, Explain: a.Explain, Features: a.Features, Id: a.Id, PeakScore: a.PeakScore,
		Seconds: a.Seconds, Start: a.Start, Status: a.Status, Types: a.Types, UpdatedAt: a.UpdatedAt,
	}
}

func (s *Service) GetAlert(ctx context.Context, id int64) (api.AlertDetail, error) {
	return s.detail(ctx, s.Repo.Q, id)
}

// SetAlertStatus changes the status, records the action and audits it in one transaction.
func (s *Service) SetAlertStatus(ctx context.Context, actor *model.Principal, id int64, in api.AlertStatusUpdate) (api.AlertDetail, error) {
	if !in.Status.Valid() {
		return api.AlertDetail{}, model.Unprocessable("invalid status")
	}
	var out api.AlertDetail
	err := s.Repo.InTx(ctx, func(_ pgx.Tx, q *db.Queries) error {
		from, err := q.GetAlertStatusForUpdate(ctx, id)
		if err != nil {
			return repository.NotFound(err, "alert")
		}
		to := db.AlertStatus(in.Status)
		if err := q.SetAlertStatus(ctx, db.SetAlertStatusParams{ID: id, Status: to}); err != nil {
			return err
		}
		if err := q.InsertAlertAction(ctx, db.InsertAlertActionParams{
			AlertID: id, UserID: &actor.ID, Username: actor.Username, FromStatus: from, ToStatus: to, Comment: in.Comment,
		}); err != nil {
			return err
		}
		if err := audit(ctx, q, actor, "alert.status", fmt.Sprint(id), map[string]any{"from": from, "to": to}); err != nil {
			return err
		}
		out, err = s.detail(ctx, q, id)
		return err
	})
	return out, err
}

func (s *Service) ListAlertEvidence(ctx context.Context, id int64) ([]api.Blob, error) {
	if _, err := s.Repo.Q.GetAlert(ctx, id); err != nil {
		return nil, repository.NotFound(err, "alert")
	}
	rows, err := s.Repo.Q.ListBlobsByAlert(ctx, &id)
	if err != nil {
		return nil, err
	}
	out := make([]api.Blob, 0, len(rows))
	for _, b := range rows {
		out = append(out, model.BlobFromRow(b))
	}
	return out, nil
}

// OpenBlob returns the file and a safe download name.
func (s *Service) OpenBlob(ctx context.Context, id int64) (rc io.ReadCloser, size int64, name string, err error) {
	b, err := s.Repo.Q.GetBlob(ctx, id)
	if err != nil {
		return nil, 0, "", repository.NotFound(err, "blob")
	}
	rc, err = s.Store.Open(ctx, b.StorageKey)
	if errors.Is(err, storage.ErrNotFound) {
		return nil, 0, "", model.NotFound("blob file not found")
	}
	if err != nil {
		return nil, 0, "", err
	}
	base := fmt.Sprint(b.ID)
	if b.ChunkID != nil && chunkIDRe.MatchString(*b.ChunkID) && !strings.Contains(*b.ChunkID, "..") {
		base = *b.ChunkID
	}
	return rc, b.Size, base + ".csv.gz", nil
}

func (s *Service) ListAccessPoints(ctx context.Context, p api.ListAccessPointsParams) ([]api.AccessPoint, error) {
	var q *string
	if p.Q != nil && strings.TrimSpace(*p.Q) != "" {
		v := strings.TrimSpace(*p.Q)
		q = &v
	}
	rows, err := s.Repo.Q.ListAccessPoints(ctx, db.ListAccessPointsParams{Classification: strp(p.Classification), Q: q})
	if err != nil {
		return nil, err
	}
	out := make([]api.AccessPoint, 0, len(rows))
	for _, a := range rows {
		out = append(out, model.AccessPointFromRow(a))
	}
	return out, nil
}

// UpdateAccessPoint classifies an AP. A non-nil note replaces the note; an
// empty string clears it. An absent note leaves it unchanged.
func (s *Service) UpdateAccessPoint(ctx context.Context, actor *model.Principal, bssid string, in api.AccessPointUpdate) (api.AccessPoint, error) {
	if in.Classification != nil && !in.Classification.Valid() {
		return api.AccessPoint{}, model.Unprocessable("invalid classification")
	}
	p := db.UpdateAccessPointParams{Bssid: bssid}
	if in.Classification != nil {
		p.Classification = db.NullApClassification{ApClassification: db.ApClassification(*in.Classification), Valid: true}
	}
	if in.Note != nil {
		p.SetNote = true
		if strings.TrimSpace(*in.Note) != "" {
			p.Note = in.Note
		}
	}
	var out db.AccessPoint
	err := s.Repo.InTx(ctx, func(_ pgx.Tx, q *db.Queries) error {
		a, err := q.UpdateAccessPoint(ctx, p)
		if err != nil {
			return repository.NotFound(err, "access point")
		}
		out = a
		d := map[string]any{}
		if in.Classification != nil {
			d["classification"] = *in.Classification
		}
		if in.Note != nil {
			d["note_changed"] = true
		}
		return audit(ctx, q, actor, "ap.classify", bssid, d)
	})
	if err != nil {
		return api.AccessPoint{}, err
	}
	return model.AccessPointFromRow(out), nil
}

func (s *Service) ListDevices(ctx context.Context) ([]api.Device, error) {
	rows, err := s.Repo.Q.ListDevices(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]api.Device, 0, len(rows))
	for _, r := range rows {
		out = append(out, model.DeviceAPI(db.Device{ID: r.ID, Name: r.Name, CreatedAt: r.CreatedAt, LastSeen: r.LastSeen, LastHeartbeat: r.LastHeartbeat}, r.Online))
	}
	return out, nil
}

func (s *Service) GetDevice(ctx context.Context, id int64) (api.Device, error) {
	r, err := s.Repo.Q.GetDevice(ctx, id)
	if err != nil {
		return api.Device{}, repository.NotFound(err, "device")
	}
	return model.DeviceAPI(db.Device{ID: r.ID, Name: r.Name, CreatedAt: r.CreatedAt, LastSeen: r.LastSeen, LastHeartbeat: r.LastHeartbeat}, r.Online), nil
}

func (s *Service) Ready(ctx context.Context) error { return s.Repo.Pool.Ping(ctx) }
