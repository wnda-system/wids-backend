package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/wnda-system/wids-backend/internal/gen/api"
	"github.com/wnda-system/wids-backend/internal/gen/db"
	"github.com/wnda-system/wids-backend/internal/model"
	"github.com/wnda-system/wids-backend/internal/repository"
	"github.com/wnda-system/wids-backend/internal/storage"
)

func captureAPI(c db.ListCapturesRow, marks []api.CaptureMark) api.Capture {
	if marks == nil {
		marks = []api.CaptureMark{}
	}
	var maxPackets *int
	if c.MaxPackets != nil {
		n := int(*c.MaxPackets)
		maxPackets = &n
	}
	return api.Capture{
		Id: c.ID, DeviceId: c.DeviceID, DeviceName: c.DeviceName, Profile: api.CaptureProfile(c.Profile),
		Experiment: c.Experiment, Channel: int(c.Channel), Width: api.CaptureWidth(c.Width), DurationS: int(c.DurationS),
		MaxPackets: maxPackets, State: api.CaptureState(c.State), StopRequested: c.StopRequested, Packets: c.Packets,
		Filename: c.Filename, Message: c.Message, DetectionResumed: c.DetectionResumed, Username: c.Username,
		CreatedAt: c.CreatedAt, StartedAt: c.StartedAt, FinishedAt: c.FinishedAt, Marks: marks,
		FileAvailable: c.BlobID != nil, FileSize: c.FileSize, GroundTruthCsv: c.GroundTruthCsv,
	}
}

func (s *Service) captures(ctx context.Context, rows []db.ListCapturesRow) ([]api.Capture, error) {
	ids := make([]int64, 0, len(rows))
	for _, c := range rows {
		ids = append(ids, c.ID)
	}
	ms, err := s.Repo.Q.ListCaptureMarks(ctx, ids)
	if err != nil {
		return nil, err
	}
	by := map[int64][]api.CaptureMark{}
	for _, m := range ms {
		by[m.CaptureID] = append(by[m.CaptureID], api.CaptureMark{Id: m.ID, Start: m.StartTs, End: m.EndTs,
			Attack: api.CaptureAttack(m.Attack), Pmf: api.CapturePmf(m.Pmf), Notes: m.Notes})
	}
	out := make([]api.Capture, 0, len(rows))
	for _, c := range rows {
		out = append(out, captureAPI(c, by[c.ID]))
	}
	return out, nil
}

func (s *Service) ListCaptures(ctx context.Context) ([]api.Capture, error) {
	rows, err := s.Repo.Q.ListCaptures(ctx)
	if err != nil {
		return nil, err
	}
	return s.captures(ctx, rows)
}

func (s *Service) GetCapture(ctx context.Context, id int64) (api.Capture, error) {
	r, err := s.Repo.Q.GetCapture(ctx, id)
	if err != nil {
		return api.Capture{}, repository.NotFound(err, "capture")
	}
	out, err := s.captures(ctx, []db.ListCapturesRow{db.ListCapturesRow(r)})
	if err != nil {
		return api.Capture{}, err
	}
	return out[0], nil
}

// Quick captures are held in the sensor's memory until they end, so they are
// bounded. Field tests are written to disk as they go.
const (
	MaxQuickPackets = 100_000
	MaxQuickSeconds = 3600
)

// ValidateCapture checks what the JSON schema cannot guarantee on its own.
func ValidateCapture(in api.CaptureCreate) error {
	switch {
	case !in.Profile.Valid():
		return model.Unprocessable("invalid profile")
	case !in.Width.Valid():
		return model.Unprocessable("invalid width")
	case in.Channel < 1 || in.Channel > 233:
		return model.Unprocessable("channel must be between 1 and 233")
	case in.DurationS < 5 || in.DurationS > 86400:
		return model.Unprocessable("duration must be between 5 seconds and 24 hours")
	case in.Profile == api.CaptureQuick && in.DurationS > MaxQuickSeconds:
		return model.Unprocessable("a quick capture can last 1 hour at most, use a field test for longer ones")
	case in.MaxPackets != nil && (*in.MaxPackets < 1 || *in.MaxPackets > MaxQuickPackets):
		return model.Unprocessable("packet limit must be between 1 and 100,000")
	case in.MaxPackets != nil && in.Profile == api.CaptureField:
		return model.Unprocessable("field tests have no packet limit")
	}
	return nil
}

// CreateCapture queues a capture on an online sensor. One open capture per sensor.
func (s *Service) CreateCapture(ctx context.Context, actor *model.Principal, in api.CaptureCreate) (api.Capture, error) {
	if err := ValidateCapture(in); err != nil {
		return api.Capture{}, err
	}
	dev, err := s.GetDevice(ctx, in.DeviceId)
	if err != nil {
		return api.Capture{}, err
	}
	if !dev.Online {
		return api.Capture{}, model.Conflict("the sensor is offline")
	}
	p := db.CreateCaptureParams{DeviceID: in.DeviceId, Profile: string(in.Profile), Channel: int32(in.Channel),
		Width: string(in.Width), DurationS: int32(in.DurationS), CreatedBy: &actor.ID, Username: actor.Username}
	if in.Experiment != nil && in.Profile == api.CaptureField {
		p.Experiment = strings.TrimSpace(*in.Experiment)
	}
	if in.Profile == api.CaptureQuick {
		n := int32(MaxQuickPackets)
		if in.MaxPackets != nil {
			n = int32(*in.MaxPackets)
		}
		p.MaxPackets = &n
	}
	var id int64
	err = s.Repo.InTx(ctx, func(_ pgx.Tx, q *db.Queries) error {
		var err error
		if id, err = q.CreateCapture(ctx, p); err != nil {
			return err
		}
		return audit(ctx, q, actor, "capture.start", fmt.Sprint(id), map[string]any{
			"device_id": in.DeviceId, "profile": in.Profile, "channel": in.Channel, "width": in.Width, "duration_s": in.DurationS})
	})
	if isUniqueViolation(err) {
		return api.Capture{}, model.Conflict("this sensor already has a capture in progress")
	}
	if err != nil {
		return api.Capture{}, err
	}
	return s.GetCapture(ctx, id)
}

// changeCapture runs one state-guarded statement plus its audit entry.
func (s *Service) changeCapture(ctx context.Context, actor *model.Principal, id int64, action, refused string,
	fn func(q *db.Queries) (int64, error), details map[string]any) (api.Capture, error) {
	if _, err := s.Repo.Q.GetCapture(ctx, id); err != nil {
		return api.Capture{}, repository.NotFound(err, "capture")
	}
	err := s.Repo.InTx(ctx, func(_ pgx.Tx, q *db.Queries) error {
		n, err := fn(q)
		if err != nil {
			return err
		}
		if n == 0 {
			return model.Conflict("%s", refused)
		}
		return audit(ctx, q, actor, action, fmt.Sprint(id), details)
	})
	if err != nil {
		return api.Capture{}, err
	}
	return s.GetCapture(ctx, id)
}

func (s *Service) StopCapture(ctx context.Context, actor *model.Principal, id int64) (api.Capture, error) {
	return s.changeCapture(ctx, actor, id, "capture.stop", "the capture has already ended",
		func(q *db.Queries) (int64, error) { return q.StopCapture(ctx, id) }, nil)
}

func (s *Service) StartCaptureMark(ctx context.Context, actor *model.Principal, id int64, in api.CaptureMarkCreate) (api.Capture, error) {
	if !in.Attack.Valid() || !in.Pmf.Valid() {
		return api.Capture{}, model.Unprocessable("invalid attack or PMF value")
	}
	p := db.InsertCaptureMarkParams{CaptureID: id, Attack: string(in.Attack), Pmf: string(in.Pmf), Username: actor.Username}
	if in.Notes != nil {
		p.Notes = strings.TrimSpace(*in.Notes)
	}
	out, err := s.changeCapture(ctx, actor, id, "capture.mark_start", "attacks can only be marked while a field test is recording",
		func(q *db.Queries) (int64, error) { return q.InsertCaptureMark(ctx, p) }, map[string]any{"attack": in.Attack, "pmf": in.Pmf})
	if isUniqueViolation(err) {
		return out, model.Conflict("an attack is already marked as running, end it first")
	}
	return out, err
}

func (s *Service) EndCaptureMark(ctx context.Context, actor *model.Principal, id int64) (api.Capture, error) {
	return s.changeCapture(ctx, actor, id, "capture.mark_end", "no attack is marked as running",
		func(q *db.Queries) (int64, error) { return q.EndRunningMark(ctx, id) }, nil)
}

func (s *Service) DeleteCaptureMark(ctx context.Context, actor *model.Principal, id, markID int64) (api.Capture, error) {
	return s.changeCapture(ctx, actor, id, "capture.mark_delete", "this mark does not exist or the capture has ended",
		func(q *db.Queries) (int64, error) {
			return q.DeleteCaptureMark(ctx, db.DeleteCaptureMarkParams{ID: markID, CaptureID: id})
		}, map[string]any{"mark_id": markID})
}

var captureFileRe = regexp.MustCompile(`^[A-Za-z0-9_-]{1,100}`)

// OpenCaptureFile returns the packets of a capture. Every download is audited.
func (s *Service) OpenCaptureFile(ctx context.Context, actor *model.Principal, id int64) (io.ReadCloser, int64, string, error) {
	b, err := s.Repo.Q.GetCaptureBlob(ctx, id)
	if err != nil {
		return nil, 0, "", repository.NotFound(err, "capture file")
	}
	rc, err := s.Store.Open(ctx, b.StorageKey)
	if errors.Is(err, storage.ErrNotFound) {
		return nil, 0, "", model.NotFound("capture file not found")
	}
	if err != nil {
		return nil, 0, "", err
	}
	if err := audit(ctx, s.Repo.Q, actor, "capture.download", fmt.Sprint(id), nil); err != nil {
		_ = rc.Close()
		return nil, 0, "", err
	}
	name := fmt.Sprintf("capture_%d", id)
	if b.Filename != nil {
		if base := captureFileRe.FindString(*b.Filename); base != "" {
			name = base
		}
	}
	return rc, b.Size, name + ".csv.gz", nil
}

// ------------------------------------------------------------- device side

// PollCapture returns the device's open capture, if any.
func (s *Service) PollCapture(ctx context.Context, dev *model.DevicePrincipal) (api.CaptureJob, error) {
	out := api.CaptureJob{ServerTimeMs: time.Now().UnixMilli()}
	id, err := s.Repo.Q.GetOpenCaptureID(ctx, dev.ID)
	if errors.Is(err, pgx.ErrNoRows) {
		return out, nil
	}
	if err != nil {
		return out, err
	}
	c, err := s.GetCapture(ctx, id)
	if err != nil {
		return out, err
	}
	out.Capture = &c
	return out, nil
}

// ReportCapture moves a capture forward. The state guard is in the query.
func (s *Service) ReportCapture(ctx context.Context, dev *model.DevicePrincipal, id int64, in api.CaptureReport) error {
	if !in.State.Valid() {
		return model.Unprocessable("invalid state")
	}
	return s.Repo.InTx(ctx, func(_ pgx.Tx, q *db.Queries) error {
		n, err := q.ReportCapture(ctx, db.ReportCaptureParams{ID: id, DeviceID: dev.ID, State: string(in.State), Packets: in.Packets,
			Filename: in.Filename, Message: in.Message, DetectionResumed: in.DetectionResumed, GroundTruthCsv: in.GroundTruthCsv})
		if err != nil {
			return err
		}
		if n == 0 {
			return model.Conflict("the capture is closed or cannot go to state %q", in.State)
		}
		if in.State != api.CaptureStarting && in.State != api.CaptureCapturing {
			_, err = q.EndRunningMark(ctx, id)
		}
		return err
	})
}

// UploadCaptureFile stores the packets of a capture in state saving. Safe to repeat.
func (s *Service) UploadCaptureFile(ctx context.Context, dev *model.DevicePrincipal, id int64, sum string, body io.Reader) error {
	if !sha256Re.MatchString(sum) {
		return model.Invalid("invalid X-Content-SHA256")
	}
	c, err := s.Repo.Q.GetCapture(ctx, id)
	if err != nil {
		return repository.NotFound(err, "capture")
	}
	if c.DeviceID != dev.ID {
		return model.NotFound("capture not found")
	}
	if c.BlobID != nil {
		return nil
	}
	if c.State != string(api.CaptureSaving) {
		return model.Conflict("the capture is not waiting for a file")
	}
	tmp, size, err := s.receive(body, sum)
	if err != nil {
		return err
	}
	defer func() { _ = tmp.Close(); _ = os.Remove(tmp.Name()) }()
	st, err := s.Repo.Q.GetSettings(ctx)
	if err != nil {
		return err
	}
	key := fmt.Sprintf("captures/%d/%s.csv.gz", id, uuid.NewString())
	if err := s.Store.Put(ctx, key, tmp); err != nil {
		return err
	}
	exp := time.Now().Add(time.Duration(st.RetentionEvidenceDays) * 24 * time.Hour)
	err = s.Repo.InTx(ctx, func(_ pgx.Tx, q *db.Queries) error {
		blob, err := q.InsertCaptureBlob(ctx, db.InsertCaptureBlobParams{StorageKey: key, DeviceID: dev.ID, Size: size, Sha256: sum, ExpiresAt: &exp})
		if err != nil {
			return err
		}
		n, err := q.SetCaptureBlob(ctx, db.SetCaptureBlobParams{ID: id, DeviceID: dev.ID, BlobID: &blob})
		if err == nil && n == 0 {
			err = model.Conflict("the capture is not waiting for a file")
		}
		return err
	})
	if err != nil {
		_ = s.Store.Delete(ctx, key)
	}
	return err
}

// receive writes an upload to a temporary file and checks its hash. The caller
// closes and removes the file.
func (s *Service) receive(body io.Reader, sum string) (*os.File, int64, error) {
	dir := filepath.Join(s.Cfg.BlobDir, ".tmp")
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return nil, 0, err
	}
	tmp, err := os.CreateTemp(dir, "upload-*")
	if err != nil {
		return nil, 0, err
	}
	h := sha256.New()
	size, err := io.Copy(io.MultiWriter(tmp, h), body)
	if err == nil && size == 0 {
		err = model.Invalid("empty body")
	}
	if err == nil && hex.EncodeToString(h.Sum(nil)) != sum {
		err = model.Invalid("sha256 of the body does not match X-Content-SHA256")
	}
	if err == nil {
		_, err = tmp.Seek(0, io.SeekStart)
	}
	if err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmp.Name())
		return nil, 0, err
	}
	return tmp, size, nil
}
