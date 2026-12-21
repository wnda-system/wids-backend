package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/wnda-system/wids-backend/internal/gen/api"
	"github.com/wnda-system/wids-backend/internal/gen/db"
	"github.com/wnda-system/wids-backend/internal/model"
	"github.com/wnda-system/wids-backend/internal/repository"
	"github.com/wnda-system/wids-backend/internal/worker"
)

// ---------------------------------------------------------------- features

// DedupeWindows keeps one window per second; the last one in the batch wins.
func DedupeWindows(ws []api.FeatureWindow) []api.FeatureWindow {
	idx := make(map[int64]int, len(ws))
	out := make([]api.FeatureWindow, 0, len(ws))
	for _, w := range ws {
		if i, ok := idx[w.Win]; ok {
			out[i] = w
			continue
		}
		idx[w.Win] = len(out)
		out = append(out, w)
	}
	return out
}

// FilterWindows keeps windows inside [now - retentionDays, now + 1 day].
func FilterWindows(ws []api.FeatureWindow, now time.Time, retentionDays int) []api.FeatureWindow {
	lo := now.Add(-time.Duration(retentionDays) * 24 * time.Hour).Unix()
	hi := now.Add(24 * time.Hour).Unix()
	out := ws[:0:0]
	for _, w := range ws {
		if w.Win >= lo && w.Win <= hi {
			out = append(out, w)
		}
	}
	return out
}

// IngestFeatures stores a batch and returns how many windows were accepted.
func (s *Service) IngestFeatures(ctx context.Context, dev *model.DevicePrincipal, b api.FeatureBatch) (int, error) {
	st, err := s.Repo.Q.GetSettings(ctx)
	if err != nil {
		return 0, err
	}
	ws := FilterWindows(DedupeWindows(b.Windows), time.Now(), int(st.RetentionFeaturesDays))
	rows := make([]repository.FeatureRow, 0, len(ws))
	for _, w := range ws {
		fj, err := json.Marshal(w.Features)
		if err != nil {
			return 0, model.Unprocessable("invalid features")
		}
		rows = append(rows, repository.FeatureRow{
			Win: w.Win, Features: fj, AScore: w.AScore,
			AAlert: w.AAlert != nil && *w.AAlert, BAlert: w.BAlert != nil && *w.BAlert,
		})
	}
	if err := s.Repo.UpsertFeatures(ctx, dev.ID, b.FeatureVersion, rows); err != nil {
		return 0, err
	}
	return len(rows), nil
}

// ------------------------------------------------------------------ alerts

// DedupeAlerts keeps one alert per edge_event_id, the one with the largest end.
func DedupeAlerts(as []api.EdgeAlert) []api.EdgeAlert {
	idx := make(map[string]int, len(as))
	out := make([]api.EdgeAlert, 0, len(as))
	for _, a := range as {
		if i, ok := idx[a.EdgeEventId]; ok {
			if a.End > out[i].End {
				out[i] = a
			}
			continue
		}
		idx[a.EdgeEventId] = len(out)
		out = append(out, a)
	}
	return out
}

// IngestAlerts upserts edge alerts in one transaction.
func (s *Service) IngestAlerts(ctx context.Context, dev *model.DevicePrincipal, b api.EdgeAlertBatch) (int, error) {
	for _, a := range b.Alerts {
		if a.Detector == api.DetectorSystem || a.Confidence == api.ConfidenceSystem {
			return 0, model.Unprocessable("devices may not send detector or confidence 'system'")
		}
		if !a.Detector.Valid() || !a.Confidence.Valid() {
			return 0, model.Unprocessable("invalid detector or confidence")
		}
		if a.End < a.Start {
			return 0, model.Unprocessable("alert end is before start")
		}
	}
	alerts := DedupeAlerts(b.Alerts)
	accepted := 0
	err := s.Repo.InTx(ctx, func(tx pgx.Tx, _ *db.Queries) error {
		for _, a := range alerts {
			row := repository.AlertRow{
				EdgeEventID: a.EdgeEventId, Start: a.Start, End: a.End, Seconds: a.Seconds,
				Detector: string(a.Detector), Types: nonNil(a.Types), Confidence: string(a.Confidence),
				PeakScore: a.PeakScore, Features: marshalOr(a.Features, "{}"), Details: marshalOr(a.Details, "{}"),
				Explain: nonNilPtr(a.Explain),
			}
			id, inserted, ok, err := repository.UpsertAlert(ctx, tx, dev.ID, row)
			if err != nil {
				return err
			}
			if !ok {
				continue
			}
			accepted++
			if inserted && (a.Confidence == api.ConfidenceRule || a.Confidence == api.ConfidenceInfo) && s.River != nil {
				if _, err := s.River.InsertTx(ctx, tx, worker.WebhookArgs{AlertID: id}, nil); err != nil {
					return err
				}
			}
		}
		return nil
	})
	return accepted, err
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}
func nonNilPtr(s *[]string) []string {
	if s == nil {
		return []string{}
	}
	return nonNil(*s)
}
func marshalOr[T any](v *T, def string) json.RawMessage {
	if v == nil {
		return json.RawMessage(def)
	}
	b, err := json.Marshal(v)
	if err != nil {
		return json.RawMessage(def)
	}
	return b
}

// -------------------------------------------------------------- heartbeats

// IngestHeartbeat stores health data and the access points the device sees.
func (s *Service) IngestHeartbeat(ctx context.Context, dev *model.DevicePrincipal, hb api.Heartbeat) (int64, error) {
	aps := hb.AccessPoints
	hb.AccessPoints = nil
	raw, err := json.Marshal(hb)
	if err != nil {
		return 0, model.Unprocessable("invalid heartbeat")
	}
	rows := make([]repository.APRow, 0)
	if aps != nil {
		seen := map[string]int{}
		for _, a := range *aps {
			r := repository.APRow{BSSID: a.Bssid, SSID: a.Ssid, Channel: a.Channel, SignalDBM: a.SignalDbm, FirstSeen: a.FirstSeen, LastSeen: a.LastSeen}
			if i, ok := seen[a.Bssid]; ok {
				if a.LastSeen >= rows[i].LastSeen {
					rows[i] = r
				}
				continue
			}
			seen[a.Bssid] = len(rows)
			rows = append(rows, r)
		}
	}
	err = s.Repo.InTx(ctx, func(tx pgx.Tx, q *db.Queries) error {
		if err := q.SetHeartbeat(ctx, db.SetHeartbeatParams{ID: dev.ID, LastHeartbeat: raw}); err != nil {
			return err
		}
		return repository.UpsertAccessPoints(ctx, tx, dev.ID, rows)
	})
	if err != nil {
		return 0, err
	}
	return time.Now().Unix(), nil
}

// ------------------------------------------------------------------ chunks

var chunkIDRe = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,128}$`)
var sha256Re = regexp.MustCompile(`^[a-f0-9]{64}$`)

// ValidateChunkID enforces the contract pattern and rejects "..".
func ValidateChunkID(id string) error {
	if !chunkIDRe.MatchString(id) || strings.Contains(id, "..") {
		return model.Invalid("invalid chunkId")
	}
	return nil
}

// UploadChunk stores an evidence file. The storage key never contains client input.
func (s *Service) UploadChunk(ctx context.Context, dev *model.DevicePrincipal, chunkID string, p api.UploadChunkParams, body io.Reader) (api.Blob, error) {
	if err := ValidateChunkID(chunkID); err != nil {
		return api.Blob{}, err
	}
	if l := len(p.AlertEventId); l == 0 || l > 128 {
		return api.Blob{}, model.Invalid("invalid alert_event_id")
	}
	if !sha256Re.MatchString(p.XContentSHA256) {
		return api.Blob{}, model.Invalid("invalid X-Content-SHA256")
	}
	if p.End < p.Start {
		return api.Blob{}, model.Invalid("end is before start")
	}
	alertID, err := s.Repo.Q.GetAlertIDByDeviceEvent(ctx, db.GetAlertIDByDeviceEventParams{DeviceID: dev.ID, EdgeEventID: p.AlertEventId})
	if errors.Is(err, pgx.ErrNoRows) {
		return api.Blob{}, model.Conflict("alert %q has not been uploaded yet", p.AlertEventId)
	}
	if err != nil {
		return api.Blob{}, err
	}
	existing := db.GetBlobByAlertChunkParams{AlertID: &alertID, ChunkID: &chunkID}
	if b, err := s.Repo.Q.GetBlobByAlertChunk(ctx, existing); err == nil {
		return model.BlobFromRow(b), nil
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return api.Blob{}, err
	}

	tmp, size, err := s.receive(body, p.XContentSHA256)
	if err != nil {
		return api.Blob{}, err
	}
	defer func() { _ = tmp.Close(); _ = os.Remove(tmp.Name()) }()
	key := fmt.Sprintf("evidence/%d/%s.csv.gz", alertID, uuid.NewString())
	if err := s.Store.Put(ctx, key, tmp); err != nil {
		return api.Blob{}, err
	}
	st, err := s.Repo.Q.GetSettings(ctx)
	if err != nil {
		_ = s.Store.Delete(ctx, key)
		return api.Blob{}, err
	}
	exp := time.Now().Add(time.Duration(st.RetentionEvidenceDays) * 24 * time.Hour)
	start, end := time.Unix(p.Start, 0), time.Unix(p.End, 0)
	row, err := s.Repo.Q.InsertBlob(ctx, db.InsertBlobParams{
		StorageKey: key, DeviceID: dev.ID, AlertID: &alertID, ChunkID: &chunkID,
		StartTs: &start, EndTs: &end, Size: size, Sha256: p.XContentSHA256, ExpiresAt: &exp,
	})
	if errors.Is(err, pgx.ErrNoRows) { // concurrent upload of the same chunk won
		_ = s.Store.Delete(ctx, key)
		b, gerr := s.Repo.Q.GetBlobByAlertChunk(ctx, existing)
		if gerr != nil {
			return api.Blob{}, gerr
		}
		return model.BlobFromRow(b), nil
	}
	if err != nil {
		_ = s.Store.Delete(ctx, key)
		return api.Blob{}, err
	}
	return model.BlobFromRow(row), nil
}
