package handler

import (
	"context"

	"github.com/wnda-system/wids-backend/internal/gen/api"
	"github.com/wnda-system/wids-backend/internal/middleware"
)

func (h *Handler) IngestStatus(ctx context.Context, r api.IngestStatusRequestObject) (api.IngestStatusResponseObject, error) {
	if err := h.Svc.IngestStatus(ctx, middleware.Device(ctx), *r.Body); err != nil {
		return nil, err
	}
	return api.IngestStatus204Response{}, nil
}

func (h *Handler) IngestTraining(ctx context.Context, r api.IngestTrainingRequestObject) (api.IngestTrainingResponseObject, error) {
	if err := h.Svc.IngestTraining(ctx, middleware.Device(ctx), *r.Body); err != nil {
		return nil, err
	}
	return api.IngestTraining204Response{}, nil
}

func (h *Handler) GetDeviceStatus(ctx context.Context, r api.GetDeviceStatusRequestObject) (api.GetDeviceStatusResponseObject, error) {
	st, err := h.Svc.GetDeviceStatus(ctx, r.DeviceId)
	if err != nil {
		return nil, err
	}
	return api.GetDeviceStatus200JSONResponse(st), nil
}

func (h *Handler) GetDeviceTraining(ctx context.Context, r api.GetDeviceTrainingRequestObject) (api.GetDeviceTrainingResponseObject, error) {
	t, err := h.Svc.GetDeviceTraining(ctx, r.DeviceId)
	if err != nil {
		return nil, err
	}
	return api.GetDeviceTraining200JSONResponse(t), nil
}
