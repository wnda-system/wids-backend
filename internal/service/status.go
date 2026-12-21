package service

import (
	"context"
	"encoding/json"
	"time"

	"github.com/wnda-system/wids-backend/internal/gen/api"
	"github.com/wnda-system/wids-backend/internal/gen/db"
	"github.com/wnda-system/wids-backend/internal/model"
	"github.com/wnda-system/wids-backend/internal/repository"
)

// maxFuture bounds how far ahead a device clock may be. Only a newer report
// replaces the stored one, so a far-future timestamp would block all later ones.
const maxFuture = 5 * time.Minute

// deviceTime converts a device's epoch seconds and rejects far-future values.
func deviceTime(sec int64, now time.Time) (time.Time, error) {
	t := time.Unix(sec, 0)
	if sec <= 0 || t.After(now.Add(maxFuture)) {
		return time.Time{}, model.Unprocessable("device timestamp is out of range, check the sensor clock")
	}
	return t, nil
}

// IngestStatus replaces the device's latest model status. Safe to repeat.
func (s *Service) IngestStatus(ctx context.Context, dev *model.DevicePrincipal, st api.SensorStatus) error {
	at, err := deviceTime(st.SentAt, time.Now())
	if err != nil {
		return err
	}
	raw, err := json.Marshal(st)
	if err != nil {
		return model.Unprocessable("invalid status")
	}
	return s.Repo.Q.UpsertDeviceStatus(ctx, db.UpsertDeviceStatusParams{DeviceID: dev.ID, SentAt: at, Status: raw})
}

// IngestTraining replaces the device's latest training-data info. Safe to repeat.
func (s *Service) IngestTraining(ctx context.Context, dev *model.DevicePrincipal, in api.TrainingInfo) error {
	at, err := deviceTime(in.Now, time.Now())
	if err != nil {
		return err
	}
	raw, err := json.Marshal(in)
	if err != nil {
		return model.Unprocessable("invalid training info")
	}
	return s.Repo.Q.UpsertDeviceTraining(ctx, db.UpsertDeviceTrainingParams{DeviceID: dev.ID, ComputedAt: at, Info: raw})
}

// GetDeviceStatus returns the latest status, or not found until one was sent.
func (s *Service) GetDeviceStatus(ctx context.Context, id int64) (out api.SensorStatus, err error) {
	raw, err := s.Repo.Q.GetDeviceStatus(ctx, id)
	if err != nil {
		return out, repository.NotFound(err, "device status")
	}
	return out, json.Unmarshal(raw, &out)
}

// GetDeviceTraining returns the latest training info, or not found until one was sent.
func (s *Service) GetDeviceTraining(ctx context.Context, id int64) (out api.TrainingInfo, err error) {
	raw, err := s.Repo.Q.GetDeviceTraining(ctx, id)
	if err != nil {
		return out, repository.NotFound(err, "device training info")
	}
	return out, json.Unmarshal(raw, &out)
}
