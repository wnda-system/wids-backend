package handler

import (
	"context"
	"fmt"

	"github.com/wnda-system/wids-backend/internal/gen/api"
	"github.com/wnda-system/wids-backend/internal/middleware"
)

func (h *Handler) ListCaptures(ctx context.Context, _ api.ListCapturesRequestObject) (api.ListCapturesResponseObject, error) {
	c, err := h.Svc.ListCaptures(ctx)
	if err != nil {
		return nil, err
	}
	return api.ListCaptures200JSONResponse(c), nil
}

func (h *Handler) CreateCapture(ctx context.Context, r api.CreateCaptureRequestObject) (api.CreateCaptureResponseObject, error) {
	c, err := h.Svc.CreateCapture(ctx, actor(ctx), *r.Body)
	if err != nil {
		return nil, err
	}
	return api.CreateCapture201JSONResponse(c), nil
}

func (h *Handler) StopCapture(ctx context.Context, r api.StopCaptureRequestObject) (api.StopCaptureResponseObject, error) {
	c, err := h.Svc.StopCapture(ctx, actor(ctx), r.CaptureId)
	if err != nil {
		return nil, err
	}
	return api.StopCapture200JSONResponse(c), nil
}

func (h *Handler) StartCaptureMark(ctx context.Context, r api.StartCaptureMarkRequestObject) (api.StartCaptureMarkResponseObject, error) {
	c, err := h.Svc.StartCaptureMark(ctx, actor(ctx), r.CaptureId, *r.Body)
	if err != nil {
		return nil, err
	}
	return api.StartCaptureMark200JSONResponse(c), nil
}

func (h *Handler) EndCaptureMark(ctx context.Context, r api.EndCaptureMarkRequestObject) (api.EndCaptureMarkResponseObject, error) {
	c, err := h.Svc.EndCaptureMark(ctx, actor(ctx), r.CaptureId)
	if err != nil {
		return nil, err
	}
	return api.EndCaptureMark200JSONResponse(c), nil
}

func (h *Handler) DeleteCaptureMark(ctx context.Context, r api.DeleteCaptureMarkRequestObject) (api.DeleteCaptureMarkResponseObject, error) {
	c, err := h.Svc.DeleteCaptureMark(ctx, actor(ctx), r.CaptureId, r.MarkId)
	if err != nil {
		return nil, err
	}
	return api.DeleteCaptureMark200JSONResponse(c), nil
}

func (h *Handler) DownloadCaptureFile(ctx context.Context, r api.DownloadCaptureFileRequestObject) (api.DownloadCaptureFileResponseObject, error) {
	rc, size, name, err := h.Svc.OpenCaptureFile(ctx, actor(ctx), r.CaptureId)
	if err != nil {
		return nil, err
	}
	cd := fmt.Sprintf(`attachment; filename="%s"`, name)
	return api.DownloadCaptureFile200ApplicationgzipResponse{
		Body: rc, ContentLength: size, Headers: api.DownloadCaptureFile200ResponseHeaders{ContentDisposition: &cd},
	}, nil
}

func (h *Handler) PollCapture(ctx context.Context, _ api.PollCaptureRequestObject) (api.PollCaptureResponseObject, error) {
	j, err := h.Svc.PollCapture(ctx, middleware.Device(ctx))
	if err != nil {
		return nil, err
	}
	return api.PollCapture200JSONResponse(j), nil
}

func (h *Handler) ReportCapture(ctx context.Context, r api.ReportCaptureRequestObject) (api.ReportCaptureResponseObject, error) {
	if err := h.Svc.ReportCapture(ctx, middleware.Device(ctx), r.CaptureId, *r.Body); err != nil {
		return nil, err
	}
	return api.ReportCapture204Response{}, nil
}

// UploadCaptureFile: the body is capped at 64 MiB by middleware.BodyLimit.
func (h *Handler) UploadCaptureFile(ctx context.Context, r api.UploadCaptureFileRequestObject) (api.UploadCaptureFileResponseObject, error) {
	if err := h.Svc.UploadCaptureFile(ctx, middleware.Device(ctx), r.CaptureId, r.Params.XContentSHA256, r.Body); err != nil {
		return nil, err
	}
	return api.UploadCaptureFile204Response{}, nil
}
